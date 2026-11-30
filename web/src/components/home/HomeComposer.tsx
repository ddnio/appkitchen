import { useEffect, useRef, useState } from "react";
import { ArrowUp, Kanban, Loader2, Sparkles, Timer, Vote, Wallet } from "lucide-react";
import { FEATURED_EXAMPLES, type FeaturedExample } from "../../data/examples";
import type { AuthUser, HealthResponse, QuotaStatus, SiteInfo } from "../../types";
import { QuotaBadge } from "../QuotaBadge";

function ExamplePillIcon({ icon }: { icon: FeaturedExample["icon"] }) {
  const cls = "h-3.5 w-3.5 text-[var(--color-text-muted)]";
  switch (icon) {
    case "wallet":
      return <Wallet className={cls} aria-hidden="true" />;
    case "timer":
      return <Timer className={cls} aria-hidden="true" />;
    case "vote":
      return <Vote className={cls} aria-hidden="true" />;
    case "kanban":
      return <Kanban className={cls} aria-hidden="true" />;
    default:
      return <Sparkles className={cls} aria-hidden="true" />;
  }
}

function useIsNarrowViewport(): boolean {
  const [narrow, setNarrow] = useState(() => {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") return false;
    return window.matchMedia("(max-width: 639px)").matches;
  });

  useEffect(() => {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") return;
    const mq = window.matchMedia("(max-width: 639px)");
    const onChange = (e: MediaQueryListEvent) => setNarrow(e.matches);
    setNarrow(mq.matches);
    mq.addEventListener("change", onChange);
    return () => mq.removeEventListener("change", onChange);
  }, []);

  return narrow;
}

interface HomeComposerProps {
  prompt: string;
  onPromptChange: (val: string) => void;
  onSubmit: () => void;
  creating: boolean;
  health: HealthResponse | null;
  /** Visual hint below the send button row when logged out, e.g. "登录后开始构建". */
  footnote?: string;
  quota?: QuotaStatus | null;
  user?: AuthUser | null;
  siteInfo?: SiteInfo | null;
  onOpenAuth?: () => void;
}

/** Matte `#212121` composer with a crisp hairline border and 4 monochrome starter pills. */
export function HomeComposer({
  prompt,
  onPromptChange,
  onSubmit,
  creating,
  health,
  footnote,
  quota = null,
  user = null,
  siteInfo = null,
  onOpenAuth,
}: HomeComposerProps) {
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const isComposingRef = useRef(false);
  const isNarrow = useIsNarrowViewport();
  const hasPrompt = prompt.trim().length > 0;
  const canSend = hasPrompt && !creating;
  const examples =
    siteInfo?.home_examples && siteInfo.home_examples.length > 0
      ? siteInfo.home_examples
      : FEATURED_EXAMPLES;

  function handleKeyDown(e: React.KeyboardEvent<HTMLTextAreaElement>) {
    if (e.key === "Enter" && !e.shiftKey && !isComposingRef.current && !e.nativeEvent.isComposing) {
      e.preventDefault();
      onSubmit();
    }
  }

  function selectExample(example: FeaturedExample) {
    onPromptChange(example.prompt);
    requestAnimationFrame(() => {
      const el = textareaRef.current;
      if (el) {
        el.focus();
        el.setSelectionRange(example.prompt.length, example.prompt.length);
      }
    });
  }

  return (
    <div className="w-full">
      <div className="w-full rounded-[18px] border border-white/[0.12] bg-[var(--color-surface-2)] p-3.5 transition-colors focus-within:border-white/[0.24]">
        <textarea
          ref={textareaRef}
          name="homePrompt"
          aria-label="描述你想构建的应用"
          autoComplete="off"
          value={prompt}
          onChange={(e) => onPromptChange(e.target.value)}
          onKeyDown={handleKeyDown}
          onCompositionStart={() => {
            isComposingRef.current = true;
          }}
          onCompositionEnd={() => {
            isComposingRef.current = false;
          }}
          rows={3}
          disabled={creating}
          placeholder={
            isNarrow
              ? "描述你想做的应用，比如「咖啡门店收银系统」…"
              : "描述你想做的应用，比如「咖啡门店收银与库存系统」，按 Enter 开始…"
          }
          className="w-full resize-none bg-transparent px-1 py-0.5 text-[15px] leading-relaxed text-[var(--color-text-primary)] placeholder:text-[var(--color-text-muted)] focus:outline-none disabled:opacity-60"
        />

        <div className="mt-2 flex items-center justify-between gap-2">
          <div className="flex min-w-0 items-center gap-2">
            {health !== null && !health.llm_configured && (
              <span
                className="inline-flex items-center gap-1.5 rounded-full bg-amber-500/10 px-2.5 py-1 text-xs text-amber-300"
                title="请检查后端模型配置"
              >
                <span className="h-1.5 w-1.5 rounded-full bg-amber-400" aria-hidden="true" />
                <span>未配置模型</span>
              </span>
            )}
            {footnote && (
              <span className="truncate text-[12px] text-[var(--color-text-muted)]">{footnote}</span>
            )}
          </div>

          <div className="flex shrink-0 items-center gap-2">
            <QuotaBadge
              quota={quota}
              user={user}
              siteInfo={siteInfo}
              onOpenAuth={onOpenAuth}
              mode="pill"
            />
            <button
              type="button"
              disabled={!canSend}
              onClick={onSubmit}
              aria-label="开始构建"
              className={`inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-full transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white/60 ${
                canSend
                  ? "bg-[#f5f5f5] text-[#111111] hover:bg-[#e5e5e5]"
                  : "bg-[#333333] text-[#8a8a8a]"
              }`}
            >
              {creating ? (
                <Loader2 className="h-4 w-4 animate-spin" aria-hidden="true" />
              ) : (
                <ArrowUp className="h-4 w-4" strokeWidth={2.4} aria-hidden="true" />
              )}
            </button>
          </div>
        </div>
      </div>

      <QuotaBadge
        quota={quota}
        user={user}
        siteInfo={siteInfo}
        onOpenAuth={onOpenAuth}
        mode="guidance"
        className="mt-2.5"
      />

      <div className="mt-4 flex flex-wrap items-center justify-center gap-2">
        {examples.map((example) => (
          <button
            key={example.id}
            type="button"
            disabled={creating}
            onClick={() => selectExample(example)}
            className="inline-flex h-8 items-center gap-1.5 rounded-full border border-white/10 bg-[var(--color-surface-1)] px-3 text-[13px] text-[var(--color-text-secondary)] transition-colors hover:border-white/20 hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white/40 disabled:opacity-50"
          >
            <ExamplePillIcon icon={example.icon} />
            <span>{example.title}</span>
          </button>
        ))}
      </div>
    </div>
  );
}
