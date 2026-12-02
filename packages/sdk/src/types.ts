// Types mirroring services/api-gateway/openapi.yaml.

export type Role = "owner" | "admin" | "member" | "viewer";
export type Confidence = "confirmed" | "probable" | "inferred" | "unknown";
export type VersionStatus = "pending" | "analyzing" | "ready" | "failed" | "cancelled";
export type JobStatus = "queued" | "running" | "succeeded" | "failed" | "cancelled";
export type SourceKind = "git" | "github" | "local" | "upload";
export type ParseStatus = "parsed" | "parsed_with_errors" | "unsupported" | "skipped" | "failed";
export type FeatureStatus = "implemented" | "experimental" | "planned" | "unsupported";
export type RelationshipKind =
  | "CONTAINS" | "IMPORTS" | "EXPORTS" | "CALLS" | "INSTANTIATES" | "EXTENDS" | "IMPLEMENTS" | "REFERENCES" | "DEPENDS_ON";

export const CONFIDENCE_LEVELS: Confidence[] = ["confirmed", "probable", "inferred", "unknown"];
export const RELATIONSHIP_KINDS: RelationshipKind[] = [
  "CONTAINS", "IMPORTS", "EXPORTS", "CALLS", "INSTANTIATES", "EXTENDS", "IMPLEMENTS", "REFERENCES", "DEPENDS_ON",
];

export interface Principal {
  user_id: string;
  email: string;
  display_name: string;
  organization_id: string;
  organization_name: string;
  role: Role;
  kind: "session" | "token";
}

export interface Session {
  principal: Principal;
  csrf_token?: string;
}

export interface Feature {
  id: string;
  status: FeatureStatus;
  detail: string;
}

export interface SystemInfo {
  version: string;
  signup_allowed: boolean;
  features: Feature[];
  sources: Record<SourceKind, boolean>;
  limits: Record<string, number>;
  engine: { version: string; ir_schema_version: number; languages: { language: string; fingerprint: string }[] } | null;
  /** Whether invitation and password reset links are sent by email. */
  email?: boolean;
}

export interface Member {
  user_id: string;
  email: string;
  display_name: string;
  role: Role;
  disabled: boolean;
  joined_at: string;
}

export interface Organization {
  id: string;
  name: string;
  role: Role;
}

export type InvitationStatus = "open" | "accepted" | "revoked" | "expired";

export interface Invitation {
  id: string;
  email: string;
  role: Role;
  created_by: string | null;
  created_at: string;
  expires_at: string;
  accepted_at: string | null;
  revoked_at: string | null;
  status: InvitationStatus;
}

export interface InvitationPreview {
  organization_name: string;
  email: string;
  role: Role;
  existing_account: boolean;
}

export interface CreatedInvitation {
  invitation: Invitation;
  emailed: boolean;
  /** Present when the link was not emailed; shown once. */
  accept_path?: string;
  email_error?: string;
}

export interface ApiToken {
  id: string;
  name: string;
  prefix: string;
  role: Role;
  created_at: string;
  last_used_at: string | null;
  expires_at: string | null;
  revoked_at: string | null;
}

export interface Workspace {
  id: string;
  name: string;
  created_at: string;
}

/** Measured statistics of an analysis run. Present once a version is ready. */
export interface VersionStats {
  files?: number;
  bytes?: number;
  lines?: number;
  files_by_language?: Record<string, number>;
  files_by_category?: Record<string, number>;
  files_by_parse_status?: Record<string, number>;
  changes?: Record<"added" | "modified" | "unchanged" | "removed", number>;
  parse_cache_hits?: number;
  parse_cache_misses?: number;
  symbols?: number;
  graph?: { nodes: number; edges: number; edges_by_kind: Record<string, number>; edges_by_confidence: Record<string, number> };
  references_by_outcome?: Record<string, number>;
  dropped_edges?: number;
  build_systems?: string[];
  declared_dependencies?: number;
  manifest_problems?: { path: string; message: string }[];
  skipped_symlinks?: number;
  skipped_ignored?: number;
  engine_version?: string;
  durations_ms?: Record<string, number>;
}

