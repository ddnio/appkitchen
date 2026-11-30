import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  composerDraftAfterFailedSend,
  getComposerDraftPageGeneration,
  loadComposerDraft,
  restoreComposerDraft,
  saveComposerDraft,
  subscribeToComposerDrafts,
} from "./composerDraftStorage";

describe("composer draft session storage", () => {
  beforeEach(() => {
    const items = new Map<string, string>();
    vi.stubGlobal("sessionStorage", {
      getItem: (key: string) => items.get(key) ?? null,
      setItem: (key: string, value: string) => items.set(key, value),
      removeItem: (key: string) => items.delete(key),
    });
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("round-trips untrimmed text in separate project drafts", () => {
    saveComposerDraft("p_a", "  增加搜索\n支持中文  ");
    saveComposerDraft("p_b", "改背景颜色");

    expect(loadComposerDraft("p_a")).toBe("  增加搜索\n支持中文  ");
    expect(loadComposerDraft("p_b")).toBe("改背景颜色");
    expect(loadComposerDraft("p_c")).toBe("");
  });

  it("removes an empty draft without affecting other projects", () => {
    saveComposerDraft("p_a", "已发送");
    saveComposerDraft("p_b", "还在编辑");
    saveComposerDraft("p_a", "");

    expect(sessionStorage.getItem("appkitchen_composer_draft:p_a")).toBeNull();
    expect(loadComposerDraft("p_b")).toBe("还在编辑");
  });

  it("keeps the draft in memory when session storage is unavailable", () => {
    vi.stubGlobal("sessionStorage", undefined);
    expect(() => saveComposerDraft("p_no_storage", "增加搜索")).not.toThrow();
    expect(loadComposerDraft("p_no_storage")).toBe("增加搜索");
    saveComposerDraft("p_no_storage", "");
    expect(loadComposerDraft("p_no_storage")).toBe("");
  });

  it("clears on submit and lets a newly mounted composer observe a failed send", () => {
    saveComposerDraft("p_a", "增加搜索");
    saveComposerDraft("p_b", "支持中文");
    saveComposerDraft("p_a", "");
    expect(loadComposerDraft("p_a")).toBe("");
    saveComposerDraft("p_a", "加筛选");
    const onChange = vi.fn();
    const unsubscribe = subscribeToComposerDrafts(onChange);

    restoreComposerDraft("p_a", "增加搜索", getComposerDraftPageGeneration());
    expect(onChange).toHaveBeenCalledOnce();
    expect(loadComposerDraft("p_a")).toBe("增加搜索\n加筛选");
    expect(loadComposerDraft("p_b")).toBe("支持中文");
    unsubscribe();
  });
});

describe("composerDraftAfterFailedSend", () => {
  it("restores the submitted draft verbatim when the composer is empty", () => {
    expect(composerDraftAfterFailedSend("  增加搜索  ", "")).toBe("  增加搜索  ");
  });

  it("prepends the submitted draft to edits made while the request was pending", () => {
    expect(composerDraftAfterFailedSend("增加搜索", "再加筛选")).toBe("增加搜索\n再加筛选");
  });

  it("keeps the current draft when the document left before the request failed", () => {
    expect(composerDraftAfterFailedSend("增加搜索", "", true)).toBe("");
    expect(composerDraftAfterFailedSend("增加搜索", "再加筛选", true)).toBe("再加筛选");
  });
});
