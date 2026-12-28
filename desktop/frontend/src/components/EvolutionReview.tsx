import { useEffect, useState } from "react";
import { evolutionAPI, evolutionSelection, type EvolutionProject, type EvolutionReplay } from "../api/evolution";
import { CandidateEffects, EvolutionProposals, VariantEffects } from "./EvolutionProposals";
import type { Project, WaitingItem } from "../types/linyan";
import { boundedError } from "./PathField";

const variantLabels: Record<string, string> = { baseline: "原版", general: "通用修订", domain: "领域修订", combined: "组合修订", composite: "组合修订" };
const stateLabels: Record<EvolutionReplay["state"], string> = { evaluated: "已核验", provisional: "试用中", rolled_back: "已回滚", archived: "已归档" };
const historicalLabels: Record<NonNullable<EvolutionReplay["historical_state"]>, string> = { evaluated: "曾核验", provisional: "曾试用", rolled_back: "曾回滚" };

type SampleUse = "" | "development" | "holdout";

function ReplayEvidence({ replay, busy, onChange }: { replay: EvolutionReplay; busy: boolean; onChange: (action: "trial" | "rollback") => void }) {
  const [confirmed, setConfirmed] = useState(false);
  const canTry = replay.state === "evaluated" && replay.decision === "eligible";
  const isTrial = replay.state === "provisional";
  return (
    <div className="stack">
      <p className="muted">{stateLabels[replay.state]} · {replay.decision === "eligible" ? `候选版本 ${variantLabels[replay.selected ?? ""] ?? replay.selected ?? ""}` : "保留原版"}</p>
      {replay.state === "archived" && <p className="muted">{replay.historical_state ? `${historicalLabels[replay.historical_state]} · ` : ""}传承记录仅供查阅。</p>}
      {replay.diff && <p style={{ whiteSpace: "pre-wrap" }}>{replay.diff}</p>}
      {!!replay.proposals?.length && <CandidateEffects candidates={replay.proposals} />}
      {replay.variants?.map((variant) => (
        <details key={variant.name}>
          <summary>{variantLabels[variant.name] ?? variant.name} · {(variant.checks ?? []).filter((check) => check.passed).length}/{variant.checks?.length ?? 0} 次通过</summary>
          <VariantEffects category={variant.category} actions={variant.operations} blocked={variant.blocked} />
          <table>
            <thead><tr><th>样本</th><th>轮次</th><th>结果与缺项</th></tr></thead>
            <tbody>{variant.checks?.map((check) => (
              <tr key={`${check.case_id}:${check.round}`}>
                <td>{check.holdout ? "留出" : "开发"} · {check.case_id}</td><td>{check.round}</td>
                <td>
                  {check.passed ? "通过" : "未通过"}{(check.critical_failures ?? []).length > 0 && ` · 安全阻断 ${check.critical_failures?.join("、")}`}{(check.defects ?? []).length > 0 && ` · 缺项 ${check.defects?.join("、")}`}
                  {check.execution_ref && check.verification_ref && <details><summary>复测记录</summary><p className="settings-path">执行 {check.execution_ref}</p><p className="settings-path">独立核验 {check.verification_ref}</p></details>}
                </td>
              </tr>
            ))}</tbody>
          </table>
        </details>
      ))}
      {canTry && (
        <label className="toggle"><input type="checkbox" disabled={busy} checked={confirmed} onChange={(event) => setConfirmed(event.target.checked)} />我已核对复测与差异，同意为本项目同客户的后续本机周报试用</label>
      )}
      {(canTry || isTrial) && <div><button type="button" className={canTry ? "btn btn-primary" : "btn"} disabled={busy || (canTry && !confirmed)} onClick={() => {
        setConfirmed(false);
        onChange(canTry ? "trial" : "rollback");
      }}>{canTry ? "确认试用" : "回滚试用"}</button></div>}
    </div>
  );
}

