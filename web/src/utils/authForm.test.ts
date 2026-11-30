import { describe, expect, it } from "vitest";
import { ApiError } from "../api/client";
import { authErrorMessage, hasAuthFormErrors, summarizePrompt, validateAuthForm } from "./authForm";

describe("validateAuthForm", () => {
  it("requires a well-formed email and a password", () => {
    expect(validateAuthForm({ mode: "login", email: "", password: "" })).toEqual({
      email: "请输入邮箱",
      password: "请输入密码",
    });
    expect(validateAuthForm({ mode: "login", email: "nope", password: "x" }).email).toBe(
      "邮箱格式不正确"
    );
  });

  it("enforces ≥8 char passwords only on register", () => {
    expect(validateAuthForm({ mode: "login", email: "a@b.co", password: "short" })).toEqual({});
    expect(validateAuthForm({ mode: "register", email: "a@b.co", password: "short" }).password).toBe(
      "密码至少 8 位"
    );
    const ok = validateAuthForm({ mode: "register", email: " a@b.co ", password: "longenough" });
    expect(hasAuthFormErrors(ok)).toBe(false);
  });

  it("counts password length in code points and caps UTF-8 bytes like the backend", () => {
    // 4 emoji = 8 UTF-16 units but only 4 code points: too short.
    expect(
      validateAuthForm({ mode: "register", email: "a@b.co", password: "😀😀😀😀" }).password
    ).toBe("密码至少 8 位");
    // 8 emoji = 8 code points, 32 bytes: fine.
    expect(
      validateAuthForm({ mode: "register", email: "a@b.co", password: "😀".repeat(8) }).password
    ).toBeUndefined();
    // 43 CJK chars = 129 UTF-8 bytes: too long, on both register and login.
    const long = "密".repeat(43);
    expect(validateAuthForm({ mode: "register", email: "a@b.co", password: long }).password).toBe(
      "密码过长，请控制在 128 字节以内"
    );
    expect(validateAuthForm({ mode: "login", email: "a@b.co", password: long }).password).toBe(
      "密码过长，请控制在 128 字节以内"
    );
    expect(
      validateAuthForm({ mode: "register", email: "a@b.co", password: "a".repeat(128) }).password
    ).toBeUndefined();
  });

  it("limits display names to 40 characters", () => {
    const errors = validateAuthForm({
      mode: "register",
      email: "a@b.co",
      password: "longenough",
      name: "名".repeat(41),
    });
    expect(errors.name).toBe("昵称最多 40 个字");
  });
});

describe("authErrorMessage", () => {
  it("maps backend codes to clear Chinese copy", () => {
    expect(authErrorMessage(new ApiError(401, "x", "invalid_credentials"), "login")).toBe(
      "邮箱或密码不正确"
    );
    expect(authErrorMessage(new ApiError(409, "x", "email_taken"), "register")).toBe(
      "该邮箱已注册，请直接登录"
    );
    // weak_password keeps the backend's specific reason (too short vs. too long)
    expect(
      authErrorMessage(new ApiError(400, "密码长度不能超过 128 字节", "weak_password"), "register")
    ).toBe("密码长度不能超过 128 字节");
    expect(authErrorMessage(new ApiError(400, "", "weak_password"), "register")).toBe(
      "密码至少 8 位"
    );
  });

  it("falls back on status codes and messages", () => {
    expect(authErrorMessage(new ApiError(401, "Unauthorized"), "login")).toBe("邮箱或密码不正确");
    expect(authErrorMessage(new ApiError(500, "服务器错误"), "login")).toBe("服务器错误");
    expect(authErrorMessage(null, "register")).toBe("注册失败，请稍后重试");
  });
});

describe("summarizePrompt", () => {
  it("collapses whitespace and truncates long prompts", () => {
    expect(summarizePrompt("  做一个\n记账本  ")).toBe("做一个 记账本");
    expect(summarizePrompt("一".repeat(40), 10)).toBe(`${"一".repeat(10)}…`);
  });
});
