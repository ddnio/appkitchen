import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { PlanDraftState } from "../components/workspace/PlanApprovalCard";
import {
  clearPlanDrafts,
  loadPlanDraft,
  parseStoredPlanDraft,
  planDraftStorageKey,
  savePlanDraft,
} from "./planDraftStorage";

class MemoryStorage implements Storage {
  private map = new Map<string, string>();
  get length() {
    return this.map.size;
  }
  clear() {
    this.map.clear();
  }
  getItem(key: string) {
    return this.map.has(key) ? this.map.get(key)! : null;
  }
  key(index: number) {
    return Array.from(this.map.keys())[index] ?? null;
  }
  removeItem(key: string) {
    this.map.delete(key);
  }
  setItem(key: string, value: string) {
    this.map.set(key, value);
  }
}

const DRAFT: PlanDraftState = {
  runId: "run_ab12",
  features: [{ id: "F1", title: "作品墙", desc: "瀑布流展示" }],
  themePreset: "",
  themeTouched: false,
  conceptId: "c2",
  customPalette: false,
  note: "背景更明亮一些",
};

describe("plan draft sessionStorage persistence", () => {
  let storage: MemoryStorage;
  beforeEach(() => {
    storage = new MemoryStorage();
    vi.stubGlobal("sessionStorage", storage);
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("round-trips a draft under appkitchen_plan_draft:<project>:<run>", () => {
    savePlanDraft("p_1", DRAFT);
    expect(storage.getItem(planDraftStorageKey("p_1", "run_ab12"))).not.toBeNull();
    expect(planDraftStorageKey("p_1", "run_ab12")).toBe("appkitchen_plan_draft:p_1:run_ab12");
    expect(loadPlanDraft("p_1", "run_ab12")).toEqual(DRAFT);
    expect(loadPlanDraft("p_1", "run_other")).toBeNull();
    expect(loadPlanDraft("p_2", "run_ab12")).toBeNull();
  });

  it("clears stale runs (keeping the active one) and everything after approval", () => {
    savePlanDraft("p_1", DRAFT);
    savePlanDraft("p_1", { ...DRAFT, runId: "run_new" });
    savePlanDraft("p_2", DRAFT);
    clearPlanDrafts("p_1", "run_new");
    expect(loadPlanDraft("p_1", "run_ab12")).toBeNull();
    expect(loadPlanDraft("p_1", "run_new")?.runId).toBe("run_new");
    clearPlanDrafts("p_1");
    expect(loadPlanDraft("p_1", "run_new")).toBeNull();
    expect(loadPlanDraft("p_2", "run_ab12")).toEqual(DRAFT);
  });

  it("rejects malformed or mismatched payloads", () => {
    expect(parseStoredPlanDraft("not json", "run_ab12")).toBeNull();
    expect(parseStoredPlanDraft(JSON.stringify({ ...DRAFT, runId: "run_x" }), "run_ab12")).toBeNull();
    expect(parseStoredPlanDraft(JSON.stringify({ ...DRAFT, features: [{ id: 1 }] }), "run_ab12")).toBeNull();
  });

  it("is a silent no-op when sessionStorage is unavailable", () => {
    vi.stubGlobal("sessionStorage", undefined);
    expect(() => savePlanDraft("p_1", DRAFT)).not.toThrow();
    expect(loadPlanDraft("p_1", "run_ab12")).toBeNull();
    expect(() => clearPlanDrafts("p_1")).not.toThrow();
  });
});
