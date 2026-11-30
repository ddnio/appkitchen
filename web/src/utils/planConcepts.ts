import type {
  EngineEvent,
  PendingPlan,
  PlanConcept,
  PlanConceptImageStatus,
  ThemeSpec,
} from "../types";

export const CONCEPT_EVENT_NAMES = new Set([
  "concepts_ready",
  "concept_image_ready",
  "concept_image_failed",
  "concepts_failed",
]);

const IMAGE_STATUSES = new Set<PlanConceptImageStatus>(["pending", "ready", "failed", "disabled"]);

function asRecord(v: unknown): Record<string, unknown> {
  return v && typeof v === "object" && !Array.isArray(v) ? (v as Record<string, unknown>) : {};
}

function asString(v: unknown): string {
  return typeof v === "string" ? v.trim() : "";
}

/** Normalizes one untrusted concept JSON object; returns null when id/name are missing. */
export function parsePlanConcept(raw: unknown): PlanConcept | null {
  const obj = asRecord(raw);
  const id = asString(obj.id);
  const name = asString(obj.name);
  if (!id || !name) return null;
  const themeObj = asRecord(obj.theme);
  const theme: ThemeSpec = {};
  for (const key of ["preset", "accent", "radius", "font", "density"] as const) {
    const val = asString(themeObj[key]);
    if (val) theme[key] = val;
  }
  const status = asString(obj.image_status) as PlanConceptImageStatus;
  const imageUrl = asString(obj.image_url);
  return {
    id,
    name,
    style_direction: asString(obj.style_direction),
    theme,
    ...(IMAGE_STATUSES.has(status) ? { image_status: status } : {}),
    ...(imageUrl ? { image_url: imageUrl } : {}),
  };
}

/** CUSTOM events carry `{ name, value }`; tolerate fields at the payload top level too. */
function readConceptEvent(ev: EngineEvent): { name: string; value: Record<string, unknown> } | null {
  if (ev.type !== "CUSTOM" || !ev.payload) return null;
  const name = asString(ev.payload.name);
  if (!CONCEPT_EVENT_NAMES.has(name)) return null;
  const nested = asRecord(ev.payload.value);
  return { name, value: Object.keys(nested).length > 0 ? nested : ev.payload };
}

function isTerminalImage(c: PlanConcept): boolean {
  return c.image_status === "ready" || c.image_status === "failed" || c.image_status === "disabled";
}

/**
 * Overlay concept SSE events (`concepts_ready`, `concepts_failed`, `concept_image_ready`,
 * `concept_image_failed`)
 * for `plan.run_id` onto the plan hydrated from `GET /api/projects/:id`. Works for both live
 * SSE and full event replay after reload; never touches `plan.spec` identity, and returns the
 * original object when nothing applies.
 */
export function applyConceptEvents(plan: PendingPlan, events: EngineEvent[]): PendingPlan {
  let concepts = plan.concepts;
  let status = plan.concepts_status;
  let changed = false;

  // Go omits a nil `theme`; normalize hydrated snapshots so callers can rely on `theme` existing.
  if (concepts?.some((c) => !c || typeof c.theme !== "object" || c.theme === null)) {
    concepts = concepts.map(parsePlanConcept).filter((c): c is PlanConcept => c !== null);
    changed = true;
  }

  for (const ev of events) {
    const parsed = readConceptEvent(ev);
    if (!parsed) continue;
    const { name, value } = parsed;
    if (asString(value.plan_run_id) !== plan.run_id) continue;

    if (name === "concepts_failed") {
      // Ideator gave up: leave skeletons for the honest planner card (keep any concepts we have).
      if (!concepts || concepts.length === 0) {
        status = "failed";
        changed = true;
      }
      continue;
    }

    if (name === "concepts_ready") {
      const incoming = (Array.isArray(value.concepts) ? value.concepts : [])
        .map(parsePlanConcept)
        .filter((c): c is PlanConcept => c !== null);
      if (incoming.length === 0) continue;
      const existing = new Map((concepts ?? []).map((c) => [c.id, c]));
      concepts = incoming.map((c) => {
        const prev = existing.get(c.id);
        // A persisted snapshot may already know the image finished; never regress it to pending.
        if (prev && isTerminalImage(prev) && (!c.image_status || c.image_status === "pending")) {
          return { ...c, image_status: prev.image_status, ...(prev.image_url ? { image_url: prev.image_url } : {}) };
        }
        return c;
      });
      status = "ready";
      changed = true;
      continue;
    }

    const conceptId = asString(value.concept_id);
    if (!conceptId || !concepts) continue;
    const imageUrl = asString(value.image_url);
    concepts = concepts.map((c) => {
      if (c.id !== conceptId) return c;
      if (name === "concept_image_ready") {
        return imageUrl ? { ...c, image_status: "ready", image_url: imageUrl } : c;
      }
      return c.image_status === "ready" ? c : { ...c, image_status: "failed" };
    });
    changed = true;
  }

  if (!changed) return plan;
  return {
    ...plan,
    ...(concepts ? { concepts } : {}),
    ...(status ? { concepts_status: status } : {}),
  };
}

export interface BuildRunFlagsInput {
  planGate: boolean;
  isWaitingPlanApproval?: boolean;
  hasVersions: boolean;
  autoPlan: boolean;
}

/**
 * Single source of truth for plan_gate / auto_plan flags across every WorkspacePage
 * run entry (initial prompt, chat send, clarify submit, and interrupted-run retry).
 */
export function buildRunFlags(
  input: BuildRunFlagsInput
): { plan_gate: true } | { auto_plan: boolean } | Record<string, never> {
  const forcePlanGate = input.planGate || (Boolean(input.isWaitingPlanApproval) && !input.hasVersions);
  if (forcePlanGate) return { plan_gate: true };
  if (!input.hasVersions) return { auto_plan: input.autoPlan };
  return {};
}
