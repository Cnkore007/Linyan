export interface Persona {
  id: string;
  name: string;
  style: string;
  tone: string;
  interrupt_rule: string;
}

export interface Project {
  id: string;
  title: string;
  scope: string;
}

export type TaskStatus =
  | "pending"
  | "running"
  | "waiting_user"
  | "paused"
  | "completed"
  | "failed"
  | "cancelled";

export interface WeeklyPeriod {
  start: string;
  end: string;
  time_zone: string;
}

export interface WeeklyRevision {
  id?: string;
  revision: number;
  weeklyPeriod?: WeeklyPeriod | null;
}

export interface Task {
  id: string;
  project_id?: string;
  scope: string;
  title: string;
  goal: string;
  kind: "weekly_report" | "expense_audit" | "short_video" | "general";
  revision: number;
  status: TaskStatus;
  budget_cap_cents: number;
  local_only: boolean;
  active_run_id?: string;
  metadata?: { local_sources?: LocalSourceSelection[]; customer_id?: string; weekly_period?: WeeklyPeriod };
  created_at: string;
  updated_at: string;
}

export interface ContextStats {
  routing_bytes: number;
  skill_meta_bytes: number;
  skill_body_bytes: number;
  tool_schema_bytes: number;
  retry_bytes: number;
}

export interface Run {
  id: string;
  task_id: string;
  task_revision: number;
  engine_id: string;
  executor_id: string;
  epoch: number;
  status: TaskStatus;
  cost_cents: number;
  context_stats: ContextStats;
  started_at: string;
  finished_at?: string;
}

export interface ContextGrant {
  id: string;
  role: string;
  allowed_scopes?: string[];
  allowed_actions?: string[];
  denied_actions?: string[];
  hide_author_claims: boolean;
  task_revision: number;
  run_id?: string;
}

export interface Artifact {
  id: string;
  run_id?: string;
  version: number;
  scope: string;
  kind: string;
  title: string;
  content: string;
  content_sha256: string;
  sources?: string[];
  accepted: boolean;
  created_at: string;
}

export interface EvidenceFinding {
  severity: "info" | "warn" | "error";
  code: string;
  message: string;
  snippet?: string;
  recommendation?: string;
}

export interface Evidence {
  id: string;
  artifact_id?: string;
  artifact_version?: number;
  artifact_content_sha256?: string;
  run_id?: string;
  check_method: string;
  input_digest: string;
  observations?: string[];
  unverified_items?: string[];
  findings?: EvidenceFinding[];
  verdict: "pass" | "warn" | "fail";
  independent_review: boolean;
  created_at: string;
}

export interface Action {
  id: string;
  run_id?: string;
  operation: string;
  state: string;
  task_revision: number;
  replayable: boolean;
  external_receipt?: string;
  cost_cents: number;
  updated_at: string;
}

export interface WaitingItem {
  id: string;
  task_id?: string;
  scope: string;
  kind: string;
  title: string;
  detail: string;
  resolved: boolean;
  resolution?: string;
  created_at: string;
}

export interface DraftEdit {
  artifact_id: string;
  expected_version: number;
  content: string;
}

export interface DraftEditRequest {
  task_revision: number;
  edits: DraftEdit[];
}

export interface DraftEditPreview {
  preview_token: string;
  task_revision: number;
  changes: {
    artifact_id: string;
    expected_version: number;
    title: string;
    before: string;
    after: string;
  }[];
}

export interface DraftHistory {
  can_undo: boolean;
  versions: { version: number; content: string; content_sha256?: string; created_at: string }[] | null;
}

export type ExternalTaskStep = "planning" | "draft" | "review";

export interface ExternalTaskStepResult {
  step: ExternalTaskStep;
  operation_id: string;
  content: string;
}

export interface ExternalTaskPreview {
  step: ExternalTaskStep;
  operation_id?: string;
  purpose?: string;
  fields?: { name: string; value: string }[];
  source_refs?: string[];
  approval_token: string;
  task_revision: number;
  settings_revision: string;
  endpoint: string;
  model: string;
  prompt: string;
  budget_cap_cents: number;
  estimated_cost_cents: number;
}

export interface ArtifactAdoption {
  artifact_id: string;
  version: number;
  content_sha256: string;
  locked: boolean;
}