export interface Version {
  id: string;
  repository_id: string;
  sequence: number;
  status: VersionStatus;
  requested_ref: string;
  commit_sha: string;
  branch: string;
  tree_hash: string;
  parent_version_id: string | null;
  stats: VersionStats;
  error: string;
  created_at: string;
  analyzed_at: string | null;
  /** What started the analysis. */
  trigger?: AnalysisTrigger;
  /** For pull requests: the base-branch analysis new findings are compared with. */
  baseline_version_id?: string | null;
}

export interface AnalysisTrigger {
  kind: "manual" | "push" | "schedule" | "pull_request";
  branch?: string;
  sha?: string;
  pull_request?: { number: number; title: string; url: string; head_sha: string; head_ref: string; base_ref: string };
}

export interface Repository {
  id: string;
  workspace_id: string;
  name: string;
  source_kind: SourceKind;
  source_location: string;
  default_ref: string;
  created_at: string;
  /** Set for repositories added through the GitHub App. */
  github?: { installation_id: number | null; repository_id: number } | null;
  /** An access token is stored (it is never returned). */
  has_credential?: boolean;
  analysis_schedule?: "none" | "daily" | "weekly";
  analyze_on_push?: boolean;
  pull_request_checks?: boolean;
  latest_version: Version | null;
}

export interface GitHubInstallation {
  id: number;
  account_login: string;
  account_type: string;
  linked_at: string;
  suspended_at: string | null;
  repositories: number;
}

export interface GitHubStatus {
  configured: boolean;
  app_slug?: string;
  app_url?: string;
  installations: GitHubInstallation[];
}

export interface GitHubRepository {
  id: number;
  full_name: string;
  private: boolean;
  default_branch: string;
  html_url: string;
  archived: boolean;
  /** Set when the repository was already added to USIE. */
  usie_repository_id?: string;
}

export type PlanID = "free" | "team" | "business" | "self_hosted";

/** A subscription plan. Limits of 0 mean unlimited. */
export interface Plan {
  id: PlanID;
  name: string;
  description: string;
  members: number;
  repositories: number;
  /** Daily AI token budget of the plan; 0 means the plan sets none. */
  ai_tokens_per_day: number;
  pull_request_checks: boolean;
  /** Whether a Stripe price is configured, so the plan can be subscribed to. */
  price_configured: boolean;
}

export interface Billing {
  /** False when Stripe is not configured: the plan is self_hosted, with no limits. */
  enabled: boolean;
  plan: Plan;
  plans: Plan[];
  subscription: {
    plan: string;
    /** Stripe subscription status (active, trialing, past_due, canceled, ...); empty without one. */
    status: string;
    current_period_end: string | null;
    cancel_at_period_end: boolean;
  };
  usage: { members: number; open_invitations: number; repositories: number; ai_tokens_today: number };
}

export interface RepositorySettings {
  analysis_schedule: "none" | "daily" | "weekly";
  analyze_on_push: boolean;
  pull_request_checks: boolean;
}

export interface Enqueued {
  version_id: string;
  job_id: string;
}

export interface Commit {
  sha: string;
  parents: string[];
  author_name: string;
  authored_at: string | null;
  committed_at: string | null;
  subject: string;
}

export interface Branch {
  name: string;
  head_sha: string;
  is_default: boolean;
}

export interface DirEntry {
  name: string;
  path: string;
  files: number;
}

export interface SourceFile {
  path: string;
  content_hash: string;
  size_bytes: number;
  language: string;
  category: string;
  encoding: string;
  is_generated: boolean;
  is_vendored: boolean;
  content_stored: boolean;
  parse_status: ParseStatus;
  parse_detail: string;
  change: "added" | "modified" | "unchanged";
  line_count: number;
  symbol_count: number;
  diagnostic_count: number;
  analyzed_at: string | null;
}

