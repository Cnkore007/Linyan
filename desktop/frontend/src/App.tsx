import { useCallback, useEffect, useState } from "react";
import { api } from "./api/client";
import { readLocalSourcePreferences, saveLocalSourcePreferences } from "./api/localSourcePreferences";
import { boundedError } from "./components/PathField";
import { GovernorView } from "./components/GovernorView";
import { HomeView } from "./components/HomeView";
import { LegacyView } from "./components/LegacyView";
import { MemoryView } from "./components/MemoryView";
import { SectView } from "./components/SectView";
import { SkillsView } from "./components/SkillsView";
import { SystemView } from "./components/SystemView";
import { TaskWorkbench } from "./components/TaskWorkbench";
import type {
  DeviceBenchmark,
  DeviceProfile,
  Entitlement,
  EvalCaseRecord,
  GovernorStatus,
  LocalSourceSelection,
  MCPToolSummary,
  ModelSettings,
  MemoryEdge,
  MemoryNode,
  MemoryTombstone,
  Overview,
  Skill,
  TaskDetail,
} from "./types/linyan";

type Tab = "home" | "memory" | "skills" | "sect" | "governor" | "legacy" | "system";

function serviceHost(endpoint?: string): string | undefined {
  if (!endpoint) return undefined;
  try {
    const url = new URL(endpoint);
    return url.protocol === "https:" ? url.host : undefined;
  } catch {
    return undefined;
  }
}

