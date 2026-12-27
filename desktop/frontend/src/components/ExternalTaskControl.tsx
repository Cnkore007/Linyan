import { useState } from "react";
import { api, formatCents } from "../api/client";
import type { Action, ExternalTaskPreview, Task } from "../types/linyan";
import { LargeTextPreview } from "./LargeTextPreview";
import { boundedError } from "./PathField";

export function ExternalTaskControl({ task, settingsRevision, onRefresh }: {
  task: Task;
  settingsRevision: string;
  onRefresh: () => Promise<void>;
}) {
  const [preview, setPreview] = useState<ExternalTaskPreview>();
  const [upload, setUpload] = useState(false);
  const [paidCall, setPaidCall] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const approvedPreview = preview?.task_revision === task.revision && preview.settings_revision === settingsRevision ? preview : undefined;

  function clearPreview() {
    setPreview(undefined);
    setUpload(false);
    setPaidCall(false);
  }

  async function withdraw(review: ExternalTaskPreview) {
    setBusy(true);
    setError("");
    clearPreview();
    try {
      await api.withdrawExternalPreview(task.id, review.approval_token);
    } catch (cause) {
      setError(`未能撤回授权预览。${boundedError(cause, "请检查主脑是否可用。")}`);
    } finally {
      setBusy(false);
    }
  }

  async function run(review?: ExternalTaskPreview) {
    setBusy(true);
    setError("");
    clearPreview();
    try {
      if (review) {
        try {
          await api.runExternalTask(task.id, review);
        } finally {
          await onRefresh();
        }
      } else {
        setPreview(await api.previewExternalTask(task.id, task.budget_cap_cents));
      }
    } catch (cause) {
      setError(boundedError(cause, "无法完成外部调用，请查看操作记录。"));
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="card stack">
      <h3>外部模型调用</h3>
      {!approvedPreview ? (
        <div><button type="button" className="btn" disabled={busy} onClick={() => void run()}>预览上传内容与费用</button></div>
      ) : (
        <>
          <p>{approvedPreview.endpoint} · {approvedPreview.model}</p>
          <LargeTextPreview text={approvedPreview.prompt} emptyText="上传内容为空" ariaLabel="本次上传内容" />
          <label className="toggle"><input type="checkbox" checked={upload} onChange={(event) => setUpload(event.target.checked)} />允许向以上服务上传这段文字</label>
          <label className="toggle"><input type="checkbox" checked={paidCall} onChange={(event) => setPaidCall(event.target.checked)} />允许调用一次，预计 {formatCents(approvedPreview.estimated_cost_cents)}，上限 {formatCents(approvedPreview.budget_cap_cents)}</label>
          <div className="row-left">
            <button type="button" className="btn btn-primary" disabled={busy || !upload || !paidCall} onClick={() => void run(approvedPreview)}>确认并调用</button>
            <button type="button" className="btn" disabled={busy} onClick={() => void withdraw(approvedPreview)}>取消授权</button>
          </div>
        </>
      )}
      {busy && <p role="status">正在处理…</p>}
      {error && <p className="alert danger" role="alert">{error}</p>}
    </section>
  );
}

export function ReconcileAction({ taskId, action, onRefresh }: {
  taskId: string;
  action: Action;
  onRefresh: () => Promise<void>;
}) {
  const [outcome, setOutcome] = useState<"" | "completed" | "not_completed">("");
  const [receipt, setReceipt] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function submit() {
    if (!outcome || !receipt.trim()) return;
    setBusy(true);
    setError("");
    try {
      await api.reconcileExternalAction(taskId, action.id, outcome, receipt.trim());
      await onRefresh();
    } catch (cause) {
      setError(boundedError(cause, "无法保存此次核实结果。"));
    } finally {
      setBusy(false);
    }
  }

  return (
    <details className="advanced">
      <summary>核实外部操作 {action.id}</summary>
      <fieldset className="stack batch-editor" disabled={busy}>
        <p>请在服务商处核对原操作结果。此操作只记录核实结果。</p>
        <label className="stack">核实结果
          <select className="field-select" value={outcome} onChange={(event) => setOutcome(event.target.value as typeof outcome)}>
            <option value="">选择结果</option>
            <option value="completed">已执行</option>
            <option value="not_completed">确认未执行</option>
          </select>
        </label>
        <label className="stack">回执或核实依据<input className="field-input" value={receipt} onChange={(event) => setReceipt(event.target.value)} /></label>
        <div><button className="btn" type="button" disabled={!outcome || !receipt.trim()} onClick={() => void submit()}>保存核实结果</button></div>
      </fieldset>
      {error && <p className="alert danger" role="alert">{error}</p>}
    </details>
  );
}
