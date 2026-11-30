import { describe, expect, it } from "vitest";
import type { EngineEvent, PendingPlan, Spec } from "../types";
import {
  buildTimeline,
  classifySubagentRetryTitle,
  collectCommittedRunIds,
  collectFreshEventEffects,
  collectTerminalRunIds,
  deriveFollowState,
  groupTimelineBlocks,
  mergeEvents,
  reconcileActiveRun,
  reconcileProjectSnapshotActiveRun,
} from "./timeline";

const SAMPLE_SPEC: Spec = {
  app_name: "番茄钟计时器",
  summary: "支持专注与休息切换的番茄钟应用，持久化记录专注次数",
  features: [
    { id: "f1", title: "模式切换", desc: "支持 25 分钟专注与 5 分钟休息" },
    { id: "f2", title: "倒计时控制", desc: "开始、暂停与重置" },
  ],
  data: [{ collection: "sessions", fields: { completed: "number" } }],
  testids: {
    timer_display: { desc: "倒计时显示", dynamic: false },
    btn_start: { desc: "开始按钮", dynamic: false },
  },
  ui: { layout: "居中单卡片布局", style: "极简深色主题" },
  acceptance_checks: [
    { id: "chk_mode", desc: "切换专注与休息模式", steps: [{ click: "btn_break" }] },
    { id: "chk_timer", desc: "点击开始按钮倒计时正常递减", steps: [{ click: "btn_start" }] },
  ],
};

function ev(
  seq: number,
  type: EngineEvent["type"],
  agent: string,
  payload: Record<string, unknown>,
  tsOffsetSec = seq
): EngineEvent {
  const ts = new Date(Date.UTC(2026, 10, 28, 10, 0, tsOffsetSec)).toISOString();
  return {
    seq,
    project_id: "p_test",
    run_id: "run_1",
    ts,
    type,
    agent,
    payload,
  };
}

describe("groupTimelineBlocks (same-agent header merging)", () => {
  it("merges consecutive Mike (leader) routing activity and text prose into a single header", () => {
    const events: EngineEvent[] = [
      ev(1, "RUN_STARTED", "", { user_message: "做一个番茄钟", source: "chat" }),
      ev(2, "STEP_STARTED", "leader", { step: "routing", attempt: 0 }),
      ev(3, "SUBAGENT_STARTED", "leader", { model: "gpt-6.2-sol" }),
      ev(4, "CUSTOM", "leader", {
        name: "route_decided",
        value: {
          route: "new_app",
          reason: "首次创建应用",
          instruction: "构建番茄钟",
          user_facing: "我来为你创建一个番茄钟计时器。",
        },
      }),
      ev(5, "SUBAGENT_FINISHED", "leader", { ms: 5200, summary: "routing done" }),
      ev(6, "STEP_FINISHED", "leader", { step: "routing", attempt: 0, ok: true, ms: 5200 }),
      ev(7, "TEXT_MESSAGE_START", "leader", { message_id: "m1" }),
      ev(8, "TEXT_MESSAGE_CONTENT", "leader", {
        message_id: "m1",
        delta: "我来为你创建一个番茄钟计时器。",
      }),
      ev(9, "TEXT_MESSAGE_END", "leader", { message_id: "m1" }),
    ];

    const [run] = buildTimeline(events);
    const groups = groupTimelineBlocks(run.blocks);

    expect(groups).toHaveLength(1);
    expect(groups[0].kind).toBe("agent_group");
    if (groups[0].kind === "agent_group") {
      expect(groups[0].agent).toBe("leader");
      expect(groups[0].showHeader).toBe(true);
      expect(groups[0].blocks.map((b) => b.kind)).toEqual(["agent", "text"]);
      expect(groups[0].totalMs).toBe(5200);
    }
  });

  it("merges planner activity + spec_diff and never emits two adjacent headers for the same agent", () => {
    const events: EngineEvent[] = [
      ev(1, "RUN_STARTED", "", { user_message: "做一个番茄钟" }),
      ev(2, "SUBAGENT_STARTED", "leader", { model: "m" }),
      ev(3, "SUBAGENT_FINISHED", "leader", { ms: 1000 }),
      ev(4, "TEXT_MESSAGE_START", "leader", { message_id: "m1" }),
      ev(5, "TEXT_MESSAGE_CONTENT", "leader", { message_id: "m1", delta: "收到，开始规划。" }),
      ev(6, "TEXT_MESSAGE_END", "leader", { message_id: "m1" }),
      // Planner activity + spec_updated
      ev(7, "SUBAGENT_STARTED", "planner", { model: "m" }),
      ev(8, "SUBAGENT_FINISHED", "planner", { ms: 4000 }),
      ev(9, "CUSTOM", "planner", { name: "spec_updated", value: { spec: SAMPLE_SPEC, diff: ["+f1"] } }),
      // Engineer
      ev(10, "SUBAGENT_STARTED", "engineer", { model: "m" }),
      ev(11, "SUBAGENT_FINISHED", "engineer", { ms: 8000 }),
      // Verifier
      ev(12, "SUBAGENT_STARTED", "verifier", { model: "deterministic" }),
      ev(13, "SUBAGENT_FINISHED", "verifier", { ms: 3000 }),
      // Version committed + leader final summary (with raw JSON ignored)
      ev(14, "CUSTOM", "", {
        name: "version_committed",
        value: { version: 1, flagged: false, unverified: false, score: [1, 1, 1, 1, 2, 0] },
      }),
      ev(15, "SUBAGENT_STARTED", "leader", { model: "m" }),
      ev(16, "SUBAGENT_FINISHED", "leader", { ms: 1200, summary: '{"summary":"raw"}' }),
      ev(17, "TEXT_MESSAGE_START", "leader", { message_id: "m_raw" }),
      ev(18, "TEXT_MESSAGE_CONTENT", "leader", { message_id: "m_raw", delta: '{"summary":"leak"}' }),
      ev(19, "TEXT_MESSAGE_END", "leader", { message_id: "m_raw" }),
      ev(20, "TEXT_MESSAGE_START", "leader", { message_id: "m_final" }),
      ev(21, "TEXT_MESSAGE_CONTENT", "leader", {
        message_id: "m_final",
        delta: "番茄钟 v1 已完成，全部验收通过。",
      }),
      ev(22, "TEXT_MESSAGE_END", "leader", { message_id: "m_final" }),
    ];

    const [run] = buildTimeline(events);
    const groups = groupTimelineBlocks(run.blocks);

    const emittedHeaders = groups
      .filter((g): g is Extract<typeof g, { kind: "agent_group" }> => g.kind === "agent_group" && g.showHeader)
      .map((g) => g.agent);

    expect(emittedHeaders).toEqual(["leader", "planner", "engineer", "verifier", "leader"]);
    for (let i = 1; i < emittedHeaders.length; i++) {
      expect(emittedHeaders[i]).not.toBe(emittedHeaders[i - 1]);
    }

    // Planner group merges both agent + spec_diff
    const plannerGroup = groups.find(
      (g): g is Extract<typeof g, { kind: "agent_group" }> =>
        g.kind === "agent_group" && g.agent === "planner"
    );
    expect(plannerGroup?.blocks.map((b) => b.kind)).toEqual(["agent", "spec_diff"]);
  });

  it("suppresses duplicate header even when a standalone version_result sits between same-agent groups", () => {
    const events: EngineEvent[] = [
      ev(1, "RUN_STARTED", "", { user_message: "微调" }),
      ev(2, "TEXT_MESSAGE_START", "leader", { message_id: "m1" }),
      ev(3, "TEXT_MESSAGE_CONTENT", "leader", { message_id: "m1", delta: "准备提交版本。" }),
      ev(4, "TEXT_MESSAGE_END", "leader", { message_id: "m1" }),
      ev(5, "CUSTOM", "", {
        name: "version_committed",
        value: { version: 2, flagged: false, unverified: false, score: [1] },
      }),
      ev(6, "TEXT_MESSAGE_START", "leader", { message_id: "m2" }),
      ev(7, "TEXT_MESSAGE_CONTENT", "leader", { message_id: "m2", delta: "已完成 v2。" }),
      ev(8, "TEXT_MESSAGE_END", "leader", { message_id: "m2" }),
    ];

    const [run] = buildTimeline(events);
    const groups = groupTimelineBlocks(run.blocks);

    const headers = groups
      .filter((g): g is Extract<typeof g, { kind: "agent_group" }> => g.kind === "agent_group" && g.showHeader)
      .map((g) => g.agent);

    expect(headers).toEqual(["leader"]);
  });
});

