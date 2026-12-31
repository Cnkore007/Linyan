import {
  MessageSquare,
  Brain,
  Blocks,
  Activity,
  Archive,
  Monitor,
  Settings,
  X,
} from "lucide-static";
import { useCallback, useEffect, useState } from "react";
import type { SetupReport } from "./appearance/adapt";
import { api, hasCurrentExternalDraft } from "./api/client";
import {
  readLocalSourcePreferences,
  saveLocalSourcePreferences,
} from "./api/localSourcePreferences";
import { GovernorView } from "./components/GovernorView";
import { LiveScreenDraftReview, LiveScreenLaunch, LiveScreenParticle, useDesktopLiveScreen, type LiveScreenDraft, type LiveAppAction } from "./components/DesktopLiveScreen";
import { useDesktopVoice } from "./components/DesktopVoice";
import { completeGuide, initialGuide, Onboarding } from "./components/Onboarding";
import { HomeView } from "./components/HomeView";
import { LegacyView } from "./components/LegacyView";
import { MemoryView } from "./components/MemoryView";
import { SkillsView } from "./components/SkillsView";
import { SystemView } from "./components/SystemView";
import { TaskWorkbench } from "./components/TaskWorkbench";
import type {
  DeviceBenchmark,
  DeviceProfile,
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
  WeeklyPeriod,
} from "./types/linyan";

type Tab =
  "home" | "memory" | "skills" | "governor" | "legacy" | "system";

