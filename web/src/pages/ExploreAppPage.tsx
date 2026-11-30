import { useEffect, useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { AlertCircle, ArrowLeft, CopyPlus, ExternalLink, Loader2 } from "lucide-react";
import { api, ApiError, isAbortError } from "../api/client";
import { useGatedActions } from "../hooks/useGatedActions";
import type { ProjectSummary } from "../types";

/** `/app/{slug}?embed=1` hides the published corner badge since this page owns the chrome. */
export function embeddedAppSrc(slug: string): string {
  return `/app/${encodeURIComponent(slug)}?embed=1`;
}

export function standaloneAppHref(slug: string): string {
  return `/app/${encodeURIComponent(slug)}`;
}

export function explorePageErrorMessage(err: unknown): string {
  if (err instanceof ApiError) {
    if (err.status === 404) return "这个作品不存在或已下线";
    if (err.status === 0) return err.message;
  }
  return err instanceof Error && err.message ? err.message : "加载作品失败";
}

type LoadState =
  | { kind: "loading" }
  | { kind: "ready"; project: ProjectSummary }
  | { kind: "error"; message: string };

export function ExploreAppPage() {
  const { slug = "" } = useParams<{ slug: string }>();
  const navigate = useNavigate();
  const gated = useGatedActions();
  const [state, setState] = useState<LoadState>({ kind: "loading" });

  useEffect(() => {
    const controller = new AbortController();
    setState({ kind: "loading" });
    api
      .getPublishedProject(slug, { signal: controller.signal })
      .then((res) => {
        if (!res?.project) {
          setState({ kind: "error", message: "这个作品不存在或已下线" });
          return;
        }
        setState({ kind: "ready", project: res.project });
      })
      .catch((err) => {
        if (controller.signal.aborted || isAbortError(err)) return;
        setState({ kind: "error", message: explorePageErrorMessage(err) });
      });
    return () => controller.abort();
  }, [slug]);

  useEffect(() => {
    if (state.kind !== "ready") return;
    document.title = `${state.project.name} · AppKitchen`;
    return () => {
      document.title = "AppKitchen";
    };
  }, [state]);

  const backButton = (
    <button
      type="button"
      onClick={() => navigate("/")}
      className="btn-ghost h-8 shrink-0 rounded-lg px-2.5 text-[13px]"
    >
      <ArrowLeft className="h-3.5 w-3.5" aria-hidden="true" />
      返回首页
    </button>
  );

  if (state.kind !== "ready") {
    return (
      <div className="flex h-screen flex-col bg-[var(--color-surface-0)] text-[var(--color-text-primary)]">
        <header className="flex h-12 shrink-0 items-center border-b border-white/[0.08] bg-[var(--color-surface-sidebar)] px-3">
          {backButton}
        </header>
        <div className="flex flex-1 flex-col items-center justify-center px-6 text-center">
          {state.kind === "loading" ? (
            <>
              <Loader2 className="h-5 w-5 animate-spin text-[var(--color-text-muted)]" aria-hidden="true" />
              <p className="mt-3 text-[13px] text-[var(--color-text-secondary)]">正在加载作品…</p>
            </>
          ) : (
            <>
              <AlertCircle className="h-6 w-6 text-[var(--color-text-muted)]" aria-hidden="true" />
              <p className="mt-3 text-[15px] font-medium">{state.message}</p>
              <p className="mt-1 font-mono text-[12px] text-[var(--color-text-muted)]">/app/{slug}</p>
              <button
                type="button"
                onClick={() => navigate("/")}
                className="btn-primary mt-5 h-9 rounded-lg px-4 text-[13px]"
              >
                <ArrowLeft className="h-3.5 w-3.5" aria-hidden="true" />
                返回首页
              </button>
            </>
          )}
        </div>
      </div>
    );
  }

  const { project } = state;
  const busy = gated.cloningId === project.id;

  return (
    <div className="flex h-screen flex-col overflow-hidden bg-[var(--color-surface-0)] text-[var(--color-text-primary)]">
      <header className="flex h-12 shrink-0 items-center justify-between gap-3 border-b border-white/[0.08] bg-[var(--color-surface-sidebar)] px-3">
        <div className="flex min-w-0 items-center gap-2">
          {backButton}
          <span className="h-4 w-px shrink-0 bg-white/[0.12]" aria-hidden="true" />
          <h1 className="ml-1 min-w-0 truncate text-[14px] font-medium" title={project.name}>
            {project.name}
          </h1>
          <span className="hidden shrink-0 rounded-md border border-[var(--color-border-subtle)] px-1.5 py-0.5 font-mono text-[11px] text-[var(--color-text-muted)] sm:inline">
            /app/{slug}
          </span>
        </div>

        <div className="flex shrink-0 items-center gap-2">
          <a
            href={standaloneAppHref(slug)}
            target="_blank"
            rel="noreferrer"
            className="btn-ghost h-8 rounded-lg px-2.5 text-[13px]"
          >
            <ExternalLink className="h-3.5 w-3.5" aria-hidden="true" />
            <span className="hidden sm:inline">新窗口打开</span>
          </a>
          <button
            type="button"
            disabled={busy}
            onClick={() => gated.cloneProject(project)}
            title="免费复制到你的工作台继续改造，不消耗积分"
            className="btn-primary h-8 rounded-lg px-3 text-[13px]"
          >
            {busy ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
            ) : (
              <CopyPlus className="h-3.5 w-3.5" aria-hidden="true" />
            )}
            复制改造 · 免费
          </button>
        </div>
      </header>

      <div className="min-h-0 flex-1 bg-white">
        <iframe
          key={slug}
          src={embeddedAppSrc(slug)}
          title={project.name}
          allow="fullscreen; gamepad; autoplay; clipboard-write"
          className="h-full w-full border-0"
        />
      </div>
    </div>
  );
}
