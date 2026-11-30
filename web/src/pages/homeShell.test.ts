import { describe, expect, it } from "vitest";
import { isTransientAuthError, userInitial } from "../contexts/AuthContext";
import { previewEmptyHint, previewEmptyTitle } from "../components/workspace/PreviewTab";
import { exploreHref } from "../components/home/ShowcaseCard";
import { embeddedAppSrc, explorePageErrorMessage, standaloneAppHref } from "./ExploreAppPage";
import { parseDashboardTab, resolveHomeView } from "./HomePage";
import { ApiError } from "../api/client";
import type { AuthUser } from "../types";

const user: AuthUser = {
  id: "usr_1",
  email: "nova@example.com",
  name: "nova",
  created_at: "2026-11-29T00:00:00Z",
};

describe("resolveHomeView", () => {
  it("switches strictly on the authenticated user, never on project count", () => {
    expect(resolveHomeView(null, false)).toBe("landing");
    expect(resolveHomeView(user, false)).toBe("dashboard");
  });

  it("lets a logged-in user peek the public landing via /landing", () => {
    expect(resolveHomeView(user, true)).toBe("landing");
    expect(resolveHomeView(null, true)).toBe("landing");
  });
});

describe("showcase navigation helpers", () => {
  it("routes cards in-app and embeds the published app without double chrome", () => {
    expect(exploreHref("coffee-pos")).toBe("/explore/coffee-pos");
    expect(embeddedAppSrc("coffee-pos")).toBe("/app/coffee-pos?embed=1");
    expect(standaloneAppHref("a b")).toBe("/app/a%20b");
  });

  it("maps 404 to a friendly message", () => {
    expect(explorePageErrorMessage(new ApiError(404, "not found"))).toBe("这个作品不存在或已下线");
    expect(explorePageErrorMessage(new Error("boom"))).toBe("boom");
  });
});

describe("userInitial", () => {
  it("uses the first character of the name, falling back to email", () => {
    expect(userInitial(user)).toBe("N");
    expect(userInitial({ name: "", email: "zed@x.co" })).toBe("Z");
    expect(userInitial({ name: "小明", email: "a@b.co" })).toBe("小");
    expect(userInitial(null)).toBe("?");
  });
});

describe("dashboard tab URL sync", () => {
  it("parses ?tab= with home as the default", () => {
    expect(parseDashboardTab(null)).toBe("home");
    expect(parseDashboardTab("explore")).toBe("explore");
    expect(parseDashboardTab("projects")).toBe("projects");
    expect(parseDashboardTab("bogus")).toBe("home");
  });
});

describe("auth refresh error classification", () => {
  it("treats network/5xx failures as transient so a signed-in user is kept", () => {
    expect(isTransientAuthError(new ApiError(0, "offline"))).toBe(true);
    expect(isTransientAuthError(new ApiError(502, "bad gateway"))).toBe(true);
    expect(isTransientAuthError(new ApiError(404, "no auth routes"))).toBe(false);
    expect(isTransientAuthError(new ApiError(401, "unauthorized"))).toBe(false);
  });
});

describe("preview empty state", () => {
  it("explains a stopped run instead of the generic waiting copy", () => {
    expect(previewEmptyTitle(false, true)).toBe("本轮构建已停止");
    expect(previewEmptyHint(false, true)).toBe("可在左侧补充想法后继续生成");
    expect(previewEmptyTitle(false, false)).toBe("等待构建应用");
    expect(previewEmptyTitle(true, true)).toBe("正在构建应用预览…");
  });
});
