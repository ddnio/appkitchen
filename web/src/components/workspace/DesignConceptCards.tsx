import { useEffect, useMemo, useState, type ReactNode } from "react";
import { Check, ChevronDown, Maximize2, Palette, Sparkles, X } from "lucide-react";
import type { PlanConcept, PlanConceptsStatus, Spec, ThemeSpec } from "../../types";
import { THEME_PRESET_CATALOG } from "../../utils/format";
import { AuthImage } from "../ui/AuthImage";

export type ConceptRadius = "sm" | "md" | "lg";
export type ConceptFont = "sans" | "serif-display";
export type ConceptDensity = "cozy" | "compact";

export interface ConceptPalette {
  preset: string;
  label: string;
  tone: "warm" | "cool" | "neutral";
  bg: string;
  surface: string;
  surfaceAlt: string;
  sidebarBg: string;
  sidebarFg: string;
  border: string;
  primary: string;
  primarySoft: string;
  primaryFg: string;
  fg: string;
  muted: string;
}

export const CONCEPT_PALETTES: Record<string, ConceptPalette> = {
  espresso: {
    preset: "espresso",
    label: "暖棕咖啡",
    tone: "warm",
    bg: "#faf6f0",
    surface: "#ffffff",
    surfaceAlt: "#f3ece1",
    sidebarBg: "#261c15",
    sidebarFg: "#f5ede3",
    border: "#e7dccd",
    primary: "#8a4b1f",
    primarySoft: "#f4e6d8",
    primaryFg: "#ffffff",
    fg: "#231a14",
    muted: "#7a6a5d",
  },
  grove: {
    preset: "grove",
    label: "森林绿",
    tone: "cool",
    bg: "#f6faf7",
    surface: "#ffffff",
    surfaceAlt: "#ebf4ee",
    sidebarBg: "#132a1d",
    sidebarFg: "#ebf5ee",
    border: "#d7e7dc",
    primary: "#15803d",
    primarySoft: "#dcfce7",
    primaryFg: "#ffffff",
    fg: "#132219",
    muted: "#587061",
  },
  ledger: {
    preset: "ledger",
    label: "石板青",
    tone: "cool",
    bg: "#f7f9fb",
    surface: "#ffffff",
    surfaceAlt: "#eef3f6",
    sidebarBg: "#132229",
    sidebarFg: "#e9f2f6",
    border: "#dce5ec",
    primary: "#0f766e",
    primarySoft: "#ccfbf1",
    primaryFg: "#ffffff",
    fg: "#0f172a",
    muted: "#64748b",
  },
  editorial: {
    preset: "editorial",
    label: "墨与赭",
    tone: "warm",
    bg: "#fbfaf7",
    surface: "#ffffff",
    surfaceAlt: "#f3efe8",
    sidebarBg: "#1e1b18",
    sidebarFg: "#f5f1ea",
    border: "#e5ded2",
    primary: "#a8442a",
    primarySoft: "#fae7e1",
    primaryFg: "#ffffff",
    fg: "#1c1917",
    muted: "#78716c",
  },
  coral: {
    preset: "coral",
    label: "珊瑚橘",
    tone: "warm",
    bg: "#fff8f6",
    surface: "#ffffff",
    surfaceAlt: "#fdeee9",
    sidebarBg: "#2b1613",
    sidebarFg: "#fff1ed",
    border: "#f4dad2",
    primary: "#c2381f",
    primarySoft: "#ffe4dc",
    primaryFg: "#ffffff",
    fg: "#231411",
    muted: "#7e5e57",
  },
  ocean: {
    preset: "ocean",
    label: "海洋蓝",
    tone: "cool",
    bg: "#f5f9fd",
    surface: "#ffffff",
    surfaceAlt: "#e9f2fb",
    sidebarBg: "#102138",
    sidebarFg: "#eaf2fc",
    border: "#d5e4f5",
    primary: "#0b63c5",
    primarySoft: "#dbeafe",
    primaryFg: "#ffffff",
    fg: "#0f1c2e",
    muted: "#5b718c",
  },
  plum: {
    preset: "plum",
    label: "梅紫",
    tone: "cool",
    bg: "#fbf8fc",
    surface: "#ffffff",
    surfaceAlt: "#f2eaf6",
    sidebarBg: "#23162b",
    sidebarFg: "#f5eef9",
    border: "#e5d7ec",
    primary: "#7b3a96",
    primarySoft: "#f3e8ff",
    primaryFg: "#ffffff",
    fg: "#201426",
    muted: "#72617d",
  },
  citrus: {
    preset: "citrus",
    label: "柑橘青柠",
    tone: "warm",
    bg: "#fffcf3",
    surface: "#ffffff",
    surfaceAlt: "#fbf2d9",
    sidebarBg: "#262011",
    sidebarFg: "#fcf5e1",
    border: "#efe1bc",
    primary: "#d97706",
    primarySoft: "#fef3c7",
    primaryFg: "#ffffff",
    fg: "#231c0e",
    muted: "#7c6c4e",
  },
  graphite: {
    preset: "graphite",
    label: "石墨钴蓝",
    tone: "neutral",
    bg: "#fafafa",
    surface: "#ffffff",
    surfaceAlt: "#f1f2f5",
    sidebarBg: "#14161c",
    sidebarFg: "#eef0f5",
    border: "#e4e6ec",
    primary: "#2747c9",
    primarySoft: "#e0e7ff",
    primaryFg: "#ffffff",
    fg: "#111318",
    muted: "#666b78",
  },
  rose: {
    preset: "rose",
    label: "玫瑰酒红",
    tone: "warm",
    bg: "#fdf8f9",
    surface: "#ffffff",
    surfaceAlt: "#f8eaee",
    sidebarBg: "#29141b",
    sidebarFg: "#fceef2",
    border: "#ecd5dc",
    primary: "#9f1d47",
    primarySoft: "#ffe4ec",
    primaryFg: "#ffffff",
    fg: "#241218",
    muted: "#7c5e68",
  },
};

