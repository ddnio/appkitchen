import { describe, expect, it } from "vitest";
import type { EngineEvent, PendingPlan } from "../types";
import { applyConceptEvents, buildRunFlags } from "./planConcepts";

const PLAN: PendingPlan = {
  run_id: "run_ab12",
  original_message: "做一个冲浪日志",
  spec: {
    app_name: "冲浪日志",
    summary: "",
    features: [],
    data: [],
    testids: {},
    ui: { layout: "single", style: "clean" },
    theme: { preset: "ocean" },
    acceptance_checks: [],
  },
  plain_checks: [],
  created_at: "2026-11-29T00:00:00Z",
  concepts_status: "pending",
};

let seq = 0;
function custom(name: string, value: Record<string, unknown>): EngineEvent {
  seq += 1;
  return {
    seq,
    project_id: "p_1",
    run_id: "run_ab12",
    ts: "2026-11-29T00:00:01Z",
    type: "CUSTOM",
    agent: "planner",
    payload: { name, value },
  };
}

const READY = custom("concepts_ready", {
  plan_run_id: "run_ab12",
  concepts: [
    { id: "c1", name: "落日海湾", style_direction: "暖橙渐变。", theme: { preset: "coral" }, image_status: "pending", image_prompt: "secret" },
    { id: "c2", name: "深海杂志", style_direction: "深蓝衬线。", theme: { preset: "ocean" }, image_status: "pending" },
    { id: "c3", name: "石墨网格", style_direction: "紧凑网格。", theme: { preset: "graphite" }, image_status: "pending" },
  ],
});

describe("applyConceptEvents", () => {
  it("returns the same plan object when no concept events match", () => {
    const other = custom("concepts_ready", { plan_run_id: "run_other", concepts: [{ id: "c1", name: "x", theme: {} }] });
    expect(applyConceptEvents(PLAN, [other])).toBe(PLAN);
  });

  it("applies concepts_ready then per-concept image ready/failed updates, keeping spec identity", () => {
    const next = applyConceptEvents(PLAN, [
      READY,
      custom("concept_image_ready", {
        plan_run_id: "run_ab12",
        concept_id: "c2",
        image_url: "/api/projects/p_1/plans/run_ab12/concepts/c2/image",
      }),
      custom("concept_image_failed", { plan_run_id: "run_ab12", concept_id: "c3" }),
    ]);
    expect(next.spec).toBe(PLAN.spec);
    expect(next.concepts_status).toBe("ready");
    expect(next.concepts?.map((c) => [c.id, c.image_status])).toEqual([
      ["c1", "pending"],
      ["c2", "ready"],
      ["c3", "failed"],
    ]);
    expect(next.concepts?.[1].image_url).toBe("/api/projects/p_1/plans/run_ab12/concepts/c2/image");
    expect(next.concepts?.[0]).not.toHaveProperty("image_prompt");
  });

  it("normalizes hydrated concepts whose theme Go omitted", () => {
    const hydrated = {
      ...PLAN,
      concepts: [{ id: "c1", name: "落日海湾", style_direction: "暖橙。" }],
    } as unknown as PendingPlan;
    const next = applyConceptEvents(hydrated, []);
    expect(next.concepts?.[0].theme).toEqual({});
  });

  it("concepts_failed for this run leaves skeletons for the honest planner card", () => {
    const failed = custom("concepts_failed", { plan_run_id: "run_ab12" });
    const next = applyConceptEvents(PLAN, [failed]);
    expect(next.concepts_status).toBe("failed");
    expect(next.spec).toBe(PLAN.spec);
    // Other runs' failures are ignored; an already-delivered concept set is never wiped
    expect(applyConceptEvents(PLAN, [custom("concepts_failed", { plan_run_id: "run_other" })])).toBe(PLAN);
    expect(applyConceptEvents(PLAN, [READY, failed]).concepts_status).toBe("ready");
  });

  it("never regresses a persisted ready image back to pending on event replay after reload", () => {
    const hydrated: PendingPlan = {
      ...PLAN,
      concepts_status: "ready",
      concepts: [
        { id: "c1", name: "落日海湾", style_direction: "", theme: { preset: "coral" }, image_status: "ready", image_url: "/img/c1" },
      ],
    };
    const next = applyConceptEvents(hydrated, [READY]);
    expect(next.concepts?.[0]).toMatchObject({ image_status: "ready", image_url: "/img/c1" });
    expect(next.concepts?.[1].image_status).toBe("pending");
  });
});

describe("buildRunFlags", () => {
  it("forces plan_gate when explicit planGate is enabled", () => {
    expect(buildRunFlags({ planGate: true, hasVersions: false, autoPlan: true })).toEqual({ plan_gate: true });
    expect(buildRunFlags({ planGate: true, hasVersions: true, autoPlan: false })).toEqual({ plan_gate: true });
  });

  it("forces plan_gate when refining an unbuilt pending plan", () => {
    expect(
      buildRunFlags({ planGate: false, isWaitingPlanApproval: true, hasVersions: false, autoPlan: true })
    ).toEqual({ plan_gate: true });
  });

  it("sends auto_plan on 0-version projects (initial prompt, chat, clarify, retry)", () => {
    expect(buildRunFlags({ planGate: false, hasVersions: false, autoPlan: true })).toEqual({ auto_plan: true });
    expect(buildRunFlags({ planGate: false, hasVersions: false, autoPlan: false })).toEqual({ auto_plan: false });
  });

  it("omits plan flags on incremental follow-up turns once a version exists", () => {
    expect(buildRunFlags({ planGate: false, hasVersions: true, autoPlan: true })).toEqual({});
  });
});
