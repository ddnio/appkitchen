import type { CompileMsInfo, ThemeSpec } from "../types";

export interface ThemePresetItem {
  name: string;
  label: string;
  domains: string;
  primary: string;
  background: string;
}

export const THEME_PRESET_CATALOG: ThemePresetItem[] = [
  { name: "espresso", label: "暖棕咖啡", domains: "咖啡馆、烘焙、餐饮、收银 POS", primary: "#8a4b1f", background: "#faf6f0" },
  { name: "grove", label: "森林绿", domains: "健身、健康、习惯打卡、身心健康", primary: "#15803d", background: "#f6faf7" },
  { name: "ledger", label: "石板青", domains: "财务、记账、库存、SaaS 后台管理", primary: "#0f766e", background: "#f7f9fb" },
  { name: "editorial", label: "墨与赭", domains: "作品集、博客、杂志、个人主页", primary: "#a8442a", background: "#fbfaf7" },
  { name: "coral", label: "珊瑚橘", domains: "活动、社交、投票、社区", primary: "#c2381f", background: "#fff8f6" },
  { name: "ocean", label: "海洋蓝", domains: "旅行、预订、排班、日程", primary: "#0b63c5", background: "#f5f9fd" },
  { name: "plum", label: "梅紫", domains: "美业、设计工作室、创意工具", primary: "#7b3a96", background: "#fbf8fc" },
  { name: "citrus", label: "柑橘青柠", domains: "教育、闪卡、学习、儿童", primary: "#f59e0b", background: "#fffcf3" },
  { name: "graphite", label: "石墨钴蓝", domains: "开发者工具、看板、效率工具", primary: "#2747c9", background: "#fafafa" },
  { name: "rose", label: "玫瑰酒红", domains: "生活方式、个人日记、婚礼与纪念活动", primary: "#9f1d47", background: "#fdf8f9" },
];

export const THEME_PRESET_COLORS: Record<string, string> = Object.fromEntries(
  THEME_PRESET_CATALOG.map((p) => [p.name, p.primary])
);

export function isCatalogThemePreset(name?: string | null): boolean {
  if (!name) return false;
  return Boolean(THEME_PRESET_COLORS[name.trim().toLowerCase()]);
}

export function themePresetLabel(preset?: string | null): string {
  const key = (preset ?? "").trim().toLowerCase();
  if (!key) return "";
  const found = THEME_PRESET_CATALOG.find((p) => p.name === key);
  return found ? found.label : (preset ?? "").trim();
}

const ARCHETYPE_LABELS: Record<string, string> = {
  "pos-split": "分栏收银",
  "workspace-sidebar": "侧栏工作台",
  "dashboard-sidebar": "侧栏工作台",
  sidebar: "侧栏工作台",
  "board-columns": "多列看板",
  "kanban-board": "多列看板",
  kanban: "多列看板",
  "editorial-single": "单栏刊物",
  editorial: "单栏刊物",
  "focused-tool": "专注工具",
  "tool-focus": "专注工具",
  "split-detail": "列表详情",
  "master-detail": "列表详情",
  "top-nav": "顶栏应用",
  "feed-cards": "卡片网格",
  "landing-sections": "专题展示",
};

export function archetypeLabel(archetype?: string | null): string {
  const raw = (archetype ?? "").trim();
  if (!raw) return "";
  return ARCHETYPE_LABELS[raw.toLowerCase()] ?? raw;
}

const SAFE_HEX_COLOR_RE = /^#(?:[0-9a-f]{3}|[0-9a-f]{6})$/i;

export function resolveThemeSwatchColor(theme?: ThemeSpec | null): string | null {
  if (!theme) return null;
  const accent = typeof theme.accent === "string" ? theme.accent.trim() : "";
  if (accent && SAFE_HEX_COLOR_RE.test(accent)) {
    return accent;
  }
  const preset = typeof theme.preset === "string" ? theme.preset.trim().toLowerCase() : "";
  if (preset && THEME_PRESET_COLORS[preset]) {
    return THEME_PRESET_COLORS[preset];
  }
  return null;
}

