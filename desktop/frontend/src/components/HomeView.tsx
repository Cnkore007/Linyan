import { useEffect, useRef, useState, type ReactNode } from "react";
import { formatCents, taskStatusLabel } from "../api/client";
import type { LocalSourceSelection, Overview, Project, Task, WeeklyPeriod } from "../types/linyan";
import { LocalSourceSettings } from "./LocalSourceSettings";
import type { LiveScreenDraft } from "./DesktopLiveScreen";
import { type DesktopVoiceState, VoiceControls, VoiceTranscript } from "./DesktopVoice";
import { EvolutionWaitingItem, EvolutionWorkspace } from "./EvolutionReview";
import { boundedError } from "./PathField";
import { validWeeklyCustomer, WeeklyCustomerField } from "./WeeklyCustomerField";
import { weeklyPeriodError, WeeklyPeriodField } from "./WeeklyPeriodField";

interface HomeViewProps {
  overview: Overview;
  voice?: DesktopVoiceState;
  liveScreenLaunch?: ReactNode;
  liveScreenDraft?: LiveScreenDraft;
  onLiveScreenDraftFilled?: () => void;
  localSources?: LocalSourceSelection[];
  onCreateProject?: (title: string) => Promise<Project>;
  onSaveLocalSources?: (sources: LocalSourceSelection[]) => void;
  showFirstSteps?: boolean;
  onRestoreBackup?: () => void;
  onSkipGuide?: () => void;
  externalCostCents?: number;
  externalService?: string;
  externalSettingsRevision?: string;
  onCreateTask: (
    goal: string,
    scope: string,
    localOnly: boolean,
    localSources?: LocalSourceSelection[],
    externalBudgetCents?: number,
    customerID?: string,
    weeklyPeriod?: WeeklyPeriod,
  ) => Promise<void>;
  onOpenTask: (taskId: string) => void;
  onPauseTask: (taskId: string) => Promise<void>;
  onCancelTask: (taskId: string) => Promise<void>;
  onResolveWaiting: (id: string, resolution: string, promote: boolean) => Promise<void>;
}

