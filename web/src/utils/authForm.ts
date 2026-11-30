import { ApiError } from "../api/client";

export type AuthFormMode = "login" | "register";

export interface AuthFormValues {
  mode: AuthFormMode;
  email: string;
  password: string;
  name?: string;
}

export interface AuthFormErrors {
  email?: string;
  password?: string;
  name?: string;
}

export const MIN_PASSWORD_LENGTH = 8;
/** Backend limit: passwords are capped at 128 UTF-8 bytes (PBKDF2 input bound). */
export const MAX_PASSWORD_BYTES = 128;
export const MAX_NAME_LENGTH = 40;

const EMAIL_RE = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

/** Inline Chinese validation, mirroring the backend rules in PRODUCT-SHELL-V2-SPEC §1. */
export function validateAuthForm(values: AuthFormValues): AuthFormErrors {
  const errors: AuthFormErrors = {};
  const email = values.email.trim();
  if (!email) {
    errors.email = "请输入邮箱";
  } else if (!EMAIL_RE.test(email)) {
    errors.email = "邮箱格式不正确";
  }

  if (!values.password) {
    errors.password = "请输入密码";
  } else if (values.mode === "register") {
    // Match the backend: count Unicode code points (not UTF-16 units) and cap UTF-8 bytes.
    if (Array.from(values.password).length < MIN_PASSWORD_LENGTH) {
      errors.password = `密码至少 ${MIN_PASSWORD_LENGTH} 位`;
    } else if (new TextEncoder().encode(values.password).length > MAX_PASSWORD_BYTES) {
      errors.password = "密码过长，请控制在 128 字节以内";
    }
  } else if (new TextEncoder().encode(values.password).length > MAX_PASSWORD_BYTES) {
    errors.password = "密码过长，请控制在 128 字节以内";
  }

  if (values.mode === "register" && values.name) {
    const nameLen = Array.from(values.name.trim()).length;
    if (nameLen > MAX_NAME_LENGTH) {
      errors.name = `昵称最多 ${MAX_NAME_LENGTH} 个字`;
    }
  }
  return errors;
}

export function hasAuthFormErrors(errors: AuthFormErrors): boolean {
  return Boolean(errors.email || errors.password || errors.name);
}

/** Map backend auth error codes to clear Chinese messages. */
export function authErrorMessage(err: unknown, mode: AuthFormMode): string {
  if (err instanceof ApiError) {
    switch (err.code) {
      case "invalid_credentials":
        return "邮箱或密码不正确";
      case "email_taken":
        return "该邮箱已注册，请直接登录";
      case "invalid_email":
        return "邮箱格式不正确";
      case "weak_password":
        // The backend explains which rule failed (too short vs. too long); keep its wording.
        return err.message || `密码至少 ${MIN_PASSWORD_LENGTH} 位`;
      case "csrf_rejected":
        return "请求被拒绝，请刷新页面后重试";
      case "registration_closed":
        return "当前站点仅限受邀/管理员开通账号，请直接登录";
    }
    if (err.status === 401 && mode === "login") return "邮箱或密码不正确";
    if (err.status === 409 && mode === "register") return "该邮箱已注册，请直接登录";
    if (err.status === 0) return err.message;
    if (err.status === 404) return "当前后端暂不支持账号功能，请先以游客身份试用";
    if (err.message) return err.message;
  }
  if (err instanceof Error && err.message) return err.message;
  return mode === "login" ? "登录失败，请稍后重试" : "注册失败，请稍后重试";
}

/** Truncate a long prompt for the "登录后立即开始构建「…」" context banner. */
export function summarizePrompt(prompt: string, max = 28): string {
  const flat = prompt.replace(/\s+/g, " ").trim();
  const chars = Array.from(flat);
  if (chars.length <= max) return flat;
  return `${chars.slice(0, max).join("")}…`;
}
