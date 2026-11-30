import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import {
  Loader2,
  Lock,
  RefreshCw,
  RotateCcw,
  Save,
  Sliders,
} from "lucide-react";
import {
  adminApi,
  type AdminSettingsResponse,
  type AdminSiteSettings,
} from "../../api/admin";
import { isAbortError } from "../../api/client";
import { useToast } from "../../components/Toast";
import { AdminErrorBanner, adminInputClass } from "./AdminShared";
import { ModelConfigSection } from "./ModelConfigSection";
import { buildSettingsPatch } from "./adminUtils";

interface NumericSettingMeta {
  key:
    | "daily_credit_quota"
    | "guest_daily_credit_quota"
    | "global_daily_credit_cap"
    | "guest_global_daily_credit_cap";
  label: string;
  description: string;
}

const NUMERIC_SETTINGS: readonly NumericSettingMeta[] = [
  {
    key: "daily_credit_quota",
    label: "注册用户每日默认积分",
    description: "未设置个人自定义额度的注册用户每日默认可用积分。",
  },
  {
    key: "guest_daily_credit_quota",
    label: "游客每日默认积分",
    description: "未登录访客（按浏览器/IP）每日可用积分，设为 0 可关闭游客生成。",
  },
  {
    key: "global_daily_credit_cap",
    label: "全站每日积分总闸",
    description: "所有用户与游客的当日总消耗上限，设为 0 表示不限制。",
  },
  {
    key: "guest_global_daily_credit_cap",
    label: "游客全站每日积分总闸",
    description: "全体未登录游客共享的当日总消耗上限，设为 0 表示不限制。",
  },
];

function EnvLockedBadge() {
  return (
    <span className="inline-flex items-center gap-1 rounded-full border border-amber-500/30 bg-amber-500/10 px-2 py-0.5 text-[11px] font-medium text-amber-300">
      <Lock className="h-2.5 w-2.5" aria-hidden="true" />
      环境变量锁定
    </span>
  );
}

