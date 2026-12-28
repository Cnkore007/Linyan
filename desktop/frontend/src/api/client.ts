import type {
  Artifact,
  ArtifactAdoption,
  BackupSettings,
  BaselineMatrix,
  ConsolidationReport,
  DeviceBenchmark,
  DeviceProfile,
  DraftEditPreview,
  DraftEditRequest,
  DraftHistory,
  EvalCaseRecord,
  EvalSuiteReport,
  ExternalTaskPreview,
  ExternalTaskStep,
  ExternalTaskStepResult,
  GovernorStatus,
  LegacyAttachment,
  LegacyInspectReport,
  LocalLLMProbeResult,
  LocalLLMRuntime,
  LocalSourceSelection,
  MCPServerSummary,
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
  Project,
  Skill,
  SkillSelection,
  Task,
  TaskDetail,
  WaitingItem,
  WeeklyPeriod,
  WeeklyRevision,
} from "../types/linyan";

import type { ForgetImpact, MemoryMatchReason } from "./longTermAssets";

export function hasCurrentExternalDraft({ task, actions }: TaskDetail): boolean {
  return Boolean(task.active_run_id) && actions.some((action) =>
    action.id === `external-inference:${task.id}:${task.revision}` &&
    action.operation === "external_inference" && action.state === "completed" &&
    action.run_id === task.active_run_id && action.task_revision === task.revision,
  );
}

