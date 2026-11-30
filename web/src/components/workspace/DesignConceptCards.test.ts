import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { ApiError } from "../../api/client";
import type { PlanConcept, ProjectSummary, Spec } from "../../types";
import { archetypeLabel, themePresetLabel } from "../../utils/format";
import {
  formatPublishError,
  normalizeBaseOrigin,
  resolvePublishUrl,
  validatePublishSlug,
} from "../PublishModal";
import { buildDisambiguatedLabels } from "../../pages/HomePage";
import {
  conceptBadge,
  conceptPalette,
  conceptThemeLabel,
  DesignConceptCards,
  type DesignConceptCardsProps,
  resolveConceptCardsMode,
  resolveConceptVisualState,
  shouldCardHandleKey,
} from "./DesignConceptCards";

const SPEC: Spec = {
  app_name: "海边冲浪日志",
  summary: "记录每次冲浪的浪况、时长与心情",
  features: [{ id: "F1", title: "记录冲浪", desc: "填写浪高与时长" }],
  data: [],
  testids: {},
  ui: { layout: "single", style: "清爽海风、留白充足的日志卡片", archetype: "editorial-single" },
  theme: { preset: "ocean", radius: "lg", font: "sans", density: "cozy" },
  acceptance_checks: [],
};

function makeConcepts(overrides?: Partial<Record<string, Partial<PlanConcept>>>): PlanConcept[] {
  const base: PlanConcept[] = [
    {
      id: "c1",
      name: "落日海湾 · 手绘暖调",
      style_direction: "暖橙落日渐变铺满首屏，手绘线条点缀卡片边缘。大圆角与宽松留白营造度假感。",
      theme: { preset: "coral", radius: "lg", font: "sans", density: "cozy" },
      image_status: "pending",
    },
    {
      id: "c2",
      name: "深海杂志 · 衬线排版",
      style_direction: "深蓝底色配刊物衬线大标题，像一本冲浪杂志。图片区域占比更大。",
      theme: { preset: "ocean", radius: "md", font: "serif-display", density: "cozy" },
      image_status: "pending",
    },
    {
      id: "c3",
      name: "石墨数据 · 紧凑网格",
      style_direction: "石墨灰紧凑网格，突出浪高与时长统计数字，适合频繁记录。",
      theme: { preset: "graphite", radius: "sm", font: "sans", density: "compact" },
      image_status: "pending",
    },
  ];
  return base.map((c) => ({ ...c, ...(overrides?.[c.id] ?? {}) }));
}

function render(props: Partial<DesignConceptCardsProps>): string {
  return renderToStaticMarkup(
    createElement(DesignConceptCards, {
      spec: SPEC,
      selectedConceptId: "",
      customPreset: "",
      onSelectConcept: () => {},
      onSelectPreset: () => {},
      ...props,
    })
  );
}

