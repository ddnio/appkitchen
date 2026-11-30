import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import {
  api,
  ApiError,
  onAuthInvalidated,
  parseQuotaStatus,
  setClientAuthenticated,
} from "../api/client";
import { useToast } from "../components/Toast";
import type {
  AuthSessionResponse,
  AuthUser,
  LoginRequest,
  QuotaStatus,
  RegisterRequest,
  SiteInfo,
} from "../types";

export type AuthModalMode = "login" | "register";

/** Describes one opening of the shared AuthModal (rendered once by `AuthModalHost`). */
export interface AuthModalRequest {
  mode?: AuthModalMode;
  /** Prompt the visitor typed before being asked to sign in (shown as a context banner). */
  pendingPrompt?: string;
  /** Short context line when there is no prompt, e.g. "登录后复制「记账本」到你的账号". */
  contextLabel?: string;
  /** Default state of the "import guest projects" checkbox (default true). */
  defaultClaimGuest?: boolean;
  /** When present, the modal shows a bottom "continue as guest" escape hatch. */
  onGuestContinue?: () => void;
  guestContinueLabel?: string;
  /** Called after a successful login/register (auth state is already refreshed). */
  onAuthenticated?: (res: AuthSessionResponse) => void;
}

/**
 * Result of one /api/auth/me check: the confirmed user (or null), or `undefined` when the check
 * was superseded by a newer one or failed transiently (state was left untouched).
 */
export type RefreshAuthResult = AuthUser | null | undefined;

export interface AuthContextValue {
  user: AuthUser | null;
  guestProjectCount: number;
  quota: QuotaStatus | null;
  siteInfo: SiteInfo | null;
  loading: boolean;
  refreshAuth: () => Promise<RefreshAuthResult>;
  updateQuota: (q: QuotaStatus) => void;
  refreshQuota: () => Promise<void>;
  /** Call after a guest creates/clones a project so the import checkbox count is never stale. */
  noteGuestProjectCreated: () => void;
  login: (payload: LoginRequest) => Promise<AuthSessionResponse>;
  register: (payload: RegisterRequest) => Promise<AuthSessionResponse>;
  logout: () => Promise<void>;
  claimGuest: () => Promise<number>;
  authModal: AuthModalRequest | null;
  openAuthModal: (req?: AuthModalRequest) => void;
  closeAuthModal: () => void;
}

const AuthContext = createContext<AuthContextValue | null>(null);

/** Transient failures (offline, 5xx) must never wipe a valid signed-in user. */
export function isTransientAuthError(err: unknown): boolean {
  if (err instanceof ApiError) return err.status === 0 || err.status >= 500;
  return true;
}

export const SESSION_LOST_MESSAGE = "登录状态已失效，请重新登录";

