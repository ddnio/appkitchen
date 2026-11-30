// Strictly aligned with SPEC.md §3.2, §3.3, §3.4 and engine/types.go

export type ProjectEngine = "vanilla" | "react";

/** React multi-file is the default engine (auto-falls back to vanilla if runtime unavailable) */
export const DEFAULT_ENGINE: ProjectEngine = "react";

export interface CompileMsInfo {
  esbuild_ms?: number;
  tailwind_ms?: number;
  total_ms?: number;
}

export interface CreateProjectRequest {
  name?: string;
  engine?: ProjectEngine;
}

export interface HealthResponse {
  ok: boolean;
  model_fast: string;
  model_strong: string;
  llm_configured: boolean;
  react_ready?: boolean;
  public_base_url?: string;
}

export interface ProjectSummary {
  id: string;
  name: string;
  summary?: string;
  engine?: ProjectEngine;
  version_count: number;
  latest_route: string;
  flagged: boolean;
  unverified: boolean;
  publish_slug: string; // "" means unpublished
  published_version_n: number; // 0 means unpublished
  has_screenshot: boolean;
  created_at: string; // RFC3339
  updated_at: string; // RFC3339
}

export interface VersionMeta {
  n: number;
  parent_n: number;
  route: string;
  source_message: string;
  flagged: boolean;
  unverified: boolean;
  score: number[]; // [6]int
  checks_passed: number;
  checks_total: number;
  ms: number;
  compile_ms?: CompileMsInfo;
  file_count?: number;
  has_screenshot: boolean;
  has_seed?: boolean;
  screenshots?: string[];
  created_at: string;
}

export interface ActiveRunInfo {
  run_id: string;
  status: "running";
  started_at: string;
}

export interface TestID {
  desc: string;
  dynamic: boolean;
}

export interface Feature {
  id: string;
  title: string;
  desc?: string;
}

export interface CollectionSpec {
  collection: string;
  fields: unknown;
}

export interface ThemeSpec {
  preset?: string;
  accent?: string;
  radius?: string;
  font?: string;
  density?: string;
}

export interface UISpec {
  layout: string;
  style: string;
  archetype?: string;
  icon?: string;
  tagline?: string;
}

export interface ChangeEntry {
  version: number;
  route: string;
  change: string;
}

export type CheckStep = Record<string, unknown>;

export interface AcceptanceCheck {
  id: string;
  desc?: string;
  steps: CheckStep[];
}

export interface Spec {
  app_name: string;
  summary: string;
  features: Feature[];
  data: CollectionSpec[];
  testids: Record<string, TestID>;
  ui: UISpec;
  theme?: ThemeSpec;
  acceptance_checks: AcceptanceCheck[];
  changelog?: ChangeEntry[];
}

export interface ProbeError {
  kind: string;
  msg: string;
  line: number;
  col: number;
}

export interface StaticIssue {
  rule: string;
  message: string;
  line: number;
  col: number;
}

export interface LoadReport {
  first_error: ProbeError | null;
  error_count: number;
  blank: boolean;
  visible_chars: number;
  missing_testids: string[];
  harness_error: string | null;
}

export interface CheckReport {
  id: string;
  pass: boolean;
  failed_step: number;
  reason: string;
  error: ProbeError | null;
  excerpt: string;
}

export type ScreenshotViewport = "d1280" | "m375";

export interface LintRect {
  x: number;
  y: number;
  w: number;
  h: number;
}

export interface LintIssue {
  rule: string;
  severity: "error" | "warn";
  viewport: ScreenshotViewport;
  message: string;
  selector?: string;
  rect?: LintRect;
}

export interface Report {
  compile_ms?: CompileMsInfo;
  load: LoadReport;
  checks: CheckReport[];
  ms: number;
  issues?: StaticIssue[];
  lint?: LintIssue[];
  unverified?: boolean;
}

export interface Question {
  id: string;
  text: string;
  options: string[];
  default: number;
}

export interface Clarify {
  questions: Question[];
}

