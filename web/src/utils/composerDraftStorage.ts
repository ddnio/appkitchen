const KEY_PREFIX = "appkitchen_composer_draft:";
const inMemoryDrafts = new Map<string, string>();
const listeners = new Set<() => void>();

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

export function composerDraftAfterFailedSend(submitted: string, current: string): string {
  return current ? `${submitted}\n${current}` : submitted;
}

export function restoreComposerDraft(projectId: string, submitted: string): void {
  saveComposerDraft(projectId, composerDraftAfterFailedSend(submitted, loadComposerDraft(projectId)));
}
