import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import {
  AlertCircle,
  ArrowRight,
  Check,
  Compass,
  CopyPlus,
  ExternalLink,
  FolderKanban,
  Globe,
  Home,
  Loader2,
  LogOut,
  Menu,
  MoreHorizontal,
  PanelLeftClose,
  PanelLeftOpen,
  Pencil,
  RefreshCw,
  Search,
  Shield,
  Sparkles,
  Trash2,
  X,
} from "lucide-react";
import { api } from "../api/client";
import { BrandMark } from "../components/home/BrandMark";
import { HomeComposer } from "../components/home/HomeComposer";
import { ShowcaseCard } from "../components/home/ShowcaseCard";
import { PublishedBadge, VerificationBadge } from "../components/StatusBadge";
import { useToast } from "../components/Toast";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "../components/ui/DropdownMenu";
import { Tooltip } from "../components/ui/Tooltip";
import { useAuth, userInitial } from "../contexts/AuthContext";
import { useGatedActions } from "../hooks/useGatedActions";
import type { AuthUser, HealthResponse, ProjectSummary } from "../types";
import { formatRelativeTime } from "../utils/format";

export type DashboardTab = "home" | "explore" | "projects";

const MAX_RECENT_PROJECTS = 6;
const DASHBOARD_SHOWCASE_PREVIEW = 6;
const SIDEBAR_STORAGE_KEY = "appkitchen_sidebar_collapsed";


/** Break only after the comma so short words like「几分钟」never split on narrow screens. */
function NoSplitPhrase({ parts }: { parts: readonly string[] }) {
  return (
    <>
      {parts.map((part, i) => (
        <span key={i} className="whitespace-nowrap">
          {part}
        </span>
      ))}
    </>
  );
}

const HERO_TITLE_PARTS = ["输入想法，", "几分钟产出可用产品"] as const;
const HERO_SUBTITLE_PARTS = ["写下需求，", "自动设计、开发并上线可直接使用的真实应用。"] as const;

/**
 * Disambiguate recent project names when multiple items share the same title
 * using a right-aligned relative timestamp (and `#1` / `#2` suffix if two duplicates
 * share the exact same relative-time bucket, e.g. both "刚刚").
 */
export function buildDisambiguatedLabels(
  items: ProjectSummary[]
): Map<string, { title: string; disambiguator: string | null }> {
  const nameCounts = new Map<string, number>();
  for (const item of items) {
    const key = item.name.trim();
    nameCounts.set(key, (nameCounts.get(key) ?? 0) + 1);
  }

  const bucketCounts = new Map<string, number>();
  const rawRelById = new Map<string, string>();
  for (const item of items) {
    const key = item.name.trim();
    if ((nameCounts.get(key) ?? 0) <= 1) continue;
    const rel = formatRelativeTime(item.updated_at || item.created_at);
    rawRelById.set(item.id, rel);
    const bucketKey = `${key}\u0000${rel}`;
    bucketCounts.set(bucketKey, (bucketCounts.get(bucketKey) ?? 0) + 1);
  }

  const bucketSeen = new Map<string, number>();
  const result = new Map<string, { title: string; disambiguator: string | null }>();
  for (const item of items) {
    const key = item.name.trim();
    const isDuplicate = (nameCounts.get(key) ?? 0) > 1;
    if (!isDuplicate) {
      result.set(item.id, { title: item.name, disambiguator: null });
      continue;
    }
    const rel = rawRelById.get(item.id) ?? "";
    const bucketKey = `${key}\u0000${rel}`;
    const inSameBucket = (bucketCounts.get(bucketKey) ?? 0) > 1;
    if (inSameBucket) {
      const idx = (bucketSeen.get(bucketKey) ?? 0) + 1;
      bucketSeen.set(bucketKey, idx);
      result.set(item.id, {
        title: item.name,
        disambiguator: rel ? `${rel} #${idx}` : `#${idx}`,
      });
    } else {
      result.set(item.id, {
        title: item.name,
        disambiguator: rel || null,
      });
    }
  }
  return result;
}

/** Which home surface to render: strictly driven by real auth state, never by project count. */
export function resolveHomeView(
  user: AuthUser | null,
  forceLanding: boolean
): "landing" | "dashboard" {
  return user !== null && !forceLanding ? "dashboard" : "landing";
}

export function parseDashboardTab(raw: string | null): DashboardTab {
  return raw === "explore" || raw === "projects" ? raw : "home";
}

export function isAdminUser(user: AuthUser | null | undefined): boolean {
  return user?.role === "admin";
}

function readSidebarCollapsed(): boolean {
  try {
    const stored = localStorage.getItem(SIDEBAR_STORAGE_KEY);
    if (stored === "1") return true;
    if (stored === "0") return false;
  } catch {
    // Storage unavailable; fall through to viewport default.
  }
  if (typeof window !== "undefined" && typeof window.matchMedia === "function") {
    return window.matchMedia("(max-width: 767px)").matches;
  }
  return false;
}

function useHomeSupplementalData() {
  const [publishedProjects, setPublishedProjects] = useState<ProjectSummary[]>([]);
  const [health, setHealth] = useState<HealthResponse | null>(null);

  useEffect(() => {
    let active = true;
    api
      .listPublishedProjects()
      .then((res) => {
        if (active) setPublishedProjects(res.projects ?? []);
      })
      .catch(() => {
        // Showcase is supplemental; never block the page.
      });
    api
      .health()
      .then((res) => {
        if (active) setHealth(res);
      })
      .catch(() => {
        // Health probe is supplemental.
      });
    return () => {
      active = false;
    };
  }, []);

  return { publishedProjects, setPublishedProjects, health };
}