export interface GraphNode {
  id: number;
  key: string;
  kind: string;
  name: string;
  qualified_name?: string;
  path?: string;
  start_line?: number;
  end_line?: number;
  signature?: string;
  doc?: string;
  exported?: boolean;
  attrs?: Record<string, unknown>;
}

export interface GraphEdge {
  src: number;
  dst: number;
  kind: RelationshipKind;
  confidence: Confidence;
  rule: string;
  evidence_path?: string;
  evidence_line?: number;
  occurrences: number;
}

export interface Subgraph {
  nodes: GraphNode[];
  edges: GraphEdge[];
  truncated: boolean;
}

export interface GraphStats {
  nodes: number;
  edges: number;
  nodes_by_kind: Record<string, number>;
  edges_by_kind: Record<string, number>;
  edges_by_confidence: Record<string, number>;
}

export interface EdgeKeys {
  src: string;
  dst: string;
  kind: string;
  confidence: Confidence;
}

export interface GraphDiff {
  nodes_added: number;
  nodes_removed: number;
  nodes_changed: number;
  edges_added: number;
  edges_removed: number;
  added: GraphNode[];
  removed: GraphNode[];
  changed: GraphNode[];
  added_edges: EdgeKeys[];
  removed_edges: EdgeKeys[];
  truncated: boolean;
}

export interface FileDetail {
  file: SourceFile;
  content: string | null;
  content_unavailable_reason: string;
  symbols: GraphNode[];
}

export interface Dependency {
  manifest_path: string;
  ecosystem: string;
  name: string;
  requirement: string;
  scope: string;
}

export interface Reference {
  path: string;
  line: number;
  col: number;
  kind: string;
  text: string;
  source_key: string;
  outcome: "resolved" | "external" | "builtin" | "unresolved";
  confidence: Confidence;
  target_key: string;
  rule: string;
  reason: string;
}

export interface Job {
  id: string;
  repository_id: string;
  repository_name: string;
  version_id: string;
  kind: string;
  status: JobStatus;
  priority: number;
  attempts: number;
  max_attempts: number;
  cancel_requested: boolean;
  worker_id: string | null;
  stage: string;
  progress: Record<string, unknown>;
  error: string;
  created_at: string;
  started_at: string | null;
  finished_at: string | null;
  updated_at: string;
}

export interface Worker {
  id: string;
  hostname: string;
  pid: number;
  version: string;
  capabilities: Record<string, unknown>;
  status: "idle" | "busy" | "stopped";
  started_at: string;
  last_heartbeat_at: string;
  jobs_completed: number;
  jobs_failed: number;
  online: boolean;
}

export interface AuditEvent {
  id: number;
  actor_user_id: string | null;
  actor_email: string;
  actor_kind: string;
  action: string;
  target_type: string;
  target_id: string;
  outcome: string;
  ip: string;
  request_id: string;
  detail: Record<string, unknown>;
  created_at: string;
}

// ---- AI reasoning ----

export interface AIStatus {
  enabled: boolean;
  provider: string;
  model: string;
  /** Tokens per organization per UTC day; 0 means no cap. */
  daily_token_budget: number;
  tokens_used_today: number;
  /** What is sent to the provider. Show it to users. */
  data_notice: string;
}

/** How a claim is backed after server-side validation. */
export type AIClaimSupport = "evidence" | "inference" | "unsupported";

export interface AIClaim {
  statement: string;
  support: AIClaimSupport;
  citations: string[];
  invalid_citations?: string[];
}

export interface AIAnswer {
  answerable?: "yes" | "partially" | "no";
  summary?: string;
  claims?: AIClaim[];
  limitations?: string[];
  followups?: string[];
  validation_notes?: string[];
}

export interface AIEvidence {
  id: string;
  kind: "overview" | "readme" | "file_index" | "symbol" | "file";
  key?: string;
  path?: string;
  start_line?: number;
  end_line?: number;
  title: string;
  content: string;
  truncated?: boolean;
}

