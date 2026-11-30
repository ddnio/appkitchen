import { useEffect } from "react";
import { Link, useSearchParams } from "react-router-dom";
import {
  Activity,
  ArrowLeft,
  FileText,
  LayoutDashboard,
  Loader2,
  LogIn,
  Shield,
  ShieldAlert,
  Sliders,
  Sparkles,
  Users,
  type LucideIcon,
} from "lucide-react";
import { BrandMark } from "../../components/home/BrandMark";
import { useAuth } from "../../contexts/AuthContext";
import { AuditTab } from "./AuditTab";
import { OverviewTab } from "./OverviewTab";
import { RunsTab } from "./RunsTab";
import { SettingsTab } from "./SettingsTab";
import { ShowcaseTab } from "./ShowcaseTab";
import { UsersTab } from "./UsersTab";
import { parseAdminTab, type AdminTab } from "./adminUtils";

interface AdminTabSpec {
  id: AdminTab;
  label: string;
  icon: LucideIcon;
}

const ADMIN_TABS: readonly AdminTabSpec[] = [
  { id: "overview", label: "概览", icon: LayoutDashboard },
  { id: "users", label: "用户与额度", icon: Users },
  { id: "runs", label: "运行记录", icon: Activity },
  { id: "settings", label: "站点与模型", icon: Sliders },
  { id: "showcase", label: "展示厅与示例", icon: Sparkles },
  { id: "audit", label: "审计日志", icon: FileText },
];