export async function req<T>(path: string, init?: RequestInit): Promise<T> {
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
  overview: async (signal?: AbortSignal): Promise<Overview> => {
    const overview = await req<Overview>("/api/overview", { signal });
    return { ...overview, projects: overview.projects ?? [], tasks: overview.tasks ?? [], waiting: overview.waiting ?? [] };
  },
  createProject: (title: string) => req<Project>("/api/projects", { method: "POST", body: JSON.stringify({ title }) }),
  createTask: (payload: {
    title?: string;
    goal: string;
    kind?: string;
    scope: string;
    local_only: boolean;
    budget_cap_cents: number;
    auto_run: boolean;
    has_template?: boolean;
    cloud_stages?: boolean;
    customer_id?: string;
    weekly_period?: WeeklyPeriod;
    local_sources?: LocalSourceSelection[];
  }) => req<{ id: string } | { task: { id: string } }>("/api/tasks", { method: "POST", body: JSON.stringify(payload) }),
  runLocalSourcesTask: (id: string) => req<unknown>(`/api/tasks/${encodeURIComponent(id)}/run`, { method: "POST", body: "{}" }),
  previewExternalTask: (id: string, budgetCapCents: number, step: ExternalTaskStep) =>
    req<ExternalTaskPreview>(`/api/tasks/${encodeURIComponent(id)}/external-preview`, {
      method: "POST", body: JSON.stringify({ budget_cap_cents: budgetCapCents, step }),
    }),
  withdrawExternalPreview: (id: string, approvalToken: string) =>
    req<void>(`/api/tasks/${encodeURIComponent(id)}/external-preview/${encodeURIComponent(approvalToken)}`, { method: "DELETE" }),
  runExternalTask: (id: string, preview: ExternalTaskPreview) =>
    req<{ external_step_result?: ExternalTaskStepResult }>(`/api/tasks/${encodeURIComponent(id)}/run`, {
      method: "POST",
      body: JSON.stringify({
        PreferredEngineID: "configured-external",
        AllowUpload: true,
        AllowPaidCall: true,
        BudgetCapCents: preview.budget_cap_cents,
        ExpectedModelSettingsRevision: preview.settings_revision,
        ExternalApprovalToken: preview.approval_token,
        external_step: preview.step,
      }),
    }),
  getTask: (id: string, signal?: AbortSignal) => req<TaskDetail>(`/api/tasks/${encodeURIComponent(id)}`, { signal }),
  previewDraftEdits: (id: string, payload: DraftEditRequest) =>
    req<DraftEditPreview>(`/api/tasks/${encodeURIComponent(id)}/draft-edits/preview`, {
      method: "POST", body: JSON.stringify(payload),
    }),
  applyDraftEdits: (id: string, payload: DraftEditRequest & { preview_token?: string }) =>
    req<{ artifacts: Artifact[] }>(`/api/tasks/${encodeURIComponent(id)}/draft-edits/apply`, {
      method: "POST", body: JSON.stringify(payload),
    }),
  undoDraftEdit: (id: string, payload: { task_revision: number; artifact_id: string; expected_version: number }) =>
    req<{ artifact: Artifact }>(`/api/tasks/${encodeURIComponent(id)}/draft-edits/undo`, {
      method: "POST", body: JSON.stringify(payload),
    }),
  getDraftHistory: (id: string, artifactId: string, signal?: AbortSignal) =>
    req<DraftHistory>(`/api/tasks/${encodeURIComponent(id)}/draft-edits/${encodeURIComponent(artifactId)}/history`, { signal }),
  adoptArtifact: (id: string, artifactId: string, taskRevision: number, version: number) =>
    req<ArtifactAdoption>(`/api/tasks/${encodeURIComponent(id)}/artifacts/${encodeURIComponent(artifactId)}/adopt`, {
      method: "POST", body: JSON.stringify({ task_revision: taskRevision, expected_version: version }),
    }),
  reconcileExternalAction: (id: string, actionId: string, outcome: "completed" | "not_completed", receipt: string) =>
    req<unknown>(`/api/tasks/${encodeURIComponent(id)}/actions/${encodeURIComponent(actionId)}/reconcile`, {
      method: "POST", body: JSON.stringify({ outcome, receipt }),
    }),
  pauseTask: (id: string, taskRevision?: number) => req<Task>(`/api/tasks/${encodeURIComponent(id)}/pause`, {
    method: "POST", body: taskRevision === undefined ? undefined : JSON.stringify({ task_revision: taskRevision }),
  }),
  resumeExternalTask: (id: string, revision: number) => req<Task>(`/api/tasks/${encodeURIComponent(id)}/resume`, {
    method: "POST", body: JSON.stringify({ task_revision: revision }),
  }),
  cancelTask: (id: string) => req<unknown>(`/api/tasks/${id}/cancel`, { method: "POST", body: "{}" }),
  reviseTask: (id: string, goal: string, localOnly: boolean, forbidSending = localOnly, weekly?: WeeklyRevision) =>
    req<unknown>(`/api/tasks/${id}/revise`, {
      method: "POST",
      body: JSON.stringify({
        goal, local_only: localOnly, forbidden_actions: localOnly || forbidSending ? ["send_email", "publish"] : [],
        customer_id: weekly?.id, weekly_period: weekly?.weeklyPeriod, expected_revision: weekly?.revision,
      }),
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
  searchMemory: (scope: string, query: string, signal?: AbortSignal) =>
    req<{ all_nodes: MemoryNode[]; edges: MemoryEdge[]; reasons?: Record<string, MemoryMatchReason> }>("/api/memory/search", {
      signal,
      method: "POST",
      body: JSON.stringify({ scope, query, include_personal: true }),
    }),
  addMemory: (payload: { scope: string; kind: string; title: string; text: string }) =>
    req<MemoryNode>("/api/memory", { method: "POST", body: JSON.stringify({ ...payload, confirmed: true }) }),
  forgetMemory: (id: string) => req<{ forgotten: string; impact?: ForgetImpact }>(`/api/memory/${encodeURIComponent(id)}`, { method: "DELETE" }),
  listSkills: () => req<Skill[]>("/api/skills"),
  selectSkill: (scope: string, query: string, useAdaptive = true) =>
    req<SkillSelection>("/api/skills/select", {
      method: "POST",
      body: JSON.stringify({ scope, query, use_adaptive_ranker: useAdaptive, available_grants: ["read_local", "draft_local"] }),
    }),
  toggleSkill: (id: string, enabled: boolean) =>
    req<{ enabled: boolean }>(`/api/skills/${id}/toggle`, { method: "POST", body: JSON.stringify({ enabled }) }),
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
  exportLegacy: (passphrase: string, outputPath = "", excludeAttachments = false) =>
    req<{ output_path: string; snapshot_id: string; encrypted: boolean; bytes: number; file_count: number; excluded_attachment_count?: number; warnings?: string[] }>(
      "/api/legacy/export",
      { method: "POST", body: JSON.stringify({ passphrase, output_path: outputPath, exclude_attachments: excludeAttachments }) }
    ),
  inspectLegacy: (archivePath: string, passphrase: string) =>
    req<LegacyInspectReport>("/api/legacy/inspect", {
      method: "POST",
      body: JSON.stringify({ archive_path: archivePath, passphrase }),
    }),
  restoreLegacy: (archivePath: string, passphrase: string, expectedSnapshotID?: string) =>
    req<{ snapshot_id: string; skipped_duplicate_snapshot: boolean; restored_nodes: number; paused_items: number; pending_actions: number; restored_attachments?: number; restored_evolution_replays?: number }>(
      "/api/legacy/restore",
      { method: "POST", body: JSON.stringify({ archive_path: archivePath, passphrase, preserve_conflicts: true, expected_snapshot_id: expectedSnapshotID }) }
    ),
  checkConnectivity: (signal: AbortSignal) =>
    req<{ github: boolean; ollama: boolean }>("/api/device/connectivity", { method: "POST", signal, body: "{}" }),
  getAgents: (signal: AbortSignal) => req<string[]>("/api/device/setup?phase=agents", { signal }),
  getSetup: (signal: AbortSignal, dependenciesOnly=false) => req<{
    network_available: boolean; agents: string[]; runtimes: string[]; skills: number;
    model_state: "configured" | "available" | "absent" | "unreachable" | "missing" | "external";
    ollama_ready: boolean; candidate?: ModelSettingsInput["local"];
  }>(dependenciesOnly ? "/api/device/setup?phase=dependencies" : "/api/device/setup", { signal }),
  enableLocal: (local: ModelSettingsInput["local"], download: boolean, signal: AbortSignal) =>
    req<{enabled: boolean}>("/api/device/setup", { method: "POST", signal, body: JSON.stringify({ local, download, test_and_enable: true }) }),
  getDevice: (signal?: AbortSignal) => req<{ profile: DeviceProfile; benchmarks: DeviceBenchmark[] | null }>("/api/device", { signal }),
  runDeviceBench: (taskKind = "weekly_report") =>
    req<DeviceBenchmark>("/api/device/bench", { method: "POST", body: JSON.stringify({ task_kind: taskKind }) }),
  listMCPTools: () => req<MCPToolSummary[]>("/api/mcp/tools"),
  listMCPServers: (signal?: AbortSignal) => req<MCPServerSummary[]>("/api/mcp/servers", { signal }),
  syncMCPServer: (input: { server_id: string; endpoint: string; allowed_scopes: string[]; trusted: boolean; headers?: Record<string, string> }, signal: AbortSignal) =>
    req<{ server_id: string; count: number; tools: MCPToolSummary[] }>("/api/mcp/sync", { method: "POST", body: JSON.stringify(input), signal }),
  revokeMCPServer: (id: string) => req<void>(`/api/mcp/servers/${encodeURIComponent(id)}`, { method: "DELETE" }),
  listEvalCases: () => req<EvalCaseRecord[]>("/api/eval/cases"),
  runEval: (baselinePassRate = 1.0) =>
    req<EvalSuiteReport>("/api/eval/run", { method: "POST", body: JSON.stringify({ baseline_pass_rate: baselinePassRate }) }),
  consolidateMemory: (scope = "personal", proposeProcedural = true) =>
    req<ConsolidationReport>("/api/memory/consolidate", {
      method: "POST",
      body: JSON.stringify({ scope, propose_procedural: proposeProcedural }),
    }),
  getPolicyHistory: (scope = "personal") =>
    reqOptional<PolicyHistoryEntry[]>(`/api/policy/history?scope=${encodeURIComponent(scope)}`, []),
  rollbackPolicy: (payload: { scope: string; target_version: number; reason: string }) =>
    req<PolicyRollbackResponse>("/api/policy/rollback", {
      method: "POST",
      body: JSON.stringify(payload),
    }),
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