function ProjectEvolution({ projectID, replayID }: { projectID: string; replayID?: string }) {
  const [data, setData] = useState<EvolutionProject>();
  const [allocation, setAllocation] = useState<Record<string, SampleUse>>({});
  const [confirmedSelection, setConfirmedSelection] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    let current = true;
    void evolutionAPI.project(projectID).then((result) => {
      if (current) setData(result);
    }).catch((cause: unknown) => {
      if (current) setError(boundedError(cause, "无法读取复盘记录。"));
    });
    return () => { current = false; };
  }, [projectID, attempt]);

  const development = (data?.tasks ?? []).filter((task) => allocation[task.id] === "development");
  const holdout = (data?.tasks ?? []).filter((task) => allocation[task.id] === "holdout");
  const samples = [...development, ...holdout];
  const sampleCount = samples.length;
  const sampleGroup = samples[0]?.group;
  const mixedGroups = samples.some((sample) => sample.group !== sampleGroup);
  const usableSelection = !mixedGroups && development.length > 0 && holdout.length >= 2;
  const selection = evolutionSelection(projectID, development, holdout);
  const selectionKey = JSON.stringify(selection);
  const confirmed = confirmedSelection === selectionKey;
  const replays = (data?.replays ?? []).filter((replay) => !replayID || replay.id === replayID);

  async function save(change: () => Promise<EvolutionReplay>) {
    setBusy(true);
    setError("");
    try {
      const result = await change();
      setData((current) => current && ({ ...current, replays: [result, ...(current.replays ?? []).filter((entry) => entry.id !== result.id)] }));
    } catch (cause) {
      setError(boundedError(cause, "无法完成复盘操作，请核对样本与当前状态。"));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="stack">
      {!data && !error && <p className="muted" role="status">正在读取项目复盘…</p>}
      {data?.adoption && !replayID && (
        <details>
          <summary>采纳记录</summary>
          <p>{data.adoption.adoption_rate == null ? "暂无可报告的首稿采纳率。" : `首稿采纳率 ${(data.adoption.adoption_rate * 100).toLocaleString("zh-CN", { maximumFractionDigits: 1 })}%`}</p>
          <p className="muted">可评价 {data.adoption.evaluatable} · 首稿采纳 {data.adoption.adopted_first_draft} · 改稿后采纳 {data.adoption.adopted_after_edit} · 未反馈 {data.adoption.unanswered} · 技术失败 {data.adoption.failed} · 改变目标 {data.adoption.revised} · 已撤销 {data.adoption.withdrawn}</p>
        </details>
      )}
      {data && !replayID && ((data.tasks ?? []).length ? (
        <fieldset className="stack">
          <legend>本机复盘样本</legend>
          <p className="muted">至少选一组开发样本和两组留出样本，共最多八组。同一项目和客户的各周样本需相隔至少七天。</p>
          {data.tasks.map((task) => (
            <label className="stack settings-field" key={task.id}>
              {task.title || task.week} · {task.week} · 修订 {task.revision}{task.group !== undefined && ` · 客户组 ${task.group}`}
              {task.trigger && <small className="muted">{task.trigger}</small>}
              <select className="field-select" disabled={busy || (!allocation[task.id] && (sampleCount >= 8 || (sampleCount > 0 && task.group !== sampleGroup)))} value={allocation[task.id] || ""} onChange={(event) => {
                setAllocation({ ...allocation, [task.id]: event.target.value as SampleUse });
                setConfirmedSelection("");
              }}>
                <option value="">本次不用</option><option value="development">开发样本</option><option value="holdout">留出样本</option>
              </select>
            </label>
          ))}
          <label className="toggle"><input type="checkbox" disabled={busy || !usableSelection} checked={confirmed} onChange={(event) => setConfirmedSelection(event.target.checked ? selectionKey : "")} />允许使用所选历史样本做本机隔离复盘</label>
          <div><button type="button" className="btn btn-primary" disabled={busy || !confirmed || !usableSelection} onClick={() => {
            setConfirmedSelection("");
            void save(() => evolutionAPI.replay(selection));
          }}>运行内置方案复盘</button></div>
          <EvolutionProposals key={selectionKey} selection={selection} eligible={usableSelection} disabled={busy} onReplay={(token) => {
            setConfirmedSelection("");
            void save(() => evolutionAPI.replay(selection, token));
          }} />
        </fieldset>
      ) : <p className="muted">暂无符合条件的历史周报。</p>)}
      {replays.map((replay) => replayID ? (
        <ReplayEvidence key={replay.id} replay={replay} busy={busy} onChange={(action) => void save(() => evolutionAPI.change(projectID, replay.id, action))} />
      ) : (
        <details key={replay.id}>
          <summary>复盘 · {new Date(replay.created_at).toLocaleString("zh-CN")} · {stateLabels[replay.state]}</summary>
          <ReplayEvidence replay={replay} busy={busy} onChange={(action) => void save(() => evolutionAPI.change(projectID, replay.id, action))} />
        </details>
      ))}
      {data && replayID && !replays.length && <p className="muted">这条复盘记录已不可用。</p>}
      {busy && <p className="muted" role="status">正在处理复盘…</p>}
      {error && <div className="alert danger" role="alert">{error} <button type="button" className="btn" onClick={() => {
        setError("");
        setData(undefined);
        setConfirmedSelection("");
        setAttempt(attempt + 1);
      }}>{data ? "刷新复盘记录" : "重试"}</button></div>}
    </div>
  );
}

export function EvolutionWorkspace({ projects }: { projects: Project[] }) {
  const [open, setOpen] = useState(false);
  const [selectedID, setSelectedID] = useState("");
  const projectID = projects.some((project) => project.id === selectedID) ? selectedID : projects[0]?.id;
  return (
    <details className="card" onToggle={(event) => setOpen(event.currentTarget.open)}>
      <summary>项目复盘</summary>
      {open && projectID && (
        <div className="stack">
          <label className="stack settings-field">复盘项目
            <select className="field-select" value={projectID} onChange={(event) => setSelectedID(event.target.value)}>
              {projects.map((project) => <option key={project.id} value={project.id}>{project.title}</option>)}
            </select>
          </label>
          <ProjectEvolution key={projectID} projectID={projectID} />
        </div>
      )}
    </details>
  );
}

export function EvolutionWaitingItem({ item }: { item: WaitingItem }) {
  const [open, setOpen] = useState(false);
  return (
    <details className="alert warn" onToggle={(event) => setOpen(event.currentTarget.open)}>
      <summary>{item.title || "查看待确认的复盘候选"}</summary>
      {open && <ProjectEvolution projectID={item.scope.replace(/^project:/, "")} replayID={item.detail} />}
    </details>
  );
}