export function HomePage({ forceLanding = false }: { forceLanding?: boolean }) {
  const { user, loading } = useAuth();
  const [searchParams] = useSearchParams();
  const engine =
    searchParams.get("engine")?.trim().toLowerCase() === "vanilla" ? "vanilla" : undefined;
  const gated = useGatedActions({ engine });
  const supplemental = useHomeSupplementalData();
  const [prompt, setPrompt] = useState("");

  useEffect(() => {
    document.title = "AppKitchen";
  }, []);

  if (loading) {
    return (
      <div
        aria-busy="true"
        aria-label="正在加载"
        className="flex min-h-screen w-full flex-col items-center justify-center bg-[var(--color-surface-0)]"
      >
        <BrandMark />
        <Loader2
          className="mt-5 h-4 w-4 animate-spin text-[var(--color-text-muted)]"
          aria-hidden="true"
        />
      </div>
    );
  }

  const shared = {
    prompt,
    setPrompt,
    gated,
    publishedProjects: supplemental.publishedProjects,
    health: supplemental.health,
  };

  if (resolveHomeView(user, forceLanding) === "dashboard" && user) {
    return (
      <Dashboard
        key={user.id}
        {...shared}
        user={user}
        setPublishedProjects={supplemental.setPublishedProjects}
      />
    );
  }
  return <PublicLanding {...shared} />;
}

interface SharedHomeProps {
  prompt: string;
  setPrompt: (v: string) => void;
  gated: ReturnType<typeof useGatedActions>;
  publishedProjects: ProjectSummary[];
  health: HealthResponse | null;
}

function SectionHeading({ title, aside }: { title: string; aside?: React.ReactNode }) {
  return (
    <div className="mb-5 flex items-baseline justify-between gap-4">
      <h2 className="text-[18px] leading-[1.25] font-medium tracking-normal text-[var(--color-text-primary)]">
        {title}
      </h2>
      {aside && <div className="text-[13px] text-[var(--color-text-muted)]">{aside}</div>}
    </div>
  );
}

function ShowcaseGrid({
  projects,
  gated,
}: {
  projects: ProjectSummary[];
  gated: ReturnType<typeof useGatedActions>;
}) {
  return (
    <div className="grid grid-cols-1 gap-5 sm:grid-cols-2 lg:grid-cols-3">
      {projects.map((project) => (
        <ShowcaseCard
          key={`pub-${project.id}`}
          project={project}
          isBusy={gated.cloningId === project.id}
          onClone={(p) => gated.cloneProject(p)}
        />
      ))}
    </div>
  );
}

/* ============================================================================
 * Logged-out public landing (also reachable at /landing by logged-in users)
 * ========================================================================== */

function PublicLanding({ prompt, setPrompt, gated, publishedProjects, health }: SharedHomeProps) {
  const navigate = useNavigate();
  const { user, guestProjectCount, quota, siteInfo, openAuthModal } = useAuth();
  const [lastGuestProject, setLastGuestProject] = useState<ProjectSummary | null>(null);
  const registrationClosed = siteInfo?.registration_mode === "closed";

  useEffect(() => {
    if (user || guestProjectCount <= 0) {
      setLastGuestProject(null);
      return;
    }
    let active = true;
    api
      .listProjects()
      .then((res) => {
        if (active) setLastGuestProject(res.projects?.[0] ?? null);
      })
      .catch(() => {
        // Hint is optional.
      });
    return () => {
      active = false;
    };
  }, [user, guestProjectCount]);

  const scrollTo = (id: string) => {
    document.getElementById(id)?.scrollIntoView({ behavior: "smooth", block: "start" });
  };

  return (
    <div className="min-h-screen w-full overflow-x-hidden bg-[var(--color-surface-0)] text-[var(--color-text-primary)]">
      <header className="sticky top-0 z-30 border-b border-[var(--color-border-subtle)] bg-[var(--color-surface-0)]/90 backdrop-blur-md">
        <div className="mx-auto flex h-14 w-full max-w-6xl items-center justify-between gap-4 px-6">
          <div className="flex items-center gap-8">
            <button
              type="button"
              onClick={() => window.scrollTo({ top: 0, behavior: "smooth" })}
              className="rounded-lg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white/40"
              aria-label="回到顶部"
            >
              <BrandMark />
            </button>
            <nav className="hidden items-center gap-1 sm:flex" aria-label="页面导航">
              {publishedProjects.length > 0 && (
                <button
                  type="button"
                  onClick={() => scrollTo("showcase")}
                  className="btn-ghost h-8 rounded-md px-2.5 text-[13px] font-normal"
                >
                  精选作品
                </button>
              )}
            </nav>
          </div>

          <div className="flex items-center gap-2">
            {user ? (
              <button
                type="button"
                onClick={() => navigate("/")}
                className="btn-primary h-8 rounded-lg px-3.5 text-[13px]"
              >
                返回工作台
                <ArrowRight className="h-3.5 w-3.5" aria-hidden="true" />
              </button>
            ) : (
              <>
                <button
                  type="button"
                  onClick={() => openAuthModal({ mode: "login" })}
                  className={
                    registrationClosed
                      ? "btn-primary h-8 rounded-lg px-3.5 text-[13px]"
                      : "btn-ghost h-8 rounded-lg px-3 text-[13px]"
                  }
                >
                  登录
                </button>
                {!registrationClosed && (
                  <button
                    type="button"
                    onClick={() => openAuthModal({ mode: "register" })}
                    className="btn-primary h-8 rounded-lg px-3.5 text-[13px]"
                  >
                    免费注册
                  </button>
                )}
              </>
            )}
          </div>
        </div>
      </header>

      <main className="mx-auto w-full max-w-6xl px-6 pb-20">
        <section className="mx-auto flex min-h-[56vh] w-full max-w-[680px] flex-col items-center justify-center py-16 sm:py-20">
          <h1 className="text-center text-[30px] leading-[1.25] font-medium tracking-normal text-balance text-[var(--color-text-primary)] sm:text-[40px]">
            <NoSplitPhrase parts={HERO_TITLE_PARTS} />
          </h1>
          <p className="mt-4 max-w-[540px] text-center text-[15px] leading-relaxed text-[var(--color-text-secondary)] [text-wrap:balance]">
            <NoSplitPhrase parts={HERO_SUBTITLE_PARTS} />
          </p>
          <div className="mt-9 w-full">
            <HomeComposer
              prompt={prompt}
              onPromptChange={setPrompt}
              onSubmit={() => gated.launchPrompt(prompt)}
              creating={gated.creating}
              health={health}
              quota={quota}
              user={user}
              siteInfo={siteInfo}
              onOpenAuth={() =>
                openAuthModal({
                  mode: registrationClosed ? "login" : "register",
                  contextLabel: `登录后每日可获 ${siteInfo?.daily_credit_quota ?? 100} 积分，项目永久保存`,
                })
              }
            />
          </div>

          {!user && guestProjectCount > 0 && (
            <div className="mt-6 flex w-full flex-wrap items-center justify-center gap-x-3 gap-y-2 text-[13px] text-[var(--color-text-secondary)]">
              <span>本机有 {guestProjectCount} 个游客试用项目</span>
              {lastGuestProject && (
                <Link
                  to={`/p/${lastGuestProject.id}`}
                  className="inline-flex max-w-[260px] items-center gap-1 text-[var(--color-text-primary)] underline-offset-4 hover:underline"
                >
                  <span className="truncate">继续「{lastGuestProject.name}」</span>
                  <ArrowRight className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                </Link>
              )}
              <button
                type="button"
                onClick={() =>
                  openAuthModal({
                    mode: registrationClosed ? "login" : "register",
                    contextLabel: `${registrationClosed ? "登录" : "注册"}后自动导入这 ${guestProjectCount} 个项目，换设备也能继续`,
                  })
                }
                className="btn-secondary h-7 rounded-md px-2.5 text-[12px]"
              >
                {registrationClosed ? "登录并保存" : "注册并保存"}
              </button>
            </div>
          )}
        </section>

        {publishedProjects.length > 0 && (
          <section id="showcase" className="mt-12 scroll-mt-20">
            <SectionHeading title="精选作品" aside="点击在线体验，或复制一份改成你的" />
            <ShowcaseGrid projects={publishedProjects} gated={gated} />
          </section>
        )}

      </main>

      <footer className="border-t border-[var(--color-border-subtle)]">
        <div className="mx-auto flex h-14 w-full max-w-6xl items-center justify-between px-6 text-[12px] text-[var(--color-text-muted)]">
          <span translate="no">AppKitchen</span>
          <span>写下想法，得到能用的应用</span>
        </div>
      </footer>
    </div>
  );
}

