import type {
  BackupSettings,
  BaselineMatrix,
  ConsolidationReport,
  DeviceBenchmark,
  DeviceProfile,
  Entitlement,
  EvalCaseRecord,
  EvalSuiteReport,
  ExpiringQuotaReminder,
  GovernorStatus,
  LegacyAttachment,
  LegacyInspectReport,
  LocalLLMProbeResult,
  LocalLLMRuntime,
  LocalSourceSelection,
  MCPToolSummary,
  ModelSettings,
  ModelSettingsInput,
  MemoryEdge,
  MemoryNode,
  MemoryTombstone,
  NativeSignals,
  Overview,
  PolicyHistoryEntry,
  PolicyRollbackResponse,
  RouteDecision,
  Skill,
  SkillSelection,
  TaskDetail,
  WaitingItem,
} from "../types/linyan";

async function req<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    headers: { "Content-Type": "application/json" },
    ...init,
  });
  const data = (await res.json().catch(() => ({}))) as T & { error?: string };
  if (!res.ok) {
    throw new Error(data.error || `请求失败（HTTP ${res.status}）`);
  }
  return data;
}

async function reqOptional<T>(path: string, fallback: T, init?: RequestInit): Promise<T> {
  try {
    const res = await fetch(path, {
      headers: { "Content-Type": "application/json" },
      ...init,
    });
    if (res.status === 404) {
      return fallback;
    }
    if (!res.ok) {
      return fallback;
    }
    const text = await res.text();
    if (!text.trim()) {
      return fallback;
    }
    const parsed = JSON.parse(text) as T | null;
    return parsed ?? fallback;
  } catch {
    return fallback;
  }
}

export function formatCents(cents: number): string {
  const yuan = (cents / 100).toFixed(2);
  return `¥${yuan}`;
}

export function taskStatusLabel(status: string): string {
  const map: Record<string, string> = {
    pending: "待启动",
    running: "进行中",
    waiting_user: "等你确认",
    paused: "已暂停",
    completed: "已完成",
    failed: "失败",
    cancelled: "已取消",
  };
  return map[status] ?? status;
}

