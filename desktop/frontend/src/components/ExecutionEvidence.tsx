import { useEffect, useState } from "react";
import { api, req } from "../api/client";
import { assetAPI } from "../api/longTermAssets";
import type { Task, WeeklyReuse } from "../types/linyan";
import { LargeTextPreview } from "./LargeTextPreview";
import { boundedError } from "./PathField";

const roles: Record<string, string> = { planner: "编排", collector: "资料整理", reader: "资料读取", researcher: "资料整理", writer: "起草", verifier: "独立核验", reviewer: "核验", assembler: "组装", presenter: "交付" };
const statuses: Record<string, string> = { pending: "待执行", ready: "就绪", completed: "已完成", running: "进行中", passed: "已通过", failed: "失败", blocked: "待补证", skipped: "已跳过", paused: "已暂停", cancelled: "已取消", unplanned: "尚无执行步骤", missing_inputs: "等待补充资料" };
const reuseLabels: Record<WeeklyReuse["kind"], string> = { adopted_template: "上一份已采纳终稿", project_rule: "项目规则", personal_rule: "个人规则", skill: "技能正文" };
const reasonLabels: Record<WeeklyReuse["reason"], string> = {
  adopted_layout: "沿用已采纳终稿的章节顺序",
  explicit_layout: "本次明确要求决定章节顺序",
  project_layout: "项目规则决定章节顺序",
  personal_layout: "个人规则决定章节顺序",
  skill_layout: "使用技能正文指定的默认顺序",
  layout_conflict: "适用规则冲突，需本人确认",
};

interface GraphStep {
  id: string;
  role: string;
  status: string;
  depends_on?: string[];
  source_indexes?: number[];
  skill_id?: string;
  skill_version?: string;
  model?: string;
}

interface GraphStatus {
  task_revision: number;
  status: string;
  missing_inputs?: string[];
  steps: GraphStep[];
}

async function loadSource(item: WeeklyReuse, task: Task) {
  const { scope } = task;
  if (item.memory_id) {
    const { node } = await assetAPI.explainMemory(item.memory_id);
    if (node.confirmed && (node.scope === scope || node.scope === "personal")) return node.text;
  }
  if (item.task_id && item.artifact_id && item.artifact_version) {
    const detail = await api.getTask(item.task_id);
    if (detail.task.scope !== scope || (detail.task.metadata?.customer_id ?? "") !== (task.metadata?.customer_id ?? "")) return undefined;
    const expectedDigest = item.artifact_sha256 ?? item.reference.split("#sha256:")[1];
    if (!expectedDigest) return undefined;
    const pinned = detail.adoptions?.some((adoption) => adoption.artifact_id === item.artifact_id && adoption.version === item.artifact_version && expectedDigest === adoption.content_sha256);
    if (!pinned) return undefined;
    const artifact = detail.artifacts?.find((entry) => entry.id === item.artifact_id);
    if (artifact?.version === item.artifact_version && expectedDigest === artifact.content_sha256) return artifact.content;
    if (artifact) {
      const history = await api.getDraftHistory(item.task_id, item.artifact_id);
      return history.versions?.find((version) => version.version === item.artifact_version && version.content_sha256 === expectedDigest)?.content;
    }
  }
  return undefined;
}

function WeeklySource({ item, task }: { item: WeeklyReuse; task: Task }) {
  const [text, setText] = useState<string>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const canRead = item.memory_id || (item.task_id && item.artifact_id && item.artifact_version);

  async function openSource() {
    setBusy(true);
    setError("");
    try {
      const found = await loadSource(item, task);
      if (found === undefined) setError("原始版本已撤回或无法读取。");
      else setText(found);
    } catch (cause) {
      setError(boundedError(cause, "无法读取原始依据。"));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="stack">
      <div>
        <strong>{reuseLabels[item.kind]}</strong> · {item.used ? "本次采用" : "本次未采用"}
        <p className="muted">{reasonLabels[item.reason]}</p>
      </div>
      {item.reference && <code className="settings-path">{item.reference}</code>}
      {canRead && text === undefined && <div><button className="btn" type="button" disabled={busy} onClick={() => void openSource()}>{busy ? "正在读取…" : "查看原始依据"}</button></div>}
      {text !== undefined && <LargeTextPreview text={text} ariaLabel="原始依据" />}
      {error && <p className="alert warn" role="alert">{error}</p>}
    </div>
  );
}

function ExecutionSteps({ task }: { task: Task }) {
  const [graph, setGraph] = useState<GraphStatus>();
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    void req<GraphStatus>(`/api/tasks/${encodeURIComponent(task.id)}/execution-graph`, { signal: controller.signal }).then((result) => {
      if (!controller.signal.aborted) {
        if (result.task_revision === task.revision) setGraph(result);
        else setError("任务修订已更新，请重新打开任务。");
      }
    }).catch((cause: unknown) => {
      if (!controller.signal.aborted) setError(boundedError(cause, "无法读取本次执行步骤。"));
    });
    return () => controller.abort();
  }, [task.id, task.revision, task.status, task.updated_at, attempt]);

  const steps = graph?.steps ?? [];
  return (
    <div className="stack">
      <div className="row">
        <h4>本次执行步骤</h4>
        <button className="btn" type="button" onClick={() => { setError(""); setGraph(undefined); setAttempt(attempt + 1); }}>刷新步骤</button>
      </div>
      {graph && <p className="muted">修订 {graph.task_revision} · {statuses[graph.status] ?? graph.status}</p>}
      {!graph && !error && <p className="muted" role="status">正在读取步骤…</p>}
      {!!graph?.missing_inputs?.length && <ul aria-label="待补资料">{graph.missing_inputs.map((input) => <li key={input}>{input}</li>)}</ul>}
      {!!steps.length && <ol>
        {steps.map((step) => <li key={step.id}>
          <strong>{roles[step.role] ?? step.role}</strong> · {statuses[step.status] ?? step.status}
          <span className="muted">{step.skill_id && ` · ${step.skill_id}${step.skill_version ? ` v${step.skill_version}` : ""}`}{step.model && ` · ${step.model}`}
            {!!step.source_indexes?.length && ` · 选中来源 ${step.source_indexes.join("、")}`}
            {!!step.depends_on?.length && ` · 依赖 ${step.depends_on.map((id) => { const dependency = steps.find((entry) => entry.id === id); return dependency ? roles[dependency.role] ?? dependency.role : id; }).join("、")}`}
          </span>
        </li>)}
      </ol>}
      {error && <p className="alert warn" role="alert">{error}</p>}
    </div>
  );
}

export function ExecutionEvidence({ task, reuse }: { task: Task; reuse: WeeklyReuse[] }) {
  const [open, setOpen] = useState(false);
  return (
    <details className="advanced card" onToggle={(event) => setOpen(event.currentTarget.open)}>
      <summary>执行步骤与复用依据</summary>
      {open && <div className="stack">
        <ExecutionSteps key={`${task.id}:${task.revision}`} task={task} />
        {reuse.length > 0 && <div className="stack">
          <h4>本次复用依据</h4>
          {reuse.map((item) => <WeeklySource key={`${task.revision}:${item.kind}:${item.reference}`} item={item} task={task} />)}
        </div>}
      </div>}
    </details>
  );
}
