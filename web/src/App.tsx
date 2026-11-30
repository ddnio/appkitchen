import { Component, Suspense, lazy, type ReactNode } from "react";
import { BrowserRouter, Navigate, Route, Routes } from "react-router-dom";
import { Loader2, RefreshCw } from "lucide-react";
import { AuthModalHost } from "./components/AuthModal";
import { ToastProvider } from "./components/Toast";
import { TooltipProvider } from "./components/ui/Tooltip";
import { AuthProvider } from "./contexts/AuthContext";
import { ExploreAppPage } from "./pages/ExploreAppPage";
import { HomePage } from "./pages/HomePage";

class RouteErrorBoundary extends Component<
  { children: ReactNode },
  { error: Error | null }
> {
  state: { error: Error | null } = { error: null };

  static getDerivedStateFromError(error: Error) {
    return { error };
  }

  render() {
    if (this.state.error) {
      return (
        <div className="flex h-screen flex-col items-center justify-center bg-[var(--color-surface-0)] px-6 text-center text-[var(--color-text-primary)]">
          <p className="text-[15px] font-medium">页面加载失败</p>
          <p className="mt-1.5 max-w-md text-[13px] text-[var(--color-text-secondary)]">
            资源加载中断或发生异常，请刷新页面重试。
          </p>
          <button
            type="button"
            onClick={() => window.location.reload()}
            className="btn-primary mt-5 h-9 rounded-lg px-4 text-[13px]"
          >
            <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
            重新加载
          </button>
        </div>
      );
    }
    return this.props.children;
  }
}

const WorkspacePage = lazy(() =>
  import("./pages/WorkspacePage").then((m) => ({ default: m.WorkspacePage }))
);

const AdminPage = lazy(() => import("./pages/admin/AdminPage"));

function WorkspaceFallback() {
  return (
    <div className="flex h-screen flex-col items-center justify-center bg-[var(--color-surface-0)] text-[var(--color-text-secondary)]">
      <Loader2 className="h-6 w-6 animate-spin text-[var(--color-text-secondary)]" aria-hidden="true" />
      <p className="mt-3 text-xs">正在加载工作台…</p>
    </div>
  );
}

function AdminFallback() {
  return (
    <div className="flex h-screen flex-col items-center justify-center bg-[var(--color-surface-0)] text-[var(--color-text-secondary)]">
      <Loader2 className="h-6 w-6 animate-spin text-[var(--color-text-secondary)]" aria-hidden="true" />
      <p className="mt-3 text-xs">正在加载管理后台…</p>
    </div>
  );
}

export function App() {
  return (
    <TooltipProvider delayDuration={200} skipDelayDuration={120}>
      <ToastProvider>
        <BrowserRouter>
          <AuthProvider>
            <Routes>
              <Route path="/" element={<HomePage />} />
              <Route path="/landing" element={<HomePage forceLanding />} />
              <Route path="/explore/:slug" element={<ExploreAppPage />} />
              <Route
                path="/p/:id"
                element={
                  <RouteErrorBoundary>
                    <Suspense fallback={<WorkspaceFallback />}>
                      <WorkspacePage />
                    </Suspense>
                  </RouteErrorBoundary>
                }
              />
              <Route
                path="/admin"
                element={
                  <RouteErrorBoundary>
                    <Suspense fallback={<AdminFallback />}>
                      <AdminPage />
                    </Suspense>
                  </RouteErrorBoundary>
                }
              />
              <Route path="*" element={<Navigate to="/" replace />} />
            </Routes>
            <AuthModalHost />
          </AuthProvider>
        </BrowserRouter>
      </ToastProvider>
    </TooltipProvider>
  );
}

export default App;
