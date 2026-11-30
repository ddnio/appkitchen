import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import type { PlanConcept, Spec } from "../../types";
import { deriveProjectName, formatCollectionFields } from "../../utils/format";
import {
  applySubmissionToSpec,
  buildPlanApprovalSubmission,
  createInitialPlanDraft,
  deriveLivePlainChecks,
  describeApprovalOutcome,
  PlanApprovalCard,
  resolveSelectedConceptId,
} from "./PlanApprovalCard";
import { clipLintRectToViewport } from "./ReportTab";

const SAMPLE_SPEC: Spec = {
  app_name: "轻量销售 CRM",
  summary: "管理客户、商机阶段与跟进记录",
  features: [
    { id: "F1", title: "客户档案管理", desc: "录入和搜索客户联系方式与所属公司" },
    { id: "F2", title: "商机看板跟进", desc: "按阶段推进商机并统计预期成交金额" },
  ],
  data: [
    {
      collection: "customers",
      fields: [
        { name: "id", type: "string" },
        { name: "name", type: "string" },
        { name: "budget", type: "number" },
      ],
    },
    {
      collection: "deals",
      fields: { title: "string", amount: "number", active: "boolean" },
    },
  ],
  testids: {},
  ui: { layout: "sidebar", style: "clean", archetype: "dashboard-sidebar" },
  theme: { preset: "ledger" },
  acceptance_checks: [],
};

const CONCEPTS: PlanConcept[] = [
  {
    id: "c1",
    name: "石板商务 · 清爽表格",
    style_direction: "石板青主色配清爽表格，信息密度适中。",
    theme: { preset: "ledger", radius: "md", font: "sans", density: "cozy" },
    image_status: "pending",
  },
  {
    id: "c2",
    name: "暖棕咖啡 · 刊物标题",
    style_direction: "暖棕底色配衬线标题，像一本商业杂志。",
    theme: { preset: "espresso", radius: "lg", font: "serif-display", density: "cozy" },
    image_status: "ready",
    image_url: "/api/projects/p_1/plans/run_ab/concepts/c2/image",
  },
  {
    id: "c3",
    name: "石墨钴蓝 · 紧凑看板",
    style_direction: "石墨灰紧凑看板，突出金额数字。",
    theme: { preset: "graphite", radius: "sm", font: "sans", density: "compact" },
    image_status: "failed",
  },
];