const RADIUS_LABEL: Record<ConceptRadius, string> = {
  sm: "利落小圆角",
  md: "均衡圆角",
  lg: "柔和圆角",
};

const FONT_LABEL: Record<ConceptFont, string> = {
  sans: "现代无衬线",
  "serif-display": "刊物衬线标题",
};

export function normalizeConceptRadius(raw?: string): ConceptRadius {
  const v = (raw ?? "").trim().toLowerCase();
  if (v === "sm" || v === "none" || v === "xs") return "sm";
  if (v === "lg" || v === "xl" || v === "full") return "lg";
  return "md";
}

export function normalizeConceptFont(raw?: string): ConceptFont {
  const v = (raw ?? "").trim().toLowerCase();
  if (v.includes("serif") || v === "editorial") return "serif-display";
  return "sans";
}

export function normalizeConceptDensity(raw?: string): ConceptDensity {
  const v = (raw ?? "").trim().toLowerCase();
  if (v === "compact" || v === "dense") return "compact";
  return "cozy";
}

const FALLBACK_PALETTE_KEY = "ledger";

export function headingFontFamily(font: ConceptFont): string {
  if (font === "serif-display") {
    return '"Songti SC", "STSong", "Noto Serif SC", Georgia, serif';
  }
  return '"Inter Variable", "Inter", "PingFang SC", sans-serif';
}

/** Real palette tokens for a concept/planner theme (never invented colors). */
export function conceptPalette(theme?: ThemeSpec): ConceptPalette {
  const key = (theme?.preset ?? "").trim().toLowerCase();
  return CONCEPT_PALETTES[key] ?? CONCEPT_PALETTES[FALLBACK_PALETTE_KEY];
}