export interface AIMessage {
  id: string;
  seq: number;
  role: "user" | "assistant";
  content: string;
  focus_key: string;
  status: "pending" | "ok" | "error" | "refused";
  answer: AIAnswer;
  context: AIEvidence[];
  provider: string;
  model: string;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  latency_ms: number;
  error: string;
  created_at: string;
  completed_at: string | null;
}

export interface AIConversation {
  id: string;
  repository_id: string;
  version_id: string;
  title: string;
  created_by: string | null;
  created_at: string;
  updated_at: string;
  messages?: AIMessage[];
}

// ---- change impact ----

export interface ImpactRequest {
  /** Node keys treated as changed. */
  symbols?: string[];
  /** Paths whose declarations are all treated as changed. */
  files?: string[];
  /** A unified diff that applies to the analyzed version. */
  diff?: string;
  /** An earlier analyzed version of the same repository. */
  base_version_id?: string;
  depth?: number;
  min_confidence?: "confirmed" | "probable" | "inferred";
}

export interface ImpactChanged {
  node: GraphNode;
  reason: string;
}

export interface ImpactNode {
  node: GraphNode;
  distance: number;
  confidence: "confirmed" | "probable" | "inferred";
  /** Node keys from this dependent to the changed node. */
  via: string[];
  /** Relationship kinds along `via`. */
  kinds: string[];
  test: boolean;
}

export interface RiskFactor {
  id: string;
  label: string;
  value: number;
  weight: number;
  points: number;
  explanation: string;
}

export interface Impact {
  changed: ImpactChanged[];
  unmatched: string[];
  affected: ImpactNode[];
  tests: ImpactNode[];
  untested_changes: string[];
  affected_files: number;
  risk: { score: number; level: "low" | "medium" | "high"; factors: RiskFactor[]; note: string };
  depth: number;
  min_confidence: string;
  truncated: boolean;
  limitations: string[];
}

// ---- AI code changes and verification ----

export type ChangeStatus = "pending" | "proposed" | "declined" | "failed" | "discarded";

export interface ChangeEdit {
  path: string;
  action: "modify" | "create" | "delete";
  search: string;
  replace: string;
  reason: string;
}

export interface CodeChange {
  id: string;
  repository_id: string;
  version_id: string;
  request: string;
  focus_key: string;
  status: ChangeStatus;
  summary: string;
  rationale: string;
  risks: string[];
  test_plan: string[];
  limitations: string[];
  edits: ChangeEdit[];
  diff: string;
  files_changed: number;
  lines_added: number;
  lines_removed: number;
  /** Change impact of the diff; empty object until proposed. */
  impact: Partial<Impact>;
  provider: string;
  model: string;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  latency_ms: number;
  error: string;
  created_by: string | null;
  created_at: string;
  completed_at: string | null;
  /** A sandbox verification run of this change passed. */
  verified: boolean;
  /** The finding this change is meant to fix, if it was requested as a fix. */
  finding?: FindingRef | null;
  /** The rules re-run on the changed file, for fixes of findings. */
  finding_check?: FindingCheck | null;
}

export interface VerificationProfile {
  id: string;
  label: string;
  description: string;
  requires: string[];
  steps: { name: string; argv: string[]; tests: boolean }[];
  detected: boolean;
  available: boolean;
  reason?: string;
}

export interface TestSummary {
  passed: number;
  failed: number;
  skipped: number;
  failing?: string[];
}

export interface StepResult {
  name: string;
  argv: string[];
  exit_code: number;
  timed_out: boolean;
  duration_seconds: number;
  output: string;
  output_clipped: boolean;
  tests?: TestSummary | null;
}

export interface TreeResult {
  steps: StepResult[];
  passed: boolean;
  skipped?: string[];
}

export type VerificationStatus = "queued" | "running" | "passed" | "failed" | "error" | "cancelled";