export function formatRelativeTime(iso?: string): string {
  if (!iso) return "";
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return "";
  const diffSec = Math.floor((Date.now() - date.getTime()) / 1000);
  if (diffSec < 10) return "刚刚";
  if (diffSec < 60) return `${diffSec} 秒前`;
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return `${diffMin} 分钟前`;
  const diffHour = Math.floor(diffMin / 60);
  if (diffHour < 24) return `${diffHour} 小时前`;
  const diffDay = Math.floor(diffHour / 24);
  if (diffDay < 7) return `${diffDay} 天前`;
  return new Intl.DateTimeFormat("zh-CN", {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  }).format(date);
}

export function formatClockTime(iso?: string): string {
  if (!iso) return "";
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return "";
  return new Intl.DateTimeFormat("zh-CN", {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hour12: false,
  }).format(date);
}

export function formatDurationMs(ms?: number): string {
  if (ms === undefined || ms === null || Number.isNaN(ms) || ms < 0) return "";
  if (ms < 1000) return `${Math.round(ms)}ms`;
  const sec = ms / 1000;
  if (sec < 60) return `${sec.toFixed(1)}s`;
  const min = Math.floor(sec / 60);
  const rem = Math.round(sec % 60);
  return `${min}m ${rem}s`;
}

export function formatTimerSeconds(totalSec: number): string {
  const s = Math.max(0, Math.floor(totalSec));
  const min = Math.floor(s / 60);
  const rem = s % 60;
  return `${String(min).padStart(2, "0")}:${String(rem).padStart(2, "0")}`;
}

export function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

export function formatNumber(n: number): string {
  return new Intl.NumberFormat("zh-CN").format(n);
}

const FIELD_TYPE_LABELS: Record<string, string> = {
  string: "文本",
  text: "文本",
  number: "数字",
  integer: "整数",
  int: "整数",
  float: "数值",
  decimal: "数值",
  boolean: "开关",
  bool: "开关",
  date: "日期",
  datetime: "时间",
  timestamp: "时间",
  time: "时间",
  array: "列表",
  object: "对象",
  json: "对象",
  enum: "选项",
  ref: "关联",
  id: "编号",
};

function formatFieldTypeLabel(rawType: unknown): string {
  if (typeof rawType !== "string") return "";
  const cleaned = rawType.trim();
  if (!cleaned) return "";
  return FIELD_TYPE_LABELS[cleaned.toLowerCase()] ?? cleaned;
}

/**
 * Format collection schema fields into clean, human-readable text (never raw JSON).
 * Supports string[], Array<{name, type, label, desc}>, and Record<string, string | {type}>.
 */
