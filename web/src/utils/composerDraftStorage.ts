const KEY_PREFIX = "appkitchen_composer_draft:";
const inMemoryDrafts = new Map<string, string>();
const listeners = new Set<() => void>();
let pagehideGeneration = 0;

// Returning from the back-forward cache can start new sends without reviving older callbacks.
if (typeof window !== "undefined") {
  window.addEventListener("pagehide", () => { pagehideGeneration += 1; });
}

export function getComposerDraftPageGeneration(): number {
  return pagehideGeneration;
}

export function subscribeToComposerDrafts(listener: () => void): () => void {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}

export function loadComposerDraft(projectId: string): string {
  if (!projectId) return "";
  const inMemoryDraft = inMemoryDrafts.get(projectId);
  if (inMemoryDraft !== undefined) return inMemoryDraft;
  try {
    return sessionStorage.getItem(`${KEY_PREFIX}${projectId}`) ?? "";
  } catch {
    return "";
  }
}

export function saveComposerDraft(projectId: string, draft: string): void {
  if (!projectId) return;
  try {
    const key = `${KEY_PREFIX}${projectId}`;
    if (draft) {
      sessionStorage.setItem(key, draft);
    } else {
      sessionStorage.removeItem(key);
    }
    inMemoryDrafts.delete(projectId);
  } catch {
    inMemoryDrafts.set(projectId, draft);
  }
  for (const listener of listeners) listener();
}

export function composerDraftAfterFailedSend(submitted: string, current: string, pageLeft = false): string {
  if (pageLeft) return current;
  return current ? `${submitted}\n${current}` : submitted;
}

export function restoreComposerDraft(projectId: string, submitted: string, requestGeneration: number): void {
  const current = loadComposerDraft(projectId);
  const restored = composerDraftAfterFailedSend(submitted, current, requestGeneration !== pagehideGeneration);
  if (restored !== current) saveComposerDraft(projectId, restored);
}
