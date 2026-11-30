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

/** A response may only clear the draft it actually submitted. */
export function composerDraftAfterSend(current: string, submitted: string, accepted: boolean): string {
  return accepted && current === submitted ? "" : current;
}

export function finishSendingComposerDraft(projectId: string, submitted: string, accepted: boolean): void {
  const current = loadComposerDraft(projectId);
  const remaining = composerDraftAfterSend(current, submitted, accepted);
  if (remaining !== current) saveComposerDraft(projectId, remaining);
}
