import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { AlertCircle, ArrowRight, Check, Loader2, Lock, Sparkles, X } from "lucide-react";
import { useAuth, type AuthModalMode, type AuthModalRequest } from "../contexts/AuthContext";
import { useToast } from "./Toast";
import {
  authErrorMessage,
  hasAuthFormErrors,
  MIN_PASSWORD_LENGTH,
  summarizePrompt,
  validateAuthForm,
  type AuthFormErrors,
} from "../utils/authForm";

/** Renders the single shared AuthModal whenever `openAuthModal()` was called. */
export function AuthModalHost() {
  const { authModal, closeAuthModal } = useAuth();
  if (!authModal) return null;
  return <AuthModal request={authModal} onClose={closeAuthModal} />;
}

interface AuthModalProps {
  request: AuthModalRequest;
  onClose: () => void;
}

const inputClass =
  "h-10 w-full rounded-lg border bg-[var(--color-surface-2)] px-3 text-[14px] text-[var(--color-text-primary)] placeholder:text-[var(--color-text-muted)] transition-colors focus:outline-none focus-visible:border-[var(--color-border-focus)] disabled:opacity-60";

export function AuthModal({ request, onClose }: AuthModalProps) {
  const { login, register, guestProjectCount, siteInfo, refreshAuth } = useAuth();
  const { notify } = useToast();
  const registrationClosed = siteInfo?.registration_mode === "closed";
  const forceClaim = request.defaultClaimGuest === true;
  const [mode, setMode] = useState<AuthModalMode>(
    registrationClosed ? "login" : (request.mode ?? "register")
  );
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [name, setName] = useState("");
  const [claimGuest, setClaimGuest] = useState(request.defaultClaimGuest ?? true);
  const [fieldErrors, setFieldErrors] = useState<AuthFormErrors>({});
  const [submitError, setSubmitError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const emailRef = useRef<HTMLInputElement | null>(null);
  const titleId = useId();
  const baseId = useId();

  useEffect(() => {
    if (registrationClosed && mode === "register") {
      setMode("login");
      setFieldErrors({});
      setSubmitError(null);
    }
  }, [registrationClosed, mode]);

  useEffect(() => {
    emailRef.current?.focus();
    // The cached guest count may predate a project created in this tab; re-check on open.
    void refreshAuth();
  }, [refreshAuth]);

  useEffect(() => {
    function onKey(e: KeyboardEvent) {
      if (e.key === "Escape" && !submitting) onClose();
    }
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose, submitting]);

  function switchMode(next: AuthModalMode) {
    if (registrationClosed && next === "register") return;
    if (next === mode) return;
    setMode(next);
    setFieldErrors({});
    setSubmitError(null);
  }

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    if (submitting) return;
    const errors = validateAuthForm({ mode, email, password, name });
    setFieldErrors(errors);
    setSubmitError(null);
    if (hasAuthFormErrors(errors)) return;

    const shouldClaim = claimGuest && (forceClaim || guestProjectCount > 0);
    setSubmitting(true);
    try {
      const res =
        mode === "login"
          ? await login({ email: email.trim(), password, claim_guest: shouldClaim })
          : await register({
              email: email.trim(),
              password,
              name: name.trim() || undefined,
              claim_guest: shouldClaim,
            });
      onClose();
      if (res.claimed_projects > 0) {
        notify(`已将 ${res.claimed_projects} 个项目保存到你的账号`, "success");
      }
      request.onAuthenticated?.(res);
    } catch (err) {
      setSubmitError(authErrorMessage(err, mode));
      setSubmitting(false);
    }
  }

  function handleGuest() {
    onClose();
    request.onGuestContinue?.();
  }

  const isLogin = mode === "login";
  const pendingPrompt = request.pendingPrompt?.trim();
  const contextLine = pendingPrompt
    ? `登录后立即开始构建「${summarizePrompt(pendingPrompt)}」`
    : request.contextLabel;

  return (
    <div
      className="fixed inset-0 z-[100] flex items-center justify-center bg-black/60 px-4 py-6 backdrop-blur-[2px]"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget && !submitting) onClose();
      }}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        className="animate-preview-fade-in relative w-full max-w-[400px] rounded-2xl border border-[var(--color-border-strong)] bg-[var(--color-surface-1)] p-6 shadow-[0_24px_64px_-16px_rgba(0,0,0,0.6)]"
      >
        <button
          type="button"
          onClick={onClose}
          disabled={submitting}
          aria-label="关闭"
          className="btn-ghost absolute top-3.5 right-3.5 h-7 w-7 rounded-md"
        >
          <X className="h-4 w-4" aria-hidden="true" />
        </button>

        <h2
          id={titleId}
          className="text-[18px] leading-[1.25] font-medium tracking-normal text-[var(--color-text-primary)]"
        >
          {isLogin ? "登录 AppKitchen" : "创建 AppKitchen 账号"}
        </h2>
        <p className="mt-1.5 text-[13px] text-[var(--color-text-secondary)]">
          {isLogin ? "欢迎回来，继续你的项目。" : "免费注册，项目永久保存在你的账号下。"}
        </p>

        {contextLine && (
          <div className="mt-4 flex items-start gap-2 rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-3 py-2.5 text-[13px] text-[var(--color-text-primary)]">
            <Sparkles
              className="mt-0.5 h-3.5 w-3.5 shrink-0 text-[var(--color-text-secondary)]"
              aria-hidden="true"
            />
            <span className="min-w-0 break-words">{contextLine}</span>
          </div>
        )}

        {/* Segmented 登录 / 注册 switch (or calm closed-registration notice) */}
        {registrationClosed ? (
          <div
            role="note"
            className="mt-4 flex items-start gap-2 rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-3 py-2 text-[12.5px] text-[var(--color-text-secondary)]"
          >
            <Lock
              className="mt-0.5 h-3.5 w-3.5 shrink-0 text-[var(--color-text-muted)]"
              aria-hidden="true"
            />
            <span>当前站点仅限受邀/管理员开通账号，请直接登录</span>
          </div>
        ) : (
          <div
            role="tablist"
            aria-label="登录或注册"
            className="mt-5 grid grid-cols-2 gap-1 rounded-lg border border-[var(--color-border-subtle)] bg-[var(--color-surface-sidebar)] p-1"
          >
            {(["login", "register"] as const).map((m) => (
              <button
                key={m}
                type="button"
                role="tab"
                aria-selected={mode === m}
                disabled={submitting}
                onClick={() => switchMode(m)}
                className={`h-8 rounded-md text-[13px] font-medium transition-colors ${
                  mode === m
                    ? "bg-[var(--color-surface-3)] text-[var(--color-text-primary)]"
                    : "text-[var(--color-text-secondary)] hover:text-[var(--color-text-primary)]"
                }`}
              >
                {m === "login" ? "登录" : "注册"}
              </button>
            ))}
          </div>
        )}

        <form className="mt-5 space-y-3.5" onSubmit={(e) => void handleSubmit(e)} noValidate>
          <Field id={`${baseId}-email`} label="邮箱" error={fieldErrors.email}>
            <input
              ref={emailRef}
              id={`${baseId}-email`}
              type="email"
              name="email"
              autoComplete="email"
              inputMode="email"
              placeholder="you@example.com"
              value={email}
              disabled={submitting}
              aria-invalid={Boolean(fieldErrors.email)}
              onChange={(e) => setEmail(e.target.value)}
              className={`${inputClass} ${
                fieldErrors.email ? "border-rose-500/60" : "border-[var(--color-border-strong)]"
              }`}
            />
          </Field>

          <Field
            id={`${baseId}-password`}
            label="密码"
            hint={isLogin ? undefined : `至少 ${MIN_PASSWORD_LENGTH} 位`}
            error={fieldErrors.password}
          >
            <input
              id={`${baseId}-password`}
              type="password"
              name="password"
              autoComplete={isLogin ? "current-password" : "new-password"}
              placeholder={isLogin ? "输入密码" : `至少 ${MIN_PASSWORD_LENGTH} 位字符`}
              value={password}
              disabled={submitting}
              aria-invalid={Boolean(fieldErrors.password)}
              onChange={(e) => setPassword(e.target.value)}
              className={`${inputClass} ${
                fieldErrors.password ? "border-rose-500/60" : "border-[var(--color-border-strong)]"
              }`}
            />
          </Field>

          {!isLogin && (
            <Field id={`${baseId}-name`} label="昵称" hint="选填" error={fieldErrors.name}>
              <input
                id={`${baseId}-name`}
                type="text"
                name="name"
                autoComplete="nickname"
                placeholder="展示在你的工作台"
                value={name}
                disabled={submitting}
                aria-invalid={Boolean(fieldErrors.name)}
                onChange={(e) => setName(e.target.value)}
                className={`${inputClass} ${
                  fieldErrors.name ? "border-rose-500/60" : "border-[var(--color-border-strong)]"
                }`}
              />
            </Field>
          )}

          {(guestProjectCount > 0 || forceClaim) && (
            <label
              htmlFor={`${baseId}-claim`}
              className="flex items-center gap-2.5 pt-0.5 text-[13px] text-[var(--color-text-secondary)] select-none"
            >
              <span className="relative inline-flex h-4 w-4 shrink-0 items-center justify-center">
                <input
                  id={`${baseId}-claim`}
                  type="checkbox"
                  checked={claimGuest}
                  disabled={submitting}
                  onChange={(e) => setClaimGuest(e.target.checked)}
                  className="peer h-4 w-4 cursor-pointer appearance-none rounded border border-[var(--color-border-focus)] bg-[var(--color-surface-2)] checked:border-[var(--color-accent)] checked:bg-[var(--color-accent)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-white/50"
                />
                <Check
                  className="pointer-events-none absolute h-3 w-3 text-white opacity-0 peer-checked:opacity-100"
                  strokeWidth={3}
                  aria-hidden="true"
                />
              </span>
              <span>
                {guestProjectCount > 0
                  ? `同时导入本机之前的 ${guestProjectCount} 个项目`
                  : "同时保存当前游客项目到我的账号"}
              </span>
            </label>
          )}

          {submitError && (
            <div
              role="alert"
              className="flex items-start gap-2 rounded-lg border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-[13px] text-rose-200"
            >
              <AlertCircle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-rose-400" aria-hidden="true" />
              <span className="min-w-0">
                {submitError}
                {(submitError.startsWith("该邮箱已注册") ||
                  submitError.includes("仅限受邀/管理员开通账号")) &&
                  !isLogin && (
                    <button
                      type="button"
                      onClick={() => switchMode("login")}
                      className="ml-1.5 font-medium text-rose-100 underline underline-offset-2"
                    >
                      去登录
                    </button>
                  )}
              </span>
            </div>
          )}

          <button
            type="submit"
            disabled={submitting}
            className="btn-primary h-10 w-full rounded-lg text-[14px]"
          >
            {submitting && <Loader2 className="h-4 w-4 animate-spin" aria-hidden="true" />}
            {isLogin ? "登录" : "注册并继续"}
          </button>
        </form>

        {!registrationClosed && (
          <p className="mt-4 text-center text-[13px] text-[var(--color-text-muted)]">
            {isLogin ? "还没有账号？" : "已有账号？"}
            <button
              type="button"
              disabled={submitting}
              onClick={() => switchMode(isLogin ? "register" : "login")}
              className="ml-1 font-medium text-[var(--color-text-primary)] underline-offset-2 hover:underline"
            >
              {isLogin ? "免费注册" : "直接登录"}
            </button>
          </p>
        )}

        {request.onGuestContinue && (
          <div className="mt-5 border-t border-[var(--color-border-subtle)] pt-4">
            <button
              type="button"
              disabled={submitting}
              onClick={handleGuest}
              className="btn-secondary h-9 w-full rounded-lg text-[13px]"
            >
              {request.guestContinueLabel ?? "暂不注册，先以游客身份试一次"}
              <ArrowRight className="h-3.5 w-3.5" aria-hidden="true" />
            </button>
            <p className="mt-2 text-center text-[12px] text-[var(--color-text-muted)]">
              游客项目保存在本机浏览器，随时登录即可导入账号
            </p>
          </div>
        )}
      </div>
    </div>
  );
}

function Field({
  id,
  label,
  hint,
  error,
  children,
}: {
  id: string;
  label: string;
  hint?: string;
  error?: string;
  children: React.ReactNode;
}) {
  return (
    <div>
      <div className="mb-1.5 flex items-baseline justify-between">
        <label htmlFor={id} className="text-[13px] font-medium text-[var(--color-text-primary)]">
          {label}
        </label>
        {hint && <span className="text-[12px] text-[var(--color-text-muted)]">{hint}</span>}
      </div>
      {children}
      {error && <p className="mt-1.5 text-[12px] text-rose-300">{error}</p>}
    </div>
  );
}