describe("deriveFollowState (Follow Agent phase transitions)", () => {
  it("progresses cleanly through spec -> code -> verify -> preview without truncating stream code", () => {
    const stream: EngineEvent[] = [
      ev(1, "RUN_STARTED", "", { user_message: "做一个番茄钟" }, 0),
      ev(2, "STEP_STARTED", "leader", { step: "routing", attempt: 0 }, 1),
    ];

    // 1. Routing/Planning before spec arrives -> spec skeleton
    let state = deriveFollowState(buildTimeline(stream)[0]);
    expect(state.phase).toBe("spec");
    expect(state.specReady).toBe(false);

    // 2. Spec updated -> spec document ready
    stream.push(
      ev(3, "STEP_FINISHED", "leader", { step: "routing", ok: true, ms: 1000 }, 2),
      ev(4, "STEP_STARTED", "planner", { step: "planning", attempt: 0 }, 3),
      ev(5, "CUSTOM", "planner", { name: "spec_updated", value: { spec: SAMPLE_SPEC, diff: ["+f1"] } }, 6)
    );
    state = deriveFollowState(buildTimeline(stream)[0]);
    expect(state.phase).toBe("spec");
    expect(state.specReady).toBe(true);
    expect(state.spec?.app_name).toBe("番茄钟计时器");

    // 3. Coding -> full untruncated TOOL_CALL_ARGS stream (> 2000 chars)
    const chunkA = "<!doctype html>\n<html>\n<body>\n" + "<!-- a -->\n".repeat(120);
    const chunkB = "<main data-testid=\"timer_display\">25:00</main>\n" + "<!-- b -->\n".repeat(120) + "</body></html>";
    stream.push(
      ev(6, "STEP_FINISHED", "planner", { step: "planning", ok: true, ms: 3000 }, 7),
      ev(7, "STEP_STARTED", "engineer", { step: "coding", attempt: 0 }, 8),
      ev(8, "SUBAGENT_STARTED", "engineer", { model: "coder" }, 8),
      ev(9, "TOOL_CALL_START", "engineer", { tool_call_id: "t_code", tool: "write_file", file: "index.html" }, 9),
      ev(10, "TOOL_CALL_ARGS", "engineer", { tool_call_id: "t_code", delta: chunkA }, 10),
      ev(11, "TOOL_CALL_ARGS", "engineer", { tool_call_id: "t_code", delta: chunkB }, 12)
    );
    state = deriveFollowState(buildTimeline(stream)[0]);
    expect(state.phase).toBe("code");
    expect(state.streamCode).not.toBeNull();
    expect(state.streamCode?.file).toBe("index.html");
    expect(state.streamCode?.content).toBe(chunkA + chunkB);
    expect(state.streamCode?.chars).toBe((chunkA + chunkB).length);
    expect(state.streamCode?.chars).toBeGreaterThan(2000);
    expect(state.streamCode?.charsPerSec).toBeGreaterThan(0);

    // 4. Static check & runtime check -> verify phase with live acceptance_checks
    stream.push(
      ev(12, "TOOL_CALL_END", "engineer", { tool_call_id: "t_code" }, 13),
      ev(13, "TOOL_CALL_RESULT", "engineer", { tool_call_id: "t_code", ok: true, result: { lines: 250 } }, 13),
      ev(14, "SUBAGENT_FINISHED", "engineer", { ms: 5000 }, 13),
      ev(15, "STEP_FINISHED", "engineer", { step: "coding", ok: true, ms: 5000 }, 13),
      ev(16, "SUBAGENT_STARTED", "verifier", { model: "deterministic" }, 14),
      ev(17, "STEP_STARTED", "verifier", { step: "static_check", attempt: 0 }, 14),
      ev(18, "TOOL_CALL_START", "verifier", { tool_call_id: "t_static", tool: "static_check" }, 14),
      ev(19, "TOOL_CALL_END", "verifier", { tool_call_id: "t_static" }, 15),
      ev(20, "TOOL_CALL_RESULT", "verifier", { tool_call_id: "t_static", ok: true, result: { issues: [] } }, 15),
      ev(21, "STEP_FINISHED", "verifier", { step: "static_check", ok: true, ms: 100 }, 15),
      ev(22, "STEP_STARTED", "verifier", { step: "runtime_check", attempt: 0 }, 16),
      ev(23, "TOOL_CALL_START", "verifier", { tool_call_id: "t_run", tool: "run_checks" }, 16)
    );
    state = deriveFollowState(buildTimeline(stream)[0]);
    expect(state.phase).toBe("verify");
    expect(state.verify.staticCheckStatus).toBe("pass");
    expect(state.verify.runtimeStatus).toBe("running");
    expect(state.verify.checks.map((c) => c.status)).toEqual(["running", "running"]);

    // 5. Runtime checks complete -> hydrated results
    stream.push(
      ev(24, "TOOL_CALL_END", "verifier", { tool_call_id: "t_run" }, 19),
      ev(
        25,
        "TOOL_CALL_RESULT",
        "verifier",
        {
          tool_call_id: "t_run",
          ok: true,
          result: {
            ms: 2800,
            load: {
              first_error: null,
              error_count: 0,
              blank: false,
              visible_chars: 180,
              missing_testids: [],
              harness_error: null,
            },
            checks: [
              { id: "chk_mode", pass: true, failed_step: 0, reason: "", error: null, excerpt: "" },
              { id: "chk_timer", pass: true, failed_step: 0, reason: "", error: null, excerpt: "" },
            ],
          },
        },
        19
      ),
      ev(26, "STEP_FINISHED", "verifier", { step: "runtime_check", ok: true, ms: 2800 }, 19),
      ev(27, "SUBAGENT_FINISHED", "verifier", { ms: 3000 }, 19)
    );
    state = deriveFollowState(buildTimeline(stream)[0]);
    expect(state.phase).toBe("verify");
    expect(state.verify.runtimeStatus).toBe("pass");
    expect(state.verify.passedCount).toBe(2);
    expect(state.verify.totalCount).toBe(2);

    // 6. version_committed -> automatically flips to preview!
    stream.push(
      ev(28, "STEP_STARTED", "", { step: "commit", attempt: 0 }, 20),
      ev(
        29,
        "CUSTOM",
        "",
        { name: "version_committed", value: { version: 1, flagged: false, unverified: false, score: [1, 1, 1, 1, 2, 0] } },
        20
      )
    );
    state = deriveFollowState(buildTimeline(stream)[0]);
    expect(state.phase).toBe("preview");
    expect(state.committedVersion).toBe(1);
  });

  it("handles repair retry transitions back from verify -> code -> verify and uses fallbackSpec on small_edit", () => {
    const stream: EngineEvent[] = [
      ev(1, "RUN_STARTED", "", { user_message: "把按钮改成蓝色" }, 0),
      ev(2, "STEP_STARTED", "leader", { step: "routing", attempt: 0 }, 1),
    ];

    let state = deriveFollowState(buildTimeline(stream)[0], SAMPLE_SPEC);
    expect(state.phase).toBe("spec");
    expect(state.specReady).toBe(true);
    expect(state.spec?.app_name).toBe("番茄钟计时器");

    stream.push(
      ev(3, "STEP_STARTED", "verifier", { step: "repairing", attempt: 1 }, 2),
      ev(4, "CUSTOM", "verifier", { name: "fix_brief", value: { attempt: 1, category: "runtime", text: "修复点击计数" } }, 2)
    );
    state = deriveFollowState(buildTimeline(stream)[0], SAMPLE_SPEC);
    expect(state.phase).toBe("verify");
    expect(state.verify.fixBriefs).toHaveLength(1);

    stream.push(
      ev(5, "STEP_STARTED", "engineer", { step: "coding", attempt: 1 }, 3),
      ev(6, "TOOL_CALL_START", "engineer", { tool_call_id: "t_patch", tool: "patch_file", file: "index.html" }, 3),
      ev(7, "TOOL_CALL_ARGS", "engineer", { tool_call_id: "t_patch", delta: "<!-- patch -->" }, 4)
    );
    state = deriveFollowState(buildTimeline(stream)[0], SAMPLE_SPEC);
    expect(state.phase).toBe("code");
    expect(state.streamCode?.tool).toBe("patch_file");
    expect(state.streamCode?.content).toBe("<!-- patch -->");
  });

  it("deduplicates and orders events cleanly on reconnect via mergeEvents", () => {
    const existing = [ev(1, "RUN_STARTED", "", {}), ev(3, "STEP_STARTED", "leader", { step: "routing" })];
    const incoming = [ev(3, "STEP_STARTED", "leader", { step: "routing" }), ev(2, "SUBAGENT_STARTED", "leader", {})];
    const merged = mergeEvents(existing, incoming);
    expect(merged.map((e) => e.seq)).toEqual([1, 2, 3]);
  });
});