/** Readable theme label, e.g. `暖棕咖啡 · 柔和圆角`. */
export function conceptThemeLabel(theme?: ThemeSpec): string {
  const palette = conceptPalette(theme);
  return `${palette.label} · ${RADIUS_LABEL[normalizeConceptRadius(theme?.radius)]}`;
}

export function conceptBadge(id: string): string {
  if (id === "c1") return "主推方案";
  if (id === "c2") return "方向 B";
  if (id === "c3") return "方向 C";
  return "默认方案";
}

export type ConceptCardsMode = "loading" | "concepts" | "planner-fallback";

/** Concepts win as soon as they exist; skeletons only while the ideator is still running. */
export function resolveConceptCardsMode(
  concepts: PlanConcept[] | undefined,
  status: PlanConceptsStatus | undefined
): ConceptCardsMode {
  if (concepts && concepts.length > 0) return "concepts";
  if (status === "pending") return "loading";
  return "planner-fallback";
}

export type ConceptVisualState = "image-pending" | "image-ready" | "text-only" | "text-only-failed";

export function resolveConceptVisualState(concept: PlanConcept): ConceptVisualState {
  switch (concept.image_status) {
    case "pending":
      return "image-pending";
    case "ready":
      return concept.image_url ? "image-ready" : "text-only";
    case "failed":
      return "text-only-failed";
    default:
      return "text-only";
  }
}

function PaletteSwatches({ palette, size = "sm" }: { palette: ConceptPalette; size?: "sm" | "md" }) {
  const dot = size === "md" ? "h-3.5 w-3.5" : "h-2.5 w-2.5";
  return (
    <span className="inline-flex items-center gap-1" aria-hidden="true">
      {[palette.bg, palette.primary, palette.fg].map((color, idx) => (
        <span
          key={idx}
          className={`${dot} rounded-full ring-1 ring-white/20`}
          style={{ backgroundColor: color }}
        />
      ))}
    </span>
  );
}

/** Calm palette-tinted shimmer shown while the concept's mood image is still being drawn. */
function PendingVisual({ palette }: { palette: ConceptPalette }) {
  return (
    <div
      data-concept-visual="pending"
      className="absolute inset-0"
      style={{
        background: `radial-gradient(120% 90% at 18% 12%, ${palette.primary}40 0%, transparent 62%), radial-gradient(90% 80% at 88% 92%, ${palette.primary}26 0%, transparent 60%), ${palette.bg}`,
      }}
    >
      <div className="absolute inset-0 animate-pulse bg-white/[0.12]" />
      <span
        className="absolute bottom-2 left-2 inline-flex items-center gap-1.5 rounded-full bg-black/45 px-2 py-0.5 text-[10px] text-white/85 backdrop-blur-sm"
      >
        <span className="h-1.5 w-1.5 animate-pulse rounded-full bg-white/80" aria-hidden="true" />
        参考图绘制中 · 可先选方案
      </span>
    </div>
  );
}

/** Honest editorial header built only from the concept's real colors and type direction. */
function MoodHeader({
  palette,
  font,
  textOnly,
}: {
  palette: ConceptPalette;
  font: ConceptFont;
  textOnly: boolean;
}) {
  return (
    <div
      data-concept-visual="mood"
      className="absolute inset-0 flex"
      style={{ backgroundColor: palette.bg, color: palette.fg }}
    >
      <div className="flex flex-1 flex-col justify-between p-3">
        <div className="flex flex-col items-start gap-1.5">
          {textOnly && (
            <span className="inline-flex rounded-full bg-black/35 px-1.5 py-0.5 text-[9.5px] leading-tight text-white/90 backdrop-blur-sm">
              仅文字与色板
            </span>
          )}
          <span
            className="text-[32px] leading-none font-semibold tracking-tight"
            style={{ fontFamily: headingFontFamily(font) }}
          >
            Aa
          </span>
        </div>
        <span className="text-[10px]" style={{ color: palette.muted }}>
          字体风格 · {FONT_LABEL[font]}
        </span>
      </div>
      <div className="flex w-[34%] flex-col" aria-hidden="true">
        <span className="flex-1" style={{ backgroundColor: palette.surfaceAlt }} />
        <span className="flex-[1.4]" style={{ backgroundColor: palette.primary }} />
        <span className="flex-1" style={{ backgroundColor: palette.fg }} />
      </div>
    </div>
  );
}