/* ============================================================================
 * Logged-in dashboard layout
 * ========================================================================== */

interface DashboardProps extends SharedHomeProps {
  user: AuthUser;
  setPublishedProjects: React.Dispatch<React.SetStateAction<ProjectSummary[]>>;
}

function Dashboard({
  user,
  prompt,
  setPrompt,
  gated,
  publishedProjects,
  setPublishedProjects,
  health,
}: DashboardProps) {
  const navigate = useNavigate();
  const { notify } = useToast();
  const { guestProjectCount, quota, siteInfo, logout, claimGuest, refreshAuth } = useAuth();

  const [searchParams, setSearchParams] = useSearchParams();
  const activeTab = parseDashboardTab(searchParams.get("tab"));
  const setActiveTab = useCallback(
    (tab: DashboardTab) => {
      setSearchParams(
        (prev) => {
          const next = new URLSearchParams(prev);
          if (tab === "home") next.delete("tab");
          else next.set("tab", tab);
          return next;
        },
        { replace: false }
      );
    },
    [setSearchParams]
  );
  const [collapsed, setCollapsed] = useState(readSidebarCollapsed);
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [projects, setProjects] = useState<ProjectSummary[]>([]);
  const [loadingProjects, setLoadingProjects] = useState(true);
  const [projectsError, setProjectsError] = useState<string | null>(null);
  const [search, setSearch] = useState("");
  const [claimDismissed, setClaimDismissed] = useState(false);
  const [claiming, setClaiming] = useState(false);
  const [loggingOut, setLoggingOut] = useState(false);

  const [renamingId, setRenamingId] = useState<string | null>(null);
  const [renameDraft, setRenameDraft] = useState("");
  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null);
  const [busyProjectId, setBusyProjectId] = useState<string | null>(null);

  // Monotonic guard: a slow response from an older request (or a previous account) never wins.
  const requestSeqRef = useRef(0);
  const loadProjects = useCallback(async () => {
    const seq = ++requestSeqRef.current;
    setLoadingProjects(true);
    setProjectsError(null);
    try {
      const res = await api.listProjects();
      if (seq !== requestSeqRef.current) return;
      setProjects(res.projects ?? []);
    } catch (err) {
      if (seq !== requestSeqRef.current) return;
      setProjectsError(err instanceof Error ? err.message : "加载项目失败");
    } finally {
      if (seq === requestSeqRef.current) setLoadingProjects(false);
    }
  }, []);

  useEffect(() => {
    // Re-verify the session on every dashboard visit: if the cookie expired, the owner list
    // would silently come back as the (empty) guest list. A null /me drops back to the landing.
    void refreshAuth();
  }, [refreshAuth]);

  useEffect(() => {
    // Identity changed: never show the previous account's projects while the new list loads.
    setProjects([]);
    void loadProjects();
    return () => {
      requestSeqRef.current += 1;
    };
  }, [loadProjects, user.id]);

  useEffect(() => {
    if (!drawerOpen) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setDrawerOpen(false);
    };
    const mq = window.matchMedia?.("(min-width: 768px)");
    const onWide = (e: MediaQueryListEvent) => {
      if (e.matches) setDrawerOpen(false);
    };
    window.addEventListener("keydown", onKey);
    mq?.addEventListener("change", onWide);
    return () => {
      window.removeEventListener("keydown", onKey);
      mq?.removeEventListener("change", onWide);
    };
  }, [drawerOpen]);

  function toggleSidebar() {
    setCollapsed((prev) => {
      const next = !prev;
      try {
        localStorage.setItem(SIDEBAR_STORAGE_KEY, next ? "1" : "0");
      } catch {
        // Non-critical preference.
      }
      return next;
    });
  }

  async function handleClaim() {
    setClaiming(true);
    try {
      const n = await claimGuest();
      notify(n > 0 ? `已导入 ${n} 个项目到你的账号` : "没有需要导入的项目", "success");
      await loadProjects();
    } catch (err) {
      notify(err instanceof Error ? err.message : "导入失败", "error");
    } finally {
      setClaiming(false);
    }
  }

  async function handleLogout() {
    setLoggingOut(true);
    setDrawerOpen(false);
    requestSeqRef.current += 1;
    setProjects([]);
    try {
      await logout();
      navigate("/", { replace: true });
    } catch (err) {
      notify(err instanceof Error ? err.message : "退出登录失败", "error");
      setLoggingOut(false);
    }
  }

  async function handleSaveRename(id: string) {
    const nextName = renameDraft.trim();
    if (!nextName) {
      setRenamingId(null);
      return;
    }
    setBusyProjectId(id);
    try {
      const { project } = await api.renameProject(id, nextName);
      setProjects((prev) => prev.map((p) => (p.id === id ? project : p)));
      setPublishedProjects((prev) => prev.map((p) => (p.id === id ? project : p)));
      notify("已重命名", "success");
    } catch (err) {
      notify(err instanceof Error ? err.message : "重命名失败", "error");
    } finally {
      setBusyProjectId(null);
      setRenamingId(null);
    }
  }

  async function handleDelete(id: string) {
    setBusyProjectId(id);
    try {
      await api.deleteProject(id);
      setProjects((prev) => prev.filter((p) => p.id !== id));
      setPublishedProjects((prev) => prev.filter((p) => p.id !== id));
      notify("项目已删除", "info");
    } catch (err) {
      notify(err instanceof Error ? err.message : "删除失败", "error");
    } finally {
      setBusyProjectId(null);
      setConfirmDeleteId(null);
    }
  }

  const recentProjects = useMemo(() => projects.slice(0, MAX_RECENT_PROJECTS), [projects]);
  const disambiguatedRecent = useMemo(
    () => buildDisambiguatedLabels(recentProjects),
    [recentProjects]
  );
  const filteredProjects = useMemo(() => {
    const q = search.trim().toLowerCase();
    return q ? projects.filter((p) => p.name.toLowerCase().includes(q)) : projects;
  }, [projects, search]);

  const displayName = user.name?.trim() || user.email.split("@")[0];
  const showClaimBar = guestProjectCount > 0 && !claimDismissed;

  const navItems: Array<{ key: DashboardTab; label: string; icon: typeof Home; count?: number }> = [
    { key: "home", label: "首页", icon: Home },
    { key: "explore", label: "探索作品", icon: Compass },
    { key: "projects", label: "我的项目", icon: FolderKanban, count: projects.length },
  ];

  function selectTab(tab: DashboardTab) {
    setActiveTab(tab);
    setDrawerOpen(false);
  }

  function openProject(id: string) {
    setDrawerOpen(false);
    navigate(`/p/${id}`);
  }

  /** Sidebar body shared by the desktop rail (232/56px) and the mobile overlay drawer. */
  function renderSidebar(isCollapsed: boolean, inDrawer: boolean) {
    const iconOnly = isCollapsed && !inDrawer;
    const footerBtn = `btn-ghost rounded-lg text-[13px] font-normal ${
      iconOnly ? "h-9 w-9" : "h-9 w-full justify-start gap-2.5 px-2.5"
    }`;
    return (
      <>
        {/* Top row: brand + collapse/expand toggle (always at the top) */}
        <div
          className={`flex shrink-0 ${
            iconOnly
              ? "flex-col items-center gap-2 px-2 pt-3"
              : "h-14 items-center justify-between pr-2.5 pl-4"
          }`}
        >
          <Tooltip content="回到首页" side="right" disabled={!iconOnly}>
            <button
              type="button"
              onClick={() => selectTab("home")}
              title="回到首页"
              className="rounded-lg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white/40"
              aria-label="回到首页"
            >
              <BrandMark compact={iconOnly} />
            </button>
          </Tooltip>
          {inDrawer ? (
            <button
              type="button"
              onClick={() => setDrawerOpen(false)}
              aria-label="关闭导航"
              title="关闭导航"
              className="btn-ghost h-8 w-8 rounded-md"
            >
              <X className="h-4 w-4" aria-hidden="true" />
            </button>
          ) : (
            <Tooltip content={isCollapsed ? "展开侧边栏" : "收起侧边栏"} side="right">
              <button
                type="button"
                onClick={toggleSidebar}
                aria-label={isCollapsed ? "展开侧边栏" : "收起侧边栏"}
                title={isCollapsed ? "展开侧边栏" : "收起侧边栏"}
                aria-expanded={!isCollapsed}
                className="btn-ghost h-8 w-8 rounded-md"
              >
                {isCollapsed ? (
                  <PanelLeftOpen className="h-4 w-4" aria-hidden="true" />
                ) : (
                  <PanelLeftClose className="h-4 w-4" aria-hidden="true" />
                )}
              </button>
            </Tooltip>
          )}
        </div>

        {/* Account workspace card */}
        <div className={iconOnly ? "mt-3 flex justify-center px-2" : "px-2.5"}>
          {iconOnly ? (
            <Tooltip content={`${displayName} 的空间 · ${user.email}`} side="right">
              <span
                title={`${displayName} 的空间 · ${user.email}`}
                className="flex h-8 w-8 items-center justify-center rounded-full bg-[var(--color-surface-3)] text-[13px] font-medium text-[var(--color-text-primary)] ring-1 ring-white/10"
                aria-label={`${displayName} 的空间`}
              >
                {userInitial(user)}
              </span>
            </Tooltip>
          ) : (
            <div className="flex items-center gap-2.5 rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] px-2.5 py-2">
              <span
                className="flex h-8 w-8 shrink-0 items-center justify-center rounded-full bg-[var(--color-surface-3)] text-[13px] font-medium text-[var(--color-text-primary)] ring-1 ring-white/10"
                aria-hidden="true"
              >
                {userInitial(user)}
              </span>
              <div className="min-w-0">
                <p className="truncate text-[13px] font-medium text-[var(--color-text-primary)]">
                  {displayName} 的空间
                </p>
                <p className="truncate text-[12px] text-[var(--color-text-muted)]" title={user.email}>
                  {user.email}
                </p>
              </div>
            </div>
          )}
        </div>

        <nav
          className={`mt-3 space-y-0.5 ${iconOnly ? "flex flex-col items-center px-2" : "px-2.5"}`}
          aria-label="主导航"
        >
          {navItems.map((item) => {
            const Icon = item.icon;
            const active = activeTab === item.key;
            const label = item.count !== undefined ? `${item.label} (${item.count})` : item.label;
            return (
              <Tooltip key={item.key} content={label} side="right" disabled={!iconOnly}>
                <button
                  type="button"
                  onClick={() => selectTab(item.key)}
                  aria-current={active ? "page" : undefined}
                  aria-label={label}
                  title={iconOnly ? label : undefined}
                  className={`flex items-center rounded-lg text-[13px] transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white/40 ${
                    iconOnly ? "h-9 w-9 justify-center" : "h-9 w-full gap-2.5 px-2.5"
                  } ${
                    active
                      ? "bg-[var(--color-surface-3)] text-[var(--color-text-primary)]"
                      : "text-[var(--color-text-secondary)] hover:bg-white/[0.05] hover:text-[var(--color-text-primary)]"
                  }`}
                >
                  <Icon className="h-4 w-4 shrink-0" aria-hidden="true" />
                  {!iconOnly && (
                    <>
                      <span className="flex-1 text-left">{item.label}</span>
                      {item.count !== undefined && (
                        <span className="font-mono text-[11px] tabular-nums text-[var(--color-text-muted)]">
                          {item.count}
                        </span>
                      )}
                    </>
                  )}
                </button>
              </Tooltip>
            );
          })}
        </nav>

        {/* Recent projects */}
        {iconOnly ? (
          <div className="flex-1" />
        ) : (
          <div className="mt-5 flex min-h-0 flex-1 flex-col px-2.5">
            <div className="mb-1 flex items-center justify-between px-2.5">
              <span className="text-[12px] text-[var(--color-text-muted)]">最近项目</span>
              <Tooltip content="刷新项目列表" side="right">
                <button
                  type="button"
                  onClick={() => void loadProjects()}
                  disabled={loadingProjects}
                  aria-label="刷新项目列表"
                  className="btn-ghost h-6 w-6 rounded"
                >
                  <RefreshCw
                    className={`h-3 w-3 ${loadingProjects ? "animate-spin" : ""}`}
                    aria-hidden="true"
                  />
                </button>
              </Tooltip>
            </div>

            <div className="flex-1 space-y-0.5 overflow-y-auto pb-3">
              {projectsError ? (
                <div className="px-2.5 py-3 text-xs text-rose-300">
                  <p>{projectsError}</p>
                  <button
                    type="button"
                    onClick={() => void loadProjects()}
                    className="mt-1.5 text-xs text-[var(--color-text-primary)] underline-offset-2 hover:underline"
                  >
                    重试
                  </button>
                </div>
              ) : !loadingProjects && recentProjects.length === 0 ? (
                <p className="px-2.5 py-6 text-center text-[12px] leading-relaxed text-[var(--color-text-muted)]">
                  {inDrawer ? "还没有项目，在首页输入想法即可开始" : "还没有项目，在右侧输入想法即可开始"}
                </p>
              ) : (
                recentProjects.map((project) => {
                  const labelMeta = disambiguatedRecent.get(project.id);
                  return (
                    <button
                      key={project.id}
                      type="button"
                      onClick={() => openProject(project.id)}
                      title={
                        labelMeta?.disambiguator
                          ? `${labelMeta.title} (${labelMeta.disambiguator})`
                          : project.name
                      }
                      className="flex h-8 w-full items-center justify-between gap-2 rounded-lg px-2.5 text-left text-[13px] text-[var(--color-text-secondary)] transition-colors hover:bg-white/[0.05] hover:text-[var(--color-text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white/40"
                    >
                      <span className="min-w-0 truncate">{labelMeta?.title ?? project.name}</span>
                      {labelMeta?.disambiguator && (
                        <span className="shrink-0 text-[11px] tabular-nums text-[var(--color-text-muted)]">
                          {labelMeta.disambiguator}
                        </span>
                      )}
                    </button>
                  );
                })
              )}
              {projects.length > MAX_RECENT_PROJECTS && (
                <button
                  type="button"
                  onClick={() => selectTab("projects")}
                  className="mt-1 flex h-8 w-full items-center justify-between rounded-lg px-2.5 text-[12px] text-[var(--color-text-muted)] transition-colors hover:bg-white/[0.05] hover:text-[var(--color-text-primary)]"
                >
                  <span>查看全部 {projects.length} 个项目</span>
                  <ArrowRight className="h-3 w-3" aria-hidden="true" />
                </button>
              )}
            </div>
          </div>
        )}

        {/* Footer: admin (when admin), public landing, divider, logout */}
        <div
          className={`shrink-0 border-t border-[var(--color-border-subtle)] py-2.5 ${
            iconOnly ? "flex flex-col items-center gap-1 px-2" : "space-y-0.5 px-2.5"
          }`}
        >
          {isAdminUser(user) && (
            <Tooltip content="管理后台" side="right" disabled={!iconOnly}>
              <Link
                to="/admin"
                aria-label="管理后台"
                title={iconOnly ? "管理后台" : undefined}
                onClick={() => setDrawerOpen(false)}
                className={footerBtn}
              >
                <Shield className="h-4 w-4 shrink-0" aria-hidden="true" />
                {!iconOnly && <span>管理后台</span>}
              </Link>
            </Tooltip>
          )}
          <Tooltip content="公开主页" side="right" disabled={!iconOnly}>
            <Link
              to="/landing"
              aria-label="公开主页"
              title={iconOnly ? "公开主页" : undefined}
              onClick={() => setDrawerOpen(false)}
              className={footerBtn}
            >
              <Globe className="h-4 w-4 shrink-0" aria-hidden="true" />
              {!iconOnly && <span>公开主页</span>}
            </Link>
          </Tooltip>
          <div
            className={`my-1 h-px bg-[var(--color-border-subtle)] ${iconOnly ? "w-6" : "w-full"}`}
            aria-hidden="true"
          />
          <Tooltip content="退出登录" side="right" disabled={!iconOnly}>
            <button
              type="button"
              onClick={() => void handleLogout()}
              disabled={loggingOut}
              aria-label="退出登录"
              title={iconOnly ? "退出登录" : undefined}
              className={footerBtn}
            >
              {loggingOut ? (
                <Loader2 className="h-4 w-4 shrink-0 animate-spin" aria-hidden="true" />
              ) : (
                <LogOut className="h-4 w-4 shrink-0" aria-hidden="true" />
              )}
              {!iconOnly && <span>退出登录</span>}
            </button>
          </Tooltip>
        </div>
      </>
    );
  }

  return (
    <div className="flex h-screen w-full flex-col overflow-hidden bg-[var(--color-surface-0)] text-[var(--color-text-primary)] md:flex-row">
      {/* Mobile (< md): slim top bar; navigation lives in an overlay drawer */}
      <header className="flex h-[52px] shrink-0 items-center justify-between border-b border-[var(--color-border-subtle)] bg-[var(--color-surface-sidebar)] px-2 md:hidden">
        <div className="flex items-center gap-1.5">
          <button
            type="button"
            onClick={() => setDrawerOpen(true)}
            aria-label="打开导航"
            aria-expanded={drawerOpen}
            title="打开导航"
            className="btn-ghost h-9 w-9 rounded-lg"
          >
            <Menu className="h-5 w-5" aria-hidden="true" />
          </button>
          <BrandMark />
        </div>
        <span
          title={`${displayName} · ${user.email}`}
          aria-label={`${displayName} 的空间`}
          className="mr-1.5 flex h-8 w-8 items-center justify-center rounded-full bg-[var(--color-surface-3)] text-[13px] font-medium ring-1 ring-white/10"
        >
          {userInitial(user)}
        </span>
      </header>

      {drawerOpen && (
        <div className="fixed inset-0 z-50 md:hidden">
          <div
            className="animate-preview-fade-in absolute inset-0 bg-black/60"
            onClick={() => setDrawerOpen(false)}
            aria-hidden="true"
          />
          <aside
            aria-label="侧边导航"
            className="animate-drawer-in fixed inset-y-0 left-0 z-50 flex w-[260px] flex-col border-r border-[var(--color-border-subtle)] bg-[var(--color-surface-sidebar)] shadow-2xl"
          >
            {renderSidebar(false, true)}
          </aside>
        </div>
      )}

      <aside
        aria-label="侧边导航"
        className={`hidden shrink-0 flex-col border-r border-[var(--color-border-subtle)] bg-[var(--color-surface-sidebar)] transition-[width] duration-200 ease-out md:flex ${
          collapsed ? "w-[56px]" : "w-[232px]"
        }`}
      >
        {renderSidebar(collapsed, false)}
      </aside>

      <main className="relative flex min-w-0 flex-1 flex-col overflow-y-auto bg-[var(--color-surface-0)]">
        {showClaimBar && (
          <div className="sticky top-0 z-20 flex items-center justify-center gap-3 border-b border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] px-4 py-2 text-[13px] text-[var(--color-text-secondary)]">
            <span>发现本机有 {guestProjectCount} 个游客期间创建的项目</span>
            <button
              type="button"
              onClick={() => void handleClaim()}
              disabled={claiming}
              className="btn-primary h-7 rounded-md px-2.5 text-[12px]"
            >
              {claiming && <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />}
              一键导入我的账号
            </button>
            <button
              type="button"
              onClick={() => setClaimDismissed(true)}
              aria-label="暂不导入"
              className="btn-ghost h-7 w-7 rounded-md"
            >
              <X className="h-3.5 w-3.5" aria-hidden="true" />
            </button>
          </div>
        )}

        {activeTab === "home" && (
          <div className="mx-auto flex w-full max-w-5xl flex-1 flex-col px-6 pb-20">
            <section className="mx-auto flex min-h-[52vh] w-full max-w-[680px] flex-col items-center justify-center pt-16 pb-10">
              <h1 className="text-center text-[28px] leading-[1.25] font-medium tracking-normal text-balance text-[var(--color-text-primary)] sm:text-[34px]">
                <NoSplitPhrase parts={HERO_TITLE_PARTS} />
              </h1>
              <div className="mt-8 w-full">
                <HomeComposer
                  prompt={prompt}
                  onPromptChange={setPrompt}
                  onSubmit={() => gated.launchPrompt(prompt)}
                  creating={gated.creating}
                  health={health}
                  quota={quota}
                  user={user}
                  siteInfo={siteInfo}
                />
              </div>
            </section>

            {publishedProjects.length > 0 && (
              <section className="mt-8 w-full">
                <SectionHeading
                  title="精选作品"
                  aside={
                    publishedProjects.length > DASHBOARD_SHOWCASE_PREVIEW ? (
                      <button
                        type="button"
                        onClick={() => setActiveTab("explore")}
                        className="btn-ghost h-7 rounded-md px-2 text-[13px] font-normal"
                      >
                        查看全部
                        <ArrowRight className="h-3.5 w-3.5" aria-hidden="true" />
                      </button>
                    ) : undefined
                  }
                />
                <ShowcaseGrid
                  projects={publishedProjects.slice(0, DASHBOARD_SHOWCASE_PREVIEW)}
                  gated={gated}
                />
              </section>
            )}
          </div>
        )}

        {activeTab === "explore" && (
          <div className="mx-auto w-full max-w-5xl px-6 pt-10 pb-16">
            <SectionHeading title="探索作品" aside="在线体验，或复制一份改成你的" />
            {publishedProjects.length === 0 ? (
              <EmptyPanel
                text="还没有公开发布的作品"
                action="回到首页构建"
                onAction={() => setActiveTab("home")}
              />
            ) : (
              <ShowcaseGrid projects={publishedProjects} gated={gated} />
            )}
          </div>
        )}

        {activeTab === "projects" && (
          <div className="mx-auto w-full max-w-5xl px-6 pt-10 pb-16">
            <div className="mb-6 flex flex-wrap items-center justify-between gap-3">
              <div className="flex items-center gap-2.5">
                <h1 className="text-[18px] leading-[1.25] font-medium tracking-normal text-[var(--color-text-primary)]">
                  我的项目
                </h1>
                <span className="rounded-full bg-white/[0.06] px-2 py-0.5 font-mono text-xs tabular-nums text-[var(--color-text-secondary)]">
                  {projects.length}
                </span>
              </div>
              <div className="flex items-center gap-2">
                {projects.length > 0 && (
                  <div className="relative">
                    <Search
                      className="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2 text-[var(--color-text-muted)]"
                      aria-hidden="true"
                    />
                    <input
                      type="search"
                      name="projectSearch"
                      aria-label="搜索项目"
                      autoComplete="off"
                      value={search}
                      onChange={(e) => setSearch(e.target.value)}
                      placeholder="搜索项目…"
                      className="h-8 w-48 rounded-lg border border-[var(--color-border-strong)] bg-[var(--color-surface-2)] pr-3 pl-8 text-xs text-[var(--color-text-primary)] placeholder:text-[var(--color-text-muted)] focus-visible:border-[var(--color-border-focus)] focus-visible:outline-none sm:w-56"
                    />
                  </div>
                )}
                <button
                  type="button"
                  onClick={() => void loadProjects()}
                  disabled={loadingProjects}
                  className="btn-secondary h-8 rounded-lg px-2.5 text-xs"
                >
                  <RefreshCw
                    className={`h-3.5 w-3.5 ${loadingProjects ? "animate-spin" : ""}`}
                    aria-hidden="true"
                  />
                  刷新
                </button>
              </div>
            </div>

            {projectsError ? (
              <div
                role="alert"
                className="flex items-center justify-between gap-3 rounded-xl border border-rose-500/30 bg-rose-500/10 px-4 py-2.5 text-xs text-rose-200"
              >
                <span className="flex min-w-0 items-center gap-2">
                  <AlertCircle className="h-4 w-4 shrink-0 text-rose-400" aria-hidden="true" />
                  <span className="truncate">加载项目失败：{projectsError}</span>
                </span>
                <button
                  type="button"
                  onClick={() => void loadProjects()}
                  className="btn-secondary h-7 rounded-md px-2.5 text-xs"
                >
                  重试
                </button>
              </div>
            ) : filteredProjects.length === 0 ? (
              <EmptyPanel
                text={search.trim() ? "没有找到匹配的项目" : "还没有项目，在首页输入想法即可开始"}
                action="回到首页构建"
                onAction={() => setActiveTab("home")}
              />
            ) : (
              <div className="overflow-hidden rounded-2xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)]">
                <div className="divide-y divide-[var(--color-border-subtle)]">
                  {filteredProjects.map((project) => (
                    <ProjectRow
                      key={project.id}
                      project={project}
                      isBusy={busyProjectId === project.id}
                      isRenaming={renamingId === project.id}
                      isConfirmDelete={confirmDeleteId === project.id}
                      renameDraft={renameDraft}
                      onRenameDraftChange={setRenameDraft}
                      onOpen={() => navigate(`/p/${project.id}`)}
                      onStartRename={() => {
                        setConfirmDeleteId(null);
                        setRenamingId(project.id);
                        setRenameDraft(project.name);
                      }}
                      onSaveRename={() => void handleSaveRename(project.id)}
                      onCancelRename={() => setRenamingId(null)}
                      onClone={() => gated.cloneProject(project)}
                      cloning={gated.cloningId === project.id}
                      onAskDelete={() => {
                        setRenamingId(null);
                        setConfirmDeleteId(project.id);
                      }}
                      onConfirmDelete={() => void handleDelete(project.id)}
                      onCancelDelete={() => setConfirmDeleteId(null)}
                    />
                  ))}
                </div>
              </div>
            )}
          </div>
        )}
      </main>
    </div>
  );
}

