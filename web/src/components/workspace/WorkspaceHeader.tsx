import { useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import {
  ArrowLeft,
  Check,
  ChevronDown,
  Code2,
  Copy,
  CopyPlus,
  Database,
  Download,
  ExternalLink,
  Eye,
  History,
  LayoutDashboard,
  LogOut,
  Monitor,
  MoreHorizontal,
  Pencil,
  Radio,
  RefreshCw,
  Rocket,
  ShieldCheck,
  Smartphone,
  UserRound,
  X,
} from "lucide-react";
import { useAuth, userInitial } from "../../contexts/AuthContext";
import { useToast } from "../Toast";
import type { ProjectSummary, VersionMeta } from "../../types";
import { AgentAvatarStack } from "../AgentAvatar";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "../ui/DropdownMenu";
import { Tooltip } from "../ui/Tooltip";

export type WorkspaceTabKey = "preview" | "code" | "data" | "versions" | "report";

interface WorkspaceHeaderProps {
  project: ProjectSummary;
  selectedVersion: VersionMeta | null;
  latestVersionN: number;
  versionsCount: number;
  activeTab: WorkspaceTabKey;
  onSelectTab: (tab: WorkspaceTabKey) => void;
  viewport: "desktop" | "mobile";
  onViewportChange: (v: "desktop" | "mobile") => void;
  onRefreshPreview: () => void;
  canRefreshPreview: boolean;
  onRename: (name: string) => Promise<void>;
  onOpenPublish: () => void;
  onCopyPublishUrl?: () => void;
  onCloneProject?: () => void;
  onExportCode?: () => void;
  canExportCode?: boolean;
  onSelectLatest: () => void;
  isRunning: boolean;
  followAgent: boolean;
  followShowingCanvas: boolean;
  onToggleFollow: () => void;
  activeAgent?: string | null;
}

export function WorkspaceHeader({
  project,
  selectedVersion,
  latestVersionN,
  versionsCount,
  activeTab,
  onSelectTab,
  viewport,
  onViewportChange,
  onRefreshPreview,
  canRefreshPreview,
  onRename,
  onOpenPublish,
  onCopyPublishUrl,
  onCloneProject,
  onExportCode,
  canExportCode = false,
  onSelectLatest,
  isRunning,
  followAgent,
  followShowingCanvas,
  onToggleFollow,
  activeAgent,
}: WorkspaceHeaderProps) {
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState(project.name);
  const [saving, setSaving] = useState(false);

  const isHistorical =
    selectedVersion !== null && latestVersionN > 0 && selectedVersion.n !== latestVersionN;
  const isPublished = Boolean(project.publish_slug);

  async function saveName() {
    const trimmed = draft.trim();
    if (!trimmed || trimmed === project.name) {
      setEditing(false);
      setDraft(project.name);
      return;
    }
    setSaving(true);
    try {
      await onRename(trimmed);
    } finally {
      setSaving(false);
      setEditing(false);
    }
  }

  const reportBadge =
    selectedVersion && !selectedVersion.unverified && selectedVersion.checks_total > 0
      ? `${selectedVersion.checks_passed}/${selectedVersion.checks_total}`
      : undefined;

  const tabs: Array<{
    key: WorkspaceTabKey;
    label: string;
    icon: typeof Eye;
    badge?: string | number;
  }> = [
    { key: "preview", label: "预览", icon: Eye },
    { key: "code", label: "代码", icon: Code2 },
    { key: "data", label: "数据", icon: Database },
    {
      key: "versions",
      label: "版本",
      icon: History,
      badge: versionsCount > 0 ? versionsCount : undefined,
    },
    {
      key: "report",
      label: "验收",
      icon: ShieldCheck,
      badge: reportBadge,
    },
  ];

  const tabButtons = (
    <nav
      className="flex min-w-0 items-center gap-0.5 overflow-x-auto rounded-full border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] p-0.5"
      aria-label="工作台面板切换"
    >
      {tabs.map((tab) => {
        const Icon = tab.icon;
        const active = !followShowingCanvas && activeTab === tab.key;
        return (
          <button
            key={tab.key}
            type="button"
            onClick={() => onSelectTab(tab.key)}
            aria-current={active ? "page" : undefined}
            className={`inline-flex shrink-0 items-center gap-1.5 rounded-full px-2.5 py-1 text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] ${
              active
                ? "bg-[var(--color-surface-3)] text-[var(--color-text-primary)]"
                : "text-[var(--color-text-secondary)] hover:bg-[var(--color-surface-2)] hover:text-[var(--color-text-primary)]"
            }`}
          >
            <Icon className="h-3.5 w-3.5" aria-hidden="true" />
            <span>{tab.label}</span>
            {tab.badge !== undefined && (
              <span
                className={`rounded-full px-1.5 py-0.2 font-mono text-[10px] tabular-nums ${
                  active
                    ? "bg-white/[0.10] text-[var(--color-text-primary)]"
                    : "bg-white/[0.06] text-[var(--color-text-secondary)]"
                }`}
              >
                {tab.badge}
              </span>
            )}
          </button>
        );
      })}
    </nav>
  );

  const followButton = (
    <Tooltip
      content={
        isRunning
          ? followAgent
            ? "正在随构建阶段自动切换：规划 → 编码 → 验收 → 预览（点击暂停）"
            : "已暂停跟随智能体，点击立即回到实时画面"
          : followAgent
            ? "构建时自动跟随智能体画面（已开启）"
            : "构建时自动跟随智能体画面（已关闭）"
      }
      side="bottom"
    >
      <button
        type="button"
        onClick={onToggleFollow}
        aria-pressed={followAgent}
        data-follow-toggle={followAgent ? "on" : "off"}
        className={`inline-flex h-7 shrink-0 items-center gap-1.5 rounded-full border px-2.5 text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] ${
          isRunning && followAgent
            ? "border-[var(--color-accent-border)] bg-[var(--color-accent-soft)] text-[var(--color-accent-text)]"
            : isRunning && !followAgent
              ? "border-[var(--color-accent-border)] bg-[var(--color-surface-2)] text-[var(--color-accent-text)] hover:bg-[var(--color-accent-soft)]"
              : followAgent
                ? "border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] text-[var(--color-text-primary)] hover:bg-[var(--color-surface-3)]"
                : "border-[var(--color-border-subtle)] bg-transparent text-[var(--color-text-secondary)] hover:bg-[var(--color-surface-2)] hover:text-[var(--color-text-primary)]"
        }`}
      >
        <Radio
          className={`h-3 w-3 shrink-0 ${
            isRunning && followAgent ? "animate-pulse text-[var(--color-accent-text)]" : ""
          }`}
          aria-hidden="true"
        />
        <span className="hidden xl:inline">
          {isRunning
            ? followAgent
              ? "正在跟随智能体"
              : "回到跟随"
            : followAgent
              ? "跟随智能体"
              : "跟随已关"}
        </span>
        <span className="xl:hidden">
          {isRunning && !followAgent ? "回到跟随" : "跟随"}
        </span>
      </button>
    </Tooltip>
  );

  return (
    <header className="shrink-0 border-b border-[var(--color-border-subtle)] bg-[var(--color-surface-0)]">
      {/* Row 1: Primary bar (always single row; full desktop layout on md+) */}
      <div className="flex h-11 items-center justify-between gap-2 px-2.5 sm:px-3">
        {/* Left: Back + Editable Project Name + Radix Project Menu */}
        <div className="flex min-w-0 flex-1 items-center gap-1.5 md:flex-initial">
          <Tooltip content="返回首页" side="bottom">
            <Link
              to="/"
              className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-[var(--color-text-secondary)] transition-colors hover:bg-[var(--color-surface-3)] hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
              aria-label="返回首页"
            >
              <ArrowLeft className="h-4 w-4" aria-hidden="true" />
            </Link>
          </Tooltip>

          {editing ? (
            <div className="flex min-w-0 items-center gap-1">
              <input
                type="text"
                name="projectName"
                aria-label="项目名称"
                autoComplete="off"
                value={draft}
                autoFocus
                disabled={saving}
                onChange={(e) => setDraft(e.target.value)}
                onBlur={() => void saveName()}
                onKeyDown={(e) => {
                  if (e.key === "Enter") void saveName();
                  if (e.key === "Escape") {
                    setEditing(false);
                    setDraft(project.name);
                  }
                }}
                className="h-7 w-36 rounded-md border border-[var(--color-border-focus)] bg-[var(--color-surface-2)] px-2 text-xs font-medium text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]/60 sm:w-48"
              />
              <button
                type="button"
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => void saveName()}
                className="rounded p-1 text-emerald-400 transition-colors hover:bg-[var(--color-surface-3)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
                aria-label="保存名称"
              >
                <Check className="h-3.5 w-3.5" aria-hidden="true" />
              </button>
              <button
                type="button"
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => {
                  setEditing(false);
                  setDraft(project.name);
                }}
                className="rounded p-1 text-[var(--color-text-secondary)] transition-colors hover:bg-[var(--color-surface-3)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
                aria-label="取消重命名"
              >
                <X className="h-3.5 w-3.5" aria-hidden="true" />
              </button>
            </div>
          ) : (
            <div className="flex min-w-0 items-center gap-0.5">
              <button
                type="button"
                onClick={() => {
                  setDraft(project.name);
                  setEditing(true);
                }}
                className="group flex min-w-0 items-center gap-1.5 rounded-md px-1.5 py-1 text-left transition-colors hover:bg-[var(--color-surface-2)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
                title="点击重命名"
              >
                <span className="max-w-[165px] truncate text-[13px] font-medium text-[var(--color-text-primary)] sm:max-w-[240px] md:max-w-[175px]">
                  {project.name}
                </span>
                <Pencil
                  className="hidden h-3 w-3 shrink-0 text-[var(--color-text-muted)] opacity-0 transition-opacity group-hover:opacity-100 sm:inline"
                  aria-hidden="true"
                />
              </button>

              {project.engine === "react" && (
                <span
                  translate="no"
                  title="React 多文件项目 (TSX + Tailwind v4)"
                  className="hidden shrink-0 items-center rounded-full border border-sky-500/25 bg-sky-500/10 px-1.5 py-0.5 font-mono text-[10px] font-medium text-sky-300 sm:inline-flex"
                >
                  React
                </span>
              )}

              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <button
                    type="button"
                    aria-label="项目菜单"
                    className="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md text-[var(--color-text-muted)] transition-colors hover:bg-[var(--color-surface-3)] hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)]"
                  >
                    <MoreHorizontal className="h-3.5 w-3.5" aria-hidden="true" />
                  </button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="start">
                  <DropdownMenuLabel>项目操作</DropdownMenuLabel>
                  <DropdownMenuItem
                    onSelect={() => {
                      setDraft(project.name);
                      setEditing(true);
                    }}
                  >
                    <Pencil className="h-3.5 w-3.5 text-[var(--color-text-secondary)]" aria-hidden="true" />
                    重命名项目
                  </DropdownMenuItem>
                  {canExportCode && onExportCode && (
                    <DropdownMenuItem onSelect={onExportCode}>
                      <Download className="h-3.5 w-3.5 text-[var(--color-text-secondary)]" aria-hidden="true" />
                      导出当前 HTML
                    </DropdownMenuItem>
                  )}
                  {versionsCount > 0 && onCloneProject && (
                    <DropdownMenuItem onSelect={onCloneProject}>
                      <CopyPlus className="h-3.5 w-3.5 text-[var(--color-text-secondary)]" aria-hidden="true" />
                      复制为新项目
                    </DropdownMenuItem>
                  )}
                  <DropdownMenuSeparator />
                  <DropdownMenuItem onSelect={() => onSelectTab("versions")}>
                    <History className="h-3.5 w-3.5 text-[var(--color-text-secondary)]" aria-hidden="true" />
                    查看版本历史
                  </DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>
            </div>
          )}

          {isHistorical && (
            <button
              type="button"
              onClick={onSelectLatest}
              className="hidden items-center gap-1 rounded-full border border-amber-500/30 bg-amber-500/10 px-2 py-0.5 text-[11px] font-medium tabular-nums text-amber-300 transition-colors hover:bg-amber-500/20 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-amber-400 xl:inline-flex"
              title={`当前正在查看历史版本 v${selectedVersion.n}，点击回到最新 v${latestVersionN}`}
            >
              v{selectedVersion.n} · 回到 v{latestVersionN}
            </button>
          )}
        </div>

        {/* Center (Desktop md+): Atoms Capsule Tab Switcher */}
        <div className="hidden min-w-0 md:flex">{tabButtons}</div>

        {/* Right: Follow Agent (md+) + Viewport Controls + 4 Agent Avatars + Account + Publish */}
        <div className="flex shrink-0 items-center gap-1.5 sm:gap-2">
          <div className="hidden md:flex">{followButton}</div>

          {!followShowingCanvas && activeTab === "preview" && (
            <div className="hidden items-center gap-0.5 rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] p-0.5 md:flex">
              <Tooltip content="桌面视口" side="bottom">
                <button
                  type="button"
                  onClick={() => onViewportChange("desktop")}
                  aria-pressed={viewport === "desktop"}
                  className={`rounded-md p-1 transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] ${
                    viewport === "desktop"
                      ? "bg-[var(--color-surface-3)] text-[var(--color-text-primary)]"
                      : "text-[var(--color-text-secondary)] hover:text-[var(--color-text-primary)]"
                  }`}
                  aria-label="桌面视口"
                >
                  <Monitor className="h-3.5 w-3.5" aria-hidden="true" />
                </button>
              </Tooltip>
              <Tooltip content="手机视口 (390px)" side="bottom">
                <button
                  type="button"
                  onClick={() => onViewportChange("mobile")}
                  aria-pressed={viewport === "mobile"}
                  className={`rounded-md p-1 transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] ${
                    viewport === "mobile"
                      ? "bg-[var(--color-surface-3)] text-[var(--color-text-primary)]"
                      : "text-[var(--color-text-secondary)] hover:text-[var(--color-text-primary)]"
                  }`}
                  aria-label="手机视口"
                >
                  <Smartphone className="h-3.5 w-3.5" aria-hidden="true" />
                </button>
              </Tooltip>
              <span className="mx-0.5 h-3.5 w-px bg-[var(--color-border-subtle)]" aria-hidden="true" />
              <Tooltip content="刷新预览" side="bottom">
                <button
                  type="button"
                  disabled={!canRefreshPreview}
                  onClick={onRefreshPreview}
                  className="rounded-md p-1 text-[var(--color-text-secondary)] transition-colors hover:bg-[var(--color-surface-3)] hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--color-accent)] disabled:opacity-35"
                  aria-label="刷新预览"
                >
                  <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
                </button>
              </Tooltip>
            </div>
          )}

          <AgentAvatarStack activeAgent={activeAgent} />

          <AccountControl />

          {/* Publish Primary Button + Radix Auxiliary Menu when published */}
          <div className="inline-flex items-center">
            <button
              type="button"
              onClick={onOpenPublish}
              className={`btn-primary h-7 px-2.5 text-xs sm:px-3 ${
                isPublished ? "rounded-l-lg" : "rounded-lg"
              }`}
            >
              <Rocket className="h-3.5 w-3.5" aria-hidden="true" />
              <span>{isPublished ? "已发布" : "发布"}</span>
            </button>

            {isPublished && (
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <button
                    type="button"
                    aria-label="发布更多选项"
                    className="btn-primary h-7 rounded-r-lg border-l border-black/15 px-1.5"
                  >
                    <ChevronDown className="h-3.5 w-3.5" aria-hidden="true" />
                  </button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end">
                  <DropdownMenuLabel>线上版本 v{project.published_version_n}</DropdownMenuLabel>
                  <DropdownMenuItem asChild>
                    <a
                      href={`/app/${project.publish_slug}`}
                      target="_blank"
                      rel="noreferrer"
                      className="flex w-full items-center gap-2"
                    >
                      <ExternalLink className="h-3.5 w-3.5 text-emerald-400" aria-hidden="true" />
                      在新窗口打开线上版
                    </a>
                  </DropdownMenuItem>
                  {onCopyPublishUrl && (
                    <DropdownMenuItem onSelect={onCopyPublishUrl}>
                      <Copy className="h-3.5 w-3.5 text-[var(--color-text-secondary)]" aria-hidden="true" />
                      复制公开链接
                    </DropdownMenuItem>
                  )}
                  <DropdownMenuSeparator />
                  <DropdownMenuItem onSelect={onOpenPublish}>
                    <Rocket className="h-3.5 w-3.5 text-[var(--color-text-secondary)]" aria-hidden="true" />
                    管理发布设置…
                  </DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>
            )}
          </div>
        </div>
      </div>

      {/* Row 2 (Mobile < md): Full-width scrollable view switcher + Follow toggle */}
      <div className="flex items-center justify-between gap-2 border-t border-[var(--color-border-subtle)]/70 px-2.5 py-1.5 md:hidden">
        {tabButtons}
        {followButton}
      </div>
    </header>
  );
}