export function App() {
  const [tab, setTab] = useState<Tab>("home");
  const [overview, setOverview] = useState<Overview | null>(null);
  const [activeDetail, setActiveDetail] = useState<TaskDetail | null>(null);
  const [memoryData, setMemoryData] = useState<{
    nodes: MemoryNode[];
    edges: MemoryEdge[];
    tombstones: MemoryTombstone[];
  }>({ nodes: [], edges: [], tombstones: [] });
  const [skills, setSkills] = useState<Skill[]>([]);
  const [entitlements, setEntitlements] = useState<Entitlement[]>([]);
  const [sysData, setSysData] = useState<{
    profile: DeviceProfile | null;
    benchmarks: DeviceBenchmark[];
    mcpTools: MCPToolSummary[];
    evalCases: EvalCaseRecord[];
  }>({ profile: null, benchmarks: [], mcpTools: [], evalCases: [] });
  const [error, setError] = useState("");
  const [localSources, setLocalSources] = useState(readLocalSourcePreferences);
  const [modelSettings, setModelSettings] = useState<ModelSettings | null>(null);

  const loadOverview = useCallback(async () => {
    try {
      const ov = await api.overview();
      setOverview(ov);
      setError("");
    } catch (e) {
      setError((e as Error).message);
    }
  }, []);

  const loadTabData = useCallback(async (t: Tab) => {
    try {
      if (t === "memory") {
        setMemoryData(await api.listMemory());
      } else if (t === "skills") {
        setSkills(await api.listSkills());
      } else if (t === "sect") {
        setEntitlements(await api.listSect());
      } else if (t === "system") {
        const [dev, mcpTools, evalCases] = await Promise.all([api.getDevice(), api.listMCPTools(), api.listEvalCases()]);
        setSysData({
          profile: dev.profile,
          benchmarks: dev.benchmarks ?? [],
          mcpTools: mcpTools ?? [],
          evalCases: evalCases ?? [],
        });
      }
    } catch (e) {
      setError((e as Error).message);
    }
  }, []);

  useEffect(() => {
    void loadOverview();
    const es = new EventSource("/api/events");
    const refresh = () => void loadOverview();
    es.addEventListener("update", refresh);
    es.addEventListener("governor", refresh);
    return () => es.close();
  }, [loadOverview]);

  useEffect(() => {
    void loadTabData(tab);
  }, [tab, loadTabData]);

  useEffect(() => {
    if (tab !== "home") return;
    let active = true;
    void api.getModelSettings().then(
      (settings) => { if (active) setModelSettings(settings); },
      () => { if (active) setModelSettings(null); },
    );
    return () => { active = false; };
  }, [tab]);

  const external = modelSettings?.mode === "external" && modelSettings.external?.key_configured && modelSettings.external.keychain_available
    ? modelSettings.external : undefined;
  const externalHost = serviceHost(external?.endpoint);
  const externalService = externalHost && external ? `${externalHost} · ${external.model}` : undefined;
  const externalSettingsRevision = external?.settings_revision;

  async function createTask(goal: string, scope: string, localOnly: boolean, sources: LocalSourceSelection[] = [], externalBudgetCents?: number) {
    if (externalBudgetCents !== undefined) {
      if (localOnly || sources.length || !external || !externalService || !externalSettingsRevision ||
        !Number.isSafeInteger(externalBudgetCents) || externalBudgetCents < external.cost_per_call_cents) {
        throw new Error("请核对外部服务、付费上限和本机来源设置。");
      }
      const current = await api.getModelSettings();
      if (current.mode !== "external" || !current.external.key_configured || !current.external.keychain_available ||
        current.external.settings_revision !== externalSettingsRevision) {
        setModelSettings(current);
        throw new Error("外部服务配置已变更，请核对后重新授权。");
      }
      const task = await api.createTask({
        goal, scope, kind: "general", local_only: false, budget_cap_cents: externalBudgetCents, auto_run: false,
      });
      if (!("id" in task) || !task.id) throw new Error("后台未返回任务编号。");
      try {
        await api.runExternalTask(task.id, externalBudgetCents, externalSettingsRevision);
      } catch (cause) {
        throw new Error(`任务已创建，调用未完成。${boundedError(cause, "请查看任务详情。")}`);
      } finally {
        await loadOverview();
      }
      return;
    }
    await api.createTask({
      goal, scope, local_only: localOnly || sources.length > 0, budget_cap_cents: 0,
      auto_run: true, has_template: true, local_sources: sources.length ? sources : undefined,
    });
    await loadOverview();
  }

  const openTask = async (id: string) => {
    const det = await api.getTask(id);
    setActiveDetail(det);
    setTab("home");
  };

  const refreshDetailIfOpen = async (id: string) => {
    if (activeDetail && activeDetail.task.id === id) {
      setActiveDetail(await api.getTask(id));
    }
    await loadOverview();
  };

  const handleGovernorUpdate = (next: GovernorStatus) => {
    setOverview((prev) => (prev ? { ...prev, governor: next } : prev));
  };

  return (
    <div className="shell">
      <header className="topbar">
        <div className="brand">
          <div className="brand-mark" aria-hidden="true">
            <svg width="20" height="20" viewBox="0 0 36 36">
              <g fill="none" stroke="#ceefa9" strokeWidth="2.4">
                <path d="M7 18Q14 16 18 6Q21 15 29 18Q21 21 18 30Q15 21 7 18Z" />
                <circle cx="18" cy="18" r="2.2" fill="#ceefa9" />
              </g>
            </svg>
          </div>
          <span>灵衍 · Linyan</span>
        </div>

        <nav className="nav-tabs" aria-label="主导航">
          {[
            ["home", "主工作台"],
            ["memory", "记忆"],
            ["skills", "功法"],
            ["sect", "宗门"],
            ["governor", "退让策略"],
            ["legacy", "传承"],
            ["system", "系统与评测"],
          ].map(([id, label]) => (
            <button
              key={id}
              type="button"
              aria-pressed={tab === id}
              onClick={() => {
                setTab(id as Tab);
                if (id !== "home") setActiveDetail(null);
              }}
            >
              {label}
            </button>
          ))}
        </nav>

        {overview && (
          <button
            type="button"
            className={`gov-pill ${overview.governor.heavy_allowed ? "" : "warn"}`}
            onClick={() => setTab("governor")}
            title={overview.governor.reason}
          >
            <span className="dot" />
            {overview.governor.heavy_allowed ? "本机空闲可用" : "前台优先保护中"}
          </button>
        )}
      </header>

      <main style={{ marginTop: 22 }}>
        {error && (
          <div className="alert danger" style={{ marginBottom: 16 }}>
            连接后台失败：{error}（请确认 <code>linyan-daemon</code> 已启动）
          </div>
        )}

        {!overview ? (
          <div className="card empty-state">正在连接本机主脑后台…</div>
        ) : tab === "home" && activeDetail ? (
          <TaskWorkbench
            detail={activeDetail}
            onBack={() => setActiveDetail(null)}
            onRunLocalSources={async (id) => {
              await api.runLocalSourcesTask(id);
              await refreshDetailIfOpen(id);
            }}
            onPause={async (id) => {
              await api.pauseTask(id);
              await refreshDetailIfOpen(id);
            }}
            onCancel={async (id) => {
              await api.cancelTask(id);
              await refreshDetailIfOpen(id);
            }}
            onRevise={async (id, goal) => {
              await api.reviseTask(id, goal);
              await refreshDetailIfOpen(id);
            }}
            onCorrection={async (id, payload) => {
              await api.recordCorrection(id, payload);
              await refreshDetailIfOpen(id);
            }}
          />
        ) : tab === "home" ? (
          <HomeView
            overview={overview}
            localSources={localSources}
            externalCostCents={externalService && externalSettingsRevision ? external?.cost_per_call_cents : undefined}
            externalService={externalService}
            externalSettingsRevision={externalSettingsRevision}
            onCreateTask={createTask}
            onOpenTask={(id) => void openTask(id)}
            onPauseTask={async (id) => {
              await api.pauseTask(id);
              await loadOverview();
            }}
            onCancelTask={async (id) => {
              await api.cancelTask(id);
              await loadOverview();
            }}
            onResolveWaiting={async (id, resolution, promote) => {
              await api.resolveWaiting(id, resolution, promote);
              await loadOverview();
            }}
            onSeedDemo={async () => {
              await api.seedDemo();
              await loadOverview();
            }}
          />
        ) : tab === "memory" ? (
          <MemoryView
            nodes={memoryData.nodes}
            edges={memoryData.edges}
            tombstones={memoryData.tombstones}
            onRefresh={async () => {
              setMemoryData(await api.listMemory());
              await loadOverview();
            }}
          />
        ) : tab === "skills" ? (
          <SkillsView
            skills={skills}
            learning={overview.learning}
            onRefresh={async () => {
              setSkills(await api.listSkills());
              await loadOverview();
            }}
          />
        ) : tab === "sect" ? (
          <SectView entitlements={entitlements} />
        ) : tab === "governor" ? (
          <GovernorView status={overview.governor} onUpdate={handleGovernorUpdate} />
        ) : tab === "legacy" ? (
          <LegacyView onRestored={loadOverview} />
        ) : (
          <SystemView
            profile={sysData.profile}
            benchmarks={sysData.benchmarks}
            mcpTools={sysData.mcpTools}
            evalCases={sysData.evalCases}
            localSources={localSources}
            onSaveSources={(sources) => {
              saveLocalSourcePreferences(sources);
              setLocalSources(sources);
            }}
            onSaveModels={setModelSettings}
            onRefresh={async () => {
              await loadTabData("system");
              await loadOverview();
            }}
          />
        )}
      </main>

      <footer className="footer">
        <span>本地优先 · 永久免费 · 无静默外发与扣费</span>
        <span>灵衍 · Linyan Phase 1</span>
      </footer>
    </div>
  );
}
