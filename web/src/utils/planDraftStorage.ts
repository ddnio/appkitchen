import type { Feature } from "../types";
import type { PlanDraftState } from "../components/workspace/PlanApprovalCard";

const KEY_PREFIX = "appkitchen_plan_draft:";

export function planDraftStorageKey(projectId: string, runId: string): string {
  return `${KEY_PREFIX}${projectId}:${runId}`;
}

function getStorage(): Storage | null {
  try {
    return typeof sessionStorage === "undefined" ? null : sessionStorage;
  } catch {
    return null;
  }
}

function optionalString(v: unknown): string | undefined {
  return typeof v === "string" && v ? v : undefined;
}

/** Validates an untrusted stored draft; returns null unless it is a well-formed draft for `runId`. */
export function parseStoredPlanDraft(raw: string | null, runId: string): PlanDraftState | null {
  if (!raw) return null;
  let obj: Record<string, unknown>;
  try {
    const parsed: unknown = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return null;
    obj = parsed as Record<string, unknown>;
  } catch {
    return null;
  }
  if (obj.runId !== runId || !Array.isArray(obj.features)) return null;
  const features: Feature[] = [];
  for (const f of obj.features) {
    if (!f || typeof f !== "object") return null;
    const rec = f as Record<string, unknown>;
    if (typeof rec.id !== "string" || typeof rec.title !== "string") return null;
    features.push({ id: rec.id, title: rec.title, desc: typeof rec.desc === "string" ? rec.desc : "" });
  }
  const themeRadius = optionalString(obj.themeRadius);
  const themeFont = optionalString(obj.themeFont);
  const themeDensity = optionalString(obj.themeDensity);
  return {
    runId,
    features,
    themePreset: typeof obj.themePreset === "string" ? obj.themePreset : "",
    ...(themeRadius ? { themeRadius } : {}),
    ...(themeFont ? { themeFont } : {}),
    ...(themeDensity ? { themeDensity } : {}),
    themeTouched: obj.themeTouched === true,
    conceptId: typeof obj.conceptId === "string" ? obj.conceptId : "",
    customPalette: obj.customPalette === true,
    note: typeof obj.note === "string" ? obj.note : "",
  };
}

export function loadPlanDraft(projectId: string, runId: string): PlanDraftState | null {
  const storage = getStorage();
  if (!storage || !projectId || !runId) return null;
  try {
    return parseStoredPlanDraft(storage.getItem(planDraftStorageKey(projectId, runId)), runId);
  } catch {
    return null;
  }
}

export function savePlanDraft(projectId: string, draft: PlanDraftState): void {
  const storage = getStorage();
  if (!storage || !projectId || !draft.runId) return;
  try {
    storage.setItem(planDraftStorageKey(projectId, draft.runId), JSON.stringify(draft));
  } catch {
    // Quota / private mode: persistence is best-effort.
  }
}

/** Removes this project's stored drafts, except the one for `keepRunId` when given. */
export function clearPlanDrafts(projectId: string, keepRunId?: string): void {
  const storage = getStorage();
  if (!storage || !projectId) return;
  try {
    const prefix = `${KEY_PREFIX}${projectId}:`;
    const keep = keepRunId ? planDraftStorageKey(projectId, keepRunId) : null;
    const doomed: string[] = [];
    for (let i = 0; i < storage.length; i += 1) {
      const key = storage.key(i);
      if (key && key.startsWith(prefix) && key !== keep) doomed.push(key);
    }
    for (const key of doomed) storage.removeItem(key);
  } catch {
    // Ignore storage errors.
  }
}
