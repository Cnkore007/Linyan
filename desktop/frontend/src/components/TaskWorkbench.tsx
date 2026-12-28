import { useRef, useState } from "react";
import { hasCurrentExternalDraft, taskStatusLabel } from "../api/client";
import type { TaskDetail, WeeklyPeriod, WeeklyRevision } from "../types/linyan";
import { BatchDraftEditor } from "./BatchDraftEditor";
import { DraftResult } from "./DraftResult";
import { type DesktopVoiceState, VerifiedVoicePlayback, VoiceControls, VoiceTranscript } from "./DesktopVoice";
import { ExecutionEvidence } from "./ExecutionEvidence";
import { validWeeklyCustomer, WeeklyCustomerField } from "./WeeklyCustomerField";
import { sameWeeklyPeriod, weeklyPeriodError, WeeklyPeriodField } from "./WeeklyPeriodField";
import { ExternalTaskControl, ReconcileAction } from "./ExternalTaskControl";
import { boundedError } from "./PathField";

interface TaskWorkbenchProps {
  detail: TaskDetail;
  voice?: DesktopVoiceState;
  canPauseVoiceTask?: boolean;
  onBack: () => void;
  onRefresh: () => Promise<void>;
  externalSettingsRevision?: string;
  onRunLocalSources?: (taskId: string) => Promise<void>;
  onPause: (id: string) => Promise<void>;
  onCancel: (id: string) => Promise<void>;
  onRevise: (id: string, goal: string, localOnly: boolean, forbidSending: boolean, weekly?: WeeklyRevision) => Promise<void>;
  onCorrection: (
    taskId: string,
    payload: { episode_text: string; rule_text: string; promote_to_rule: boolean; no_record?: boolean; artifact_id?: string }
  ) => Promise<void>;
}