export interface RouteDecision {
  route: string;
  reason: string;
  instruction: string;
  user_facing: string;
  answer?: string;
  clarify?: Clarify;
  new_testids?: Record<string, TestID>;
}

export interface Suggestion {
  label: string;
  route: string;
  instruction: string;
  new_testids?: Record<string, TestID>;
}

export interface PendingClarify {
  run_id: string;
  original_message: string;
  questions: Question[];
  defaults: Record<string, number>;
  created_at: string;
}

export interface PlanSwatch {
  primary: string;
  background?: string;
}

export type PlanConceptImageStatus = "pending" | "ready" | "failed" | "disabled";

export interface PlanConcept {
  id: string;
  name: string;
  style_direction: string;
  theme: ThemeSpec;
  image_status?: PlanConceptImageStatus;
  image_url?: string;
}

export type PlanConceptsStatus = "pending" | "ready" | "failed";

export interface PendingPlan {
  run_id: string;
  original_message: string;
  route?: RouteDecision;
  spec: Spec;
  plain_checks: string[];
  swatch?: PlanSwatch;
  created_at: string;
  concepts?: PlanConcept[];
  concepts_status?: PlanConceptsStatus;
}

export interface Turn {
  run_id: string;
  user_message: string;
  route: string;
  summary: string;
}

export interface Version {
  n: number;
  code: string;
  files?: Record<string, string>;
  compile_ms?: CompileMsInfo;
  spec: Spec;
  seed?: Record<string, Array<Record<string, unknown>>>;
  route: string;
  source_message: string;
  flagged: boolean;
  unverified: boolean;
  score: number[];
  report: Report;
  screenshots?: string[];
  parent_n: number;
  created_at: string;
}

export interface VersionCodeResponse {
  code: string;
  files?: Record<string, string>;
  compile_ms?: CompileMsInfo;
}

export interface ProjectState {
  project_id: string;
  current: (Omit<Version, "code"> & { code?: string }) | null;
  spec: Spec;
  recent_turns: Turn[];
  pending_clarify: PendingClarify | null;
  pending_plan?: PendingPlan | null;
  clarify_used: boolean;
}

export interface ProjectDetailResponse {
  project: ProjectSummary;
  state: ProjectState;
  versions: VersionMeta[];
  active_run: ActiveRunInfo | null;
}

export type EngineEventType =
  | "RUN_STARTED"
  | "RUN_FINISHED"
  | "RUN_ERROR"
  | "STEP_STARTED"
  | "STEP_FINISHED"
  | "SUBAGENT_STARTED"
  | "SUBAGENT_PROGRESS"
  | "SUBAGENT_FINISHED"
  | "SUBAGENT_ERROR"
  | "TEXT_MESSAGE_START"
  | "TEXT_MESSAGE_CONTENT"
  | "TEXT_MESSAGE_END"
  | "TOOL_CALL_START"
  | "TOOL_CALL_ARGS"
  | "TOOL_CALL_END"
  | "TOOL_CALL_RESULT"
  | "STATE_SNAPSHOT"
  | "CUSTOM";

export const ALL_ENGINE_EVENT_TYPES: EngineEventType[] = [
  "RUN_STARTED",
  "RUN_FINISHED",
  "RUN_ERROR",
  "STEP_STARTED",
  "STEP_FINISHED",
  "SUBAGENT_STARTED",
  "SUBAGENT_PROGRESS",
  "SUBAGENT_FINISHED",
  "SUBAGENT_ERROR",
  "TEXT_MESSAGE_START",
  "TEXT_MESSAGE_CONTENT",
  "TEXT_MESSAGE_END",
  "TOOL_CALL_START",
  "TOOL_CALL_ARGS",
  "TOOL_CALL_END",
  "TOOL_CALL_RESULT",
  "STATE_SNAPSHOT",
  "CUSTOM",
];

export interface EngineEvent {
  seq: number;
  project_id: string;
  run_id: string;
  ts: string;
  type: EngineEventType;
  agent: string; // "" | "leader" | "planner" | "engineer" | "verifier"
  payload: Record<string, unknown>;
}