function ConceptVisual({
  concept,
  palette,
  font,
}: {
  concept: PlanConcept;
  palette: ConceptPalette;
  font: ConceptFont;
}) {
  const state = resolveConceptVisualState(concept);
  const [loaded, setLoaded] = useState(false);

  if (state === "image-pending") return <PendingVisual palette={palette} />;
  if (state !== "image-ready") {
    return <MoodHeader palette={palette} font={font} textOnly={state === "text-only-failed"} />;
  }
  return (
    <>
      {!loaded && <PendingVisual palette={palette} />}
      <AuthImage
        src={concept.image_url ?? ""}
        alt={`${concept.name} 风格参考图`}
        data-concept-visual="image"
        onLoad={() => setLoaded(true)}
        fallback={<MoodHeader palette={palette} font={font} textOnly />}
        className={`absolute inset-0 h-full w-full object-cover object-top transition-[opacity,transform] duration-500 group-hover:scale-[1.02] ${
          loaded ? "opacity-100" : "opacity-0"
        }`}
      />
    </>
  );
}

/**
 * The radio card only reacts to keys pressed on itself, so Enter/Space on the nested
 * 「放大查看」button still opens the lightbox instead of re-selecting the card.
 */
export function shouldCardHandleKey(e: { target: EventTarget | null; currentTarget: EventTarget | null }): boolean {
  return e.target === e.currentTarget;
}

function SkeletonCard() {
  return (
    <div
      data-concept-skeleton=""
      className="overflow-hidden rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)]"
    >
      <div className="aspect-[16/10] w-full animate-pulse bg-white/[0.04]" />
      <div className="space-y-2 px-3 py-3">
        <div className="h-3 w-14 animate-pulse rounded-full bg-white/[0.06]" />
        <div className="h-3.5 w-3/4 animate-pulse rounded bg-white/[0.07]" />
        <div className="h-2.5 w-full animate-pulse rounded bg-white/[0.05]" />
        <div className="h-2.5 w-5/6 animate-pulse rounded bg-white/[0.05]" />
      </div>
    </div>
  );
}

interface ConceptCardProps {
  id: string;
  name: string;
  styleDirection: string;
  theme: ThemeSpec;
  selected: boolean;
  disabled: boolean;
  visual: ReactNode;
  onSelect: () => void;
  onZoom?: () => void;
}