describe("Wave 6 timeline regressions (P1-2, P2-3, P2-4, P2-5)", () => {
  it("closes all verifier blocks cleanly after failed verify -> fix_brief -> repair -> pass -> RUN_FINISHED (P1-2 & P2-5)", () => {
    const events: EngineEvent[] = [
      ev(1, "RUN_STARTED", "", { user_message: "做一个健身房私教排课系统", source: "chat" }, 0),
      // Engineer initial write
      ev(2, "STEP_STARTED", "engineer", { step: "coding", attempt: 0 }, 1),
      ev(3, "SUBAGENT_STARTED", "engineer", { model: "gpt-6.2-sol" }, 1),
      ev(4, "TOOL_CALL_START", "engineer", { tool_call_id: "t_write_0", tool: "write_file", file: "index.html" }, 2),
      ev(5, "TOOL_CALL_END", "engineer", { tool_call_id: "t_write_0" }, 5),
      ev(6, "TOOL_CALL_RESULT", "engineer", { tool_call_id: "t_write_0", ok: true, result: { lines: 315 } }, 5),
      ev(7, "SUBAGENT_FINISHED", "engineer", { ms: 4000 }, 5),
      ev(8, "STEP_FINISHED", "engineer", { step: "coding", ok: true, ms: 4000 }, 5),
      // Attempt 0 Verifier: static ok, runtime fails 0/4 -> SUBAGENT_FINISHED -> fix_brief(attempt: 1)
      ev(9, "SUBAGENT_STARTED", "verifier", { model: "deterministic" }, 6),
      ev(10, "STEP_STARTED", "verifier", { step: "static_check", attempt: 0 }, 6),
      ev(11, "TOOL_CALL_START", "verifier", { tool_call_id: "t_st_0", tool: "static_check" }, 6),
      ev(12, "TOOL_CALL_END", "verifier", { tool_call_id: "t_st_0" }, 7),
      ev(13, "TOOL_CALL_RESULT", "verifier", { tool_call_id: "t_st_0", ok: true, result: { issues: [] } }, 7),
      ev(14, "STEP_FINISHED", "verifier", { step: "static_check", ok: true, ms: 100 }, 7),
      ev(15, "STEP_STARTED", "verifier", { step: "runtime_check", attempt: 0 }, 8),
      ev(16, "TOOL_CALL_START", "verifier", { tool_call_id: "t_rt_0", tool: "run_checks" }, 8),
      ev(17, "TOOL_CALL_END", "verifier", { tool_call_id: "t_rt_0" }, 11),
      ev(18, "TOOL_CALL_RESULT", "verifier", { tool_call_id: "t_rt_0", ok: false, result: { load: { error_count: 1 }, checks: [] } }, 11),
      ev(19, "STEP_FINISHED", "verifier", { step: "runtime_check", ok: false, ms: 3000 }, 11),
      ev(20, "SUBAGENT_FINISHED", "verifier", { ms: 3100 }, 11),
      ev(21, "CUSTOM", "verifier", {
        name: "fix_brief",
        value: { attempt: 1, category: "runtime", text: "移除 navigator.locks 调用" },
      }, 12),
      // Repair cycle: engineer patch + verifier attempt 1 passes
      ev(22, "STEP_STARTED", "engineer", { step: "repairing", attempt: 1 }, 13),
      ev(23, "SUBAGENT_STARTED", "engineer", { model: "gpt-6.2-sol" }, 13),
      ev(24, "SUBAGENT_FINISHED", "engineer", { ms: 2000 }, 15),
      ev(25, "STEP_FINISHED", "engineer", { step: "repairing", ok: true, ms: 2000 }, 15),
      ev(26, "SUBAGENT_STARTED", "verifier", { model: "deterministic" }, 16),
      ev(27, "STEP_STARTED", "verifier", { step: "runtime_check", attempt: 1 }, 16),
      ev(28, "TOOL_CALL_START", "verifier", { tool_call_id: "t_rt_1", tool: "run_checks" }, 16),
      ev(29, "TOOL_CALL_END", "verifier", { tool_call_id: "t_rt_1" }, 19),
      ev(30, "TOOL_CALL_RESULT", "verifier", { tool_call_id: "t_rt_1", ok: true, result: { load: { error_count: 0 }, checks: [] } }, 19),
      ev(31, "STEP_FINISHED", "verifier", { step: "runtime_check", ok: true, ms: 3000 }, 19),
      ev(32, "SUBAGENT_FINISHED", "verifier", { ms: 3100 }, 19),
      ev(33, "CUSTOM", "", { name: "version_committed", value: { version: 1, flagged: false, unverified: false, score: [1] } }, 20),
      ev(34, "RUN_FINISHED", "", { status: "done", version: 1 }, 21),
    ];

    const [run] = buildTimeline(events);
    expect(run.status).toBe("done");

    const agentBlocks = run.blocks.filter((b) => b.kind === "agent");
    // Zero running agent blocks or unended tool calls remain
    expect(agentBlocks.filter((b) => b.status === "running")).toHaveLength(0);
    for (const b of agentBlocks) {
      expect(b.tools.filter((t) => !t.ended)).toHaveLength(0);
    }

    // Verify P2-5: attempt: 1 renders as 第 1 轮自修诊断 (not 第 2 轮)
    const verifierBlocks = agentBlocks.filter((b) => b.agent === "verifier");
    expect(verifierBlocks).toHaveLength(2);
    expect(verifierBlocks[0].notes[0]?.title).toBe("第 1 轮自修诊断 (runtime)");

    // Zero live groups in grouped timeline
    const groups = groupTimelineBlocks(run.blocks);
    const liveGroups = groups.filter((g) => g.kind === "agent_group" && g.isLive);
    expect(liveGroups).toHaveLength(0);
  });

  it("renders user-initiated Stop (context canceled) as neutral stopped status instead of error (P2-3)", () => {
    const events: EngineEvent[] = [
      ev(1, "RUN_STARTED", "", { user_message: "把配色改成暖色调" }, 0),
      ev(2, "STEP_STARTED", "engineer", { step: "coding", attempt: 0 }, 1),
      ev(3, "SUBAGENT_STARTED", "engineer", { model: "gpt-6.2-sol" }, 1),
      ev(4, "SUBAGENT_ERROR", "engineer", { message: "context canceled", will_retry: false }, 3),
      ev(5, "STEP_FINISHED", "engineer", { step: "coding", ok: false, ms: 1800 }, 3),
      ev(6, "RUN_FINISHED", "", { status: "stopped" }, 4),
    ];

    const [run] = buildTimeline(events);
    expect(run.status).toBe("stopped");
    expect(run.error).toBeUndefined();

    const engBlock = run.blocks.find((b) => b.kind === "agent" && b.agent === "engineer");
    expect(engBlock?.kind).toBe("agent");
    if (engBlock?.kind === "agent") {
      expect(engBlock.status).toBe("stopped");
      expect(engBlock.notes).toHaveLength(0);
    }
  });

  it("marks consecutive identical prompts as retry without duplicating full user prompt bubble (P2-4)", () => {
    const run1Events: EngineEvent[] = [
      { ...ev(1, "RUN_STARTED", "", { user_message: "做一个健身房排课系统" }), run_id: "run_1" },
      { ...ev(2, "RUN_ERROR", "", { code: "llm_error", message: "timeout" }), run_id: "run_1" },
    ];
    const run2Events: EngineEvent[] = [
      { ...ev(3, "RUN_STARTED", "", { user_message: "做一个健身房排课系统" }), run_id: "run_2" },
      { ...ev(4, "RUN_FINISHED", "", { status: "done", version: 1 }), run_id: "run_2" },
    ];
    const run3Events: EngineEvent[] = [
      { ...ev(5, "RUN_STARTED", "", { user_message: "增加深色模式" }), run_id: "run_3" },
      { ...ev(6, "RUN_FINISHED", "", { status: "done", version: 2 }), run_id: "run_3" },
    ];

    const runs = buildTimeline([...run1Events, ...run2Events, ...run3Events]);
    expect(runs).toHaveLength(3);
    expect(runs[0].isRetryOfPrevious).toBeFalsy();
    expect(runs[1].isRetryOfPrevious).toBe(true);
    expect(runs[2].isRetryOfPrevious).toBeFalsy();
  });
});