export function SettingsTab() {
  const { notify } = useToast();
  const [data, setData] = useState<AdminSettingsResponse | null>(null);
  const [draft, setDraft] = useState<AdminSiteSettings | null>(null);
  const [rawNums, setRawNums] = useState<Record<NumericSettingMeta["key"], string>>({
    daily_credit_quota: "0",
    guest_daily_credit_quota: "0",
    global_daily_credit_cap: "0",
    guest_global_daily_credit_cap: "0",
  });

  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [formError, setFormError] = useState<string | null>(null);

  const syncFromResponse = useCallback((res: AdminSettingsResponse) => {
    setData(res);
    setDraft({ ...res.settings });
    setRawNums({
      daily_credit_quota: String(res.settings.daily_credit_quota),
      guest_daily_credit_quota: String(res.settings.guest_daily_credit_quota),
      global_daily_credit_cap: String(res.settings.global_daily_credit_cap),
      guest_global_daily_credit_cap: String(res.settings.guest_global_daily_credit_cap),
    });
    setFormError(null);
  }, []);

  const load = useCallback(
    async (signal?: AbortSignal) => {
      setLoading(true);
      setError(null);
      try {
        const res = await adminApi.getSettings({ signal });
        syncFromResponse(res);
      } catch (err) {
        if (isAbortError(err)) return;
        setError(err instanceof Error ? err.message : "加载站点设置失败");
      } finally {
        if (!signal?.aborted) {
          setLoading(false);
        }
      }
    },
    [syncFromResponse]
  );

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [load]);

  const numericErrors = useMemo(() => {
    const errs: Partial<Record<NumericSettingMeta["key"], string>> = {};
    if (!data) return errs;
    for (const field of NUMERIC_SETTINGS) {
      if (data.env_locked[field.key]) continue;
      const trimmed = rawNums[field.key].trim();
      if (!/^\d+$/.test(trimmed)) {
        errs[field.key] = "请输入非负整数";
      }
    }
    return errs;
  }, [data, rawNums]);

  const hasNumericError = Object.keys(numericErrors).length > 0;

  const pendingPatch = useMemo(() => {
    if (!data || !draft) return {};
    return buildSettingsPatch(draft, data.settings, data.env_locked);
  }, [data, draft]);

  const dirtyCount = Object.keys(pendingPatch).length;

  function handleNumericChange(key: NumericSettingMeta["key"], value: string) {
    setRawNums((prev) => ({ ...prev, [key]: value }));
    setFormError(null);
    if (/^\d+$/.test(value.trim())) {
      const parsed = Number.parseInt(value.trim(), 10);
      setDraft((prev) => (prev ? { ...prev, [key]: parsed } : prev));
    }
  }

  function handleRegistrationModeChange(mode: "open" | "closed") {
    setFormError(null);
    setDraft((prev) => (prev ? { ...prev, registration_mode: mode } : prev));
  }

  function handleResetDraft() {
    if (!data) return;
    syncFromResponse(data);
  }

  async function handleSave(e: FormEvent) {
    e.preventDefault();
    if (!data || !draft || saving || hasNumericError || dirtyCount === 0) return;

    const patch = buildSettingsPatch(draft, data.settings, data.env_locked);
    if (Object.keys(patch).length === 0) return;

    setSaving(true);
    setFormError(null);
    try {
      await adminApi.updateSettings(patch);
      const refreshed = await adminApi.getSettings();
      syncFromResponse(refreshed);
      notify("站点设置已保存并立即生效", "success");
    } catch (err) {
      setFormError(err instanceof Error ? err.message : "保存站点设置失败");
    } finally {
      setSaving(false);
    }
  }

  const envLocked = data?.env_locked;
  const regLocked = Boolean(envLocked?.registration_mode);

  return (
    <div className="grid grid-cols-1 items-start gap-4 lg:grid-cols-12">
      {/* Left: Editable Site Settings */}
      <div className="space-y-4 lg:col-span-5">
        {loading && !data ? (
          <div className="h-[480px] animate-pulse rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)]" />
        ) : error && !data ? (
          <AdminErrorBanner message={error} onRetry={() => void load()} />
        ) : data && draft && envLocked ? (
          <form
            onSubmit={(e) => void handleSave(e)}
            className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] p-5"
          >
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--color-border-subtle)] pb-3.5">
              <div className="flex items-center gap-2">
                <Sliders className="h-4 w-4 text-[var(--color-text-secondary)]" aria-hidden="true" />
                <h2 className="text-[15px] font-medium text-[var(--color-text-primary)]">
                  站点额度与注册策略
                </h2>
              </div>
              <button
                type="button"
                disabled={loading || saving}
                onClick={() => void load()}
                className="btn-ghost h-7.5 rounded-md px-2.5 text-[12px]"
              >
                <RefreshCw
                  className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`}
                  aria-hidden="true"
                />
                同步最新
              </button>
            </div>

            {error && (
              <div className="mt-4">
                <AdminErrorBanner message={error} onRetry={() => void load()} />
              </div>
            )}

            <div className="mt-4 space-y-4">
              {NUMERIC_SETTINGS.map((item) => {
                const locked = Boolean(envLocked[item.key]);
                const fieldError = numericErrors[item.key];
                return (
                  <div key={item.key} className="space-y-1.5">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <label
                        htmlFor={`setting-${item.key}`}
                        className="text-[13px] font-medium text-[var(--color-text-primary)]"
                      >
                        {item.label}
                      </label>
                      {locked && <EnvLockedBadge />}
                    </div>
                    <input
                      id={`setting-${item.key}`}
                      type="number"
                      min={0}
                      step={1}
                      disabled={locked || saving}
                      value={rawNums[item.key]}
                      onChange={(e) => handleNumericChange(item.key, e.target.value)}
                      aria-invalid={Boolean(fieldError)}
                      className={`${adminInputClass} font-mono tabular-nums ${
                        fieldError ? "border-rose-500/60" : ""
                      }`}
                    />
                    {fieldError ? (
                      <p className="text-[12px] text-rose-300">{fieldError}</p>
                    ) : (
                      <p className="text-[12px] text-[var(--color-text-muted)]">{item.description}</p>
                    )}
                  </div>
                );
              })}

              {/* Registration mode */}
              <div className="space-y-1.5 pt-1">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="text-[13px] font-medium text-[var(--color-text-primary)]">
                    注册模式
                  </span>
                  {regLocked && <EnvLockedBadge />}
                </div>

                <div
                  role="radiogroup"
                  aria-label="注册模式"
                  className="grid grid-cols-2 gap-2"
                >
                  {(
                    [
                      { value: "open", title: "开放注册（open）", desc: "允许访客自助注册账号" },
                      { value: "closed", title: "关闭注册（closed）", desc: "仅限已有/管理员账号登录" },
                    ] as const
                  ).map((opt) => {
                    const selected = draft.registration_mode === opt.value;
                    return (
                      <button
                        key={opt.value}
                        type="button"
                        role="radio"
                        aria-checked={selected}
                        disabled={regLocked || saving}
                        onClick={() => handleRegistrationModeChange(opt.value)}
                        className={`rounded-xl border px-3.5 py-2.5 text-left transition-colors disabled:cursor-not-allowed disabled:opacity-50 ${
                          selected
                            ? "border-[var(--color-border-focus)] bg-[var(--color-surface-3)] text-[var(--color-text-primary)]"
                            : "border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] text-[var(--color-text-secondary)] hover:border-[var(--color-border-strong)]"
                        }`}
                      >
                        <div className="text-[13px] font-medium">{opt.title}</div>
                        <div className="mt-0.5 text-[11.5px] text-[var(--color-text-muted)]">
                          {opt.desc}
                        </div>
                      </button>
                    );
                  })}
                </div>
              </div>
            </div>

            {formError && (
              <div
                role="alert"
                className="mt-4 rounded-lg border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-[12.5px] text-rose-200"
              >
                {formError}
              </div>
            )}

            {/* Save bar */}
            <div className="mt-6 flex flex-wrap items-center justify-between gap-3 border-t border-[var(--color-border-subtle)] pt-4">
              <span className="text-[12px] text-[var(--color-text-muted)]">
                {dirtyCount > 0
                  ? `有 ${dirtyCount} 项未保存更改（已锁定项不会提交）`
                  : "当前与服务端生效配置一致"}
              </span>

              <div className="flex items-center gap-2">
                {dirtyCount > 0 && (
                  <button
                    type="button"
                    disabled={saving}
                    onClick={handleResetDraft}
                    className="btn-secondary h-8.5 rounded-lg px-3 text-[12.5px]"
                  >
                    <RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />
                    重置
                  </button>
                )}
                <button
                  type="submit"
                  disabled={saving || dirtyCount === 0 || hasNumericError}
                  className="btn-primary h-8.5 rounded-lg px-4 text-[13px]"
                >
                  {saving ? (
                    <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
                  ) : (
                    <Save className="h-3.5 w-3.5" aria-hidden="true" />
                  )}
                  保存设置
                </button>
              </div>
            </div>
          </form>
        ) : null}
      </div>

      {/* Right: Live Model & Pricing Hot-Configuration */}
      <div className="lg:col-span-7">
        <ModelConfigSection />
      </div>
    </div>
  );
}
