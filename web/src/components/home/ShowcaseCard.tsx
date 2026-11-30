import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { CopyPlus, Loader2, Play, Sparkles } from "lucide-react";
import type { ProjectSummary } from "../../types";

export function fallbackShowcaseHint(project: Pick<ProjectSummary, "name">): string {
  const name = project.name || "";
  if (/收银|POS|点单|咖啡|奶茶|门店/i.test(name)) return "门店收银与订单管理 · 含持久化数据库";
  if (/记账|财务|账单|报销/i.test(name)) return "收支记录与分类汇总 · 数据自动持久化";
  if (/看板|任务|排期|项目/i.test(name)) return "多状态任务流转看板 · 支持实时编辑";
  if (/CRM|客户|销售/i.test(name)) return "客户档案与商机跟进工作台";
  if (/打卡|习惯|健身|排课/i.test(name)) return "每日进度追踪与统计视图";
  if (/投票|活动|问卷/i.test(name)) return "实时交互统计 · 可直接体验或二次修改";
  return "可直接交互体验的在线应用 · 内置独立数据存储";
}

/** In-app viewer route for a published slug (same-tab, instant return). */
export function exploreHref(slug: string): string {
  return `/explore/${encodeURIComponent(slug)}`;
}

interface ShowcaseCardProps {
  project: ProjectSummary;
  isBusy: boolean;
  onClone: (project: ProjectSummary) => void;
}

/** Matte card: edge-to-edge 16:10 real screenshot, title, 1-line summary, two always-visible actions. */
export function ShowcaseCard({ project, isBusy, onClone }: ShowcaseCardProps) {
  const [imgFailed, setImgFailed] = useState(false);
  const slug = project.publish_slug?.trim() || "";
  const href = exploreHref(slug);
  const screenshotSrc =
    project.has_screenshot && slug ? `/app/${encodeURIComponent(slug)}/screenshot` : "";
  const description = project.summary?.trim() || fallbackShowcaseHint(project);

  useEffect(() => {
    setImgFailed(false);
  }, [screenshotSrc]);

  return (
    <article className="group flex flex-col overflow-hidden rounded-2xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] transition-colors hover:border-[var(--color-border-strong)]">
      <Link
        to={href}
        tabIndex={-1}
        aria-hidden="true"
        className="block aspect-[16/10] w-full overflow-hidden bg-[var(--color-surface-0)]"
      >
        {screenshotSrc && !imgFailed ? (
          <img
            src={screenshotSrc}
            alt=""
            width={640}
            height={400}
            loading="lazy"
            onError={() => setImgFailed(true)}
            className="h-full w-full object-cover object-top transition-transform duration-300 group-hover:scale-[1.02]"
          />
        ) : (
          <div className="flex h-full w-full flex-col items-center justify-center bg-[var(--color-surface-2)] px-4 text-[var(--color-text-muted)]">
            <Sparkles className="h-5 w-5" aria-hidden="true" />
            <span className="mt-2 max-w-full truncate text-xs text-[var(--color-text-secondary)]">
              {project.name}
            </span>
          </div>
        )}
      </Link>

      <div className="flex flex-1 flex-col border-t border-[var(--color-border-subtle)] px-4 pt-3.5 pb-4">
        <Link
          to={href}
          title={project.name}
          className="truncate text-[15px] font-medium text-[var(--color-text-primary)] hover:underline hover:underline-offset-4 focus-visible:underline focus-visible:outline-none"
        >
          {project.name}
        </Link>
        <p className="mt-1 line-clamp-1 text-[13px] text-[var(--color-text-secondary)]">
          {description}
        </p>

        <div className="mt-4 grid grid-cols-2 gap-2">
          <Link to={href} className="btn-primary h-8 rounded-lg px-2.5 text-[12.5px]">
            <Play className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            浏览演示
          </Link>
          <button
            type="button"
            disabled={isBusy}
            onClick={() => onClone(project)}
            title="免费复制到工作台继续改造，不消耗积分"
            className="btn-ghost h-8 rounded-lg border border-white/[0.12] px-2.5 text-[12.5px] text-[var(--color-text-primary)] hover:border-white/[0.22] hover:bg-white/[0.06]"
          >
            {isBusy ? (
              <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin" aria-hidden="true" />
            ) : (
              <CopyPlus className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            )}
            免费复制改造
          </button>
        </div>
      </div>
    </article>
  );
}