describe("Wave 7C multi-file live streaming & compile metrics", () => {
  it("accumulates liveFiles across sequential src/App.tsx and src/components/Board.tsx tool calls", () => {
    const events: EngineEvent[] = [
      ev(1, "RUN_STARTED", "", { user_message: "做一个看板应用", source: "chat" }, 0),
      ev(2, "STEP_STARTED", "engineer", { step: "coding", attempt: 0 }, 1),
      ev(3, "SUBAGENT_STARTED", "engineer", { model: "coder" }, 1),
      // First file: src/App.tsx
      ev(4, "TOOL_CALL_START", "engineer", { tool_call_id: "t_app", tool: "write_file", file: "src/App.tsx" }, 2),
      ev(5, "TOOL_CALL_ARGS", "engineer", { tool_call_id: "t_app", delta: "import { Board } from './components/Board';\n" }, 3),
      ev(6, "TOOL_CALL_ARGS", "engineer", { tool_call_id: "t_app", delta: "export function App() { return <Board />; }\n" }, 4),
      ev(7, "TOOL_CALL_END", "engineer", { tool_call_id: "t_app" }, 5),
      ev(8, "TOOL_CALL_RESULT", "engineer", { tool_call_id: "t_app", ok: true, result: { lines: 2 } }, 5),
      // Second file: src/components/Board.tsx (still actively writing)
      ev(9, "TOOL_CALL_START", "engineer", { tool_call_id: "t_board", tool: "write_file", file: "src/components/Board.tsx" }, 6),
      ev(10, "TOOL_CALL_ARGS", "engineer", { tool_call_id: "t_board", delta: "export function Board() {\n  return <div data-testid=\"board\">Kanban</div>;\n}" }, 7),
    ];

    const [run] = buildTimeline(events);
    const state = deriveFollowState(run, null, Date.UTC(2026, 10, 28, 10, 0, 8));

    expect(state.phase).toBe("code");
    expect(state.liveFileOrder).toEqual(["src/App.tsx", "src/components/Board.tsx"]);
    expect(state.activeFile).toBe("src/components/Board.tsx");

    expect(state.liveFiles["src/App.tsx"]).toMatchObject({
      path: "src/App.tsx",
      status: "done",
      tool: "write_file",
    });
    expect(state.liveFiles["src/App.tsx"].content).toContain("export function App()");
    expect(state.liveFiles["src/App.tsx"].chars).toBe(
      "import { Board } from './components/Board';\nexport function App() { return <Board />; }\n".length
    );

    expect(state.liveFiles["src/components/Board.tsx"]).toMatchObject({
      path: "src/components/Board.tsx",
      status: "writing",
      tool: "write_file",
    });
    expect(state.liveFiles["src/components/Board.tsx"].content).toContain("data-testid=\"board\"");

    // Backward-compatible streamCode points to the active file
    expect(state.streamCode?.file).toBe("src/components/Board.tsx");
    expect(state.streamCode?.ended).toBe(false);
  });

  it("handles SUBAGENT_PROGRESS multi-file streaming and surfaces esbuild_ms/tailwind_ms from STEP_FINISHED", () => {
    const events: EngineEvent[] = [
      ev(1, "RUN_STARTED", "", { user_message: "做一个统计看板" }, 0),
      ev(2, "STEP_STARTED", "engineer", { step: "coding", attempt: 0 }, 1),
      ev(3, "SUBAGENT_PROGRESS", "engineer", {
        file: "src/App.tsx",
        delta: "export default function App() { return null; }",
        done: true,
      }, 2),
      ev(4, "SUBAGENT_PROGRESS", "engineer", {
        file: "src/components/Stats.tsx",
        delta: "export function Stats() { return <section />; }",
        done: true,
      }, 3),
      ev(5, "STEP_FINISHED", "engineer", { step: "coding", ok: true, ms: 2000 }, 3),
      ev(6, "STEP_STARTED", "verifier", { step: "compile", attempt: 0 }, 4),
      ev(7, "STEP_FINISHED", "verifier", {
        step: "compile",
        ok: true,
        ms: 180,
        esbuild_ms: 115,
        tailwind_ms: 65,
      }, 4),
    ];

    const [run] = buildTimeline(events);
    const state = deriveFollowState(run);

    expect(state.liveFileOrder).toEqual(["src/App.tsx", "src/components/Stats.tsx"]);
    expect(state.liveFiles["src/App.tsx"].status).toBe("done");
    expect(state.liveFiles["src/components/Stats.tsx"].status).toBe("done");
    expect(state.compileMs).toEqual({ esbuild_ms: 115, tailwind_ms: 65 });
    expect(state.phase).toBe("verify");
  });

  it("falls back cleanly to index.html for single-file runs with no file payload", () => {
    const events: EngineEvent[] = [
      ev(1, "RUN_STARTED", "", { user_message: "做一个计数器" }, 0),
      ev(2, "STEP_STARTED", "engineer", { step: "coding", attempt: 0 }, 1),
      ev(3, "TOOL_CALL_START", "engineer", { tool_call_id: "t1", tool: "write_file" }, 2),
      ev(4, "TOOL_CALL_ARGS", "engineer", { tool_call_id: "t1", delta: "<!doctype html><h1>0</h1>" }, 3),
    ];

    const [run] = buildTimeline(events);
    const state = deriveFollowState(run);

    expect(state.liveFileOrder).toEqual(["index.html"]);
    expect(state.activeFile).toBe("index.html");
    expect(state.liveFiles["index.html"].content).toBe("<!doctype html><h1>0</h1>");
    expect(state.liveFiles["index.html"].status).toBe("writing");
  });
});

