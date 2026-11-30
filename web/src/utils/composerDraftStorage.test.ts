import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  composerDraftAfterSend,
  finishSendingComposerDraft,
  loadComposerDraft,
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
    finishSendingComposerDraft("p_no_storage", "增加搜索", true);
    expect(loadComposerDraft("p_no_storage")).toBe("");
  });

  it("lets a newly mounted composer observe the result of an earlier request", () => {
    saveComposerDraft("p_a", "增加搜索");
    saveComposerDraft("p_b", "支持中文");
    const onChange = vi.fn();
    const unsubscribe = subscribeToComposerDrafts(onChange);

    finishSendingComposerDraft("p_a", "增加搜索", false);
    expect(loadComposerDraft("p_a")).toBe("增加搜索");
    expect(onChange).not.toHaveBeenCalled();

    finishSendingComposerDraft("p_a", "增加搜索", true);
    expect(onChange).toHaveBeenCalledOnce();
    expect(loadComposerDraft("p_a")).toBe("");
    expect(loadComposerDraft("p_b")).toBe("支持中文");
    unsubscribe();
  });
});

describe("composerDraftAfterSend", () => {
  it("clears an accepted draft, including whitespace omitted from the request", () => {
    expect(composerDraftAfterSend("  增加搜索  ", "  增加搜索  ", true)).toBe("");
  });

  it("preserves the full draft when the request fails", () => {
    expect(composerDraftAfterSend("  增加搜索  ", "  增加搜索  ", false)).toBe("  增加搜索  ");
  });

  it("preserves edits made after submitting a draft", () => {
    expect(composerDraftAfterSend("再加筛选", "增加搜索", true)).toBe("再加筛选");
  });
});