export function formatCollectionFields(fields: unknown): string {
  if (!fields) return "";
  if (Array.isArray(fields)) {
    const parts: string[] = [];
    for (const item of fields) {
      if (typeof item === "string") {
        const trimmed = item.trim();
        if (trimmed) parts.push(trimmed);
      } else if (item && typeof item === "object" && !Array.isArray(item)) {
        const rec = item as Record<string, unknown>;
        const name =
          (typeof rec.name === "string" && rec.name.trim()) ||
          (typeof rec.field === "string" && rec.field.trim()) ||
          (typeof rec.key === "string" && rec.key.trim()) ||
          "";
        const label =
          (typeof rec.label === "string" && rec.label.trim()) ||
          (typeof rec.desc === "string" && rec.desc.trim()) ||
          "";
        const typeLabel = formatFieldTypeLabel(rec.type);
        if (name) {
          if (label && label !== name) {
            parts.push(`${name}（${label}）`);
          } else if (typeLabel) {
            parts.push(`${name}（${typeLabel}）`);
          } else {
            parts.push(name);
          }
        } else if (label) {
          parts.push(label);
        } else {
          const entries = Object.entries(rec)
            .filter(([, v]) => v !== null && v !== undefined && typeof v !== "object")
            .map(([k, v]) => {
              const t = formatFieldTypeLabel(v);
              return t ? `${k}（${t}）` : k;
            });
          if (entries.length > 0) parts.push(entries.join("、"));
        }
      } else if (item !== null && item !== undefined) {
        parts.push(String(item));
      }
    }
    return parts.join("、");
  }
  if (typeof fields === "object") {
    return Object.entries(fields as Record<string, unknown>)
      .map(([k, v]) => {
        if (typeof v === "string") {
          const typeLabel = formatFieldTypeLabel(v);
          return typeLabel ? `${k}（${typeLabel}）` : k;
        }
        if (v && typeof v === "object" && !Array.isArray(v)) {
          const rec = v as Record<string, unknown>;
          const label =
            (typeof rec.label === "string" && rec.label.trim()) ||
            (typeof rec.desc === "string" && rec.desc.trim()) ||
            "";
          const typeLabel = formatFieldTypeLabel(rec.type);
          if (label && label !== k) return `${k}（${label}）`;
          if (typeLabel) return `${k}（${typeLabel}）`;
        }
        return k;
      })
      .join("、");
  }
  return String(fields);
}

// Leading instructions like「先出方案：」「先看计划：」「先给方案：」are not part of the app name.
const PLAN_FIRST_PREFIX_RE = /^先(出|看|给)(方案|计划)[:：]\s*/;

export function deriveProjectName(prompt: string): string {
  const stripped = prompt.trim().replace(PLAN_FIRST_PREFIX_RE, "");
  const cleaned = stripped
    .replace(/^(请|帮我|帮忙)?(做一个|开发一个|创建一个|写一个|生成一个|构建一个)/, "")
    .replace(/[：:，,。！？!?\n].*$/, "")
    .trim();
  const base = cleaned || stripped || prompt.trim();
  if (base.length <= 24) return base;

  // Avoid chopping mid-English-word or leaving unclosed parentheses
  let cut = base.slice(0, 24);
  if (/[A-Za-z0-9]$/.test(cut) && /^[A-Za-z0-9]/.test(base.slice(24))) {
    const trimmedWord = cut.replace(/[A-Za-z0-9]+$/, "").trim();
    if (trimmedWord.length >= 4) {
      cut = trimmedWord;
    }
  }
  // Drop trailing unclosed parenthesis group like "习惯打卡（Habit"
  for (const [open, close] of [
    ["（", "）"],
    ["(", ")"],
  ] as const) {
    const openIdx = cut.lastIndexOf(open);
    const closeIdx = cut.lastIndexOf(close);
    if (openIdx > closeIdx && openIdx >= 2) {
      cut = cut.slice(0, openIdx).trim();
    }
  }
  return cut || base.slice(0, 20);
}

export function routeLabel(route: string): string {
  switch (route) {
    case "new_app":
      return "全新构建";
    case "small_edit":
      return "快速微调";
    case "big_edit":
      return "架构升级";
    case "clarify":
      return "需求澄清";
    case "question":
      return "问答";
    case "restore":
      return "版本恢复";
    case "clone":
      return "复制副本";
    default:
      return route || "构建";
  }
}

export interface AgentProfile {
  key: string;
  name: string;
  role: string;
  description: string;
  initials: string;
  avatarBg: string;
  avatarText: string;
  ringColor: string;
}