function ConceptCard({
  id,
  name,
  styleDirection,
  theme,
  selected,
  disabled,
  visual,
  onSelect,
  onZoom,
}: ConceptCardProps) {
  const palette = conceptPalette(theme);
  const badge = conceptBadge(id);
  return (
    <div
      role="radio"
      aria-checked={selected}
      aria-label={`${badge}：${name}`}
      data-concept-card={id || "planner"}
      tabIndex={disabled ? -1 : 0}
      onClick={() => {
        if (!disabled) onSelect();
      }}
      onKeyDown={(e) => {
        if (disabled || !shouldCardHandleKey(e)) return;
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          onSelect();
        }
      }}
      className={`group relative flex flex-col overflow-hidden rounded-xl border text-left transition-[border-color,box-shadow] duration-150 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] ${
        disabled ? "cursor-default opacity-75" : "cursor-pointer"
      } ${
        selected
          ? "border-[var(--color-accent-border)] bg-[var(--color-surface-2)] ring-2 ring-[var(--color-accent)]/70"
          : "border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] hover:border-[var(--color-border-strong)]"
      }`}
    >
      <div className="relative aspect-[16/10] w-full overflow-hidden bg-[#0f0f12]">
        {visual}
        {selected && (
          <span
            data-concept-selected-check=""
            className="absolute top-2 right-2 inline-flex items-center gap-0.5 rounded-full bg-[var(--color-accent)] px-1.5 py-0.5 text-[10px] font-medium text-white shadow-sm"
          >
            <Check className="h-2.5 w-2.5" strokeWidth={3} aria-hidden="true" />
            已选
          </span>
        )}
        {onZoom && (
          <button
            type="button"
            aria-label={`放大查看 ${name}`}
            onClick={(e) => {
              e.stopPropagation();
              onZoom();
            }}
            className="absolute right-2 bottom-2 inline-flex h-6 items-center gap-1 rounded-md border border-white/15 bg-black/60 px-1.5 text-[10px] font-medium text-white/90 opacity-0 backdrop-blur-md transition-opacity group-hover:opacity-100 hover:bg-black/75 focus-visible:opacity-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
          >
            <Maximize2 className="h-2.5 w-2.5" aria-hidden="true" />
            放大查看
          </button>
        )}
      </div>

      <div className="flex flex-1 flex-col gap-1.5 border-t border-[var(--color-border-subtle)] px-3 py-2.5">
        <span
          className={`self-start rounded-full px-1.5 py-0.5 text-[10px] font-medium ${
            id === "c1"
              ? "bg-[var(--color-accent-soft)] text-[var(--color-accent-text)]"
              : "bg-white/[0.06] text-[var(--color-text-secondary)]"
          }`}
        >
          {badge}
        </span>
        <div className="text-[13px] font-medium leading-snug text-[var(--color-text-primary)]">
          {name}
        </div>
        {styleDirection && (
          <p className="line-clamp-3 text-[11.5px] leading-relaxed text-[var(--color-text-secondary)]">
            {styleDirection}
          </p>
        )}
        <div className="mt-auto flex items-center gap-1.5 pt-1 text-[10.5px] text-[var(--color-text-muted)]">
          <PaletteSwatches palette={palette} />
          <span className="truncate">{conceptThemeLabel(theme)}</span>
        </div>
      </div>
    </div>
  );
}

export interface DesignConceptCardsProps {
  spec: Spec;
  concepts?: PlanConcept[];
  conceptsStatus?: PlanConceptsStatus;
  /** Effective selected concept id (`""` = none / planner default / custom palette). */
  selectedConceptId: string;
  /** Non-empty only when the user picked a custom palette preset. */
  customPreset: string;
  disabled?: boolean;
  /** `""` selects the planner's original style (ideator-failed fallback card). */
  onSelectConcept: (conceptId: string) => void;
  onSelectPreset: (presetName: string) => void;
}

