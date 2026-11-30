import { describe, expect, it } from "vitest";
import {
  PRELOAD_RELOAD_COOLDOWN_MS,
  PRELOAD_RELOAD_KEY,
  shouldReloadForPreloadError,
} from "./preloadRecovery";

function memoryStorage(): Storage {
  const map = new Map<string, string>();
  return {
    get length() {
      return map.size;
    },
    clear: () => map.clear(),
    getItem: (k) => map.get(k) ?? null,
    key: (i) => Array.from(map.keys())[i] ?? null,
    removeItem: (k) => void map.delete(k),
    setItem: (k, v) => void map.set(k, v),
  };
}

describe("vite:preloadError reload guard", () => {
  it("reloads once, then refuses within the cooldown window to avoid reload loops", () => {
    const storage = memoryStorage();
    expect(shouldReloadForPreloadError(storage, 1_000_000)).toBe(true);
    expect(storage.getItem(PRELOAD_RELOAD_KEY)).toBe("1000000");
    expect(shouldReloadForPreloadError(storage, 1_000_000 + 5_000)).toBe(false);
    expect(shouldReloadForPreloadError(storage, 1_000_000 + PRELOAD_RELOAD_COOLDOWN_MS + 1)).toBe(true);
  });

  it("never reloads without sessionStorage (no loop guard available)", () => {
    expect(shouldReloadForPreloadError(null)).toBe(false);
  });
});