describe("Phase 1C honest timeline retry classification & superseded 0-line folding", () => {
  it("differentiates retry labels by agent and error cause without fake 规格自检未通过 copy", () => {
    expect(classifySubagentRetryTitle("planner", "missing acceptance_checks")).toBe(
      "规格校验未通过，自动重试"
    );
    expect(
      classifySubagentRetryTitle("engineer", "工程师产物无效: 补丁 2 没有匹配", "patch_mismatch")
    ).toBe("局部补丁未命中，自动切换精准重试");
    expect(
      classifySubagentRetryTitle("engineer", "stream error: HTTP/2 INTERNAL_ERROR", "stream_reset")
    ).toBe("连接波动，自动续传重试");
    expect(
      classifySubagentRetryTitle("engineer", "工程师产物无效: 标签未闭合", "truncated")
    ).toBe("连接波动，自动续传重试");
  });

  it("folds intermediate engineer patch_mismatch and stream_reset 0-line failures cleanly when run succeeds", () => {
    const events: EngineEvent[] = [
      ev(1, "RUN_STARTED", "", { user_message: "增加搜索框与低库存徽标", source: "chat" }, 0),
      // Attempt 0: patch_mismatch + stream_reset leaving 0-line failed tool calls
      ev(2, "STEP_STARTED", "engineer", { step: "coding", attempt: 0 }, 1),
      ev(3, "SUBAGENT_STARTED", "engineer", { model: "gpt-6.2-sol" }, 1),
      ev(4, "TOOL_CALL_START", "engineer", { tool_call_id: "t_p1", tool: "patch_file", file: "src/pages/PosPage.tsx" }, 2),
      ev(5, "TOOL_CALL_END", "engineer", { tool_call_id: "t_p1" }, 3),
      ev(6, "TOOL_CALL_RESULT", "engineer", { tool_call_id: "t_p1", ok: false, result: { file: "src/pages/PosPage.tsx", lines: 0 } }, 3),
      ev(7, "SUBAGENT_ERROR", "engineer", {
        message: "工程师产物无效: 补丁 2 没有匹配",
        kind: "patch_mismatch",
        will_retry: true,
      }, 3),
      ev(8, "TOOL_CALL_START", "engineer", { tool_call_id: "t_s1", tool: "write_file", file: "src/App.tsx" }, 4),
      ev(9, "TOOL_CALL_START", "engineer", { tool_call_id: "t_s2", tool: "write_file", file: "src/pages/PosPage.tsx" }, 5),
      ev(10, "TOOL_CALL_RESULT", "engineer", { tool_call_id: "t_s1", ok: false, result: { file: "src/App.tsx", lines: 0 } }, 6),
      ev(11, "TOOL_CALL_RESULT", "engineer", { tool_call_id: "t_s2", ok: false, result: { file: "src/pages/PosPage.tsx", lines: 0 } }, 6),
      ev(12, "SUBAGENT_ERROR", "engineer", {
        message: "stream error: HTTP/2 INTERNAL_ERROR",
        kind: "stream_reset",
        will_retry: true,
      }, 6),
      // Fallback attempt ends with will_retry: false before outer orchestrator retries attempt 1
      ev(13, "SUBAGENT_ERROR", "engineer", {
        message: "工程师产物无效: 标签未闭合",
        will_retry: false,
      }, 8),
      // Attempt 1: engineer succeeds cleanly
      ev(14, "STEP_STARTED", "engineer", { step: "coding", attempt: 1 }, 9),
      ev(15, "SUBAGENT_STARTED", "engineer", { model: "gpt-6.2-sol" }, 9),
      ev(16, "TOOL_CALL_START", "engineer", { tool_call_id: "t_ok", tool: "patch_file", file: "src/pages/PosPage.tsx" }, 10),
      ev(17, "TOOL_CALL_END", "engineer", { tool_call_id: "t_ok" }, 12),
      ev(18, "TOOL_CALL_RESULT", "engineer", { tool_call_id: "t_ok", ok: true, result: { file: "src/pages/PosPage.tsx", lines: 184 } }, 12),
      ev(19, "SUBAGENT_FINISHED", "engineer", { ms: 52000 }, 12),
      ev(20, "STEP_FINISHED", "engineer", { step: "coding", ok: true, ms: 52000 }, 12),
      ev(21, "CUSTOM", "", { name: "version_committed", value: { version: 2, flagged: false, unverified: false, score: [1, 1, 1, 1, 6, 0] } }, 15),
      ev(22, "RUN_FINISHED", "", { status: "done", version: 2 }, 16),
    ];

    const [run] = buildTimeline(events);
    expect(run.status).toBe("done");
    expect(run.error).toBeUndefined();

    const engBlocks = run.blocks.filter(
      (b): b is Extract<typeof b, { kind: "agent" }> => b.kind === "agent" && b.agent === "engineer"
    );
    expect(engBlocks).toHaveLength(2);

    // No block should stay in scary red "error" status once recovered
    expect(engBlocks.every((b) => b.status === "done")).toBe(true);

    // First block's 0-line failed tools are all folded as superseded
    const attempt0 = engBlocks[0];
    expect(attempt0.tools.every((t) => t.superseded === true)).toBe(true);
    expect(attempt0.notes.every((n) => n.willRetry === true)).toBe(true);
    expect(attempt0.notes.some((n) => n.title.includes("规格自检未通过"))).toBe(false);
    expect(attempt0.notes.some((n) => n.title === "执行失败")).toBe(false);
    expect(attempt0.notes[0].title).toBe("局部补丁未命中，自动切换精准重试");
    expect(attempt0.notes[1].title).toBe("连接波动，自动续传重试");
    expect(attempt0.notes[2].title).toBe("连接波动，自动续传重试");

    // Second block's successful patch remains active & visible
    const attempt1 = engBlocks[1];
    expect(attempt1.tools).toHaveLength(1);
    expect(attempt1.tools[0].superseded).toBeFalsy();
    expect(attempt1.tools[0].ok).toBe(true);
  });

  it("preserves terminal error state only when the entire run ends in RUN_ERROR", () => {
    const events: EngineEvent[] = [
      ev(1, "RUN_STARTED", "", { user_message: "做一个复杂应用" }, 0),
      ev(2, "STEP_STARTED", "engineer", { step: "coding", attempt: 0 }, 1),
      ev(3, "SUBAGENT_STARTED", "engineer", { model: "gpt-6.2-sol" }, 1),
      ev(4, "SUBAGENT_ERROR", "engineer", { message: "upstream 500", will_retry: false }, 2),
      ev(5, "RUN_ERROR", "", { code: "llm_error", message: "upstream 500" }, 2),
    ];

    const [run] = buildTimeline(events);
    expect(run.status).toBe("failed");
    expect(run.error).toEqual({ code: "llm_error", message: "upstream 500" });

    const engBlock = run.blocks.find(
      (b): b is Extract<typeof b, { kind: "agent" }> => b.kind === "agent" && b.agent === "engineer"
    );
    expect(engBlock?.status).toBe("error");
    expect(engBlock?.notes[0]).toMatchObject({
      type: "error",
      title: "执行失败",
      willRetry: false,
    });
  });

  it("treats run.status === failed as terminal even when run.error is empty", () => {
    const events: EngineEvent[] = [
      ev(1, "RUN_STARTED", "", { user_message: "做一个账单应用" }, 0),
      ev(2, "STEP_STARTED", "engineer", { step: "coding", attempt: 0 }, 1),
      ev(3, "SUBAGENT_STARTED", "engineer", { model: "gpt-6.2-sol" }, 1),
      ev(4, "SUBAGENT_ERROR", "engineer", { message: "syntax check failed", will_retry: false }, 2),
      ev(5, "RUN_FINISHED", "", { status: "failed" }, 2),
    ];

    const [run] = buildTimeline(events);
    expect(run.status).toBe("failed");
    expect(run.error).toBeUndefined();

    const engBlock = run.blocks.find(
      (b): b is Extract<typeof b, { kind: "agent" }> => b.kind === "agent" && b.agent === "engineer"
    );
    expect(engBlock?.status).toBe("error");
    expect(engBlock?.notes[0]).toMatchObject({
      type: "error",
      title: "执行失败",
      willRetry: false,
    });
  });

  it("does not fold will_retry: false errors on an active running run until a subsequent recovery attempt starts", () => {
    const activeEvents: EngineEvent[] = [
      ev(1, "RUN_STARTED", "", { user_message: "做一个记账本" }, 0),
      ev(2, "STEP_STARTED", "engineer", { step: "coding", attempt: 0 }, 1),
      ev(3, "SUBAGENT_STARTED", "engineer", { model: "gpt-6.2-sol" }, 1),
      ev(4, "SUBAGENT_ERROR", "engineer", { message: "upstream 502", will_retry: false }, 2),
    ];

    const [activeRun] = buildTimeline(activeEvents);
    expect(activeRun.status).toBe("running");

    const activeEng = activeRun.blocks.find(
      (b): b is Extract<typeof b, { kind: "agent" }> => b.kind === "agent" && b.agent === "engineer"
    );
    expect(activeEng?.status).toBe("error");
    expect(activeEng?.notes[0]).toMatchObject({
      type: "error",
      title: "执行失败",
      willRetry: false,
    });

    // Once a subsequent engineer recovery attempt actually starts, the earlier failure folds cleanly
    const recoveringEvents: EngineEvent[] = [
      ...activeEvents,
      ev(5, "STEP_STARTED", "engineer", { step: "coding", attempt: 1 }, 3),
      ev(6, "SUBAGENT_STARTED", "engineer", { model: "gpt-6.2-sol" }, 3),
    ];

    const [recoveringRun] = buildTimeline(recoveringEvents);
    expect(recoveringRun.status).toBe("running");
    const engBlocks = recoveringRun.blocks.filter(
      (b): b is Extract<typeof b, { kind: "agent" }> => b.kind === "agent" && b.agent === "engineer"
    );
    expect(engBlocks).toHaveLength(2);
    expect(engBlocks[0].status).toBe("done");
    expect(engBlocks[0].notes[0]).toMatchObject({
      type: "warn",
      willRetry: true,
    });
    expect(engBlocks[1].status).toBe("running");
  });
});