export function AuthProvider({ children }: { children: ReactNode }) {
  const { notify } = useToast();
  const [user, setUser] = useState<AuthUser | null>(null);
  const [guestProjectCount, setGuestProjectCount] = useState(0);
  const [quota, setQuota] = useState<QuotaStatus | null>(null);
  const [siteInfo, setSiteInfo] = useState<SiteInfo | null>(null);
  const [loading, setLoading] = useState(true);
  const [authModal, setAuthModal] = useState<AuthModalRequest | null>(null);
  const didInitialLoad = useRef(false);
  // Monotonic guard: only the newest /api/auth/me response (or login/logout) may commit state.
  const requestSeqRef = useRef(0);
  const userRef = useRef<AuthUser | null>(null);
  const invalidationCheckRef = useRef<Promise<void> | null>(null);

  const commitUser = useCallback((next: AuthUser | null) => {
    userRef.current = next;
    setClientAuthenticated(next !== null);
    setUser(next);
  }, []);

  const updateQuota = useCallback((q: QuotaStatus) => {
    setQuota(q);
  }, []);

  const refreshAuth = useCallback(async (): Promise<RefreshAuthResult> => {
    const seq = ++requestSeqRef.current;
    try {
      const res = await api.authMe();
      if (seq !== requestSeqRef.current) return undefined;
      const next = res?.user ?? null;
      if (userRef.current !== null && next === null) {
        // Not a logout (logout clears userRef first): the session silently expired.
        notify(SESSION_LOST_MESSAGE, "error");
      }
      commitUser(next);
      setGuestProjectCount(
        typeof res?.guest_project_count === "number" ? res.guest_project_count : 0
      );
      setQuota(parseQuotaStatus(res?.quota) ?? null);
      return next;
    } catch (err) {
      if (seq !== requestSeqRef.current) return undefined;
      if (isTransientAuthError(err)) {
        // Keep what we know: a signed-in user stays signed in through a network blip.
        return undefined;
      }
      // Older server without auth routes (404) etc.: behave as a logged-out guest.
      commitUser(null);
      setGuestProjectCount(0);
      setQuota(null);
      return null;
    } finally {
      if (seq === requestSeqRef.current) setLoading(false);
    }
  }, [commitUser, notify]);

  const refreshQuota = useCallback(async () => {
    await refreshAuth();
  }, [refreshAuth]);

  // Session lost mid-use (expired cookie, server restart): re-check once and drop the ghost user.
  useEffect(() => {
    return onAuthInvalidated(() => {
      if (!userRef.current || invalidationCheckRef.current) return;
      const check = refreshAuth()
        .then(() => undefined)
        .finally(() => {
          invalidationCheckRef.current = null;
        });
      invalidationCheckRef.current = check;
    });
  }, [refreshAuth]);

  // Re-verify session & daily credit quota whenever the tab becomes visible/focused again
  // (for both signed-in users and guests, so expired cookies and daily quota resets stay fresh).
  useEffect(() => {
    let lastCheck = 0;
    const onVisible = () => {
      if (document.visibilityState !== "visible") return;
      const now = Date.now();
      if (now - lastCheck < 15_000) return;
      lastCheck = now;
      void refreshAuth();
    };
    document.addEventListener("visibilitychange", onVisible);
    window.addEventListener("focus", onVisible);
    return () => {
      document.removeEventListener("visibilitychange", onVisible);
      window.removeEventListener("focus", onVisible);
    };
  }, [refreshAuth]);

  const noteGuestProjectCreated = useCallback(() => {
    if (userRef.current) return;
    setGuestProjectCount((n) => n + 1);
    void refreshAuth();
  }, [refreshAuth]);

  useEffect(() => {
    // StrictMode double-invokes effects; refs survive so /api/auth/me and /api/site load once.
    if (didInitialLoad.current) return;
    didInitialLoad.current = true;
    void refreshAuth();
    void api
      .getSiteInfo()
      .then((info) => setSiteInfo(info))
      .catch(() => {
        // Best-effort site config; never block app load.
      });
  }, [refreshAuth]);

  const login = useCallback(
    async (payload: LoginRequest) => {
      const res = await api.login(payload);
      requestSeqRef.current += 1; // discard any /me check that started before this
      commitUser(res.user);
      setLoading(false);
      await refreshAuth();
      return res;
    },
    [commitUser, refreshAuth]
  );

  const register = useCallback(
    async (payload: RegisterRequest) => {
      const res = await api.register(payload);
      requestSeqRef.current += 1; // discard any /me check that started before this
      commitUser(res.user);
      setLoading(false);
      await refreshAuth();
      return res;
    },
    [commitUser, refreshAuth]
  );

  const logout = useCallback(async () => {
    try {
      await api.logout();
    } finally {
      requestSeqRef.current += 1;
      commitUser(null);
      await refreshAuth();
    }
  }, [commitUser, refreshAuth]);

  const claimGuest = useCallback(async () => {
    const res = await api.claimGuestProjects();
    await refreshAuth();
    return res.claimed_projects ?? 0;
  }, [refreshAuth]);

  const openAuthModal = useCallback((req: AuthModalRequest = {}) => {
    setAuthModal(req);
  }, []);

  const closeAuthModal = useCallback(() => {
    setAuthModal(null);
  }, []);

  const value = useMemo<AuthContextValue>(
    () => ({
      user,
      guestProjectCount,
      quota,
      siteInfo,
      loading,
      refreshAuth,
      updateQuota,
      refreshQuota,
      noteGuestProjectCreated,
      login,
      register,
      logout,
      claimGuest,
      authModal,
      openAuthModal,
      closeAuthModal,
    }),
    [
      user,
      guestProjectCount,
      quota,
      siteInfo,
      loading,
      refreshAuth,
      updateQuota,
      refreshQuota,
      noteGuestProjectCreated,
      login,
      register,
      logout,
      claimGuest,
      authModal,
      openAuthModal,
      closeAuthModal,
    ]
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthContextValue {
  const ctx = useContext(AuthContext);
  if (!ctx) {
    throw new Error("useAuth must be used within <AuthProvider>");
  }
  return ctx;
}

/** First visible character of a display name (or email) for avatar circles. */
export function userInitial(user: Pick<AuthUser, "name" | "email"> | null | undefined): string {
  const source = (user?.name?.trim() || user?.email?.trim() || "?").replace(/^@/, "");
  const first = Array.from(source)[0] ?? "?";
  return first.toUpperCase();
}