const icons: Record<string, string> = {
  home: MessageSquare,
  memory: Brain,
  skills: Blocks,
  governor: Activity,
  legacy: Archive,
  system: Monitor,
};
const pages: Record<Tab, string> = {
  home: "对话",
  memory: "记忆",
  skills: "技能",
  legacy: "备份与恢复",
  governor: "性能与资源",
  system: "系统",
};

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
  const [liveScreenInput, setLiveScreenInput] = useState<{ target: "home" | "memory"; draft: LiveScreenDraft }>();
  const clearLiveScreenInput = useCallback(() => setLiveScreenInput(undefined), []);
  const [overview, setOverview] = useState<Overview | null>(null);
  const [activeDetail, setActiveDetail] = useState<TaskDetail | null>(null);
  const [memoryData, setMemoryData] = useState<{
    nodes: MemoryNode[];
    edges: MemoryEdge[];
    tombstones: MemoryTombstone[];
  }>({ nodes: [], edges: [], tombstones: [] });
  const [skills, setSkills] = useState<Skill[]>([]);
  const [sysData, setSysData] = useState<{
    profile: DeviceProfile | null;
    benchmarks: DeviceBenchmark[];
    mcpTools: MCPToolSummary[];
    evalCases: EvalCaseRecord[];
  }>({ profile: null, benchmarks: [], mcpTools: [], evalCases: [] });
  const [report, setReport] = useState<SetupReport>();
  useEffect(() => {
    const openGuide = (event: Event) => {
      setReport((event as CustomEvent<SetupReport>).detail ?? undefined);
      setActiveDetail(null);
      setGuide(0);
      setTab("system");
    };
    window.addEventListener("linyan:setup-guide", openGuide);
    return () => window.removeEventListener("linyan:setup-guide", openGuide);
  }, []);
  const [guide, setGuide] = useState<number | null>(null);
  const liveAppAction = useCallback((action: LiveAppAction) => {
    switch (action) {
      case "collapse":
        window.dispatchEvent(new Event("linyan:collapse"));
        return;
      case "home":
      case "memory":
      case "skills":
      case "system":
        setActiveDetail(null);
        setGuide(null);
        setTab(action);
        break;
      case "draft":
      case "expand":
        break;
      default:
        return;
    }
    window.dispatchEvent(new Event("linyan:expand"));
  }, []);
  const liveScreen = useDesktopLiveScreen(liveAppAction);
  const [guideDismissed, setGuideDismissed] = useState(false);
  const [error, setError] = useState("");
  const [localSources, setLocalSources] = useState(readLocalSourcePreferences);
  const [modelSettings, setModelSettings] = useState<ModelSettings | null>(
    null,
  );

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
      } else if (t === "system") {
        const [dev, mcpTools, evalCases] = await Promise.all([
          api.getDevice(),
          api.listMCPTools(),
          api.listEvalCases(),
        ]);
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

  const openTaskID = activeDetail?.task.id;
  useEffect(() => {
    void loadOverview();
    const es = new EventSource("/api/events");
    let detailRequest: AbortController | undefined;
    const refreshOverview = () => void loadOverview();
    const refresh = () => {
      refreshOverview();
      if (!openTaskID) return;
      detailRequest?.abort();
      const request = new AbortController();
      detailRequest = request;
      void api.getTask(openTaskID, request.signal).then((detail) => {
        if (request.signal.aborted) return;
        setActiveDetail((current) => current?.task.id === openTaskID && detail.task.revision >= current.task.revision ? detail : current);
      }).catch(() => {});
    };
    es.addEventListener("ready", refresh);
    es.addEventListener("update", refresh);
    es.addEventListener("governor", refreshOverview);
    return () => {
      detailRequest?.abort();
      es.close();
    };
  }, [loadOverview, openTaskID]);

  useEffect(() => {
    void loadTabData(tab);
  }, [tab, loadTabData]);

  useEffect(() => {
    if (tab !== "home" && tab !== "system") return;
    let active = true;
    const refreshModels = () =>
      void api.getModelSettings().then(
        (settings) => {
          if (active) setModelSettings(settings);
        },
        () => {
          if (active) setModelSettings(null);
        },
      );
    refreshModels();
    window.addEventListener("linyan:model-changed", refreshModels);
    return () => {
      window.removeEventListener("linyan:model-changed", refreshModels);
      active = false;
    };
  }, [tab]);

  const external =
    modelSettings?.mode === "external" &&
    modelSettings.external?.key_configured &&
    modelSettings.external.keychain_available
      ? modelSettings.external
      : undefined;
  const externalHost = serviceHost(external?.endpoint);
  const externalService =
    externalHost && external
      ? `${externalHost} · ${external.model}`
      : undefined;
  const externalSettingsRevision = external?.settings_revision;

  async function createTask(
    goal: string,
    scope: string,
    localOnly: boolean,
    sources: LocalSourceSelection[] = [],
    externalBudgetCents?: number,
    customerID?: string,
    weeklyPeriod?: WeeklyPeriod,
  ) {
    if (externalBudgetCents !== undefined) {
      const cloudWeekly = /周报|\bweekly report\b/i.test(goal) && scope !== "personal" &&
        sources.some((source) => source.kind === "folder");
      if (
        localOnly ||
        (sources.length > 0 && !cloudWeekly) ||
        !external ||
        !externalService ||
        !externalSettingsRevision ||
        !Number.isSafeInteger(externalBudgetCents) ||
        externalBudgetCents < external.cost_per_call_cents
      ) {
        throw new Error("请核对外部服务、付费上限和本机来源设置。");
      }
      const current = await api.getModelSettings();
      if (
        current.mode !== "external" ||
        !current.external.key_configured ||
        !current.external.keychain_available ||
        current.external.settings_revision !== externalSettingsRevision
      ) {
        setModelSettings(current);
        throw new Error("外部服务配置已变更，请核对后重新授权。");
      }
      const task = await api.createTask({
        goal,
        scope,
        kind: cloudWeekly ? "weekly_report" : "general",
        local_only: false,
        budget_cap_cents: externalBudgetCents,
        auto_run: false,
        cloud_stages: cloudWeekly || undefined,
        customer_id: customerID,
        weekly_period: weeklyPeriod,
        local_sources: cloudWeekly ? sources : undefined,
      });
      if (!("id" in task) || !task.id) throw new Error("后台未返回任务编号。");
      await openTask(task.id);
      await loadOverview();
      return;
    }
    const result = await api.createTask({
      goal,
      scope,
      kind: customerID || weeklyPeriod ? "weekly_report" : undefined,
      local_only: localOnly || sources.length > 0,
      budget_cap_cents: 0,
      auto_run: true,
      customer_id: customerID,
      weekly_period: weeklyPeriod,
      local_sources: sources.length ? sources : undefined,
    });
    const taskId = "task" in result ? result.task.id : result.id;
    if (taskId) await openTask(taskId);
    await loadOverview();
  }

  const openTask = async (id: string) => {
    const det = await api.getTask(id);
    setActiveDetail(det);
    setTab("home");
  };

  const refreshDetailIfOpen = async (id: string) => {
    const detail = await api.getTask(id);
    setActiveDetail((current) => current?.task.id === id && detail.task.revision >= current.task.revision
      ? detail : current);
    await loadOverview();
  };

  const guiding = tab === "system" && guide != null;
  const voiceTask = tab === "home" ? activeDetail?.task : undefined;
  const canPauseVoiceTask = Boolean(voiceTask && (
    ["pending", "running", "waiting_user", "failed"].includes(voiceTask.status) ||
    (voiceTask.status === "completed" && activeDetail && hasCurrentExternalDraft(activeDetail))
  ));
  const voice = useDesktopVoice(`${tab}:${voiceTask?.id ?? ""}:${voiceTask?.revision ?? ""}`, canPauseVoiceTask && voiceTask ? async () => {
    const paused = await api.pauseTask(voiceTask.id, voiceTask.revision);
    setActiveDetail((current) => current?.task.id === paused.id && current.task.revision === paused.revision
      ? { ...current, task: paused } : current);
    await refreshDetailIfOpen(voiceTask.id).catch(() => {});
  } : undefined, voiceTask ? {
    id: voiceTask.id,
    revision: voiceTask.revision,
    refreshAfterPause: () => refreshDetailIfOpen(voiceTask.id),
  } : undefined);
  const saveSources = (sources: LocalSourceSelection[]) => {
    saveLocalSourcePreferences(sources);
    setLocalSources(sources);
  };
  const handleGovernorUpdate = (next: GovernorStatus) => {
    setOverview((prev) => (prev ? { ...prev, governor: next } : prev));
  };

  return (
    <div className="shell">
      <div className="topbar">
        <nav className="nav-tabs" aria-label="主导航">
          {Object.entries(pages).map(([id, label]) => (
            <button
              key={id}
              data-page={id}
              type="button"
              aria-pressed={tab === id}
              onClick={() => {
                setTab(id as Tab);
                setActiveDetail(null);
                setGuide(null);
              }}
            >
              <span
                aria-hidden="true"
                dangerouslySetInnerHTML={{ __html: icons[id] }}
              />
              {label}
            </button>
          ))}
          <button
            id="appearance"
            type="button"
            onClick={() => window.dispatchEvent(new Event("linyan:appearance"))}
          >
            <span
              aria-hidden="true"
              dangerouslySetInnerHTML={{ __html: Settings }}
            />
            设定
          </button>
        </nav>

        {overview && (
          <button
            type="button"
            className={`gov-pill ${overview.governor.heavy_allowed ? "" : "warn"}`}
            onClick={() => setTab("governor")}
            title={overview.governor.reason}
          >
            <span className="dot" />
            {overview.governor.heavy_allowed ? "本机可用" : "前台优先"}
          </button>
        )}
      </div>
      <div className="page-heading">
        <span>
          {guiding
            ? "系统设定 · 新手引导"
            : tab === "home" && activeDetail
              ? "任务详情"
              : pages[tab]}
        </span>
        <button
          type="button"
          aria-label="收起工作台"
          onClick={() => window.dispatchEvent(new Event("linyan:collapse"))}
        >
          <span aria-hidden="true" dangerouslySetInnerHTML={{ __html: X }} />
        </button>
      </div>

      <main key={tab + (activeDetail?.task.id ?? "")} tabIndex={-1}>
        {error && (
          <div className="alert danger" style={{ marginBottom: 16 }}>
            连接后台失败：{error}（请确认 <code>linyan-daemon</code> 已启动）
          </div>
        )}

        <LiveScreenParticle liveScreen={liveScreen} />
        <LiveScreenDraftReview
          liveScreen={liveScreen}
          onTask={(draft) => {
            setLiveScreenInput({ target: "home", draft });
            setActiveDetail(null);
            setGuide(null);
            setTab("home");
          }}
          onMemory={(draft) => {
            setLiveScreenInput({ target: "memory", draft });
            setActiveDetail(null);
            setGuide(null);
            setTab("memory");
          }}
        />
        {!overview ? (
          <div className="card empty-state">正在连接本机后台服务…</div>
        ) : tab === "home" && activeDetail ? (
          <TaskWorkbench
            key={activeDetail.task.id}
            detail={activeDetail}
            voice={voice}
            canPauseVoiceTask={canPauseVoiceTask}
            onBack={() => setActiveDetail(null)}
            onRefresh={() => refreshDetailIfOpen(activeDetail.task.id)}
            externalSettingsRevision={externalSettingsRevision}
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
            onRevise={async (...args) => {
              await api.reviseTask(...args);
              await refreshDetailIfOpen(args[0]);
            }}
            onCorrection={async (id, payload) => {
              await api.recordCorrection(id, payload);
              await refreshDetailIfOpen(id);
            }}
          />
        ) : guiding ? (
          <Onboarding
            report={report}
            onModelSaved={setModelSettings}
            step={guide}
            setStep={setGuide}
            sources={localSources}
            onSave={saveSources}
            mode={modelSettings?.mode}
            onFinish={(page) => {
              setGuide(null);
              setGuideDismissed(true);
              setTab(page);
              if (page === "home")
                requestAnimationFrame(() =>
                  document
                    .querySelector<HTMLTextAreaElement>(".hero-card textarea")
                    ?.focus(),
                );
            }}
          />
        ) : tab === "home" ? (
          <>
            <div>
              <HomeView
                overview={overview}
                voice={voice}
                liveScreenLaunch={<LiveScreenLaunch liveScreen={liveScreen} />}
                liveScreenDraft={liveScreenInput?.target === "home" ? liveScreenInput.draft : undefined}
                onLiveScreenDraftFilled={clearLiveScreenInput}
                localSources={localSources}
                onSaveLocalSources={saveSources}
                onCreateProject={async (title) => {
                  const project = await api.createProject(title);
                  await loadOverview();
                  return project;
                }}
                showFirstSteps={!guideDismissed && initialGuide(overview) != null}
                onRestoreBackup={() => setTab("legacy")}
                onSkipGuide={() => {
                  completeGuide();
                  setGuideDismissed(true);
                  document.querySelector<HTMLTextAreaElement>(".hero-card textarea")?.focus();
                }}
                externalCostCents={
                  externalService && externalSettingsRevision
                    ? external?.cost_per_call_cents
                    : undefined
                }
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
              />
            </div>
          </>
        ) : tab === "memory" ? (
          <MemoryView
            liveScreenDraft={liveScreenInput?.target === "memory" ? liveScreenInput.draft : undefined}
            onLiveScreenDraftFilled={clearLiveScreenInput}
            projects={overview.projects}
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
        ) : tab === "governor" ? (
          <GovernorView
            status={overview.governor}
            onUpdate={handleGovernorUpdate}
          />
        ) : tab === "legacy" ? (
          <LegacyView onRestored={loadOverview} />
        ) : (
          <SystemView
            voice={voice}
            profile={sysData.profile}
            benchmarks={sysData.benchmarks}
            mcpTools={sysData.mcpTools}
            evalCases={sysData.evalCases}
            localSources={localSources}
            onSaveSources={saveSources}
            onSaveModels={setModelSettings}
            onDetect={() => window.dispatchEvent(new Event("linyan:detect"))}
            onRefresh={async () => {
              await loadTabData("system");
              await loadOverview();
            }}
          />
        )}
        {!guiding && (
          <footer className="footer">
            <span>外发前会请你确认</span>
            {tab === "home" && !activeDetail && (
              <div className="row">
                <button
                  className="btn"
                  onClick={() =>
                    window.dispatchEvent(new Event("linyan:setup-guide"))
                  }
                >
                  新手引导
                </button>
              </div>
            )}
          </footer>
        )}
      </main>
    </div>
  );
}