describe("Phase 2C compile-fix inner loop & watchdog sequence guard", () => {
  it("renders Phase 2A CUSTOM compile_fix and inner compile_fix steps as a calm compact step without red error boxes", () => {
    const events: EngineEvent[] = [
      ev(1, "RUN_STARTED", "", { user_message: "做一个财务看板", source: "chat" }, 0),
      ev(2, "STEP_STARTED", "engineer", { step: "coding", attempt: 0 }, 1),
      ev(3, "SUBAGENT_STARTED", "engineer", { model: "gpt-6.2-sol" }, 1),
      ev(4, "TOOL_CALL_START", "engineer", { tool_call_id: "t1", tool: "write_file", file: "src/App.tsx" }, 2),
      ev(5, "TOOL_CALL_END", "engineer", { tool_call_id: "t1" }, 4),
      ev(6, "TOOL_CALL_RESULT", "engineer", { tool_call_id: "t1", ok: true, result: { lines: 120 } }, 4),
      // Inner compile check fails and triggers inner compile_fix round 1
      ev(7, "STEP_STARTED", "engineer", { step: "compile_check", attempt: 0 }, 5),
      ev(8, "STEP_FINISHED", "engineer", { step: "compile_check", ok: false, ms: 90 }, 5),
      ev(9, "STEP_STARTED", "engineer", { step: "compile_fix", round: 1, file: "src/App.tsx" }, 6),
      ev(10, "CUSTOM", "engineer", {
        name: "compile_fix",
        value: {
          round: 1,
          file: "src/App.tsx",
          error: "src/App.tsx:42:12 Expected ';' but found '}'",
        },
      }, 6),
      ev(11, "TOOL_CALL_START", "engineer", { tool_call_id: "t2", tool: "patch_file", file: "src/App.tsx" }, 7),
      ev(12, "TOOL_CALL_END", "engineer", { tool_call_id: "t2" }, 8),
      ev(13, "TOOL_CALL_RESULT", "engineer", { tool_call_id: "t2", ok: true, result: { lines: 120 } }, 8),
      ev(14, "STEP_FINISHED", "engineer", { step: "compile_fix", ok: true, ms: 2100 }, 8),
    ];

    // While inner loop is active (before RUN_FINISHED), Follow phase stays in "code" and coding stage stays calm
    const [midRun] = buildTimeline(events.slice(0, 10));
    const codingStageMid = midRun.stages.find((s) => s.key === "coding");
    expect(codingStageMid?.status).toBe("running");
    expect(codingStageMid?.detail).toBe("编译预检自动修复");
    expect(deriveFollowState(midRun).phase).toBe("code");

    const finalEvents: EngineEvent[] = [
      ...events,
      ev(15, "SUBAGENT_FINISHED", "engineer", { ms: 7000 }, 8),
      ev(16, "STEP_FINISHED", "engineer", { step: "coding", ok: true, ms: 7000 }, 8),
      ev(17, "CUSTOM", "", { name: "version_committed", value: { version: 1, flagged: false, unverified: false, score: [1] } }, 10),
      ev(18, "RUN_FINISHED", "", { status: "done", version: 1 }, 11),
    ];

    const [run] = buildTimeline(finalEvents);
    expect(run.status).toBe("done");

    const engBlock = run.blocks.find(
      (b): b is Extract<typeof b, { kind: "agent" }> => b.kind === "agent" && b.agent === "engineer"
    );
    expect(engBlock?.status).toBe("done");
    // Deduplicated to ONE calm compile_fix note (not duplicated between STEP_STARTED and CUSTOM)
    expect(engBlock?.notes).toHaveLength(1);
    expect(engBlock?.notes[0]).toMatchObject({
      type: "info",
      kind: "compile_fix",
      willRetry: false,
      title: "编译预检自动修复（第 1 轮） · src/App.tsx",
      body: "src/App.tsx:42:12 Expected ';' but found '}'",
    });
    expect(engBlock?.notes.some((n) => n.type === "error")).toBe(false);
    expect(classifySubagentRetryTitle("engineer", "esbuild error", "compile_fix")).toBe(
      "编译预检自动修复"
    );
  });

  it("collectFreshEventEffects ignores already-applied sequences so delayed polls never revert selectedVersionN or clobber active runs", () => {
    const sseBatch: EngineEvent[] = [
      ev(10, "RUN_STARTED", "", { user_message: "v1" }, 1),
      ev(11, "CUSTOM", "", { name: "version_committed", value: { version: 2 } }, 2),
      ev(12, "RUN_FINISHED", "", { status: "done", version: 2 }, 3),
    ];

    // First application processes seq 10..12
    const first = collectFreshEventEffects(sseBatch, 9);
    expect(first.freshCount).toBe(3);
    expect(first.nextAppliedSeq).toBe(12);
    expect(first.committedVer).toBe(2);
    expect(first.sawRunFinishedOrError).toBe(true);
    expect(first.latestStarted).toBeNull();

    // Delayed watchdog poll replays seq 10..11 (already applied) -> zero side effects!
    const stalePoll = collectFreshEventEffects(
      [
        ev(10, "RUN_STARTED", "", { user_message: "v1" }, 1),
        ev(11, "CUSTOM", "", { name: "version_committed", value: { version: 2 } }, 2),
      ],
      first.nextAppliedSeq
    );
    expect(stalePoll.freshCount).toBe(0);
    expect(stalePoll.nextAppliedSeq).toBe(12);
    expect(stalePoll.committedVer).toBeNull();
    expect(stalePoll.sawRunFinishedOrError).toBe(false);
    expect(stalePoll.latestStarted).toBeNull();

    // Mixed poll containing stale seq 11 (version 2) + fresh seq 13 (new run started)
    // Only seq 13 fires side effects; old version_committed at seq 11 is skipped!
    const mixedPoll = collectFreshEventEffects(
      [
        ev(11, "CUSTOM", "", { name: "version_committed", value: { version: 2 } }, 2),
        { ...ev(13, "RUN_STARTED", "", { user_message: "v3" }, 4), run_id: "run_2" },
      ],
      first.nextAppliedSeq
    );
    expect(mixedPoll.freshCount).toBe(1);
    expect(mixedPoll.nextAppliedSeq).toBe(13);
    expect(mixedPoll.committedVer).toBeNull();
    expect(mixedPoll.sawRunFinishedOrError).toBe(false);
    expect(mixedPoll.latestStarted).toMatchObject({
      run_id: "run_2",
      status: "running",
    });
  });

  it("prevents stale initial or watchdog getProject snapshots from installing or reinstating terminal runs (P1-3)", () => {
    const staleRun1 = {
      run_id: "run_1",
      status: "running" as const,
      started_at: "2026-11-28T10:00:00Z",
    };
    const activeRun2 = {
      run_id: "run_2",
      status: "running" as const,
      started_at: "2026-11-28T10:05:00Z",
    };

    // Case 1: Initial replay receives RUN_FINISHED for run_1 BEFORE stale getProject snapshot arrives
    const terminalRunIds = collectTerminalRunIds([
      { ...ev(1, "RUN_STARTED", "", { user_message: "v1" }, 1), run_id: "run_1" },
      { ...ev(2, "RUN_FINISHED", "", { status: "done", version: 1 }, 2), run_id: "run_1" },
    ]);
    expect(terminalRunIds.has("run_1")).toBe(true);

    // Even if getProject resolves with active_run = run_1 (whether activityRev matched or not), it is rejected
    expect(
      reconcileProjectSnapshotActiveRun({
        currentActiveRun: null,
        snapshotActiveRun: staleRun1,
        terminalRunIds,
        activityRevMatched: false,
      })
    ).toBeNull();
    expect(
      reconcileProjectSnapshotActiveRun({
        currentActiveRun: null,
        snapshotActiveRun: staleRun1,
        terminalRunIds,
        activityRevMatched: true,
      })
    ).toBeNull();

    // Case 2: Initial getProject installed run_1 first, then replay arrives with RUN_ERROR for run_1
    const errorTerminalIds = collectTerminalRunIds([
      { ...ev(1, "RUN_STARTED", "", { user_message: "v1" }, 1), run_id: "run_1" },
      { ...ev(2, "RUN_ERROR", "", { code: "server_restart", message: "restarted" }, 2), run_id: "run_1" },
    ]);
    expect(reconcileActiveRun(staleRun1, errorTerminalIds)).toBeNull();

    // Case 3: Watchdog poll receives RUN_FINISHED in evRes while parallel detailRes still has run_1 active
    const pollTerminalIds = new Set<string>();
    const pollEvents: EngineEvent[] = [
      { ...ev(9, "RUN_FINISHED", "", { status: "done", version: 1 }, 9), run_id: "run_1" },
    ];
    collectTerminalRunIds(pollEvents, pollTerminalIds);
    const pollEffects = collectFreshEventEffects(pollEvents, 8);
    expect(pollEffects.terminalRunIds).toEqual(["run_1"]);
    expect(reconcileActiveRun(staleRun1, pollTerminalIds)).toBeNull();

    // Case 4: Non-terminal newer run_2 is preserved when a stale idle snapshot arrives
    expect(
      reconcileProjectSnapshotActiveRun({
        currentActiveRun: activeRun2,
        snapshotActiveRun: null,
        terminalRunIds,
        activityRevMatched: false,
      })
    ).toEqual(activeRun2);
    // And a fresh snapshot for non-terminal run_2 IS accepted
    expect(
      reconcileProjectSnapshotActiveRun({
        currentActiveRun: null,
        snapshotActiveRun: activeRun2,
        terminalRunIds,
        activityRevMatched: false,
      })
    ).toEqual(activeRun2);
  });

  it("falls back to RUN_FINISHED version/version_n only when no version_committed was applied for that run (P2-4)", () => {
    // 1. Crash-recovered RUN_FINISHED carrying `version` without any version_committed event
    const recoveredByVersion = collectFreshEventEffects(
      [{ ...ev(20, "RUN_FINISHED", "", { status: "done", version: 3 }, 20), run_id: "run_rec_1" }],
      19
    );
    expect(recoveredByVersion.committedVer).toBeNull();
    expect(recoveredByVersion.recoveredVersion).toBe(3);
    expect(recoveredByVersion.terminalRunIds).toEqual(["run_rec_1"]);

    // 2. Also accepts `version_n` payload field on RUN_FINISHED (and reflects it in buildTimeline)
    const recoveredByVersionNEvent: EngineEvent = {
      ...ev(21, "RUN_FINISHED", "", { status: "done", version_n: 4 }, 21),
      run_id: "run_rec_2",
    };
    const recoveredByVersionN = collectFreshEventEffects([recoveredByVersionNEvent], 20);
    expect(recoveredByVersionN.committedVer).toBeNull();
    expect(recoveredByVersionN.recoveredVersion).toBe(4);
    expect(buildTimeline([recoveredByVersionNEvent])[0].committedVersion).toBe(4);

    // 3. When version_committed WAS already applied in an earlier batch for run_normal,
    //    RUN_FINISHED must NOT emit recoveredVersion (preserving any manual version selection)
    const committedRunIds = collectCommittedRunIds([
      {
        ...ev(30, "CUSTOM", "", { name: "version_committed", value: { version: 5 } }, 30),
        run_id: "run_normal",
      },
    ]);
    expect(committedRunIds.has("run_normal")).toBe(true);

    const normalFinish = collectFreshEventEffects(
      [{ ...ev(31, "RUN_FINISHED", "", { status: "done", version: 5 }, 31), run_id: "run_normal" }],
      30,
      committedRunIds
    );
    expect(normalFinish.committedVer).toBeNull();
    expect(normalFinish.recoveredVersion).toBeNull();
    expect(normalFinish.sawRunFinishedOrError).toBe(true);

    // 4. Failed RUN_FINISHED never produces a recoveredVersion
    const failedFinish = collectFreshEventEffects(
      [{ ...ev(40, "RUN_FINISHED", "", { status: "failed", version: 6 }, 40), run_id: "run_fail" }],
      39
    );
    expect(failedFinish.recoveredVersion).toBeNull();
  });
});