export function DesignConceptCards({
  spec,
  concepts,
  conceptsStatus,
  selectedConceptId,
  customPreset,
  disabled = false,
  onSelectConcept,
  onSelectPreset,
}: DesignConceptCardsProps) {
  const mode = resolveConceptCardsMode(concepts, conceptsStatus);
  const [showPresets, setShowPresets] = useState(() => Boolean(customPreset));
  const [lightboxId, setLightboxId] = useState<string | null>(null);
  const lightboxConcept = useMemo(
    () => (lightboxId ? concepts?.find((c) => c.id === lightboxId) ?? null : null),
    [lightboxId, concepts]
  );

  useEffect(() => {
    if (!lightboxConcept) return;
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape") {
        e.preventDefault();
        setLightboxId(null);
      }
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [lightboxConcept]);

  const plannerStyle = spec.ui?.style?.trim() || spec.ui?.tagline?.trim() || "";

  return (
    <section className="space-y-3" aria-label="视觉风格方案">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="inline-flex items-center gap-1.5 text-xs font-semibold text-[var(--color-text-primary)]">
          <Sparkles className="h-3.5 w-3.5 text-[var(--color-accent-text)]" aria-hidden="true" />
          <span>视觉风格方案</span>
          <span className="text-[11px] font-normal text-[var(--color-text-muted)]">
            选一个方向，工程师会按它的配色与风格描述来写
          </span>
        </div>
        {customPreset && (
          <span className="rounded-full border border-[var(--color-accent-border)] bg-[var(--color-accent-soft)] px-2 py-0.5 text-[10.5px] font-medium text-[var(--color-accent-text)]">
            自定义配色
          </span>
        )}
      </div>

      {mode === "loading" && (
        <>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-3" aria-busy="true">
            <SkeletonCard />
            <SkeletonCard />
            <SkeletonCard />
          </div>
          <p className="text-[11px] text-[var(--color-text-muted)]">
            正在构思 3 套视觉风格参考，你也可以直接点击右上角按默认方案开写
          </p>
        </>
      )}

      {mode === "concepts" && (
        <div
          role="radiogroup"
          aria-label="选择视觉风格方案"
          className="grid grid-cols-1 gap-3 sm:grid-cols-3"
        >
          {(concepts ?? []).map((concept) => {
            const palette = conceptPalette(concept.theme);
            const font = normalizeConceptFont(concept.theme?.font);
            const imageReady = resolveConceptVisualState(concept) === "image-ready";
            return (
              <ConceptCard
                key={concept.id}
                id={concept.id}
                name={concept.name}
                styleDirection={concept.style_direction}
                theme={concept.theme}
                selected={!customPreset && selectedConceptId === concept.id}
                disabled={disabled}
                visual={<ConceptVisual concept={concept} palette={palette} font={font} />}
                onSelect={() => onSelectConcept(concept.id)}
                onZoom={imageReady ? () => setLightboxId(concept.id) : undefined}
              />
            );
          })}
        </div>
      )}

      {mode === "planner-fallback" && (
        <div role="radiogroup" aria-label="选择视觉风格方案" className="grid grid-cols-1 gap-3 sm:grid-cols-3">
          <ConceptCard
            id=""
            name="规划默认风格"
            styleDirection={plannerStyle}
            theme={spec.theme ?? {}}
            selected={!customPreset}
            disabled={disabled}
            visual={
              <MoodHeader
                palette={conceptPalette(spec.theme)}
                font={normalizeConceptFont(spec.theme?.font)}
                textOnly={conceptsStatus === "failed"}
              />
            }
            onSelect={() => onSelectConcept("")}
          />
        </div>
      )}

      {/* Custom palette override: picking a preset deselects every concept card */}
      <div className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)]/60">
        <button
          type="button"
          onClick={() => setShowPresets((prev) => !prev)}
          aria-expanded={showPresets}
          className="flex w-full items-center justify-between gap-2 px-3 py-2 text-xs text-[var(--color-text-secondary)] transition-colors hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
        >
          <span className="inline-flex items-center gap-1.5">
            <Palette className="h-3.5 w-3.5 text-[var(--color-text-muted)]" aria-hidden="true" />
            <span>自己选配色</span>
            <span className="text-[11px] text-[var(--color-text-muted)]">
              ({THEME_PRESET_CATALOG.length} 种)
            </span>
          </span>
          <ChevronDown
            className={`h-3.5 w-3.5 text-[var(--color-text-muted)] transition-transform ${
              showPresets ? "rotate-180" : ""
            }`}
            aria-hidden="true"
          />
        </button>

        {showPresets && (
          <div
            role="radiogroup"
            aria-label="选择自定义主题配色"
            className="grid grid-cols-2 gap-2 border-t border-[var(--color-border-subtle)] p-3 sm:grid-cols-5"
          >
            {THEME_PRESET_CATALOG.map((preset) => {
              const selected = customPreset === preset.name;
              return (
                <button
                  key={preset.name}
                  type="button"
                  role="radio"
                  aria-checked={selected}
                  disabled={disabled}
                  title={`${preset.label} · 适合：${preset.domains}`}
                  onClick={() => onSelectPreset(preset.name)}
                  className={`inline-flex items-center gap-1.5 rounded-lg border px-2.5 py-1.5 text-left text-[11.5px] transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] disabled:cursor-default disabled:opacity-75 ${
                    selected
                      ? "border-[var(--color-accent-border)] bg-[var(--color-accent-soft)] font-medium text-[var(--color-text-primary)]"
                      : "border-[var(--color-border-subtle)] bg-[var(--color-surface-2)]/70 text-[var(--color-text-secondary)] hover:border-[var(--color-border-strong)] hover:bg-[var(--color-surface-2)] hover:text-[var(--color-text-primary)]"
                  }`}
                >
                  <span
                    className="relative flex h-3 w-3 shrink-0 items-center justify-center rounded-full ring-1 ring-white/20"
                    style={{ backgroundColor: preset.primary }}
                    aria-hidden="true"
                  >
                    {selected && <Check className="h-2 w-2 text-white" strokeWidth={3} />}
                  </span>
                  <span className="truncate">{preset.label}</span>
                </button>
              );
            })}
          </div>
        )}
      </div>

      {lightboxConcept && lightboxConcept.image_url && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4 backdrop-blur-xs"
          onClick={() => setLightboxId(null)}
        >
          <div
            role="dialog"
            aria-modal="true"
            aria-label={`放大查看 ${lightboxConcept.name}`}
            className="flex max-h-full w-full max-w-3xl flex-col overflow-hidden rounded-2xl border border-[var(--color-border-strong)] bg-[var(--color-surface-1)] shadow-2xl"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center justify-between border-b border-[var(--color-border-subtle)] px-5 py-3">
              <div className="flex min-w-0 items-center gap-2">
                <span className="shrink-0 rounded-full bg-white/[0.06] px-1.5 py-0.5 text-[10.5px] text-[var(--color-text-secondary)]">
                  {conceptBadge(lightboxConcept.id)}
                </span>
                <span className="truncate text-sm font-medium text-[var(--color-text-primary)]">
                  {lightboxConcept.name}
                </span>
              </div>
              <button
                type="button"
                onClick={() => setLightboxId(null)}
                aria-label="关闭放大查看"
                className="rounded-lg p-1.5 text-[var(--color-text-secondary)] transition-colors hover:bg-[var(--color-surface-3)] hover:text-[var(--color-text-primary)]"
              >
                <X className="h-4 w-4" aria-hidden="true" />
              </button>
            </div>

            <div className="overflow-y-auto">
              <div className="relative aspect-[16/10] w-full bg-[#0f0f12]">
                <AuthImage
                  src={lightboxConcept.image_url}
                  alt={`${lightboxConcept.name} 风格参考图`}
                  className="absolute inset-0 h-full w-full object-contain"
                  fallback={
                    <MoodHeader
                      palette={conceptPalette(lightboxConcept.theme)}
                      font={normalizeConceptFont(lightboxConcept.theme?.font)}
                      textOnly
                    />
                  }
                />
              </div>
              <div className="space-y-3 px-5 py-4">
                <p className="text-[12.5px] leading-relaxed text-[var(--color-text-secondary)]">
                  {lightboxConcept.style_direction}
                </p>
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div className="flex items-center gap-2 text-xs text-[var(--color-text-muted)]">
                    <PaletteSwatches palette={conceptPalette(lightboxConcept.theme)} size="md" />
                    <span>{conceptThemeLabel(lightboxConcept.theme)}</span>
                  </div>
                  <button
                    type="button"
                    disabled={disabled}
                    onClick={() => {
                      onSelectConcept(lightboxConcept.id);
                      setLightboxId(null);
                    }}
                    className="btn-primary h-8 rounded-lg px-4 text-xs"
                  >
                    <Check className="h-3.5 w-3.5" aria-hidden="true" />
                    选用此风格
                  </button>
                </div>
              </div>
            </div>
          </div>
        </div>
      )}
    </section>
  );
}
