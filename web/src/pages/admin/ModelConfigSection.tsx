import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import {
  AlertTriangle,
  CheckCircle2,
  Cpu,
  Eye,
  EyeOff,
  KeyRound,
  Loader2,
  Lock,
  PlugZap,
  RefreshCw,
  RotateCcw,
  Save,
  XCircle,
} from "lucide-react";
import {
  adminApi,
  type AdminModelsConfig,
  type AdminModelsTestResponse,
} from "../../api/admin";
import { isAbortError } from "../../api/client";
import { useToast } from "../../components/Toast";
import { AdminErrorBanner, adminInputClass } from "./AdminShared";
import {
  buildModelsPatch,
  buildModelsTestPayload,
  isModelBaseUrlChanged,
  MODEL_PRICING_FIELDS,
  parsePricingInput,
  type AdminModelsDraft,
  type ModelPricingField,
} from "./adminUtils";

interface PricingFieldMeta {
  key: ModelPricingField;
  label: string;
  unit: string;
}

const PRICING_FIELDS_META: readonly PricingFieldMeta[] = [
  { key: "fast_input_per_1m_usd", label: "快模型输入", unit: "$/1M tokens" },
  { key: "fast_output_per_1m_usd", label: "快模型输出", unit: "$/1M tokens" },
  { key: "strong_input_per_1m_usd", label: "强模型输入", unit: "$/1M tokens" },
  { key: "strong_output_per_1m_usd", label: "强模型输出", unit: "$/1M tokens" },
  { key: "image_per_unit_usd", label: "生图单价", unit: "$/张" },
];

function formatPricingNumber(val: number): string {
  if (!Number.isFinite(val)) return "0";
  return String(val);
}

function makeRawPricing(config: AdminModelsConfig): Record<ModelPricingField, string> {
  return {
    fast_input_per_1m_usd: formatPricingNumber(config.pricing.fast_input_per_1m_usd),
    fast_output_per_1m_usd: formatPricingNumber(config.pricing.fast_output_per_1m_usd),
    strong_input_per_1m_usd: formatPricingNumber(config.pricing.strong_input_per_1m_usd),
    strong_output_per_1m_usd: formatPricingNumber(config.pricing.strong_output_per_1m_usd),
    image_per_unit_usd: formatPricingNumber(config.pricing.image_per_unit_usd),
  };
}

function makeDraftFromConfig(config: AdminModelsConfig): AdminModelsDraft {
  return {
    base_url: config.base_url,
    api_key: "",
    model_fast: config.model_fast,
    model_strong: config.model_strong,
    model_image: config.model_image,
    pricing: { ...config.pricing },
  };
}

function ConnectionSourceBadge({ config }: { config: AdminModelsConfig }) {
  if (config.connection_env_locked) {
    return (
      <span className="inline-flex items-center gap-1 rounded-full border border-amber-500/30 bg-amber-500/10 px-2 py-0.5 text-[11px] font-medium text-amber-300">
        <Lock className="h-2.5 w-2.5" aria-hidden="true" />
        环境变量锁定
      </span>
    );
  }
  if (config.connection_source === "db" && config.key_set) {
    return (
      <span className="inline-flex items-center gap-1 rounded-full border border-emerald-500/25 bg-emerald-500/10 px-2 py-0.5 text-[11px] font-medium text-emerald-300">
        <CheckCircle2 className="h-2.5 w-2.5" aria-hidden="true" />
        热配置生效中
      </span>
    );
  }
  return (
    <span className="inline-flex items-center gap-1 rounded-full border border-rose-500/30 bg-rose-500/10 px-2 py-0.5 text-[11px] font-medium text-rose-300">
      <XCircle className="h-2.5 w-2.5" aria-hidden="true" />
      尚未配置
    </span>
  );
}