export interface VerificationRun {
  id: string;
  change_id: string;
  version_id: string;
  profile: string;
  baseline: boolean;
  status: VerificationStatus;
  result: {
    sandbox?: string;
    network?: boolean;
    missing_files?: number;
    baseline?: TreeResult | null;
    change?: TreeResult | null;
    newly_failing?: string[] | null;
    fixed?: string[] | null;
    notes?: string[];
  };
  error: string;
  created_by: string | null;
  created_at: string;
  started_at: string | null;
  finished_at: string | null;
}

export interface SandboxCapability {
  sandbox: string;
  network: boolean;
  programs: string[];
}

// ---- code quality ----------------------------------------------------------

export type FindingCategory = "bug" | "vulnerability" | "hotspot" | "smell";
export type FindingSeverity = "blocker" | "critical" | "major" | "minor" | "info";
export type FindingStatus = "open" | "accepted" | "false_positive" | "safe";

export interface QualityRule {
  id: string;
  name: string;
  category: FindingCategory;
  severity: FindingSeverity;
  languages: string[];
  /** CWE numbers of the weakness, most specific first; empty when none fits. */
  cwe: number[];
  description: string;
  remediation: string;
  source: "engine" | "text" | "advisory";
}

export interface GateMetric {
  metric: string;
  description: string;
  new_code: boolean;
}

export interface GateCondition {
  metric: string;
  threshold: number;
}

export interface GateResult {
  status: "passed" | "failed";
  default: boolean;
  conditions: (GateCondition & { actual: number | null; status: "passed" | "failed" | "no_baseline" })[];
}

export interface QualityGate {
  conditions: GateCondition[];
  default: boolean;
  metrics: GateMetric[];
}

export interface CategorySummary {
  open: number;
  new: number;
  reviewed: number;
  by_severity: Partial<Record<FindingSeverity, number>>;
}

export interface QualitySummary {
  version_id: string;
  available: boolean;
  reason?: string;
  baseline_version_id?: string | null;
  gate?: GateResult;
  categories?: Record<FindingCategory, CategorySummary>;
  grades?: { reliability: string; security: string; security_review: string };
  hotspots_reviewed_percent?: number | null;
  metrics?: {
    functions: number;
    complexity: number;
    max_complexity: number;
    duplication_compared_lines: number;
    duplicated_lines: number;
    duplicated_blocks: number;
    duplicated_lines_percent: number | null;
    duplication_skipped: boolean;
  };
  rules?: { rule: string; name: string; category: string; severity: string; count: number }[];
  dependencies?: DependencyCheck;
}

/** Dependency vulnerability check of a version. */
export interface DependencyCheck {
  /** "off" when the installation does not check dependencies. */
  source: "osv" | "off";
  /** Exact package versions checked (pinned, or recorded in a lockfile). */
  checked: number;
  /** Declared version ranges with no lockfile entry: not checked. */
  not_pinned: number;
  vulnerable: number;
  advisories: number;
  /** Set when the vulnerability database could not be queried. */
  error: string;
}

export interface Finding {
  seq: number;
  rule: string;
  category: FindingCategory;
  severity: FindingSeverity;
  path: string;
  start_line: number;
  start_col: number;
  end_line: number;
  end_col: number;
  message: string;
  function: string;
  fingerprint: string;
  is_new: boolean;
  in_test: boolean;
  status: FindingStatus;
  review: { status: FindingStatus; comment: string; reviewed_by: string; reviewed_at: string } | null;
}

export interface FindingQuery {
  category?: FindingCategory;
  severity?: FindingSeverity;
  rule?: string;
  status?: "open" | "reviewed" | "accepted" | "false_positive" | "safe" | "all";
  new?: boolean;
  path?: string;
  limit?: number;
  offset?: number;
}

export interface FindingRef {
  fingerprint: string;
  rule: string;
  rule_name: string;
  category: string;
  severity: string;
  path: string;
  start_line: number;
  end_line: number;
  function: string;
  message: string;
}

export interface FindingCheck {
  /** resolved: the rule no longer matches there (a pattern check, not a proof). */
  status: "resolved" | "still_present" | "not_checked";
  detail: string;
  introduced: { rule: string; severity: string; line: number; message: string }[];
}