describe("DesignConceptCards — honest visual style direction selector", () => {
  it("State 1: renders 3 calm skeleton mood cards with a non-blocking helper note while the ideator runs", () => {
    expect(resolveConceptCardsMode(undefined, "pending")).toBe("loading");
    const html = render({ conceptsStatus: "pending" });
    expect(html.match(/data-concept-skeleton=""/g)).toHaveLength(3);
    expect(html).toContain("animate-pulse");
    expect(html).toContain("aspect-[16/10]");
    expect(html).toContain("正在构思 3 套视觉风格参考，你也可以直接点击右上角按默认方案开写");
    expect(html).not.toContain('role="radio" aria-checked');
  });

  it("State 2: text-ready concepts show palette-tinted shimmer, real name/style/swatches and stay selectable", () => {
    const concepts = makeConcepts();
    expect(resolveConceptVisualState(concepts[0])).toBe("image-pending");
    const html = render({ concepts, conceptsStatus: "ready", selectedConceptId: "c1" });

    expect(html.match(/data-concept-visual="pending"/g)).toHaveLength(3);
    expect(html).toContain("参考图绘制中 · 可先选方案");
    // Tinted with the concept's own palette (coral primary), not fake UI chrome
    expect(html).toContain(conceptPalette(concepts[0].theme).primary);
    for (const badge of ["主推方案", "方向 B", "方向 C"]) expect(html).toContain(badge);
    expect(html).toContain("落日海湾 · 手绘暖调");
    expect(html).toContain("深蓝底色配刊物衬线大标题");
    expect(html).toContain("line-clamp-3");
    expect(html).toContain(conceptThemeLabel(concepts[0].theme));
    expect(conceptThemeLabel({ preset: "espresso", radius: "lg" })).toBe("暖棕咖啡 · 柔和圆角");
    // Selectable immediately: radio cards are focusable and c1 is checked
    expect(html.match(/role="radio" aria-checked="true"[^>]*data-concept-card="c1"/)).not.toBeNull();
    expect(html.match(/tabindex="0"/g)?.length).toBeGreaterThanOrEqual(3);
    expect(html).not.toContain("放大查看");
  });

  it("State 3: ready images get the authenticated image slot, selected pill and a zoom affordance", () => {
    const concepts = makeConcepts({
      c2: { image_status: "ready", image_url: "/api/projects/p_1/plans/run_ab12/concepts/c2/image" },
    });
    expect(resolveConceptVisualState(concepts[1])).toBe("image-ready");
    const html = render({ concepts, conceptsStatus: "ready", selectedConceptId: "c2" });
    // AuthImage renders nothing server-side until its blob loads; the shimmer holds the frame.
    expect(html.match(/data-concept-visual="pending"/g)).toHaveLength(3);
    expect(html).toContain("放大查看 深海杂志 · 衬线排版");
    expect(html.match(/放大查看 /g)).toHaveLength(1);
    expect(html).toContain("data-concept-selected-check");
    expect(html).toContain("已选");
    expect(html.match(/role="radio" aria-checked="true"[^>]*data-concept-card="c2"/)).not.toBeNull();
    // 16:10 dark matte frame (object-contain) so 3:2 and 16:9 images never crop edge text
    expect(html).toContain("relative aspect-[16/10] w-full overflow-hidden bg-[#0f0f12]");
    expect(html).not.toContain("aspect-[3/2]");
  });

  it("radio card ignores keys bubbling from the nested 放大查看 button", () => {
    const card = {} as EventTarget;
    const zoomButton = {} as EventTarget;
    expect(shouldCardHandleKey({ target: card, currentTarget: card })).toBe(true);
    expect(shouldCardHandleKey({ target: zoomButton, currentTarget: card })).toBe(false);
  });

  it("State 4: failed / disabled images fall back to an honest palette + type mood header, never a broken image", () => {
    const concepts = makeConcepts({
      c1: { image_status: "failed" },
      c2: { image_status: "disabled" },
      c3: { image_status: "ready" }, // ready without URL → honest text mode
    });
    expect(resolveConceptVisualState(concepts[0])).toBe("text-only-failed");
    expect(resolveConceptVisualState(concepts[1])).toBe("text-only");
    expect(resolveConceptVisualState(concepts[2])).toBe("text-only");
    const html = render({ concepts, conceptsStatus: "ready", selectedConceptId: "c1" });
    expect(html.match(/data-concept-visual="mood"/g)).toHaveLength(3);
    expect(html).toContain("Aa");
    expect(html).toContain("字体风格");
    expect(html.match(/仅文字与色板/g)).toHaveLength(1);
    expect(html).not.toContain("<img");
    expect(html).not.toMatch(/失败|错误|error/i);
  });

  it("Ideator failure renders exactly one honest card from the planner's own style + theme", () => {
    expect(resolveConceptCardsMode([], "failed")).toBe("planner-fallback");
    expect(resolveConceptCardsMode(undefined, undefined)).toBe("planner-fallback");
    const html = render({ concepts: [], conceptsStatus: "failed" });
    expect(html.match(/data-concept-card=/g)).toHaveLength(1);
    expect(html).toContain('data-concept-card="planner"');
    expect(html).toContain("规划默认风格");
    expect(html).toContain("清爽海风、留白充足的日志卡片");
    expect(html).toContain(conceptThemeLabel(SPEC.theme));
    expect(html).toContain("仅文字与色板");
    expect(html).not.toContain("方向 B");
    expect(html).toContain('aria-checked="true"');
  });

  it("custom palette deselects every concept card and shows the 自定义配色 badge", () => {
    const html = render({
      concepts: makeConcepts(),
      conceptsStatus: "ready",
      selectedConceptId: "",
      customPreset: "grove",
    });
    expect(html).toContain("自定义配色");
    expect(html).toContain("自己选配色");
    expect(html).not.toMatch(/data-concept-card="c\d"[^>]*aria-checked="true"|aria-checked="true"[^>]*data-concept-card/);
    // Disclosure auto-opens with the chosen preset checked
    expect(html).toMatch(/role="radio" aria-checked="true"[^>]*title="森林绿/);
  });

  it("maps stable slot ids to badges", () => {
    expect(conceptBadge("c1")).toBe("主推方案");
    expect(conceptBadge("c2")).toBe("方向 B");
    expect(conceptBadge("c3")).toBe("方向 C");
    expect(conceptBadge("")).toBe("默认方案");
  });

  it("ships zero fake domain mockups or hardcoded sample strings in workspace UI sources", () => {
    const sources = import.meta.glob(["./*.tsx", "../../pages/*.tsx"], {
      query: "?raw",
      import: "default",
      eager: true,
    }) as Record<string, string>;
    expect(Object.keys(sources).length).toBeGreaterThan(5);
    const banned = [
      ["25", "00"].join(":"),
      "生椰" + "拿铁",
      "招牌" + "套餐",
      "matchArchetype" + "Hint",
      "buildDomain" + "SampleData",
    ];
    for (const [path, text] of Object.entries(sources)) {
      for (const needle of banned) {
        expect(text.includes(needle), `${path} contains ${needle}`).toBe(false);
      }
    }
  });

  it("localizes theme presets and layout archetypes into Chinese labels", () => {
    expect(themePresetLabel("espresso")).toBe("暖棕咖啡");
    expect(themePresetLabel("graphite")).toBe("石墨钴蓝");
    expect(archetypeLabel("pos-split")).toBe("分栏收银");
    expect(archetypeLabel("tool-focus")).toBe("专注工具");
    expect(archetypeLabel("workspace-sidebar")).toBe("侧栏工作台");
    expect(archetypeLabel("landing-sections")).toBe("专题展示");
  });

  it("validates custom publish slugs (including -- and reserved words), distinguishes 409 error codes, and resolves public_base_url", () => {
    expect(validatePublishSlug("")).toBeNull();
    expect(validatePublishSlug("coffee-pos-7k2f")).toBeNull();
    expect(validatePublishSlug("abc")).toBeNull();
    expect(validatePublishSlug("ab")).not.toBeNull();
    expect(validatePublishSlug("-bad-start")).not.toBeNull();
    expect(validatePublishSlug("bad-end-")).not.toBeNull();
    expect(validatePublishSlug("Bad_Caps")).not.toBeNull();
    expect(validatePublishSlug("a".repeat(33))).not.toBeNull();
    expect(validatePublishSlug("coffee--pos")).not.toBeNull();
    expect(validatePublishSlug("admin")).not.toBeNull();
    expect(validatePublishSlug("api")).not.toBeNull();
    expect(validatePublishSlug("health")).not.toBeNull();
    expect(validatePublishSlug("atoms")).not.toBeNull();

    expect(formatPublishError(new ApiError(409, "slug_taken", "slug_taken"))).toContain("占用");
    expect(
      formatPublishError(new ApiError(409, "publication_conflict", "publication_conflict"))
    ).toBe("发布状态已变化，请刷新后重试");

    const origin = normalizeBaseOrigin("https://apps.example.com///", "http://127.0.0.1:8080");
    expect(origin).toBe("https://apps.example.com");
    expect(resolvePublishUrl(origin, "coffee-pos")).toBe("https://apps.example.com/app/coffee-pos");
    expect(resolvePublishUrl(origin, "coffee-pos", "https://custom.example.com/app/coffee-pos")).toBe(
      "https://custom.example.com/app/coffee-pos"
    );
  });

  it("disambiguates duplicate recent project names cleanly including same relative-time buckets", () => {
    const now = Date.now();
    const items: ProjectSummary[] = [
      {
        id: "p1",
        name: "轻量销售 CRM",
        version_count: 2,
        latest_route: "new_app",
        flagged: false,
        unverified: false,
        publish_slug: "",
        published_version_n: 0,
        has_screenshot: false,
        created_at: new Date(now - 3600_000).toISOString(),
        updated_at: new Date(now - 3600_000).toISOString(),
      },
      {
        id: "p2",
        name: "轻量销售 CRM",
        version_count: 1,
        latest_route: "new_app",
        flagged: false,
        unverified: false,
        publish_slug: "",
        published_version_n: 0,
        has_screenshot: false,
        created_at: new Date(now - 7200_000).toISOString(),
        updated_at: new Date(now - 7200_000).toISOString(),
      },
      {
        id: "p3",
        name: "番茄钟",
        version_count: 1,
        latest_route: "new_app",
        flagged: false,
        unverified: false,
        publish_slug: "",
        published_version_n: 0,
        has_screenshot: false,
        created_at: new Date(now - 600_000).toISOString(),
        updated_at: new Date(now - 600_000).toISOString(),
      },
      {
        id: "p4",
        name: "咖啡收银台",
        version_count: 1,
        latest_route: "new_app",
        flagged: false,
        unverified: false,
        publish_slug: "",
        published_version_n: 0,
        has_screenshot: false,
        created_at: new Date(now - 2_000).toISOString(),
        updated_at: new Date(now - 2_000).toISOString(),
      },
      {
        id: "p5",
        name: "咖啡收银台",
        version_count: 1,
        latest_route: "new_app",
        flagged: false,
        unverified: false,
        publish_slug: "",
        published_version_n: 0,
        has_screenshot: false,
        created_at: new Date(now - 1_000).toISOString(),
        updated_at: new Date(now - 1_000).toISOString(),
      },
    ];

    const labels = buildDisambiguatedLabels(items);
    expect(labels.get("p1")).toEqual({ title: "轻量销售 CRM", disambiguator: "1 小时前" });
    expect(labels.get("p2")).toEqual({ title: "轻量销售 CRM", disambiguator: "2 小时前" });
    expect(labels.get("p3")).toEqual({ title: "番茄钟", disambiguator: null });
    expect(labels.get("p4")).toEqual({ title: "咖啡收银台", disambiguator: "刚刚 #1" });
    expect(labels.get("p5")).toEqual({ title: "咖啡收银台", disambiguator: "刚刚 #2" });
  });
});