export function ModelConfigSection() {
  const { notify } = useToast();
  const [data, setData] = useState<AdminModelsConfig | null>(null);
  const [draft, setDraft] = useState<AdminModelsDraft | null>(null);
  const [rawPricing, setRawPricing] = useState<Record<ModelPricingField, string>>({
    fast_input_per_1m_usd: "0",
    fast_output_per_1m_usd: "0",
    strong_input_per_1m_usd: "0",
    strong_output_per_1m_usd: "0",
    image_per_unit_usd: "0",
  });

  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);
  const [showApiKey, setShowApiKey] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [formError, setFormError] = useState<string | null>(null);
  const [testResult, setTestResult] = useState<AdminModelsTestResponse | null>(null);
  const [testError, setTestError] = useState<string | null>(null);

  const syncFromResponse = useCallback((res: AdminModelsConfig) => {
    setData(res);
    setDraft(makeDraftFromConfig(res));
    setRawPricing(makeRawPricing(res));
    setShowApiKey(false);
    setFormError(null);
  }, []);

  const load = useCallback(
    async (signal?: AbortSignal) => {
      setLoading(true);
      setLoadError(null);
      try {
        const res = await adminApi.getModels({ signal });
        syncFromResponse(res);
        setTestResult(null);
        setTestError(null);
      } catch (err) {
        if (isAbortError(err)) return;
        setLoadError(err instanceof Error ? err.message : "加载模型配置失败");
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

  const pricingErrors = useMemo(() => {
    const errs: Partial<Record<ModelPricingField, string>> = {};
    if (!data) return errs;
    for (const field of MODEL_PRICING_FIELDS) {
      const parsed = parsePricingInput(rawPricing[field]);
      if (!parsed.ok) {
        errs[field] = parsed.error;
      }
    }
    return errs;
  }, [data, rawPricing]);

  const hasPricingError = Object.keys(pricingErrors).length > 0;

  const baseUrlChanged = useMemo(() => {
    if (!data || !draft) return false;
    return isModelBaseUrlChanged(data, draft.base_url);
  }, [data, draft]);

  const needsReEnterApiKey = Boolean(
    baseUrlChanged && draft && draft.api_key.trim().length === 0
  );

  const patchPreview = useMemo(() => {
    if (!data || !draft) return null;
    return buildModelsPatch(data, draft);
  }, [data, draft]);

  const isDirty = useMemo(() => {
    if (!data || !draft) return false;
    if (!data.connection_env_locked) {
      if (draft.base_url.trim() !== data.base_url.trim()) return true;
      if (draft.api_key.trim() !== "") return true;
    }
    if (draft.model_fast.trim() !== data.model_fast.trim()) return true;
    if (draft.model_strong.trim() !== data.model_strong.trim()) return true;
    if (draft.model_image.trim() !== data.model_image.trim()) return true;
    if (hasPricingError) return true;
    if (
      MODEL_PRICING_FIELDS.some((field) => draft.pricing[field] !== data.pricing[field])
    ) {
      return true;
    }
    return Boolean(patchPreview && patchPreview.ok && patchPreview.hasChanges);
  }, [data, draft, hasPricingError, patchPreview]);

  function clearTestFeedback() {
    setTestResult(null);
    setTestError(null);
  }

  function handleFieldChange<K extends "base_url" | "api_key" | "model_fast" | "model_strong" | "model_image">(
    key: K,
    value: string
  ) {
    setFormError(null);
    if (key !== "model_image") {
      clearTestFeedback();
    }
    setDraft((prev) => (prev ? { ...prev, [key]: value } : prev));
  }

  function handlePricingChange(field: ModelPricingField, value: string) {
    setRawPricing((prev) => ({ ...prev, [field]: value }));
    setFormError(null);
    const parsed = parsePricingInput(value);
    if (parsed.ok) {
      setDraft((prev) =>
        prev
          ? {
              ...prev,
              pricing: {
                ...prev.pricing,
                [field]: parsed.value,
              },
            }
          : prev
      );
    }
  }

  function handleReset() {
    if (!data) return;
    syncFromResponse(data);
    clearTestFeedback();
  }

  async function handleTestConnection() {
    if (!data || !draft || testing || saving) return;

    setFormError(null);
    clearTestFeedback();

    const built = buildModelsTestPayload(data, draft);
    if (!built.ok) {
      setTestError(built.error);
      return;
    }

    setTesting(true);
    try {
      const res = await adminApi.testModelsConnection(built.payload);
      setTestResult(res);
    } catch (err) {
      setTestError(err instanceof Error ? err.message : "测试连接请求失败");
    } finally {
      setTesting(false);
    }
  }

  async function handleSave(e: FormEvent) {
    e.preventDefault();
    if (!data || !draft || saving || hasPricingError) return;

    const built = buildModelsPatch(data, draft);
    if (!built.ok) {
      setFormError(built.error);
      return;
    }
    if (!built.hasChanges) return;

    setSaving(true);
    setFormError(null);
    try {
      const updated = await adminApi.updateModels(built.patch);
      syncFromResponse(updated);
      clearTestFeedback();
      notify("模型与费率配置已保存并热生效", "success");
    } catch (err) {
      setFormError(err instanceof Error ? err.message : "保存模型配置失败");
    } finally {
      setSaving(false);
    }
  }

  if (loading && !data) {
    return (
      <div className="h-[520px] animate-pulse rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)]" />
    );
  }

  if (loadError && !data) {
    return <AdminErrorBanner message={loadError} onRetry={() => void load()} />;
  }

  if (!data || !draft) return null;

  const connLocked = data.connection_env_locked;
  const apiKeyPlaceholder = connLocked
    ? data.key_set
      ? `环境变量已注入 · 尾号 ${data.key_last4 || "****"}`
      : "由环境变量管理"
    : data.key_set
      ? `已配置 · 尾号 ${data.key_last4 || "****"}（留空保持不变）`
      : "sk-...";

  const canSave =
    !saving &&
    !hasPricingError &&
    !needsReEnterApiKey &&
    Boolean(patchPreview && patchPreview.ok && patchPreview.hasChanges);

  return (
    <form
      onSubmit={(e) => void handleSave(e)}
      className="rounded-xl border border-[var(--color-border-subtle)] bg-[var(--color-surface-1)] p-5"
    >
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--color-border-subtle)] pb-3.5">
        <div className="flex flex-wrap items-center gap-2">
          <Cpu className="h-4 w-4 text-[var(--color-text-secondary)]" aria-hidden="true" />
          <h2 className="text-[15px] font-medium text-[var(--color-text-primary)]">
            模型与费率热配置
          </h2>
          <ConnectionSourceBadge config={data} />
          {data.version > 0 && (
            <span className="rounded border border-[var(--color-border-subtle)] bg-[var(--color-surface-2)] px-1.5 py-0.5 font-mono text-[11px] tabular-nums text-[var(--color-text-muted)]">
              v{data.version}
            </span>
          )}
        </div>
        <button
          type="button"
          disabled={loading || saving || testing}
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

      {loadError && (
        <div className="mt-4">
          <AdminErrorBanner message={loadError} onRetry={() => void load()} />
        </div>
      )}

      <div className="mt-4 space-y-5">
        {/* Section 1: Connection Config */}
        <section aria-labelledby="model-conn-heading" className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h3
              id="model-conn-heading"
              className="text-[12px] font-medium tracking-wide text-[var(--color-text-secondary)] uppercase"
            >
              连接配置
            </h3>
            {connLocked && (
              <span className="inline-flex items-center gap-1 rounded-full border border-amber-500/30 bg-amber-500/10 px-2 py-0.5 text-[11px] font-medium text-amber-300">
                <Lock className="h-2.5 w-2.5" aria-hidden="true" />
                环境变量锁定
              </span>
            )}
          </div>

          {connLocked && (
            <p className="rounded-lg border border-amber-500/20 bg-amber-500/[0.06] px-3 py-2 text-[12px] leading-relaxed text-amber-200/90">
              网关与密钥由环境变量管理，模型名与费率仍可在线热切换。
            </p>
          )}

          <div className="space-y-3">
            <div className="space-y-1.5">
              <label
                htmlFor="model-base-url"
                className="text-[13px] font-medium text-[var(--color-text-primary)]"
              >
                网关地址 (Base URL)
              </label>
              <input
                id="model-base-url"
                type="url"
                disabled={connLocked || saving}
                value={draft.base_url}
                placeholder="https://api.openai.com/v1"
                onChange={(e) => handleFieldChange("base_url", e.target.value)}
                className={`${adminInputClass} font-mono text-[12.5px]`}
              />
            </div>

            <div className="space-y-1.5">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <label
                  htmlFor="model-api-key"
                  className="inline-flex items-center gap-1.5 text-[13px] font-medium text-[var(--color-text-primary)]"
                >
                  <KeyRound className="h-3.5 w-3.5 text-[var(--color-text-muted)]" aria-hidden="true" />
                  <span>API Key</span>
                </label>
                {data.key_set ? (
                  <span className="inline-flex items-center gap-1 text-[11.5px] text-emerald-300">
                    <CheckCircle2 className="h-3 w-3" aria-hidden="true" />
                    已配置 · 尾号{" "}
                    <code className="rounded bg-[var(--color-surface-sidebar)] px-1 py-0.5 font-mono text-[11px] text-[var(--color-text-primary)]">
                      {data.key_last4 || "****"}
                    </code>
                  </span>
                ) : (
                  <span className="inline-flex items-center gap-1 text-[11.5px] text-rose-300">
                    <XCircle className="h-3 w-3" aria-hidden="true" />
                    未配置
                  </span>
                )}
              </div>

              <div className="relative">
                <input
                  id="model-api-key"
                  type={showApiKey ? "text" : "password"}
                  autoComplete="new-password"
                  spellCheck={false}
                  disabled={connLocked || saving}
                  value={draft.api_key}
                  placeholder={apiKeyPlaceholder}
                  onChange={(e) => handleFieldChange("api_key", e.target.value)}
                  aria-invalid={needsReEnterApiKey}
                  className={`${adminInputClass} pr-9 font-mono text-[12.5px] ${
                    needsReEnterApiKey ? "border-amber-500/60" : ""
                  }`}
                />
                {!connLocked && draft.api_key.length > 0 && (
                  <button
                    type="button"
                    onClick={() => setShowApiKey((v) => !v)}
                    aria-label={showApiKey ? "隐藏 API Key" : "显示 API Key"}
                    className="btn-ghost absolute top-1/2 right-1 h-7 w-7 -translate-y-1/2 rounded-md"
                  >
                    {showApiKey ? (
                      <EyeOff className="h-3.5 w-3.5" aria-hidden="true" />
                    ) : (
                      <Eye className="h-3.5 w-3.5" aria-hidden="true" />
                    )}
                  </button>
                )}
              </div>

              {!connLocked && baseUrlChanged && (
                <div
                  role="status"
                  className={`flex items-center gap-1.5 rounded-lg border px-2.5 py-1.5 text-[12px] ${
                    needsReEnterApiKey
                      ? "border-amber-500/35 bg-amber-500/10 text-amber-200"
                      : "border-emerald-500/25 bg-emerald-500/10 text-emerald-200"
                  }`}
                >
                  {needsReEnterApiKey ? (
                    <>
                      <AlertTriangle className="h-3.5 w-3.5 shrink-0 text-amber-300" aria-hidden="true" />
                      <span>修改网关地址时必须重新填写 API Key</span>
                    </>
                  ) : (
                    <>
                      <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-emerald-300" aria-hidden="true" />
                      <span>已重新填写 API Key，将随新网关地址一并保存</span>
                    </>
                  )}
                </div>
              )}

              {(data.allow_private_base_url || data.allow_insecure_base_url) && (
                <p className="text-[11.5px] text-[var(--color-text-muted)]">
                  服务端策略：
                  {[
                    data.allow_private_base_url ? "允许内网/私网地址" : null,
                    data.allow_insecure_base_url ? "允许 HTTP 明文地址" : null,
                  ]
                    .filter(Boolean)
                    .join(" · ")}
                </p>
              )}
            </div>
          </div>
        </section>

        {/* Section 2: Model Slots */}
        <section
          aria-labelledby="model-slots-heading"
          className="space-y-3 border-t border-[var(--color-border-subtle)] pt-4"
        >
          <h3
            id="model-slots-heading"
            className="text-[12px] font-medium tracking-wide text-[var(--color-text-secondary)] uppercase"
          >
            模型槽位
          </h3>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div className="space-y-1.5">
              <label
                htmlFor="model-slot-fast"
                className="text-[13px] font-medium text-[var(--color-text-primary)]"
              >
                快模型 (Fast)
              </label>
              <input
                id="model-slot-fast"
                type="text"
                spellCheck={false}
                disabled={saving}
                value={draft.model_fast}
                placeholder="例如 gpt-4o-mini"
                onChange={(e) => handleFieldChange("model_fast", e.target.value)}
                className={`${adminInputClass} font-mono text-[12.5px]`}
              />
            </div>

            <div className="space-y-1.5">
              <label
                htmlFor="model-slot-strong"
                className="text-[13px] font-medium text-[var(--color-text-primary)]"
              >
                强模型 (Strong)
              </label>
              <input
                id="model-slot-strong"
                type="text"
                spellCheck={false}
                disabled={saving}
                value={draft.model_strong}
                placeholder="例如 claude-sonnet-4-5"
                onChange={(e) => handleFieldChange("model_strong", e.target.value)}
                className={`${adminInputClass} font-mono text-[12.5px]`}
              />
            </div>
          </div>

          <div className="space-y-1.5">
            <label
              htmlFor="model-slot-image"
              className="text-[13px] font-medium text-[var(--color-text-primary)]"
            >
              生图模型 (Image)
            </label>
            <input
              id="model-slot-image"
              type="text"
              spellCheck={false}
              disabled={saving}
              value={draft.model_image}
              placeholder="off"
              onChange={(e) => handleFieldChange("model_image", e.target.value)}
              className={`${adminInputClass} font-mono text-[12.5px]`}
            />
            <p className="text-[12px] text-[var(--color-text-muted)]">
              填 <code className="rounded bg-[var(--color-surface-2)] px-1 py-0.5 font-mono text-[11.5px] text-[var(--color-text-secondary)]">off</code> 可关闭概念图生成。
            </p>
          </div>
        </section>

        {/* Section 3: Pricing */}
        <section
          aria-labelledby="model-pricing-heading"
          className="space-y-3 border-t border-[var(--color-border-subtle)] pt-4"
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h3
              id="model-pricing-heading"
              className="text-[12px] font-medium tracking-wide text-[var(--color-text-secondary)] uppercase"
            >
              积分美元费率
            </h3>
            <span className="font-mono text-[11.5px] text-[var(--color-text-muted)]">
              1 积分 = $0.01 USD
            </span>
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            {PRICING_FIELDS_META.map((item) => {
              const fieldError = pricingErrors[item.key];
              return (
                <div key={item.key} className="space-y-1">
                  <div className="flex items-center justify-between gap-2">
                    <label
                      htmlFor={`pricing-${item.key}`}
                      className="text-[12.5px] font-medium text-[var(--color-text-primary)]"
                    >
                      {item.label}
                    </label>
                    <span className="font-mono text-[11px] text-[var(--color-text-muted)]">
                      {item.unit}
                    </span>
                  </div>
                  <input
                    id={`pricing-${item.key}`}
                    type="text"
                    inputMode="decimal"
                    disabled={saving}
                    value={rawPricing[item.key]}
                    onChange={(e) => handlePricingChange(item.key, e.target.value)}
                    aria-invalid={Boolean(fieldError)}
                    className={`${adminInputClass} h-8.5 font-mono text-[12.5px] tabular-nums ${
                      fieldError ? "border-rose-500/60" : ""
                    }`}
                  />
                  {fieldError && (
                    <p className="text-[11.5px] text-rose-300">{fieldError}</p>
                  )}
                </div>
              );
            })}
          </div>
        </section>
      </div>

      {/* Inline Test Result & Error Feedback */}
      {testResult && (
        <div
          role="status"
          className={`mt-4 rounded-lg border px-3 py-2 text-[12.5px] ${
            testResult.ok
              ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-200"
              : "border-rose-500/30 bg-rose-500/10 text-rose-200"
          }`}
        >
          {testResult.ok ? (
            <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
              <span className="inline-flex items-center gap-1.5 font-medium text-emerald-300">
                <CheckCircle2 className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                连接正常 · {testResult.latency_ms}ms · HTTP {testResult.http_status}
              </span>
              {!testResult.model_found && (
                <span className="text-[12px] text-amber-200/90">
                  （网关未在模型列表中返回所填模型名，部分兼容接口仍可正常调用）
                </span>
              )}
            </div>
          ) : (
            <div className="flex items-start gap-2">
              <XCircle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-rose-400" aria-hidden="true" />
              <span className="break-words">
                {testResult.error || "连接测试失败"}
                {testResult.http_status > 0 ? ` · HTTP ${testResult.http_status}` : ""}
                {testResult.latency_ms > 0 ? ` · ${testResult.latency_ms}ms` : ""}
              </span>
            </div>
          )}
        </div>
      )}

      {testError && (
        <div
          role="alert"
          className="mt-4 flex items-start gap-2 rounded-lg border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-[12.5px] text-rose-200"
        >
          <XCircle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-rose-400" aria-hidden="true" />
          <span className="break-words">{testError}</span>
        </div>
      )}

      {formError && (
        <div
          role="alert"
          className="mt-4 rounded-lg border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-[12.5px] text-rose-200"
        >
          {formError}
        </div>
      )}

      {/* Action Bar */}
      <div className="mt-6 flex flex-wrap items-center justify-between gap-3 border-t border-[var(--color-border-subtle)] pt-4">
        <span className="text-[12px] text-[var(--color-text-muted)]">
          {isDirty ? "有未保存更改，保存后对新发起的构建立即生效" : "当前与服务端生效配置一致"}
        </span>

        <div className="flex flex-wrap items-center gap-2">
          {isDirty && (
            <button
              type="button"
              disabled={saving || testing}
              onClick={handleReset}
              className="btn-secondary h-8.5 rounded-lg px-3 text-[12.5px]"
            >
              <RotateCcw className="h-3.5 w-3.5" aria-hidden="true" />
              重置
            </button>
          )}
          <button
            type="button"
            disabled={testing || saving || needsReEnterApiKey}
            onClick={() => void handleTestConnection()}
            className="btn-secondary h-8.5 rounded-lg px-3.5 text-[12.5px]"
          >
            {testing ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
            ) : (
              <PlugZap className="h-3.5 w-3.5" aria-hidden="true" />
            )}
            测试连接
          </button>
          <button
            type="submit"
            disabled={!canSave}
            className="btn-primary h-8.5 rounded-lg px-4 text-[13px]"
          >
            {saving ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
            ) : (
              <Save className="h-3.5 w-3.5" aria-hidden="true" />
            )}
            保存并热生效
          </button>
        </div>
      </div>
    </form>
  );
}