function EmptyPanel({
  text,
  action,
  onAction,
}: {
  text: string;
  action: string;
  onAction: () => void;
}) {
  return (
    <div className="flex flex-col items-center justify-center rounded-2xl border border-dashed border-[var(--color-border-strong)] bg-[var(--color-surface-1)] px-6 py-16 text-center">
      <Sparkles className="h-5 w-5 text-[var(--color-text-muted)]" aria-hidden="true" />
      <p className="mt-3 text-sm text-[var(--color-text-secondary)]">{text}</p>
      <button type="button" onClick={onAction} className="btn-primary mt-4 h-8 rounded-lg px-3.5 text-xs">
        {action}
      </button>
    </div>
  );
}

interface ProjectRowProps {
  project: ProjectSummary;
  isBusy: boolean;
  isRenaming: boolean;
  isConfirmDelete: boolean;
  renameDraft: string;
  onRenameDraftChange: (v: string) => void;
  onOpen: () => void;
  onStartRename: () => void;
  onSaveRename: () => void;
  onCancelRename: () => void;
  onClone: () => void;
  cloning: boolean;
  onAskDelete: () => void;
  onConfirmDelete: () => void;
  onCancelDelete: () => void;
}

function ProjectRow({
  project,
  isBusy,
  isRenaming,
  isConfirmDelete,
  renameDraft,
  onRenameDraftChange,
  onOpen,
  onStartRename,
  onSaveRename,
  onCancelRename,
  onClone,
  cloning,
  onAskDelete,
  onConfirmDelete,
  onCancelDelete,
}: ProjectRowProps) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3.5 transition-colors hover:bg-white/[0.02]">
      {isRenaming ? (
        <div className="flex min-w-0 flex-1 items-center gap-1.5">
          <input
            type="text"
            name="renameProject"
            aria-label="重命名项目"
            autoComplete="off"
            value={renameDraft}
            autoFocus
            disabled={isBusy}
            onChange={(e) => onRenameDraftChange(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") onSaveRename();
              if (e.key === "Escape") onCancelRename();
            }}
            className="h-8 min-w-0 flex-1 rounded-lg border border-[var(--color-border-focus)] bg-[var(--color-surface-2)] px-2.5 text-sm text-[var(--color-text-primary)] focus-visible:outline-none"
          />
          <button
            type="button"
            disabled={isBusy}
            onClick={onSaveRename}
            aria-label="保存"
            className="btn-secondary h-8 w-8 rounded-lg"
          >
            <Check className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
          <button type="button" onClick={onCancelRename} aria-label="取消" className="btn-ghost h-8 w-8 rounded-lg">
            <X className="h-3.5 w-3.5" aria-hidden="true" />
          </button>
        </div>
      ) : (
        <button
          type="button"
          onClick={onOpen}
          className="min-w-0 flex-1 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white/40"
        >
          <div className="flex min-w-0 items-center gap-2">
            <span
              className="min-w-0 truncate text-sm font-medium text-[var(--color-text-primary)]"
              title={project.name}
            >
              {project.name}
            </span>
            {project.version_count > 0 && (
              <span className="shrink-0 rounded bg-white/[0.06] px-1.5 py-0.5 font-mono text-[11px] tabular-nums text-[var(--color-text-secondary)]">
                v{project.version_count}
              </span>
            )}
          </div>
          <div className="mt-1 flex flex-wrap items-center gap-2">
            <VerificationBadge
              versionCount={project.version_count}
              flagged={project.flagged}
              unverified={project.unverified}
              compact
            />
            <PublishedBadge slug={project.publish_slug} versionN={project.published_version_n} />
            <span className="text-xs text-[var(--color-text-muted)]">
              更新于 {formatRelativeTime(project.updated_at)}
            </span>
          </div>
        </button>
      )}

      <div className="flex shrink-0 items-center gap-1.5">
        {isConfirmDelete ? (
          <>
            <button
              type="button"
              disabled={isBusy}
              onClick={onConfirmDelete}
              className="inline-flex h-8 items-center rounded-lg bg-rose-600 px-2.5 text-xs font-medium text-white transition-colors hover:bg-rose-500 disabled:opacity-50"
            >
              确认删除
            </button>
            <button type="button" onClick={onCancelDelete} className="btn-ghost h-8 rounded-lg px-2.5 text-xs">
              取消
            </button>
          </>
        ) : (
          <>
            <button type="button" onClick={onOpen} className="btn-secondary h-8 rounded-lg px-3 text-xs">
              打开
            </button>
            {project.publish_slug && (
              <Tooltip content="打开线上版" side="top">
                <a
                  href={`/app/${project.publish_slug}`}
                  target="_blank"
                  rel="noreferrer"
                  aria-label={`打开 ${project.name} 线上版`}
                  className="btn-ghost h-8 w-8 rounded-lg"
                >
                  <ExternalLink className="h-3.5 w-3.5" aria-hidden="true" />
                </a>
              </Tooltip>
            )}
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <button
                  type="button"
                  aria-label={`${project.name} 更多操作`}
                  className="btn-ghost h-8 w-8 rounded-lg"
                >
                  {cloning ? (
                    <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
                  ) : (
                    <MoreHorizontal className="h-3.5 w-3.5" aria-hidden="true" />
                  )}
                </button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem onSelect={onStartRename}>
                  <Pencil className="h-3.5 w-3.5 text-[var(--color-text-secondary)]" aria-hidden="true" />
                  重命名
                </DropdownMenuItem>
                {project.version_count > 0 && (
                  <DropdownMenuItem onSelect={onClone}>
                    <CopyPlus className="h-3.5 w-3.5 text-[var(--color-text-secondary)]" aria-hidden="true" />
                    复制一份
                  </DropdownMenuItem>
                )}
                <DropdownMenuSeparator />
                <DropdownMenuItem destructive onSelect={onAskDelete}>
                  <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                  删除项目
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </>
        )}
      </div>
    </div>
  );
}