export const TEAM_AGENTS: AgentProfile[] = [
  {
    key: "leader",
    name: "Mike",
    role: "组长",
    description: "统筹需求拆解、任务路由与最终交付汇报",
    initials: "M",
    avatarBg: "bg-gradient-to-br from-amber-300 to-orange-600",
    avatarText: "text-[var(--color-surface-0)]",
    ringColor: "ring-orange-400/30",
  },
  {
    key: "planner",
    name: "规划师",
    role: "架构规格",
    description: "梳理应用功能、数据集合与验收检查清单",
    initials: "P",
    avatarBg: "bg-gradient-to-br from-violet-300 to-purple-600",
    avatarText: "text-[var(--color-surface-0)]",
    ringColor: "ring-violet-400/30",
  },
  {
    key: "engineer",
    name: "Alex",
    role: "工程师",
    description: "编写与迭代可交互页面、样式与数据持久化",
    initials: "A",
    avatarBg: "bg-gradient-to-br from-sky-300 to-blue-600",
    avatarText: "text-[var(--color-surface-0)]",
    ringColor: "ring-sky-400/30",
  },
  {
    key: "verifier",
    name: "验证员",
    role: "浏览器验收",
    description: "执行静态检查与无头浏览器真实端到端测试",
    initials: "V",
    avatarBg: "bg-gradient-to-br from-emerald-300 to-emerald-600",
    avatarText: "text-[var(--color-surface-0)]",
    ringColor: "ring-emerald-400/30",
  },
];

export function agentMeta(agent: string): AgentProfile {
  const found = TEAM_AGENTS.find((a) => a.key === agent);
  if (found) return found;
  return {
    key: "system",
    name: "系统",
    role: "System",
    description: "系统执行事件",
    initials: "S",
    avatarBg: "bg-[var(--color-surface-3)]",
    avatarText: "text-[var(--color-text-primary)]",
    ringColor: "ring-white/10",
  };
}

export function toolLabel(tool: string): string {
  switch (tool) {
    case "write_file":
      return "写入代码";
    case "create_file":
      return "新建文件";
    case "patch_file":
      return "局部修改";
    case "edit_file":
    case "update_file":
      return "修改文件";
    case "delete_file":
      return "删除文件";
    case "compile":
    case "bundle":
    case "build":
      return "编译打包";
    case "compile_check":
      return "编译预检";
    case "compile_fix":
    case "compile_repair":
    case "inner_compile_fix":
      return "编译预检自动修复";
    case "static_check":
      return "静态检查";
    case "run_checks":
      return "浏览器验收";
    default:
      return tool || "执行步骤";
  }
}

export function fileActionVerb(tool: string): string {
  switch (tool) {
    case "patch_file":
    case "edit_file":
    case "update_file":
      return "修改";
    case "delete_file":
      return "删除";
    default:
      return "写入";
  }
}

export function formatCompileMs(
  compileMs?: CompileMsInfo | null
): { label: string; detail: string; totalMs: number } | null {
  if (!compileMs) return null;
  const esbuild =
    typeof compileMs.esbuild_ms === "number" && Number.isFinite(compileMs.esbuild_ms)
      ? compileMs.esbuild_ms
      : undefined;
  const tailwind =
    typeof compileMs.tailwind_ms === "number" && Number.isFinite(compileMs.tailwind_ms)
      ? compileMs.tailwind_ms
      : undefined;
  const explicitTotal =
    typeof compileMs.total_ms === "number" && Number.isFinite(compileMs.total_ms)
      ? compileMs.total_ms
      : undefined;

  if (esbuild === undefined && tailwind === undefined && explicitTotal === undefined) {
    return null;
  }

  const totalMs = explicitTotal ?? (esbuild ?? 0) + (tailwind ?? 0);
  const parts: string[] = [];
  if (esbuild !== undefined) parts.push(`esbuild ${formatDurationMs(esbuild)}`);
  if (tailwind !== undefined) parts.push(`Tailwind ${formatDurationMs(tailwind)}`);
  const detail = parts.length > 0 ? parts.join(" · ") : `编译耗时 ${formatDurationMs(totalMs)}`;

  return {
    label: `编译 ${formatDurationMs(totalMs)}`,
    detail,
    totalMs,
  };
}

export function sourceLabel(source: string): string | null {
  switch (source) {
    case "chip":
      return "采纳建议";
    case "clarify_answer":
      return "确认方案";
    case "plan_approve":
      return "批准计划";
    case "fix":
      return "报错修复";
    default:
      return null;
  }
}
