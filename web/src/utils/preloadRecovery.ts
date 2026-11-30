export const PRELOAD_RELOAD_KEY = "appkitchen_preload_reload_at";
export const PRELOAD_RELOAD_COOLDOWN_MS = 30_000;

/**
 * Decide whether a stale-chunk `vite:preloadError` should trigger a one-time reload.
 * Records the attempt in sessionStorage so a persistently broken deploy can't loop reloads;
 * returns false when storage is unavailable (no safe loop guard → no auto reload).
 */
export function shouldReloadForPreloadError(storage: Storage | null, now = Date.now()): boolean {
  if (!storage) return false;
  try {
    const last = Number(storage.getItem(PRELOAD_RELOAD_KEY) ?? "0");
    if (Number.isFinite(last) && now - last < PRELOAD_RELOAD_COOLDOWN_MS) return false;
    storage.setItem(PRELOAD_RELOAD_KEY, String(now));
    return true;
  } catch {
    return false;
  }
}

export function installPreloadErrorRecovery(win: Window = window): void {
  win.addEventListener("vite:preloadError", (event) => {
    let storage: Storage | null = null;
    try {
      storage = win.sessionStorage;
    } catch {
      storage = null;
    }
    if (shouldReloadForPreloadError(storage)) {
      event.preventDefault();
      win.location.reload();
    }
  });
}