export function HomeView({
  overview,
  voice,
  liveScreenLaunch,
  liveScreenDraft,
  onLiveScreenDraftFilled,
  localSources = [],
  onCreateProject,
  onSaveLocalSources,
  showFirstSteps,
  onRestoreBackup,
  onSkipGuide,
  externalCostCents,
  externalService,
  externalSettingsRevision,
  onCreateTask,
  onOpenTask,
  onPauseTask,
  onCancelTask,
  onResolveWaiting,
}: HomeViewProps) {
  const [projectTitle, setProjectTitle] = useState("");
  const [projectBusy, setProjectBusy] = useState(false);
  const [projectError, setProjectError] = useState("");
  const [goal, setGoal] = useState("");
  const [customerID, setCustomerID] = useState("");
  const [weeklyPeriod, setWeeklyPeriod] = useState<WeeklyPeriod | null>(null);
  const goalInput = useRef<HTMLTextAreaElement>(null);
  const [scope, setScope] = useState("personal");
  const [localOnly, setLocalOnly] = useState(true);
  const [submitting, setSubmitting] = useState(false);
  const [selectedSources, setSelectedSources] = useState<string[]>([]);
  const [submitError, setSubmitError] = useState("");
  const filledLiveScreenDraft = useRef("");
  useEffect(() => {
    if (!liveScreenDraft || filledLiveScreenDraft.current === liveScreenDraft.id || submitting) return;
    filledLiveScreenDraft.current = liveScreenDraft.id;
    setGoal((current) => current.trim() ? `${current.trimEnd()}\n${liveScreenDraft.text}` : liveScreenDraft.text);
    setLocalOnly(true);
    setScope("personal");
    setSelectedSources([]);
    goalInput.current?.focus();
    onLiveScreenDraftFilled?.();
  }, [liveScreenDraft, onLiveScreenDraftFilled, submitting]);

  const sourceKey = ({ kind, path }: LocalSourceSelection) => `${kind}:${path}`;
  const activeSources = localSources.filter((source) => selectedSources.includes(sourceKey(source)));
  const weeklyGoal = /周报|\bweekly report\b/i.test(goal);
  const projectWeekly = weeklyGoal && scope.startsWith("project:");
  const canSubmit = goal.trim() !== "" && (!projectWeekly || validWeeklyCustomer(customerID)) && (!weeklyGoal || !weeklyPeriodError(weeklyPeriod));
  const providerReady = Boolean(externalSettingsRevision) && (externalCostCents ?? 0) > 0;
  const weeklySourcesReady = providerReady && weeklyGoal && scope !== "personal" &&
    activeSources.some((source) => source.kind === "folder");
  const sourcesRequireLocal = activeSources.length > 0 && !weeklySourcesReady;
  const staysLocal = localOnly || sourcesRequireLocal;
  const externalEligible = !staysLocal && providerReady && goal.trim() !== "" &&
    (weeklyGoal ? weeklySourcesReady : !/报销|核算|发票|短片|视频|分镜/.test(goal));
  const externalBudget = externalEligible ? (externalCostCents ?? 0) * 3 : undefined;

  const voiceBusy = Boolean(voice && (voice.phase !== "idle" || voice.draft));
  const appendDictation = (text: string) => {
    setGoal((current) => current.trim() ? `${current.trimEnd()}\n${text}` : text);
    goalInput.current?.focus();
  };

  const submit = async () => {
    if (!canSubmit || voiceBusy) return;
    setSubmitting(true);
    setSubmitError("");
    try {
      const customer = projectWeekly ? customerID.trim() || undefined : undefined;
      const args = [goal.trim(), scope, staysLocal, activeSources, externalBudget, customer] as const;
      if (weeklyGoal && weeklyPeriod) await onCreateTask(...args, weeklyPeriod);
      else await onCreateTask(...args);
      setGoal("");
      setCustomerID("");
      setWeeklyPeriod(null);
      setSelectedSources([]);
    } catch (cause) {
      setSubmitError(boundedError(cause, "任务处理失败，请检查输入与本机来源。"));
    } finally {
      setSubmitting(false);
    }
  };

  async function createProject() {
    if (!onCreateProject || projectBusy || !projectTitle.trim()) return;
    setProjectBusy(true);
    setProjectError("");
    try {
      const project = await onCreateProject(projectTitle.trim());
      setScope(project.scope);
      setProjectTitle("");
    } catch (cause) {
      setProjectError(boundedError(cause, "无法创建项目。"));
    } finally {
      setProjectBusy(false);
    }
  }

  return (
    <div className="stack">
      <section className="hero-card">
        <div className="row">
          <span className="mono">助手</span>
          <span className="chip dark">{externalEligible ? "外部调用待确认" : staysLocal ? "本机处理" : "未授权外发"}</span>
        </div>
        <h2 style={{ marginTop: 12 }}>
          {overview.persona ? `想让${overview.persona.name}帮你做什么？` : "想把什么事做完？"}
        </h2>
        <textarea
          ref={goalInput}
          aria-label="主对话输入框"
          placeholder="描述你想完成的事"
          value={goal}
          disabled={submitting}
          onChange={(event) => setGoal(event.target.value)}
        />
        {voice && <>
          <VoiceControls voice={voice} disabled={submitting} onDictation={appendDictation} />
          <VoiceTranscript voice={voice} continuousOnly disabled={submitting} onConfirm={appendDictation} />
        </>}
        {liveScreenLaunch}
        {projectWeekly && <WeeklyCustomerField value={customerID} disabled={submitting} onChange={setCustomerID} />}
        {weeklyGoal && <WeeklyPeriodField value={weeklyPeriod} disabled={submitting} onChange={setWeeklyPeriod} />}
        {localSources.length > 0 && (
          <fieldset className="stack" style={{ marginTop: 12 }}>
            <legend>此任务的本地来源</legend>
            {localSources.map((source) => {
              const key = sourceKey(source);
              const selected = selectedSources.includes(key);
              return (
                <label className="toggle" key={key} style={{ overflowWrap: "anywhere" }}>
                  <input
                    type="checkbox"
                    checked={selected}
                    disabled={submitting || (!selected && activeSources.length >= 4)}
                    onChange={(event) => {
                      setSelectedSources((current) => event.target.checked
                        ? [...current, key] : current.filter((item) => item !== key));
                    }}
                  />
                  {source.kind === "git" ? "Git" : "文件夹"} · {source.path}
                </label>
              );
            })}
          </fieldset>
        )}
        {externalEligible && <p className="muted">{externalService} · 预计每步 {formatCents(externalCostCents ?? 0)}，本任务上限 {formatCents(externalBudget ?? 0)}。每一步分别确认。</p>}
        <div className="row" style={{ marginTop: 12 }}>
          <div className="row-left">
            <label className="toggle">
              <input
                type="checkbox"
                checked={staysLocal}
                disabled={submitting || sourcesRequireLocal}
                onChange={(event) => {
                  setLocalOnly(event.target.checked);
                }}
              />
              仅本机处理
            </label>
            <select
              className="field-select"
              value={scope}
              aria-label="当前空间"
              disabled={submitting}
              onChange={(event) => setScope(event.target.value)}
              style={{ padding: "4px 10px", fontSize: 13 }}
            >
              <option value="personal">个人空间</option>
              {overview.projects.map((project) => <option key={project.id} value={project.scope}>{project.title}</option>)}
            </select>
          </div>
          <div className="row-left">
            <button type="button" className="btn btn-brand" disabled={submitting || voiceBusy || !canSubmit} onClick={() => submit()}>
              {submitting ? "处理中…" : externalEligible ? "查看外部调用" : "开始处理"}
            </button>
          </div>
        </div>
        {submitError && <p className="alert danger" role="alert">{submitError}</p>}
      </section>

      {onSaveLocalSources && (
        <div className="stack">
          <details className="card">
            <summary>添加本机来源</summary>
            <LocalSourceSettings sources={localSources} onSave={onSaveLocalSources} embedded />
          </details>
          {onCreateProject && (
            <details className="card">
              <summary>新建项目</summary>
              <form className="row-left local-source-form" onSubmit={(event) => { event.preventDefault(); void createProject(); }}>
                <label className="stack">项目名称<input className="field-input" value={projectTitle} disabled={projectBusy} onChange={(event) => setProjectTitle(event.target.value)} /></label>
                <button className="btn btn-primary" disabled={projectBusy || !projectTitle.trim()}>创建项目</button>
              </form>
              {projectError && <p className="alert danger" role="alert">{projectError}</p>}
            </details>
          )}
          {showFirstSteps && (
            <div className="row-left">
              <button type="button" className="btn" onClick={onRestoreBackup}>从备份恢复</button>
              <button type="button" className="btn" onClick={onSkipGuide}>跳过引导</button>
            </div>
          )}
        </div>
      )}

      {overview.waiting.length > 0 && (
        <section className="card">
          <div className="row" style={{ marginBottom: 12 }}>
            <h3>等你处理（{overview.waiting.length}）</h3>
            <span className="chip warn">需本人确认后才生效</span>
          </div>
          <div className="stack" style={{ gap: 10 }}>
            {overview.waiting.map((item) => item.kind === "evolution_trial" ? (
              <EvolutionWaitingItem key={item.id} item={item} />
            ) : (
              <div key={item.id} className="alert warn row">
                <div style={{ flex: 1, minWidth: 220 }}>
                  <strong>{item.title}</strong>
                  <div style={{ fontSize: 13, marginTop: 2 }}>{item.detail}</div>
                </div>
                <div className="row-left">
                  {item.kind === "confirm_preference" ? (
                    <>
                      <button
                        type="button"
                        className="btn btn-primary"
                        onClick={() => onResolveWaiting(item.id, "记住该规则", true)}
                      >
                        记住规则
                      </button>
                      <button type="button" className="btn" onClick={() => onResolveWaiting(item.id, "仅本次", false)}>
                        仅本次
                      </button>
                    </>
                  ) : (
                    <button
                      type="button"
                      className="btn"
                      onClick={() => onResolveWaiting(item.id, "已核实知晓", false)}
                    >
                      已核实 / 关闭
                    </button>
                  )}
                  {item.task_id && (
                    <button type="button" className="btn" onClick={() => onOpenTask(item.task_id!)}>
                      查看任务
                    </button>
                  )}
                </div>
              </div>
            ))}
          </div>
        </section>
      )}

      <section className="card">
        <div className="row" style={{ marginBottom: 14 }}>
          <div>
            <h3>最近任务</h3>
            <p className="muted">打开任务查看进度、结果和核验记录。</p>
          </div>

        </div>

        {overview.tasks.length === 0 ? (
          <div className="empty-state">
            暂无任务。输入你的目标，开始第一次对话。
          </div>
        ) : (
          <div className="stack" style={{ gap: 12 }}>
            {overview.tasks.map((t: Task) => (
              <article
                key={t.id}
                style={{
                  borderTop: "1px solid var(--line)",
                  padding: "14px 0",
                  display: "grid",
                  gap: 8,
                }}
              >
                <div className="row">
                  <div className="row-left">
                    <strong>{t.title}</strong>
                    <span className={`chip ${t.status === "waiting_user" ? "warn" : t.status === "cancelled" ? "danger" : ""}`}>
                      {taskStatusLabel(t.status)}
                    </span>
                    <span className="muted" style={{ fontSize: 12 }}>
                      {t.scope} · 修订 v{t.revision}
                    </span>
                  </div>
                  <div className="row-left">
                    {t.status !== "cancelled" && t.status !== "paused" && (
                      <button type="button" className="btn" onClick={() => onPauseTask(t.id)}>
                        暂停
                      </button>
                    )}
                    {t.status !== "cancelled" && (
                      <button type="button" className="btn btn-danger" onClick={() => onCancelTask(t.id)}>
                        取消
                      </button>
                    )}
                    <button type="button" className="btn btn-primary" onClick={() => onOpenTask(t.id)}>
                      查看详情
                    </button>
                  </div>
                </div>
                <p className="muted">{t.goal}</p>
              </article>
            ))}
          </div>
        )}
      </section>
      {!!overview.projects?.length && <EvolutionWorkspace projects={overview.projects} />}
    </div>
  );
}
