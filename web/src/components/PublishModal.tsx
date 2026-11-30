import { useEffect, useState } from "react";
import {
  Check,
  Copy,
  ExternalLink,
  Globe,
  Link2,
  Loader2,
  Rocket,
  Trash2,
  Users,
  X,
} from "lucide-react";
import { ApiError, api } from "../api/client";
import type { ProjectSummary, Version, VersionMeta } from "../types";
import { useToast } from "./Toast";

export const PUBLISH_SLUG_RE = /^[a-z0-9][a-z0-9-]{1,30}[a-z0-9]$/;

export const RESERVED_PUBLISH_SLUGS = new Set([
  "api",
  "app",
  "apps",
  "admin",
  "www",
  "static",
  "assets",
  "health",
  "login",
  "auth",
  "new",
  "p",
  "harness",
  "atoms",
  "docs",
  "help",
]);

export function validatePublishSlug(raw: string): string | null {
  const trimmed = raw.trim();
  if (!trimmed) return null;
  if (trimmed.length < 3 || trimmed.length > 32) {
    return "短链长度需在 3–32 个字符之间";
  }
  if (!/^[a-z0-9-]+$/.test(trimmed)) {
    return "仅支持小写字母、数字和连字符 (-)";
  }
  if (!PUBLISH_SLUG_RE.test(trimmed)) {
    return "需以小写字母或数字开头和结尾";
  }
  if (trimmed.includes("--")) {
    return "短链不能包含连续的连字符 (--)";
  }
  if (RESERVED_PUBLISH_SLUGS.has(trimmed)) {
    return "该短链为系统保留名称，请换一个自定义短链";
  }
  return null;
}

export function formatPublishError(err: unknown): string {
  if (err instanceof ApiError) {
    const code = (err.code ?? "").trim().toLowerCase();
    const msgLower = err.message.toLowerCase();
    if (code === "publication_conflict" || msgLower.includes("publication_conflict")) {
      return "发布状态已变化，请刷新后重试";
    }
    if (code === "slug_taken" || msgLower.includes("slug_taken")) {
      return "该短链已被其他应用占用，请换一个自定义短链。";
    }
    return err.message || "发布失败";
  }
  return err instanceof Error ? err.message : "发布失败";
}

export function normalizeBaseOrigin(publicBaseUrl?: string | null, fallbackOrigin = ""): string {
  const trimmed = (publicBaseUrl ?? "").trim().replace(/\/+$/, "");
  if (trimmed) return trimmed;
  return fallbackOrigin.replace(/\/+$/, "");
}

export function resolvePublishUrl(
  baseOrigin: string,
  slug: string,
  serverUrl?: string | null
): string {
  if (!slug) return "";
  const candidate = (serverUrl ?? "").trim();
  if (candidate && /^https?:\/\//i.test(candidate)) {
    return candidate;
  }
  const path = candidate.startsWith("/") ? candidate : `/app/${slug}`;
  return baseOrigin ? `${baseOrigin}${path}` : path;
}

interface PublishModalProps {
  open: boolean;
  onClose: () => void;
  project: ProjectSummary;
  versions: VersionMeta[];
  selectedVersionN: number | null;
  versionCache?: Record<number, Version>;
  currentVersion?: (Omit<Version, "code"> & { code?: string }) | null;
  publicBaseUrl?: string;
  onPublishedChange: () => Promise<void> | void;
}

function hasNonEmptySeed(
  seed?: Record<string, Array<Record<string, unknown>>> | null
): boolean {
  if (!seed || typeof seed !== "object") return false;
  return Object.values(seed).some((rows) => Array.isArray(rows) && rows.length > 0);
}