export const api = {
  overview: async (): Promise<Overview> => {
    const overview = await req<Overview>("/api/overview");
    return { ...overview, projects: overview.projects ?? [], tasks: overview.tasks ?? [], waiting: overview.waiting ?? [] };
  },
  seedDemo: () => req<{ ok: boolean }>("/api/demo/seed", { method: "POST", body: "{}" }),
  createTask: (payload: {
    title?: string;
    goal: string;
    kind?: string;
    scope: string;
    local_only: boolean;
    budget_cap_cents: number;
    auto_run: boolean;
    has_template?: boolean;
    local_sources?: LocalSourceSelection[];
  }) => req<{ id: string } | { task: { id: string } }>("/api/tasks", { method: "POST", body: JSON.stringify(payload) }),
  runLocalSourcesTask: (id: string) => req<unknown>(`/api/tasks/${encodeURIComponent(id)}/run`, { method: "POST", body: "{}" }),
  runExternalTask: (id: string, budgetCapCents: number, settingsRevision: string) =>
    req<unknown>(`/api/tasks/${encodeURIComponent(id)}/run`, {
      method: "POST",
      body: JSON.stringify({
        PreferredEngineID: "configured-external",
        AllowUpload: true,
        AllowPaidCall: true,
        BudgetCapCents: budgetCapCents,
        ExpectedModelSettingsRevision: settingsRevision,
      }),
    }),
  getTask: (id: string) => req<TaskDetail>(`/api/tasks/${id}`),
  pauseTask: (id: string) => req<unknown>(`/api/tasks/${id}/pause`, { method: "POST", body: "{}" }),
  cancelTask: (id: string) => req<unknown>(`/api/tasks/${id}/cancel`, { method: "POST", body: "{}" }),
  reviseTask: (id: string, goal: string) =>
    req<unknown>(`/api/tasks/${id}/revise`, {
      method: "POST",
      body: JSON.stringify({ goal, local_only: true, forbidden_actions: ["send_email", "publish"] }),
    }),
  recordCorrection: (
    taskId: string,
    payload: { episode_text: string; rule_text: string; promote_to_rule: boolean; no_record?: boolean; artifact_id?: string }
  ) => req<unknown>(`/api/tasks/${taskId}/correction`, { method: "POST", body: JSON.stringify(payload) }),
  resolveWaiting: (id: string, resolution: string, promote: boolean) =>
    req<WaitingItem>(`/api/waiting/${id}/resolve`, { method: "POST", body: JSON.stringify({ resolution, promote }) }),
  listMemory: (scope = "") =>
    req<{ nodes: MemoryNode[]; edges: MemoryEdge[]; tombstones: MemoryTombstone[] }>(
      `/api/memory${scope ? `?scope=${encodeURIComponent(scope)}` : ""}`
    ),
  searchMemory: (scope: string, query: string) =>
    req<{ all_nodes: MemoryNode[]; edges: MemoryEdge[] }>("/api/memory/search", {
      method: "POST",
      body: JSON.stringify({ scope, query, include_personal: true }),
    }),
  addMemory: (payload: { scope: string; kind: string; title: string; text: string }) =>
    req<MemoryNode>("/api/memory", { method: "POST", body: JSON.stringify({ ...payload, confirmed: true }) }),
  forgetMemory: (id: string) => req<{ forgotten: string }>(`/api/memory/${id}`, { method: "DELETE" }),
  listSkills: () => req<Skill[]>("/api/skills"),
  selectSkill: (scope: string, query: string, useAdaptive = true) =>
    req<SkillSelection>("/api/skills/select", {
      method: "POST",
      body: JSON.stringify({ scope, query, use_adaptive_ranker: useAdaptive, available_grants: ["read_local", "draft_local"] }),
    }),
  toggleSkill: (id: string, enabled: boolean) =>
    req<{ enabled: boolean }>(`/api/skills/${id}/toggle`, { method: "POST", body: JSON.stringify({ enabled }) }),
  listSect: () => req<Entitlement[]>("/api/sect"),
  evaluateSect: (payload: { billing_entity: string; allow_upload: boolean; budget_cap_cents: number }) =>
    req<RouteDecision>("/api/sect/evaluate", {
      method: "POST",
      body: JSON.stringify({ ...payload, require_zero_spend: payload.budget_cap_cents === 0 }),
    }),
  getGovernor: () => req<GovernorStatus>("/api/governor"),
  setGovernorActivity: (activities: string[], freeMemMiB?: number) =>
    req<GovernorStatus>("/api/governor/activity", {
      method: "POST",
      body: JSON.stringify({ activities, free_mem_mib: freeMemMiB }),
    }),
  setGovernorManual: (mode: string) =>
    req<GovernorStatus>("/api/governor/manual", { method: "POST", body: JSON.stringify({ mode }) }),
  resetLearning: () => req<{ ok: boolean }>("/api/learning/reset", { method: "POST", body: "{}" }),
  getBackupSettings: () => req<BackupSettings>("/api/legacy/backup/settings"),
  saveBackupSettings: (payload: Pick<BackupSettings, "enabled" | "directory" | "interval_minutes"> & { passphrase?: string }) =>
    req<BackupSettings>("/api/legacy/backup/settings", { method: "PUT", body: JSON.stringify(payload) }),
  listLegacyAttachments: () => req<LegacyAttachment[]>("/api/legacy/attachments"),
  addLegacyAttachment: (path: string) => req<LegacyAttachment>("/api/legacy/attachments", {
    method: "POST",
    body: JSON.stringify({ path }),
  }),
  saveLegacyAttachment: (id: string, directory: string) =>
    req<{ path: string }>(`/api/legacy/attachments/${encodeURIComponent(id)}/save`, {
      method: "POST",
      body: JSON.stringify({ directory }),
    }),
  exportLegacy: (passphrase: string, outputPath = "") =>
    req<{ output_path: string; snapshot_id: string; encrypted: boolean; bytes: number; file_count: number; warnings?: string[] }>(
      "/api/legacy/export",
      { method: "POST", body: JSON.stringify({ passphrase, output_path: outputPath }) }
    ),
  inspectLegacy: (archivePath: string, passphrase: string) =>
    req<LegacyInspectReport>("/api/legacy/inspect", {
      method: "POST",
      body: JSON.stringify({ archive_path: archivePath, passphrase }),
    }),
  restoreLegacy: (archivePath: string, passphrase: string) =>
    req<{ snapshot_id: string; skipped_duplicate_snapshot: boolean; restored_nodes: number; paused_items: number; pending_actions: number; restored_attachments?: number }>(
      "/api/legacy/restore",
      { method: "POST", body: JSON.stringify({ archive_path: archivePath, passphrase, preserve_conflicts: true }) }
    ),
  getDevice: () => req<{ profile: DeviceProfile; benchmarks: DeviceBenchmark[] | null }>("/api/device"),
  runDeviceBench: (taskKind = "weekly_report") =>
    req<DeviceBenchmark>("/api/device/bench", { method: "POST", body: JSON.stringify({ task_kind: taskKind }) }),
  listMCPTools: () => req<MCPToolSummary[]>("/api/mcp/tools"),
  listEvalCases: () => req<EvalCaseRecord[]>("/api/eval/cases"),
  runEval: (baselinePassRate = 1.0) =>
    req<EvalSuiteReport>("/api/eval/run", { method: "POST", body: JSON.stringify({ baseline_pass_rate: baselinePassRate }) }),
  consolidateMemory: (scope = "project:qinghe", proposeProcedural = true) =>
    req<ConsolidationReport>("/api/memory/consolidate", {
      method: "POST",
      body: JSON.stringify({ scope, propose_procedural: proposeProcedural }),
    }),
  getPolicyHistory: (scope = "project:qinghe") =>
    reqOptional<PolicyHistoryEntry[]>(`/api/policy/history?scope=${encodeURIComponent(scope)}`, []),
  rollbackPolicy: (payload: { scope: string; target_version: number; reason: string }) =>
    req<PolicyRollbackResponse>("/api/policy/rollback", {
      method: "POST",
      body: JSON.stringify(payload),
    }),
  getExpiringQuotas: (withinHours = 168) =>
    reqOptional<ExpiringQuotaReminder[]>(`/api/sect/expiring?within_hours=${encodeURIComponent(String(withinHours))}`, []),
  getNativeSignals: () => reqOptional<NativeSignals | null>("/api/governor/native", null),
  getDeviceBaseline: () => reqOptional<BaselineMatrix | null>("/api/device/baseline", null),
  getModelSettings: () => req<ModelSettings>("/api/settings/models"),
  saveModelSettings: (payload: ModelSettingsInput) => req<ModelSettings>("/api/settings/models", {
    method: "PUT",
    body: JSON.stringify(payload),
  }),
  probeConfiguredLocalModel: (payload: ModelSettingsInput["local"]) =>
    req<LocalLLMProbeResult>("/api/settings/models/probe", { method: "POST", body: JSON.stringify(payload) }),
  probeLocalLLM: (payload: { runtime: LocalLLMRuntime; endpoint: string; model?: string }) =>
    req<LocalLLMProbeResult>("/api/device/local-llm/probe", {
      method: "POST",
      body: JSON.stringify(payload.model?.trim() ? { ...payload, model: payload.model.trim() } : { runtime: payload.runtime, endpoint: payload.endpoint }),
    }),
};