export type RunSource = "chat" | "chip" | "clarify_answer" | "fix" | "plan_approve";

export interface StartRunPayload {
  message?: string;
  source?: RunSource;
  chip?: Suggestion;
  clarify_answers?: Record<string, number>;
  fix_error?: ProbeError;
  plan_gate?: boolean;
  auto_plan?: boolean;
  skip_plan_gate?: boolean;
  plan_run_id?: string;
  edited_features?: Feature[];
  theme_preset?: string;
  theme_radius?: string;
  theme_font?: string;
  theme_density?: string;
  concept_id?: string;
}

export interface StartRunResponse {
  run_id: string;
  status: "running";
}

export interface RenderVersionResponse {
  html: string;
  inject_line: number;
  inject_col: number;
  inject_len: number;
}

export interface VersionDocTicketResponse {
  ticket: string;
  doc_url: string;
  expires_in: number;
}

export interface ProjectDataResponse {
  env: "dev" | "live";
  app_id: string;
  collections: Record<string, Array<Record<string, unknown>>>;
}

export interface PublishResponse {
  publish_slug: string;
  version_n: number;
  url: string;
}

export interface AtomsDBQueryOptions {
  where?: Record<string, unknown>;
  sort?: string | Record<string, unknown> | Array<unknown>;
  limit?: number;
}

export interface AtomsDBBatchOp {
  op: "add" | "update" | "remove";
  collection: string;
  id?: string;
  ref?: string;
  data?: unknown;
  inc?: Record<string, number>;
  if?: Record<string, unknown>;
}

export interface AtomsDBRequestMessage {
  ch: "atoms-db";
  id: number;
  doc?: string;
  op: "list" | "get" | "query" | "count" | "add" | "update" | "remove" | "batch";
  coll?: string;
  rid?: string;
  data?: unknown;
  options?: AtomsDBQueryOptions;
  where?: Record<string, unknown>;
  sort?: string | Record<string, unknown> | Array<unknown>;
  limit?: number;
  ops?: AtomsDBBatchOp[];
}

export interface AtomsErrorMessage {
  ch: "atoms-error";
  error: ProbeError;
}

// ---- Product Shell V2: account & session auth (PRODUCT-SHELL-V2-SPEC.md §1.2) ----

export type FeaturedExampleIcon = "wallet" | "timer" | "vote" | "kanban" | (string & {});

export interface FeaturedExample {
  id: string;
  title: string;
  subtitle: string;
  tag: string;
  prompt: string;
  icon: FeaturedExampleIcon;
}

export interface QuotaStatus {
  limit: number;
  used: number;
  remaining: number;
  unlimited: boolean;
  unit: "credits" | string;
  resets_at: string; // RFC3339 timestamp
}

export interface SiteInfo {
  registration_mode: "open" | "closed";
  guest_generation: boolean;
  daily_credit_quota: number;
  guest_daily_credit_quota: number;
  home_examples: FeaturedExample[] | null;
}

export interface AuthUser {
  id: string; // "usr_..."
  email: string;
  name: string;
  role?: "user" | "admin";
  created_at: string; // RFC3339
}

/** GET /api/auth/me */
export interface AuthMeResponse {
  user: AuthUser | null;
  guest_project_count: number;
  quota?: QuotaStatus;
}

/** POST /api/auth/register (201) and POST /api/auth/login (200) */
export interface AuthSessionResponse {
  user: AuthUser;
  claimed_projects: number;
}

export interface RegisterRequest {
  email: string;
  password: string;
  name?: string;
  claim_guest?: boolean;
}

export interface LoginRequest {
  email: string;
  password: string;
  claim_guest?: boolean;
}

/** POST /api/auth/claim */
export interface ClaimGuestResponse {
  claimed_projects: number;
}

/** GET /api/published/{slug} */
export interface PublishedProjectResponse {
  project: ProjectSummary;
}