export function PublishModal({
  open,
  onClose,
  project,
  versions,
  selectedVersionN,
  versionCache,
  currentVersion,
  publicBaseUrl,
  onPublishedChange,
}: PublishModalProps) {
  const { notify } = useToast();
  const latestN = versions[0]?.n ?? project.version_count;
  const [targetVersion, setTargetVersion] = useState<number>(selectedVersionN || latestN || 1);
  const [includeSeed, setIncludeSeed] = useState(false);
  const [slugInput, setSlugInput] = useState(project.publish_slug || "");
  const [lastServerUrl, setLastServerUrl] = useState<{ slug: string; url: string } | null>(null);
  const [publishing, setPublishing] = useState(false);
  const [unpublishing, setUnpublishing] = useState(false);
  const [confirmUnpublish, setConfirmUnpublish] = useState(false);
  const [copied, setCopied] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (open) {
      setTargetVersion(selectedVersionN || latestN || 1);
      setIncludeSeed(false);
      setSlugInput(project.publish_slug || "");
      setConfirmUnpublish(false);
      setError(null);
      setCopied(false);
    }
  }, [open, selectedVersionN, latestN, project.publish_slug]);

  useEffect(() => {
    if (!open) return;
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape") {
        e.preventDefault();
        onClose();
      }
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [open, onClose]);

  const targetMeta = versions.find((v) => v.n === targetVersion) ?? null;
  const cachedTarget = versionCache?.[targetVersion] ?? null;
  const targetHasSeed: boolean | null =
    typeof targetMeta?.has_seed === "boolean"
      ? targetMeta.has_seed
      : cachedTarget
        ? hasNonEmptySeed(cachedTarget.seed)
        : currentVersion && currentVersion.n === targetVersion
          ? hasNonEmptySeed(currentVersion.seed)
          : null;
  const seedUnavailable = targetHasSeed === false;

  useEffect(() => {
    if (seedUnavailable && includeSeed) {
      setIncludeSeed(false);
    }
  }, [seedUnavailable, includeSeed]);

  if (!open) return null;

  const isPublished = Boolean(project.publish_slug);
  const fallbackOrigin = typeof window !== "undefined" ? window.location.origin : "";
  const baseOrigin = normalizeBaseOrigin(publicBaseUrl, fallbackOrigin);
  const matchedServerUrl =
    lastServerUrl && lastServerUrl.slug === project.publish_slug ? lastServerUrl.url : null;
  const publishPath = isPublished ? `/app/${project.publish_slug}` : "";
  const fullUrl = isPublished
    ? resolvePublishUrl(baseOrigin, project.publish_slug, matchedServerUrl)
    : "";
  const openHref = fullUrl || publishPath;

  const normalizedSlug = slugInput.trim().toLowerCase();
  const slugValidationError = validatePublishSlug(normalizedSlug);
  const slugChanged =
    isPublished && normalizedSlug.length > 0 && normalizedSlug !== project.publish_slug;
  const hasVersions = versions.length > 0 || project.version_count > 0;
  const needsUpdate = isPublished && targetVersion !== project.published_version_n;

  async function handlePublish() {
    if (!hasVersions || slugValidationError) return;
    setPublishing(true);
    setError(null);
    try {
      const slugToSend = normalizedSlug || undefined;
      const res = await api.publishProject(
        project.id,
        targetVersion,
        seedUnavailable ? false : includeSeed,
        slugToSend
      );
      if (res.publish_slug) {
        setSlugInput(res.publish_slug);
        if (res.url) {
          setLastServerUrl({ slug: res.publish_slug, url: res.url });
        }
      }
      notify(
        slugChanged ? `已更新短链并发布 v${res.version_n}` : `已发布 v${res.version_n}`,
        "success"
      );
      await onPublishedChange();
    } catch (err) {
      setError(formatPublishError(err));
    } finally {
      setPublishing(false);
    }
  }

  async function handleUnpublish() {
    setUnpublishing(true);
    setError(null);
    try {
      await api.unpublish(project.id);
      setLastServerUrl(null);
      notify("已下线公开链接", "info");
      setConfirmUnpublish(false);
      await onPublishedChange();
    } catch (err) {
      setError(err instanceof Error ? err.message : "下线失败");
    } finally {
      setUnpublishing(false);
    }
  }

  async function handleCopy() {
    if (!fullUrl) return;
    try {
      await navigator.clipboard.writeText(fullUrl);
      setCopied(true);
      notify("链接已复制", "success");
      window.setTimeout(() => setCopied(false), 1800);
    } catch {
      notify("复制失败，请手动复制", "error");
    }
  }

  const primaryCtaLabel = slugChanged
    ? "保存短链并发布"
    : isPublished
      ? needsUpdate
        ? `更新至 v${targetVersion}`
        : `重新发布 v${targetVersion}`
      : `发布 v${targetVersion}`;

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center overscroll-contain bg-black/70 p-4 backdrop-blur-xs"
      onClick={onClose}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby="publish-modal-title"
        className="w-full max-w-md overscroll-contain rounded-2xl border border-[var(--color-border-strong)] bg-[var(--color-surface-1)] p-5 text-[var(--color-text-primary)] shadow-2xl"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-start justify-between gap-3">
          <div className="flex items-center gap-2.5">
            <div className="flex h-9 w-9 items-center justify-center rounded-xl bg-[var(--color-accent-soft)] text-[var(--color-accent-text)]">
              <Globe className="h-4.5 w-4.5" aria-hidden="true" />
            </div>
            <div>
              <h2
                id="publish-modal-title"
                className="text-[15px] font-semibold text-[var(--color-text-primary)]"
              >
                {isPublished ? "发布管理" : "发布应用"}
              </h2>
              <p className="text-xs text-[var(--color-text-secondary)]">
                生成公开访问链接，拥有独立线上数据环境
              </p>
            </div>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="rounded-lg p-1.5 text-[var(--color-text-secondary)] transition-colors hover:bg-[var(--color-surface-3)] hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
            aria-label="关闭弹窗"
          >
            <X className="h-4 w-4" aria-hidden="true" />
          </button>
        </div>

        <div className="mt-5 space-y-4">
          {!hasVersions ? (
            <div className="rounded-xl border border-amber-500/25 bg-amber-500/10 px-3.5 py-3 text-xs text-amber-200">
              当前尚未生成可发布版本，请先完成构建。
            </div>
          ) : (
            <>
              <div>
                <label
                  htmlFor="publish-version-select"
                  className="mb-1.5 block text-xs font-medium text-[var(--color-text-secondary)]"
                >
                  发布版本
                </label>
                <select
                  id="publish-version-select"
                  name="publishVersion"
                  value={targetVersion}
                  onChange={(e) => setTargetVersion(Number(e.target.value))}
                  className="w-full rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-3 py-2 text-sm text-[var(--color-text-primary)] transition-colors focus-visible:border-[var(--color-border-focus)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]/60"
                >
                  {versions.map((v) => (
                    <option
                      key={v.n}
                      value={v.n}
                      className="bg-[var(--color-surface-2)] text-[var(--color-text-primary)]"
                    >
                      v{v.n}
                      {v.n === latestN ? "（最新）" : ""}
                      {v.n === project.published_version_n ? " · 当前线上" : ""}
                      {v.flagged ? " · 存在问题" : v.unverified ? " · 待验收" : " · 验收通过"}
                    </option>
                  ))}
                </select>
              </div>

              {/* Custom Readable Slug Input */}
              <div>
                <label
                  htmlFor="publish-custom-slug"
                  className="mb-1.5 flex items-center justify-between text-xs font-medium text-[var(--color-text-secondary)]"
                >
                  <span className="inline-flex items-center gap-1.5">
                    <Link2 className="h-3.5 w-3.5 text-[var(--color-text-muted)]" aria-hidden="true" />
                    自定义短链
                  </span>
                  <span className="text-[11px] font-normal text-[var(--color-text-muted)]">
                    可选
                  </span>
                </label>
                <div
                  className={`flex items-center overflow-hidden rounded-xl border bg-[var(--color-surface-0)] transition-colors focus-within:ring-2 ${
                    slugValidationError
                      ? "border-rose-500/45 focus-within:ring-rose-500/35"
                      : "border-[var(--color-border-subtle)] focus-within:border-[var(--color-border-focus)] focus-within:ring-[var(--color-accent)]/40"
                  }`}
                >
                  <span
                    translate="no"
                    title={`${baseOrigin}/app/`}
                    className="max-w-[52%] shrink-0 truncate border-r border-[var(--color-border-subtle)] bg-[var(--color-surface-2)]/70 px-2.5 py-2 font-mono text-xs text-[var(--color-text-muted)] select-none"
                  >
                    {baseOrigin}/app/
                  </span>
                  <input
                    id="publish-custom-slug"
                    name="publishSlug"
                    type="text"
                    autoComplete="off"
                    spellCheck={false}
                    value={slugInput}
                    onChange={(e) => {
                      setSlugInput(e.target.value.toLowerCase());
                      if (error) setError(null);
                    }}
                    placeholder="coffee-pos"
                    aria-invalid={Boolean(slugValidationError)}
                    aria-describedby="publish-slug-hint"
                    className="min-w-0 flex-1 bg-transparent px-2.5 py-2 font-mono text-xs text-[var(--color-text-primary)] placeholder:text-[var(--color-text-muted)]/70 focus:outline-none"
                  />
                </div>
                <p
                  id="publish-slug-hint"
                  className={`mt-1.5 text-[11px] ${
                    slugValidationError ? "text-rose-400" : "text-[var(--color-text-muted)]"
                  }`}
                >
                  {slugValidationError ||
                    (isPublished
                      ? "留空保持当前短链，修改后将自动迁移线上数据"
                      : "留空将自动生成易读短链（如 coffee-pos-7k2f）")}
                </p>
              </div>

              {!seedUnavailable && (
                <label
                  htmlFor="publish-include-seed"
                  className="flex cursor-pointer items-center gap-2.5 rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)]/60 px-3 py-2 text-xs transition-colors hover:border-[var(--color-border-strong)]"
                >
                  <input
                    id="publish-include-seed"
                    type="checkbox"
                    checked={includeSeed}
                    onChange={(e) => setIncludeSeed(e.target.checked)}
                    className="h-3.5 w-3.5 shrink-0 rounded border-[var(--color-border-strong)] bg-[var(--color-surface-0)] accent-[var(--color-accent)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
                  />
                  <span className="text-[var(--color-text-secondary)]">
                    线上为空库时填充演示数据（默认空库）
                  </span>
                </label>
              )}

              <p className="flex items-start gap-1.5 px-0.5 text-[12px] leading-relaxed text-[var(--color-text-muted)]">
                <Users className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                <span>公开链接内的线上数据为所有访客共享，适合演示与协作</span>
              </p>

              {isPublished && (
                <div className="rounded-xl border border-[var(--color-card-version-border)] bg-[var(--color-card-version-bg)] p-3.5">
                  <div className="mb-2 flex items-center justify-between text-xs">
                    <span className="font-medium text-[var(--color-text-primary)]">
                      线上版本 v{project.published_version_n}
                    </span>
                    <span className="inline-flex items-center gap-1 rounded-full bg-emerald-500/15 px-2 py-0.5 text-[11px] font-medium text-emerald-300">
                      <span className="h-1.5 w-1.5 rounded-full bg-emerald-400" aria-hidden="true" />
                      运行中
                    </span>
                  </div>
                  <div className="flex items-center gap-1.5 rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-0)] px-2.5 py-1.5">
                    <code
                      translate="no"
                      className="min-w-0 flex-1 truncate text-xs text-[var(--color-text-primary)]"
                    >
                      {fullUrl}
                    </code>
                    <button
                      type="button"
                      onClick={() => void handleCopy()}
                      className="btn-secondary shrink-0 gap-1 rounded-md px-2 py-1 text-xs"
                    >
                      {copied ? (
                        <>
                          <Check className="h-3.5 w-3.5 text-emerald-400" aria-hidden="true" />
                          已复制
                        </>
                      ) : (
                        <>
                          <Copy className="h-3.5 w-3.5" aria-hidden="true" />
                          复制
                        </>
                      )}
                    </button>
                    <a
                      href={openHref}
                      target="_blank"
                      rel="noreferrer"
                      className="btn-primary shrink-0 gap-1 rounded-md px-2 py-1 text-xs"
                    >
                      <ExternalLink className="h-3.5 w-3.5" aria-hidden="true" />
                      打开
                    </a>
                  </div>
                </div>
              )}
            </>
          )}

          {error && (
            <div
              role="alert"
              className="rounded-xl border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-xs text-rose-300"
            >
              {error}
            </div>
          )}

          <div className="flex items-center justify-between gap-2 pt-1">
            {isPublished ? (
              confirmUnpublish ? (
                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    disabled={unpublishing}
                    onClick={() => void handleUnpublish()}
                    className="inline-flex items-center gap-1.5 rounded-xl bg-rose-600 px-3 py-2 text-xs font-medium text-white transition-colors hover:bg-rose-500 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-rose-400 disabled:opacity-50"
                  >
                    {unpublishing && <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />}
                    确认下线
                  </button>
                  <button
                    type="button"
                    onClick={() => setConfirmUnpublish(false)}
                    className="btn-ghost h-8 rounded-lg px-2.5 text-xs font-normal"
                  >
                    取消
                  </button>
                </div>
              ) : (
                <button
                  type="button"
                  onClick={() => setConfirmUnpublish(true)}
                  className="inline-flex items-center gap-1.5 rounded-xl border border-rose-500/25 bg-rose-500/5 px-3 py-2 text-xs font-medium text-rose-300 transition-colors hover:bg-rose-500/15 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-rose-400"
                >
                  <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                  下线链接
                </button>
              )
            ) : (
              <span className="text-xs text-[var(--color-text-muted)]">按 Esc 关闭</span>
            )}

            <button
              type="button"
              disabled={!hasVersions || publishing || Boolean(slugValidationError)}
              onClick={() => void handlePublish()}
              className="btn-primary h-8 rounded-lg px-4 text-xs"
            >
              {publishing ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
              ) : (
                <Rocket className="h-3.5 w-3.5" aria-hidden="true" />
              )}
              {primaryCtaLabel}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