/**
 * Unambiguous identity in the workspace: a guest-trial pill that opens the AuthModal (claiming
 * this browser's guest projects, including the current one), or the signed-in user's chip.
 */
function AccountControl() {
  const navigate = useNavigate();
  const { notify } = useToast();
  const { user, loading, openAuthModal, logout } = useAuth();

  if (loading) return null;

  if (!user) {
    return (
      <Tooltip content="游客项目只保存在本机，登录或注册后自动导入你的账号" side="bottom">
        <button
          type="button"
          onClick={() =>
            openAuthModal({
              mode: "register",
              defaultClaimGuest: true,
              contextLabel: "登录后当前项目会自动保存到你的账号",
            })
          }
          className="inline-flex h-7 shrink-0 items-center gap-1.5 rounded-full border border-[var(--color-border-strong)] px-2.5 text-xs text-[var(--color-text-secondary)] transition-colors hover:border-[var(--color-border-focus)] hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white/40"
        >
          <UserRound className="h-3.5 w-3.5" aria-hidden="true" />
          <span>游客试用</span>
          <span className="hidden text-[var(--color-text-primary)] lg:inline">· 登录保存</span>
        </button>
      </Tooltip>
    );
  }

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          aria-label={`账号：${user.name || user.email}`}
          className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-[var(--color-surface-3)] text-xs font-medium text-[var(--color-text-primary)] ring-1 ring-white/10 transition-colors hover:ring-white/25 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white/50"
        >
          {userInitial(user)}
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        <DropdownMenuLabel>
          <span className="block max-w-[200px] truncate">{user.name || user.email}</span>
          <span className="block max-w-[200px] truncate font-normal text-[var(--color-text-muted)]">
            {user.email}
          </span>
        </DropdownMenuLabel>
        <DropdownMenuSeparator />
        <DropdownMenuItem onSelect={() => navigate("/")}>
          <LayoutDashboard className="h-3.5 w-3.5 text-[var(--color-text-secondary)]" aria-hidden="true" />
          返回工作台
        </DropdownMenuItem>
        <DropdownMenuItem
          onSelect={() => {
            void logout()
              .then(() => navigate("/"))
              .catch((err: unknown) =>
                notify(err instanceof Error ? err.message : "退出登录失败", "error")
              );
          }}
        >
          <LogOut className="h-3.5 w-3.5 text-[var(--color-text-secondary)]" aria-hidden="true" />
          退出登录
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