export function TaskWorkbench({ detail, voice, canPauseVoiceTask, onBack, onRefresh, externalSettingsRevision, onRunLocalSources, onPause, onCancel, onRevise, onCorrection }: TaskWorkbenchProps) {
  const { task, runs, artifacts, evidences, actions, grants, waiting } = detail;
  const localSources = task.metadata?.local_sources ?? [];
  const [selectedArtifactId, setSelectedArtifactId] = useState("");
  const artifact = artifacts.find((entry) => entry.id === selectedArtifactId) ?? artifacts[0];
  const relatedReviews = artifact ? evidences.filter((evidence) => evidence.artifact_id === artifact.id) : [];
  const exactReview = artifact ? relatedReviews.find((evidence) => evidence.artifact_version === artifact.version &&
    evidence.artifact_content_sha256 === artifact.content_sha256) : undefined;
  const legacyReview = relatedReviews.find((evidence) => evidence.artifact_version == null && !evidence.artifact_content_sha256);
  const unverifiedEdit = artifact && detail.unverified_artifact_ids?.includes(artifact.id) && !exactReview;
  const currentReview = exactReview ?? (unverifiedEdit ? undefined : legacyReview);
  const reviewed = currentReview ?? relatedReviews[0];
  const historicalReview = Boolean(reviewed && !currentReview);
  const currentRun = artifact ? runs.find((run) => run.id === artifact.run_id) : runs[0];
  const reviewGrant = grants.find((grant) => grant.role === "reviewer" && grant.run_id === currentRun?.id);
  const authorGrant = grants.find((grant) => grant.role === "author" && grant.run_id === currentRun?.id);
  const adopted = artifact && detail.adoptions?.some((pin) => pin.artifact_id === artifact.id &&
    pin.version === artifact.version && pin.content_sha256 === artifact.content_sha256);

  const [reviseDraft, setReviseDraft] = useState<{ revision: number; text: string }>();
  const reviseText = reviseDraft?.revision === task.revision ? reviseDraft.text : "";
  const reviseInput = useRef<HTMLInputElement>(null);
  const [forceLocal, setForceLocal] = useState(false);
  const [customerEdit, setCustomerEdit] = useState<{ value: string; revision: number }>();
  const [periodEdit, setPeriodEdit] = useState<{ value: WeeklyPeriod | null; revision: number }>();
  const weekly = task.kind === "weekly_report";
  const projectWeekly = weekly && task.scope.startsWith("project:");
  const currentCustomer = task.metadata?.customer_id ?? "";
  const customerValue = customerEdit?.revision === task.revision ? customerEdit.value : currentCustomer;
  const customerChanged = projectWeekly && customerValue.trim() !== currentCustomer;
  const currentPeriod = task.metadata?.weekly_period ?? null;
  const periodValue = periodEdit?.revision === task.revision ? periodEdit.value : currentPeriod;
  const periodChanged = weekly && !sameWeeklyPeriod(periodValue, currentPeriod);
  const weeklyChanged = customerChanged || periodChanged;
  const canRevise = (!projectWeekly || validWeeklyCustomer(customerValue)) && (!weekly || !weeklyPeriodError(periodValue)) &&
    (Boolean(reviseText.trim()) || forceLocal || weeklyChanged);
  const effectiveGoal = reviseText.trim() || task.goal;
  const requestsLocal = /(?:只|仅)(?:在|用)?(?:本机|本地)|不出本机|不要上传|禁止上传|不联网/.test(effectiveGoal);
  const blocksSending = /别发|不要发|不发送|禁止发|不外发|不要分享|发送取消/.test(effectiveGoal);
  const pausingFromVoice = voice?.interruptState === "pausing";
  const dispatchControlAvailable = !pausingFromVoice && voice?.interruptState !== "failed";
  const [corrText, setCorrText] = useState("");
  const [promote, setPromote] = useState(false);
  const [notice, setNotice] = useState("");
  const unknownActions = actions.filter((action) => action.state === "unknown");
  const canResume = task.status === "paused" && (task.local_only || task.budget_cap_cents === 0) && localSources.length === 0;
  const canReadSources = task.status !== "cancelled" && task.status !== "running" && localSources.length > 0;
  const reviewOnly = hasCurrentExternalDraft(detail);
  const canUseExternal = externalSettingsRevision && !task.local_only && task.budget_cap_cents > 0 &&
    (task.status === "pending" || task.status === "paused" || task.status === "failed" || task.status === "running" ||
      ((task.status === "completed" || task.status === "waiting_user") && reviewOnly)) && !unknownActions.length;
  const [runningSources, setRunningSources] = useState(false);
  const [sourceError, setSourceError] = useState("");
  const [revising, setRevising] = useState(false);
  const [reviseError, setReviseError] = useState("");
  const voiceBusy = Boolean(voice && (voice.phase !== "idle" || voice.draft));
  const appendDictation = (text: string) => {
    setReviseDraft((current) => {
      const existing = current?.revision === task.revision ? current.text.trimEnd() : "";
      return { revision: task.revision, text: existing ? `${existing} ${text}` : text };
    });
    reviseInput.current?.focus();
  };

  async function rerunSources() {
    if (!onRunLocalSources || !dispatchControlAvailable) return;
    setSourceError("");
    setRunningSources(true);
    try {
      await onRunLocalSources(task.id);
    } catch (cause) {
      setSourceError(boundedError(cause, canResume ? "无法继续执行此任务。" : "无法重新读取此任务的本地来源。"));
    } finally {
      setRunningSources(false);
    }
  }

  const handleRevise = async () => {
    const nextGoal = reviseText.trim();
    if (pausingFromVoice || voiceBusy || !canRevise) return;
    setRevising(true);
    setReviseError("");
    setNotice("");
    try {
      const nextLocal = task.local_only || forceLocal || requestsLocal;
      if (weeklyChanged) {
        const changes: WeeklyRevision = { revision: task.revision };
        if (customerChanged) changes.id = customerValue.trim();
        if (periodChanged) changes.weeklyPeriod = periodValue;
        await onRevise(task.id, effectiveGoal, nextLocal, blocksSending, changes);
      } else {
        await onRevise(task.id, effectiveGoal, nextLocal, blocksSending);
      }
      setReviseDraft(undefined);
      setForceLocal(false);
      setCustomerEdit(undefined);
      setPeriodEdit(undefined);
      const saved = weeklyChanged ? "任务修订已保存" : nextGoal ? "新目标已保存" : "已改为仅本机处理";
      setNotice(`${saved}，旧修订中尚未提交的动作已失效。`);
    } catch (cause) {
      setReviseError(boundedError(cause, "无法修改任务目标。"));
    } finally {
      setRevising(false);
    }
  };

  const handleSaveCorrection = async (noRecord = false) => {
    if (!noRecord && !corrText.trim()) return;
    await onCorrection(task.id, {
      episode_text: corrText.trim(),
      rule_text: corrText.trim(),
      promote_to_rule: !noRecord && promote,
      no_record: noRecord,
      artifact_id: artifact?.id,
    });
    setCorrText("");
    setNotice(
      noRecord
        ? "已按「这次不记」处理，未写入长期规则。"
        : promote
          ? `已记住为 ${task.scope} 的长期规则。`
          : "已记录一次修正，并在「等你处理」中询问是否推广为长期规则。"
    );
  };

  return (
    <div className="stack">
      <div className="row">
        <div className="row-left">
          <button type="button" className="btn" onClick={onBack}>
            返回对话
          </button>
          <h2>{task.title}</h2>
          <span className={`chip ${task.status === "waiting_user" ? "warn" : task.status === "cancelled" ? "danger" : ""}`}>
            {taskStatusLabel(task.status)}
          </span>
        </div>
        <div className="row-left">
          {onRunLocalSources && (canReadSources || canResume) && (
            <button type="button" className="btn" disabled={runningSources || !dispatchControlAvailable} onClick={() => void rerunSources()}>
              {canResume ? (runningSources ? "继续中…" : "继续执行") : (runningSources ? "读取中…" : "重新读取本地来源")}
            </button>
          )}
          {task.status !== "cancelled" && task.status !== "paused" && (
            <button type="button" className="btn" onClick={() => onPause(task.id)}>
              暂停
            </button>
          )}
          {task.status !== "cancelled" && (
            <button type="button" className="btn btn-danger" onClick={() => onCancel(task.id)}>
              取消任务
            </button>
          )}
        </div>
      </div>

      {weekly && <p className="muted">周报日期 · {currentPeriod ? `${currentPeriod.start} 至 ${currentPeriod.end} · ${currentPeriod.time_zone}` : "最近七天（UTC）"}</p>}
      {notice && <div className="alert">{notice}</div>}
      {sourceError && <div className="alert danger" role="alert">{sourceError}</div>}

      {canUseExternal && dispatchControlAvailable && <ExternalTaskControl key={`${task.id}:${task.revision}:${externalSettingsRevision}:${task.status === "paused"}`} task={task} settingsRevision={externalSettingsRevision} reviewOnly={reviewOnly} onRefresh={onRefresh} />}
      <section className="card stack">
        <div className="row">
          <h3>任务结果{artifact ? ` · v${artifact.version}` : ""}</h3>
          {artifacts.length > 1 && (
            <label className="row-left">
              草稿
              <select className="field-select" value={artifact?.id} onChange={(event) => setSelectedArtifactId(event.target.value)}>
                {artifacts.map((entry) => <option key={entry.id} value={entry.id}>{entry.title} · v{entry.version}</option>)}
              </select>
            </label>
          )}
        </div>
        {artifact ? (
          <>
            {unverifiedEdit && <p className="alert warn">正文已修改，当前草稿尚未核验。</p>}
            {voice && <VerifiedVoicePlayback voice={voice} task={task} artifact={artifact} run={currentRun} review={exactReview} />}
            <DraftResult key={artifact.id} task={task} artifact={artifact} adopted={Boolean(adopted)} onRefresh={onRefresh} />
            <BatchDraftEditor task={task} artifacts={artifacts} onRefresh={onRefresh} />
          </>
        ) : <p className="muted">尚无草稿。</p>}
      </section>

      <ExecutionEvidence task={task} reuse={detail.weekly_reuse ?? []} />

      <details className="advanced card">
        <summary>{historicalReview ? "历史核验记录" : "核验与待确认项"}{reviewed ? `（${reviewed.unverified_items?.length ?? 0} 项待确认）` : ""}</summary>
        <div className="stack">
          {reviewed ? (
            <>
              <p className={`alert ${reviewed.verdict === "pass" ? "" : reviewed.verdict === "fail" ? "danger" : "warn"}`}>
                {reviewed.independent_review ? "独立核验" : "自检"} · {reviewed.verdict === "pass" ? "通过" : reviewed.verdict === "warn" ? "有待确认项" : "核验未通过"}
              </p>
              {(reviewed.findings ?? []).map((finding, index) => (
                <div key={index} className={`alert ${finding.severity === "error" ? "danger" : finding.severity === "warn" ? "warn" : ""}`}>
                  <strong>{finding.message}</strong>
                  {finding.snippet && <blockquote>{finding.snippet}</blockquote>}
                  {finding.recommendation && <p>{finding.recommendation}</p>}
                </div>
              ))}
              {!!reviewed.unverified_items?.length && <ul>{reviewed.unverified_items.map((item, index) => <li key={index}>{item}</li>)}</ul>}
              {!!reviewed.observations?.length && <ul>{reviewed.observations.map((item, index) => <li key={index}>{item}</li>)}</ul>}
            </>
          ) : <p className="muted">此稿尚无核验记录。</p>}
        </div>
      </details>

      <details className="advanced card">
        <summary>执行与授权</summary>
        <div className="stack">
          <p>范围 {task.scope} · 修订 v{task.revision} · {task.local_only ? "仅本机" : "外部操作需授权"}</p>
          <p>{currentRun ? `${currentRun.executor_id}（第 ${currentRun.epoch} 次尝试）` : "尚未运行"}</p>
          {!!localSources.length && (
            <ul className="draft-sources" aria-label="本地来源">
              {localSources.map(({ kind, path }) => <li key={`${kind}:${path}`}>{kind === "git" ? "Git" : "文件夹"} · {path}</li>)}
            </ul>
          )}
          {reviewGrant && <p>核验授权 {reviewGrant.allowed_actions?.join("、") || "只读"}</p>}
          {!!authorGrant?.denied_actions?.length && <p>起草禁用动作 {authorGrant.denied_actions.join("、")}</p>}
        </div>
      </details>

      <div className="grid-2">
        <section className="card stack">
          <h3>补充要求与记忆</h3>
          <div className="stack" style={{ gap: 8 }}>
            <input
              ref={reviseInput}
              className="field-input"
              aria-label="修改任务目标"
              placeholder="例如：别发，先留本地草稿"
              disabled={revising || task.status === "cancelled"}
              value={reviseText}
              onChange={(event) => setReviseDraft({ revision: task.revision, text: event.target.value })}
            />
            {voice && <>
              <VoiceControls voice={voice} canInterrupt={canPauseVoiceTask} disabled={revising || task.status === "cancelled"}
                taskPaused={task.status === "paused"} onDictation={appendDictation} />
              <VoiceTranscript voice={voice} continuousOnly label="用作修改要求" disabled={revising || task.status === "cancelled"}
                onConfirm={appendDictation} />
            </>}
            {projectWeekly && <WeeklyCustomerField value={customerValue} disabled={revising || task.status === "cancelled"} onChange={(value) => setCustomerEdit({ value, revision: task.revision })} />}
            {weekly && <WeeklyPeriodField value={periodValue} disabled={revising || task.status === "cancelled"} onChange={(value) => {
              const period = value && { start: value.start, end: value.end, time_zone: value.time_zone };
              setPeriodEdit({ value: period, revision: task.revision });
            }} />}
            {!task.local_only && <label className="toggle">
              <input type="checkbox" checked={forceLocal || requestsLocal} disabled={revising || requestsLocal || task.status === "cancelled"} onChange={(event) => setForceLocal(event.target.checked)} />
              改为仅本机处理
            </label>}
            {blocksSending && <p className="muted">保存后停止发送和发布。</p>}
            <button type="button" className="btn" onClick={() => void handleRevise()} disabled={revising || pausingFromVoice || voiceBusy || task.status === "cancelled" || !canRevise}>
              {weeklyChanged ? "保存修订并撤销旧授权" : forceLocal && !reviseText.trim() ? "改为仅本机并撤销旧授权" : "保存目标并撤销旧授权"}
            </button>
            {reviseError && <p role="alert" className="alert danger">{reviseError}</p>}
          </div>
          <hr style={{ border: 0, borderTop: "1px solid var(--line)", margin: "6px 0" }} />
          <div className="stack" style={{ gap: 8 }}>
            <input
              className="field-input"
              placeholder="记录你的修改或规则（例如：这个客户以后先写风险）"
              value={corrText}
              onChange={(e) => setCorrText(e.target.value)}
            />
            <label className="toggle">
              <input type="checkbox" checked={promote} onChange={(e) => setPromote(e.target.checked)} />
              明确要求仅对 <code>{task.scope}</code> 长期生效
            </label>
            <div className="row-left">
              <button type="button" className="btn btn-primary" onClick={() => handleSaveCorrection(false)} disabled={!corrText.trim()}>
                记录这次修正
              </button>
              <button type="button" className="btn" onClick={() => handleSaveCorrection(true)}>
                这次不记
              </button>
            </div>
          </div>
        </section>

        <section className="card stack">
          <h3>操作记录</h3>
          {actions.length === 0 && waiting.length === 0 ? (
            <p className="muted">本次任务未触发任何外部提交动作。</p>
          ) : (
            <table>
              <thead>
                <tr>
                  <th>操作编号</th>
                  <th>操作</th>
                  <th>状态</th>
                  <th>可重放</th>
                </tr>
              </thead>
              <tbody>
                {actions.map((a) => (
                  <tr key={a.id}>
                    <td>
                      <code>{a.id}</code>
                    </td>
                    <td>{a.operation}{a.external_receipt && <div className="draft-sources">回执 {a.external_receipt}</div>}</td>
                    <td>
                      <span className={`chip ${a.state === "unknown" ? "warn" : a.state === "invalidated" ? "danger" : ""}`}>
                        {a.state}
                      </span>
                    </td>
                    <td>{a.replayable ? "是" : "否（受保护）"}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
          {unknownActions.map((action) => <ReconcileAction key={action.id} taskId={task.id} action={action} onRefresh={onRefresh} />)}
        </section>
      </div>
    </div>
  );
}