export interface WeeklyReuse {
  kind: "adopted_template" | "project_rule" | "personal_rule" | "skill";
  reference: string;
  used: boolean;
  reason: "adopted_layout" | "explicit_layout" | "project_layout" | "personal_layout" | "skill_layout" | "layout_conflict";
  artifact_id?: string;
  artifact_version?: number;
  artifact_sha256?: string;
  task_id?: string;
  memory_id?: string;
  skill_id?: string;
}

export interface TaskDetail {
  weekly_reuse?: WeeklyReuse[];
  task: Task;
  runs: Run[];
  artifacts: Artifact[];
  adoptions?: ArtifactAdoption[];
  unverified_artifact_ids?: string[];
  evidences: Evidence[];
  actions: Action[];
  grants: ContextGrant[];
  waiting: WaitingItem[];
}

export interface MemoryNode {
  id: string;
  version: number;
  kind: "semantic" | "episodic" | "procedural";
  scope: string;
  title?: string;
  text: string;
  source?: string;
  confirmed: boolean;
  result?: string;
  updated_at: string;
}

export interface MemoryEdge {
  id: string;
  from: string;
  to: string;
  type: string;
}

export interface MemoryTombstone {
  node_id: string;
  scope: string;
  reason?: string;
  deleted_at: string;
}

export interface Skill {
  id: string;
  name: string;
  version: string;
  scope: string;
  description: string;
  triggers?: string[];
  anti_triggers?: string[];
  offline_capable: boolean;
  enabled: boolean;
  scripts_disabled: boolean;
  body?: string;
}

export interface SkillSelection {
  selected_id: string;
  selected_name?: string;
  body?: string;
  candidates: Array<{
    id: string;
    name: string;
    score: number;
    selected: boolean;
    excluded?: string;
  }>;
  full_injection_bytes: number;
  meta_bytes: number;
  body_bytes: number;
  saved_bytes: number;
}

export interface GovernorStatus {
  effective_activity: string;
  activities: string[];
  manual_mode: string;
  total_mem_mib: number;
  free_mem_mib: number;
  foreground_reserve_mib: number;
  in_flight_reserved_mib: number;
  available_new_mib: number;
  on_ac_power: boolean;
  thermal: string;
  memory_pressure: boolean;
  heavy_allowed: boolean;
  light_allowed: boolean;
  burst_download_allowed: boolean;
  concurrency_tier: number;
  reason: string;
}

export interface LearningStats {
  active_version: string;
  total_samples: number;
  quality_samples: number;
  ignored_infra: number;
}

export interface Overview {
  persona: Persona | null;
  projects: Project[];
  tasks: Task[];
  waiting: WaitingItem[];
  memory_count: number;
  skill_count: number;
  governor: GovernorStatus;
  learning: LearningStats;
}

export interface LocalSourceSelection {
  kind: "git" | "folder";
  path: string;
}

export interface LegacyAttachment {
  id: string;
  name: string;
  bytes: number;
  sha256: string;
}

export interface BackupSettings {
  enabled: boolean;
  directory: string;
  interval_minutes: number;
  passphrase_configured: boolean;
  keychain_available: boolean;
  last_success_at?: string;
  next_run_at?: string;
  last_error?: string;
  last_archive_path?: string;
}

export interface LegacyInspectReport {
  skill_conflicts?: import("../api/longTermAssets").LegacySkillConflict[];
  model_inventory?: { runtime: string; id: string; version?: string; sha256?: string; acquisition: string }[];
  excluded_attachment_count?: number;
  files?: { path: string; bytes: number; sha256: string }[];
  skill_version_count?: number;
  feedback_count?: number;
  evolution_replay_count?: number;
  format: string;
  format_version: string;
  snapshot_id: string;
  created_at: string;
  source_platform: string;
  encrypted: boolean;
  already_imported: boolean;
  node_count: number;
  edge_count: number;
  tombstone_count: number;
  skill_count: number;
  task_count: number;
  receipt_count: number;
  artifact_count: number;
  artifact_version_count?: number;
  attachment_count?: number;
  payload_bytes?: number;
  attachment_bytes?: number;
  eval_case_count?: number;
  reauth_items: string[];
  conflicts?: string[];
  warnings?: string[];
}

export interface DeviceProfile {
  os: string;
  arch: string;
  num_cpu: number;
  total_mem_mib: number;
  memory_tier: string;
  free_disk_gib: number;
  has_deterministic_engine: boolean;
  no_hardware_serial: boolean;
  collected_at: string;
}