export function AdminPage() {
  const { user, loading: authLoading, openAuthModal } = useAuth();
  const [searchParams, setSearchParams] = useSearchParams();
  const activeTab = parseAdminTab(searchParams.get("tab"));

  useEffect(() => {
    document.title = "AppKitchen 管理后台";
  }, []);

  function selectTab(next: AdminTab) {
    setSearchParams(
      (prev) => {
        const updated = new URLSearchParams(prev);
        if (next === "overview") {
          updated.delete("tab");
        } else {
          updated.set("tab", next);
        }
        return updated;
      },
      { replace: true }
    );
  }

  // Calm carbon loader while session is being verified (zero /api/admin/* calls fired).
  if (authLoading) {
    return (
      <div
        aria-busy="true"
        aria-label="正在验证管理员权限"
        className="flex min-h-screen w-full flex-col items-center justify-center bg-[var(--color-surface-0)]"
      >
        <BrandMark />
        <Loader2
          className="mt-5 h-4 w-4 animate-spin text-[var(--color-text-muted)]"
          aria-hidden="true"
        />
        <p className="mt-2.5 text-[12.5px] text-[var(--color-text-muted)]">正在验证管理员身份…</p>
      </div>
    );
  }

  // Strict frontend guard: non-admins never mount tabs or issue /api/admin/* calls.
  if (!user || user.role !== "admin") {
    return (
      <div className="flex min-h-screen w-full flex-col items-center justify-center bg-[var(--color-surface-0)] px-4 py-12">
        <div className="w-full max-w-[420px] rounded-2xl border border-[var(--color-border-strong)] bg-[var(--color-surface-1)] p-6 text-center">
          <div className="mx-auto flex h-11 w-11 items-center justify-center rounded-xl border border-rose-500/30 bg-rose-500/10 text-rose-300">
            <ShieldAlert className="h-5 w-5" aria-hidden="true" />
          </div>

          <p className="mt-4 font-mono text-[11.5px] tracking-wider text-[var(--color-text-muted)] uppercase">
            403 · Access Denied
          </p>
          <h1 className="mt-1.5 text-[18px] font-medium text-[var(--color-text-primary)]">
            {user ? "无权访问管理后台" : "需要管理员登录"}
          </h1>
          <p className="mt-2 text-[13px] leading-relaxed text-[var(--color-text-secondary)]">
            {user
              ? `当前账号（${user.email}）不是管理员角色，无法查看或修改站点管理数据。`
              : "请使用具有管理员权限的账号登录后再访问此页面。"}
          </p>

          <div className="mt-6 flex flex-wrap items-center justify-center gap-2.5">
            {!user && (
              <button
                type="button"
                onClick={() => openAuthModal({ mode: "login" })}
                className="btn-primary h-9 rounded-lg px-4 text-[13px]"
              >
                <LogIn className="h-3.5 w-3.5" aria-hidden="true" />
                登录管理员账号
              </button>
            )}
            <Link to="/" className="btn-secondary h-9 rounded-lg px-4 text-[13px]">
              <ArrowLeft className="h-3.5 w-3.5" aria-hidden="true" />
              返回首页
            </Link>
          </div>
        </div>
      </div>
    );
  }

  return (
    <div className="min-h-screen bg-[var(--color-surface-0)] text-[var(--color-text-primary)]">
      {/* Sticky Top Header & Horizontal Tab Navigation */}
      <header className="sticky top-0 z-30 border-b border-[var(--color-border-subtle)] bg-[var(--color-surface-sidebar)]/95 backdrop-blur-md">
        <div className="mx-auto max-w-[1280px] px-4 sm:px-6">
          {/* Top Bar */}
          <div className="flex h-14 items-center justify-between gap-4">
            <div className="flex min-w-0 items-center gap-3">
              <Link
                to="/"
                className="btn-ghost h-8 rounded-lg px-2.5 text-[12.5px] text-[var(--color-text-secondary)]"
              >
                <ArrowLeft className="h-3.5 w-3.5" aria-hidden="true" />
                <span>返回工作台</span>
              </Link>

              <span
                aria-hidden="true"
                className="h-4 w-px shrink-0 bg-[var(--color-border-strong)]"
              />

              <div className="flex min-w-0 items-center gap-2">
                <span className="flex h-6 w-6 shrink-0 items-center justify-center rounded-md border border-[var(--color-accent-border)] bg-[var(--color-accent-soft)] text-[var(--color-accent-text)]">
                  <Shield className="h-3.5 w-3.5" aria-hidden="true" />
                </span>
                <h1 className="truncate text-[14.5px] font-medium tracking-tight text-[var(--color-text-primary)]">
                  AppKitchen 管理后台
                </h1>
              </div>
            </div>

            <div className="flex shrink-0 items-center gap-2">
              <span className="hidden rounded-full border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] px-3 py-1 font-mono text-[12px] text-[var(--color-text-secondary)] sm:inline-flex">
                {user.email}
              </span>
            </div>
          </div>

          {/* Horizontal Tabs */}
          <nav
            role="tablist"
            aria-label="管理后台导航"
            className="-mb-px flex items-center gap-1 overflow-x-auto"
          >
            {ADMIN_TABS.map((tab) => {
              const Icon = tab.icon;
              const isActive = activeTab === tab.id;
              return (
                <button
                  key={tab.id}
                  type="button"
                  role="tab"
                  aria-selected={isActive}
                  onClick={() => selectTab(tab.id)}
                  className={`relative inline-flex shrink-0 items-center gap-1.5 px-3.5 py-2.5 text-[13px] font-medium transition-colors ${
                    isActive
                      ? "text-[var(--color-text-primary)]"
                      : "text-[var(--color-text-muted)] hover:text-[var(--color-text-secondary)]"
                  }`}
                >
                  <Icon className="h-3.5 w-3.5" aria-hidden="true" />
                  <span>{tab.label}</span>
                  {isActive && (
                    <span
                      aria-hidden="true"
                      className="absolute right-2 bottom-0 left-2 h-[2px] rounded-full bg-[var(--color-text-primary)]"
                    />
                  )}
                </button>
              );
            })}
          </nav>
        </div>
      </header>

      {/* Main Content */}
      <main className="mx-auto max-w-[1280px] px-4 py-6 sm:px-6">
        {activeTab === "overview" && <OverviewTab />}
        {activeTab === "users" && <UsersTab currentAdminId={user.id} />}
        {activeTab === "runs" && <RunsTab />}
        {activeTab === "settings" && <SettingsTab />}
        {activeTab === "showcase" && <ShowcaseTab />}
        {activeTab === "audit" && <AuditTab />}
      </main>
    </div>
  );
}

export default AdminPage;