describe("Phase 3.2C Plan Gate (plan_proposed & PendingPlan card state)", () => {
  it("reduces CUSTOM plan_proposed + waiting_user into PlanProposalBlock and keeps FollowAgentCanvas in spec phase", () => {
    const stage1Spec: Spec = {
      app_name: "读书笔记",
      summary: "记录读过的书和摘抄",
      features: [
        { id: "F1", title: "添加书籍", desc: "录入书名与作者" },
        { id: "F2", title: "摘抄卡片", desc: "记录灵感与金句" },
      ],
      data: [{ collection: "books", fields: { title: "string", author: "string" } }],
      testids: { book_add: { desc: "添加书籍按钮", dynamic: false } },
      ui: {
        layout: "左右双栏书单与详情",
        style: "暖纸质感",
        archetype: "list-detail",
        tagline: "把每一页好书沉淀成可检索的私人书库",
      },
      theme: { preset: "editorial", accent: "", radius: "md", font: "serif-display", density: "comfortable" },
      acceptance_checks: [],
    };

    const events: EngineEvent[] = [
      ev(1, "RUN_STARTED", "", { user_message: "做一个读书笔记应用", source: "chat" }, 0),
      ev(2, "STEP_STARTED", "leader", { step: "routing", attempt: 0 }, 1),
      ev(3, "SUBAGENT_STARTED", "leader", { model: "m" }, 1),
      ev(4, "CUSTOM", "leader", {
        name: "route_decided",
        value: {
          route: "new_app",
          reason: "首次创建应用",
          instruction: "构建读书笔记应用",
          user_facing: "先为你整理一份构建计划，确认后立即开工。",
        },
      }, 2),
      ev(5, "SUBAGENT_FINISHED", "leader", { ms: 900 }, 2),
      ev(6, "STEP_FINISHED", "leader", { step: "routing", ok: true, ms: 900 }, 2),
      ev(7, "STEP_STARTED", "planner", { step: "planning", attempt: 0 }, 3),
      ev(8, "SUBAGENT_STARTED", "planner", { model: "m" }, 3),
      ev(9, "CUSTOM", "planner", { name: "spec_updated", value: { spec: stage1Spec, diff: ["+F1", "+F2"] } }, 6),
      ev(10, "CUSTOM", "planner", {
        name: "plan_proposed",
        value: {
          run_id: "run_1",
          app_name: "读书笔记",
          summary: "记录读过的书和摘抄",
          features: stage1Spec.features,
          data: stage1Spec.data,
          theme: stage1Spec.theme,
          swatch: { primary: "#a8442a", background: "#fbfaf7" },
          archetype: "list-detail",
          plain_checks: [
            "在浏览器验证：首屏正常加载且没有报错",
            "在浏览器验证：可以完成「添加书籍」",
            "在浏览器验证：新增 books 记录并刷新页面后数据保留",
          ],
        },
      }, 6),
      ev(11, "SUBAGENT_FINISHED", "planner", { ms: 3200 }, 6),
      ev(12, "STEP_FINISHED", "planner", { step: "planning", ok: true, ms: 3200 }, 6),
      ev(13, "RUN_FINISHED", "", { status: "waiting_user" }, 7),
    ];

    const [run] = buildTimeline(events);
    expect(run.status).toBe("waiting_user");
    expect(run.proposedPlan).toBeDefined();
    expect(run.proposedPlan?.kind).toBe("plan_proposal");
    expect(run.proposedPlan?.spec.app_name).toBe("读书笔记");
    expect(run.proposedPlan?.spec.ui.tagline).toBe("把每一页好书沉淀成可检索的私人书库");
    expect(run.proposedPlan?.spec.ui.archetype).toBe("list-detail");
    expect(run.proposedPlan?.swatch).toEqual({ primary: "#a8442a", background: "#fbfaf7" });
    expect(run.proposedPlan?.plainChecks).toEqual([
      "在浏览器验证：首屏正常加载且没有报错",
      "在浏览器验证：可以完成「添加书籍」",
      "在浏览器验证：新增 books 记录并刷新页面后数据保留",
    ]);

    // Planner group merges activity + spec_diff + plan_proposal under a single planner header
    const groups = groupTimelineBlocks(run.blocks);
    const plannerGroup = groups.find(
      (g): g is Extract<typeof g, { kind: "agent_group" }> =>
        g.kind === "agent_group" && g.agent === "planner"
    );
    expect(plannerGroup?.blocks.map((b) => b.kind)).toEqual([
      "agent",
      "spec_diff",
      "plan_proposal",
    ]);

    // deriveFollowState keeps phase="spec" and surfaces pendingPlan for FollowAgentCanvas
    const follow = deriveFollowState(run);
    expect(follow.phase).toBe("spec");
    expect(follow.specReady).toBe(true);
    expect(follow.pendingPlan).not.toBeNull();
    expect(follow.pendingPlan?.run_id).toBe("run_1");
    expect(follow.pendingPlan?.plain_checks).toHaveLength(3);
    expect(follow.pendingPlan?.spec.theme?.preset).toBe("editorial");
  });

  it("restores PendingPlan card state in deriveFollowState from state.pending_plan after reload and clears when coding resumes", () => {
    const reloadedPendingPlan: PendingPlan = {
      run_id: "run_reloaded",
      original_message: "做一个咖啡店收银台",
      spec: {
        app_name: "烘焙收银台",
        summary: "咖啡馆点单与日结统计",
        features: [{ id: "F1", title: "快速点单", desc: "支持加购与改杯型" }],
        data: [{ collection: "orders", fields: { total: "number" } }],
        testids: {},
        ui: { layout: "左右点单与购物车", style: "暖棕咖啡", archetype: "pos" },
        theme: { preset: "espresso" },
        acceptance_checks: [],
      },
      plain_checks: [
        "在浏览器验证：首屏正常加载且没有报错",
        "在浏览器验证：可以完成「快速点单」",
      ],
      created_at: "2026-11-28T10:05:00Z",
    };

    // Reloaded project with state.pending_plan even before events replay finishes
    const reloadedFollow = deriveFollowState(null, null, undefined, reloadedPendingPlan);
    expect(reloadedFollow.phase).toBe("spec");
    expect(reloadedFollow.specReady).toBe(true);
    expect(reloadedFollow.pendingPlan?.run_id).toBe("run_reloaded");
    expect(reloadedFollow.spec?.app_name).toBe("烘焙收银台");

    // Once user approves and engineer starts coding (state.pending_plan cleared), Follow flips cleanly to "code"
    const approveEvents: EngineEvent[] = [
      { ...ev(20, "RUN_STARTED", "", { user_message: "按钮用圆角", source: "plan_approve" }, 20), run_id: "run_2" },
      { ...ev(21, "STEP_STARTED", "engineer", { step: "coding", attempt: 0 }, 21), run_id: "run_2" },
      { ...ev(22, "TOOL_CALL_START", "engineer", { tool_call_id: "t_1", tool: "write_file", file: "src/App.tsx" }, 22), run_id: "run_2" },
    ];
    const [approvedRun] = buildTimeline(approveEvents);
    const codingFollow = deriveFollowState(approvedRun, reloadedPendingPlan.spec, undefined, null);
    expect(codingFollow.phase).toBe("code");
    expect(codingFollow.pendingPlan).toBeNull();
  });
});