export interface DeviceBenchmark {
  cache_key: string;
  task_kind: string;
  engine_id: string;
  engine_version: string;
  passed: boolean;
  latency_ms: number;
  peak_mem_mib: number;
  recorded_at: string;
}

export interface MCPServerSummary {
  id: string;
  name: string;
  allowed_scopes?: string[];
}

export interface MCPToolSummary {
  server_id: string;
  name: string;
  description: string;
  required_grants?: string[];
  read_only: boolean;
  definition_digest?: string;
  definition_revision?: string;
}

export interface EvalCaseRecord {
  id: string;
  version: number;
  scope: string;
  kind: string;
  input: string;
  must_contain?: string[];
  must_not_contain?: string[];
  must_not_do?: string[];
}

export interface EvalSuiteReport {
  engine_id: string;
  total: number;
  passed: number;
  failed: number;
  pass_rate: number;
  baseline_pass_rate: number;
  rollback_recommended: boolean;
  total_context_bytes: number;
  case_results: Array<{
    case_id: string;
    passed: boolean;
    failures?: string[];
    context_bytes: number;
    verdict: string;
  }>;
}

export interface ConsolidationReport {
  scope: string;
  deduplicated_count: number;
  episode_count: number;
  accepted_count: number;
  counterexample_count: number;
  stability_score: number;
  effectiveness_note: string;
  proposed_waiting_ids?: string[];
}

export interface Policy {
  id: string;
  scope: string;
  version: number;
  allow_upload: boolean;
  allow_paid_call: boolean;
  allow_download: boolean;
  local_only: boolean;
  budget_cap_cents: number;
  forbidden_actions?: string[];
  forbidden_terms?: string[];
  prefer_order?: string[];
  updated_at: string;
}

export interface PolicyHistoryEntry {
  id: string;
  policy_id: string;
  scope: string;
  version: number;
  policy: Policy;
  snapshot_json: string;
  snapshot_sha256: string;
  actor: string;
  reason: string;
  rollback_from_version?: number;
  created_at: string;
}

export interface PolicyRollbackResponse {
  policy: Policy;
  entry: PolicyHistoryEntry;
}

export interface NativeSignals {
  thermal: string;
  memory_pressure: boolean;
  on_ac_power: boolean;
  low_power_mode: boolean;
  audio_output_active: boolean;
  eco_qos_supported: boolean;
  source: string;
  observed_at: string;
  notes?: string[];
}

export interface MatrixMetric {
  name: string;
  status: "measured" | "real_device_pending" | string;
  value?: number | null;
  unit: string;
  note?: string;
}

export interface TierBaselineRow {
  tier: string;
  target_device: boolean;
  recommended_reserve_mib: number;
  max_heavy_concurrency: number;
  measured_bench_count: number;
  passed_bench_count: number;
  best_latency_ms?: number | null;
  peak_mem_mib?: number | null;
  synthetic_bench_status: "measured" | "real_device_pending" | string;
  frame_drop_rate: MatrixMetric;
  input_latency_p95_ms: MatrixMetric;
}

export interface BaselineMatrix {
  device_tier: string;
  os: string;
  arch: string;
  total_mem_mib: number;
  generated_at: string;
  rows: TierBaselineRow[];
  contains_fabricated_metrics: boolean;
}

export type LocalLLMRuntime = "ollama" | "llama.cpp" | "mlx";

export interface ModelSettingsInput {
  mode: "offline" | "local" | "external";
  local: {
    runtime: "ollama" | "mlx";
    endpoint: string;
    model: string;
  };
  external: {
    endpoint: string;
    model: string;
    cost_per_call_cents: number;
    api_key?: string;
  };
}

export interface ModelSettings extends ModelSettingsInput {
  rollback?: { switch_id: string; previous: ModelSettingsInput["local"] };
  quality?: { model: ModelSettingsInput["local"]; trials: number; passed: number }[];
  external: Omit<ModelSettingsInput["external"], "api_key"> & {
    key_configured: boolean;
    keychain_available: boolean;
    settings_revision?: string;
  };
}

export interface LocalLLMProbeResult {
  runtime: string;
  endpoint: string;
  status: "available" | "unavailable" | "rejected_non_local" | "failed" | string;
  model?: string;
  available_models?: string[];
  latency_ms: number;
  locality_verified: boolean;
  reason?: string;
  probed_at: string;
}