describe("PlanApprovalCard & Gate 3 UX helpers", () => {
  it("formats collection fields cleanly in Chinese without leaking raw JSON", () => {
    expect(formatCollectionFields(SAMPLE_SPEC.data[0].fields)).toBe(
      "id（文本）、name（文本）、budget（数字）"
    );
    expect(formatCollectionFields(SAMPLE_SPEC.data[1].fields)).toBe(
      "title（文本）、amount（数字）、active（开关）"
    );
    expect(formatCollectionFields(["name", "phone", "stage"])).toBe("name、phone、stage");
    expect(formatCollectionFields(SAMPLE_SPEC.data[0].fields)).not.toContain("{");
    expect(formatCollectionFields(SAMPLE_SPEC.data[0].fields)).not.toContain('"');
  });

  it("includes plan_run_id and distinguishes explicitly cleared description from untouched description", () => {
    const draft = createInitialPlanDraft("run_plan_42", SAMPLE_SPEC);
    // Edit F1 title ONLY (leave desc untouched), clear F2 desc explicitly
    draft.features[0].title = "大客户管理";
    draft.features[1].desc = "";
    draft.themePreset = "ocean";
    draft.themeTouched = true;
    draft.note = "使用简洁表格";

    const submission = buildPlanApprovalSubmission("run_plan_42", SAMPLE_SPEC, draft);
    expect(submission).toEqual({
      plan_run_id: "run_plan_42",
      edited_features: [
        { id: "F1", title: "大客户管理" },
        { id: "F2", title: "商机看板跟进", desc: "" },
      ],
      theme_preset: "ocean",
      message: "使用简洁表格",
    });
    expect(Object.prototype.hasOwnProperty.call(submission.edited_features![0], "desc")).toBe(false);
    expect(Object.prototype.hasOwnProperty.call(submission.edited_features![1], "desc")).toBe(true);
    expect(submission.edited_features![1].desc).toBe("");

    // Frozen spec update reflects edited titles, cleared desc, and new theme preset
    const frozen = applySubmissionToSpec(SAMPLE_SPEC, submission);
    expect(frozen.theme?.preset).toBe("ocean");
    expect(frozen.features[0].title).toBe("大客户管理");
    expect(frozen.features[0].desc).toBe("录入和搜索客户联系方式与所属公司");
    expect(frozen.features[1].desc).toBe("");
  });

  it("updates plain_checks live when feature titles are edited", () => {
    const baseChecks = [
      "在浏览器验证：首屏正常加载且没有报错",
      "在浏览器验证：可以完成「客户档案管理」",
      "在浏览器验证：可以完成「商机看板跟进」",
    ];
    const draft = createInitialPlanDraft("run_1", SAMPLE_SPEC);
    draft.features[0].title = "核心客户库";

    expect(deriveLivePlainChecks(baseChecks, SAMPLE_SPEC.features, draft.features)).toEqual([
      "在浏览器验证：首屏正常加载且没有报错",
      "在浏览器验证：可以完成「核心客户库」",
      "在浏览器验证：可以完成「商机看板跟进」",
    ]);
  });

  it("renders a compact summary card in timeline variant and full sticky editor in canvas variant without raw JSON", () => {
    const timelineActiveHtml = renderToStaticMarkup(
      createElement(PlanApprovalCard, {
        runId: "run_1",
        spec: SAMPLE_SPEC,
        plainChecks: ["在浏览器验证：可以完成「客户档案管理」"],
        isActive: true,
        variant: "timeline",
        onApprove: () => {},
        onFocusPlan: () => {},
      })
    );
    expect(timelineActiveHtml).toContain("等待确认方案");
    expect(timelineActiveHtml).toContain("查看并编辑计划");
    expect(timelineActiveHtml).toContain("2 项功能");
    expect(timelineActiveHtml).not.toContain("<textarea");
    expect(timelineActiveHtml).not.toContain("选择主题配色预设");

    const timelineApprovedHtml = renderToStaticMarkup(
      createElement(PlanApprovalCard, {
        runId: "run_1",
        spec: {
          ...SAMPLE_SPEC,
          theme: { preset: "ocean" },
          features: [{ id: "F1", title: "自定义客户管理" }, SAMPLE_SPEC.features[1]],
        },
        plainChecks: [],
        isActive: false,
        variant: "timeline",
        onApprove: () => {},
      })
    );
    expect(timelineApprovedHtml).toContain("已批准");
    expect(timelineApprovedHtml).toContain("海洋蓝");
    expect(timelineApprovedHtml).toContain("自定义客户管理");

    const canvasHtml = renderToStaticMarkup(
      createElement(PlanApprovalCard, {
        runId: "run_1",
        spec: SAMPLE_SPEC,
        plainChecks: ["在浏览器验证：可以完成「客户档案管理」"],
        isActive: true,
        variant: "canvas",
        onApprove: () => {},
      })
    );
    expect(canvasHtml).toContain("sticky top-0");
    expect(canvasHtml).toContain("批准并开始构建");
    expect(canvasHtml).toContain("视觉风格方案");
    expect(canvasHtml).toContain("规划默认风格");
    expect(canvasHtml).toContain("以后跳过方案确认，直接构建");
    expect(canvasHtml).toContain("<textarea");
    expect(canvasHtml).toContain("id（文本）、name（文本）、budget（数字）");
    expect(canvasHtml).not.toContain('{"name":"id"');
  });

  it("carries theme_radius, theme_font, and theme_density into submission and frozen spec when no concept applies", () => {
    const draft = createInitialPlanDraft("run_concept_1", SAMPLE_SPEC);
    draft.themePreset = "editorial";
    draft.themeRadius = "lg";
    draft.themeFont = "serif-display";
    draft.themeDensity = "cozy";
    draft.themeTouched = true;

    const submission = buildPlanApprovalSubmission("run_concept_1", SAMPLE_SPEC, draft);
    expect(submission).toEqual({
      plan_run_id: "run_concept_1",
      theme_preset: "editorial",
      theme_radius: "lg",
      theme_font: "serif-display",
      theme_density: "cozy",
    });

    const frozen = applySubmissionToSpec(SAMPLE_SPEC, submission);
    expect(frozen.theme).toMatchObject({
      preset: "editorial",
      radius: "lg",
      font: "serif-display",
      density: "cozy",
    });
  });

  it("defaults to c1 once concepts arrive and approves with concept_id while omitting theme overrides", () => {
    const draft = createInitialPlanDraft("run_c", SAMPLE_SPEC);
    expect(draft.conceptId).toBe("");
    expect(draft.customPalette).toBe(false);
    expect(resolveSelectedConceptId(draft, CONCEPTS)).toBe("c1");
    expect(describeApprovalOutcome(draft, CONCEPTS, "ready")).toBe(
      "默认按主推方案开始，未完成的参考图会自动取消"
    );
    expect(buildPlanApprovalSubmission("run_c", SAMPLE_SPEC, draft, CONCEPTS)).toEqual({
      plan_run_id: "run_c",
      concept_id: "c1",
    });
  });

  it("approving before the ideator finishes omits concept_id cleanly", () => {
    const draft = createInitialPlanDraft("run_early", SAMPLE_SPEC);
    expect(resolveSelectedConceptId(draft, undefined)).toBe("");
    expect(describeApprovalOutcome(draft, undefined, "pending")).toContain("按规划的默认风格开始");
    const submission = buildPlanApprovalSubmission("run_early", SAMPLE_SPEC, draft, undefined);
    expect(submission).toEqual({ plan_run_id: "run_early" });
    expect("concept_id" in submission).toBe(false);
  });

  it("approving with c2 sends concept_id c2 and freezes the concept theme + style_direction", () => {
    const draft = { ...createInitialPlanDraft("run_c2", SAMPLE_SPEC), conceptId: "c2", note: "背景更明亮一些" };
    expect(describeApprovalOutcome(draft, CONCEPTS, "ready")).toBe("已选风格：暖棕咖啡 · 刊物标题");
    const submission = buildPlanApprovalSubmission("run_c2", SAMPLE_SPEC, draft, CONCEPTS);
    expect(submission).toEqual({
      plan_run_id: "run_c2",
      concept_id: "c2",
      message: "背景更明亮一些",
    });
    const frozen = applySubmissionToSpec(SAMPLE_SPEC, submission, CONCEPTS);
    expect(frozen.theme).toMatchObject({ preset: "espresso", radius: "lg", font: "serif-display" });
    expect(frozen.ui.style).toBe("暖棕底色配衬线标题，像一本商业杂志。");
  });

  it("custom palette clears concept_id and submits theme_preset without forcing a concept style", () => {
    const draft = {
      ...createInitialPlanDraft("run_custom", SAMPLE_SPEC),
      conceptId: "",
      customPalette: true,
      themePreset: "grove",
      themeTouched: true,
    };
    expect(resolveSelectedConceptId(draft, CONCEPTS)).toBe("");
    expect(describeApprovalOutcome(draft, CONCEPTS, "ready")).toBe("已选自定义配色：森林绿");
    const submission = buildPlanApprovalSubmission("run_custom", SAMPLE_SPEC, draft, CONCEPTS);
    expect(submission).toEqual({ plan_run_id: "run_custom", theme_preset: "grove" });
    const frozen = applySubmissionToSpec(SAMPLE_SPEC, submission, CONCEPTS);
    expect(frozen.theme?.preset).toBe("grove");
    expect(frozen.ui.style).toBe("clean");
  });

  it("renders an always-enabled CTA with the outcome summary, concept cards, note input and skip toggle", () => {
    const html = renderToStaticMarkup(
      createElement(PlanApprovalCard, {
        runId: "run_1",
        spec: SAMPLE_SPEC,
        plainChecks: [],
        concepts: CONCEPTS,
        conceptsStatus: "ready",
        isActive: true,
        variant: "canvas",
        onApprove: () => {},
      })
    );
    expect(html).toMatch(/<button type="button" class="btn-primary[^"]*">/);
    expect(html).toContain("批准并开始构建");
    expect(html).toContain("data-approval-outcome");
    expect(html).toContain("默认按主推方案开始，未完成的参考图会自动取消");
    expect(html.match(/role="radio" aria-checked="true"[^>]*data-concept-card="c1"/)).not.toBeNull();
    expect(html).toContain("补充要求或调整方向");
    expect(html).toContain("想调整风格、增减细节？在这里补充一句");
    expect(html).toContain("以后跳过方案确认，直接构建");
    expect(html).toContain("自己选配色");

    const pendingHtml = renderToStaticMarkup(
      createElement(PlanApprovalCard, {
        runId: "run_1",
        spec: SAMPLE_SPEC,
        plainChecks: [],
        conceptsStatus: "pending",
        isActive: true,
        variant: "canvas",
        onApprove: () => {},
      })
    );
    expect(pendingHtml).toMatch(/<button type="button" class="btn-primary[^"]*">/);
    expect(pendingHtml).toContain("正在构思 3 套视觉风格参考");
  });

  it("clips lint overlay rects strictly to visible viewport [0..vw, 0..vh] and drops fully offscreen rects", () => {
    // Partially offscreen left: x=-100, w=150 -> visible [0..50] out of 1000 => left=0%, width=5%
    expect(clipLintRectToViewport({ x: -100, y: 40, w: 150, h: 80 }, 1000, 800)).toEqual({
      leftPct: 0,
      topPct: 5,
      widthPct: 5,
      heightPct: 10,
    });
    // Completely offscreen left -> null
    expect(clipLintRectToViewport({ x: -200, y: 40, w: 150, h: 80 }, 1000, 800)).toBeNull();
    // Completely offscreen bottom -> null
    expect(clipLintRectToViewport({ x: 50, y: 900, w: 100, h: 40 }, 1000, 800)).toBeNull();
    // Partially offscreen right/bottom -> clamped to viewport edge
    expect(clipLintRectToViewport({ x: 950, y: 760, w: 200, h: 100 }, 1000, 800)).toEqual({
      leftPct: 95,
      topPct: 95,
      widthPct: 5,
      heightPct: 5,
    });
  });

  it("derives clean project names without mid-word chop or unclosed parentheses", () => {
    expect(deriveProjectName("做一个习惯打卡追踪器（Habit Tracker Pro Max）")).toBe(
      "习惯打卡追踪器"
    );
    expect(deriveProjectName("帮我做一个奶茶店收银台：支持加料与结账")).toBe("奶茶店收银台");
    expect(deriveProjectName("先出方案：个人作品集")).toBe("个人作品集");
    expect(deriveProjectName("先看计划: 做一个番茄钟")).toBe("番茄钟");
    expect(deriveProjectName("先给方案：")).toBe("先给方案：");
  });
});
