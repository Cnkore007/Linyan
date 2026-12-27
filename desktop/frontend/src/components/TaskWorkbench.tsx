import { useState } from "react";
import { formatCents, taskStatusLabel } from "../api/client";
import type { TaskDetail } from "../types/linyan";
import { LargeTextPreview } from "./LargeTextPreview";
import { boundedError } from "./PathField";

interface TaskWorkbenchProps {
  detail: TaskDetail;
  onBack: () => void;
  onRunLocalSources?: (taskId: string) => Promise<void>;
  onPause: (id: string) => Promise<void>;
  onCancel: (id: string) => Promise<void>;
  onRevise: (id: string, goal: string) => Promise<void>;
  onCorrection: (
    taskId: string,
    payload: { episode_text: string; rule_text: string; promote_to_rule: boolean; no_record?: boolean; artifact_id?: string }
  ) => Promise<void>;
}

export function TaskWorkbench({ detail, onBack, onRunLocalSources, onPause, onCancel, onRevise, onCorrection }: TaskWorkbenchProps) {
  const { task, runs, artifacts, evidences, actions, grants, waiting } = detail;
  const localSources = task.metadata?.local_sources ?? [];
  const latestRun = runs[0];
  const latestArt = artifacts[0];
  const latestEv = evidences[0];
  const reviewGrant = grants.find((g) => g.role === "reviewer");
  const authorGrant = grants.find((g) => g.role === "author");

  const [reviseText, setReviseText] = useState("");
  const [corrText, setCorrText] = useState("");
  const [promote, setPromote] = useState(false);
  const [notice, setNotice] = useState("");
  const [runningSources, setRunningSources] = useState(false);
  const [sourceError, setSourceError] = useState("");

  async function rerunSources() {
    if (!onRunLocalSources) return;
    setSourceError("");
    setRunningSources(true);
    try {
      await onRunLocalSources(task.id);
    } catch (cause) {
      setSourceError(boundedError(cause, "无法重新读取此任务的本地来源。"));
    } finally {
      setRunningSources(false);
    }
  }

  const handleRevise = async () => {
    if (!reviseText.trim()) return;
    await onRevise(task.id, reviseText.trim());
    setReviseText("");
    setNotice("已更新任务修订版本，并使旧版本未提交动作失效。");
  };

  const handleSaveCorrection = async (noRecord = false) => {
    if (!noRecord && !corrText.trim()) return;
    await onCorrection(task.id, {
      episode_text: corrText.trim(),
      rule_text: corrText.trim(),
      promote_to_rule: !noRecord && promote,
      no_record: noRecord,
      artifact_id: latestArt?.id,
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
            ← 返回主页
          </button>
          <h2>{task.title}</h2>
          <span className={`chip ${task.status === "waiting_user" ? "warn" : task.status === "cancelled" ? "danger" : ""}`}>
            {taskStatusLabel(task.status)}
          </span>
        </div>
        <div className="row-left">
          {onRunLocalSources && localSources.length > 0 && task.status !== "cancelled" && (
            <button type="button" className="btn" disabled={runningSources} onClick={() => void rerunSources()}>
              {runningSources ? "读取中…" : "重新读取本地来源"}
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

      {notice && <div className="alert">{notice}</div>}
      {sourceError && <div className="alert danger" role="alert">{sourceError}</div>}

      <section className="card">
        <div className="row" style={{ marginBottom: 12 }}>
          <span className="mono">任务契约与执行路径</span>
          <span className="muted">
            范围：{task.scope} · 修订 v{task.revision} · 预算上限：{formatCents(task.budget_cap_cents)} ·{" "}
            {task.local_only ? "仅本机" : "允许按授权外发"}
          </span>
        </div>
        {localSources.length > 0 && (
          <ul aria-label="本地来源" style={{ overflowWrap: "anywhere" }}>
            {localSources.map(({ kind, path }) => <li key={`${kind}:${path}`}>{kind === "git" ? "Git" : "文件夹"} · {path}</li>)}
          </ul>
        )}
        <div className="grid-3">
          <div className="alert">
            <strong>执行器与花费</strong>
            <div style={{ marginTop: 4 }}>
              {latestRun ? `${latestRun.executor_id}（第 ${latestRun.epoch} 次尝试）` : "尚未运行"}
              <div>{latestRun?.engine_id === "configured-external" ? "预计调用费用" : "实付成本"}：{formatCents(latestRun?.cost_cents ?? 0)}</div>
            </div>
          </div>
          <div className={`alert ${latestEv?.verdict === "fail" ? "danger" : latestEv?.verdict === "warn" ? "warn" : ""}`}>
            <strong>独立盲审结论</strong>
            <div style={{ marginTop: 4 }}>
              {latestEv
                ? `${latestEv.verdict === "pass" ? "通过" : latestEv.verdict === "warn" ? "待确认项" : "阻断（证据不足或违规）"}`
                : "尚无盲审记录"}
              <div>{latestEv?.independent_review ? "✓ 已隔离作者自述" : "自检"}</div>
            </div>
          </div>
          <div className="alert">
            <strong>上下文开销</strong>
            <div style={{ marginTop: 4 }}>
              路由：{latestRun?.context_stats.routing_bytes ?? 0} B · 摘要：{latestRun?.context_stats.skill_meta_bytes ?? 0} B
              <div>
                正文：{latestRun?.context_stats.skill_body_bytes ?? 0} B · 工具参数：{latestRun?.context_stats.tool_schema_bytes ?? 0} B
              </div>
            </div>
          </div>
        </div>
      </section>

      <div className="grid-2">
        <section className="card stack">
          <div className="row">
            <h3>交付产物（v{latestArt?.version ?? 0}）</h3>
            {latestArt && <span className="muted" style={{ fontSize: 12 }}>SHA-256: {latestArt.content_sha256.slice(0, 12)}…</span>}
          </div>
          <LargeTextPreview text={latestArt?.content ?? ""} emptyText="暂无产物" ariaLabel="交付产物预览" />
          {latestArt?.sources && latestArt.sources.length > 0 && (
            <div className="muted">来源引用：{latestArt.sources.join("、")}</div>
          )}
        </section>

        <section className="card stack">
          <h3>盲审边界与证据明细</h3>
          <div className="grid-2" style={{ gap: 10 }}>
            <div style={{ background: "var(--green-soft)", borderRadius: 10, padding: 12 }}>
              <strong style={{ fontSize: 13 }}>复核者可见</strong>
              <p className="muted" style={{ marginTop: 4 }}>
                原始要求、只读产物、原始证据与提交。授权动作：{reviewGrant?.allowed_actions?.join(", ") || "只读"}
              </p>
            </div>
            <div style={{ background: "var(--warn-bg)", borderRadius: 10, padding: 12 }}>
              <strong style={{ fontSize: 13, color: "var(--warn-ink)" }}>本次不提供（隔离）</strong>
              <p style={{ fontSize: 13, color: "var(--warn-ink)", marginTop: 4 }}>
                其他客户资料、起草人自述与对话。作者禁用：{authorGrant?.denied_actions?.join(", ") || "send_email, publish, pay"}
              </p>
            </div>
          </div>

          {latestEv?.findings && latestEv.findings.length > 0 ? (
            <div className="stack" style={{ gap: 8 }}>
              {latestEv.findings.map((f, idx) => (
                <div key={idx} className={`alert ${f.severity === "error" ? "danger" : "warn"}`}>
                  <strong>{f.code}</strong>：{f.message}
                  {f.recommendation && <div style={{ fontSize: 13 }}>建议：{f.recommendation}</div>}
                </div>
              ))}
            </div>
          ) : (
            <div className="alert">未发现证据缺项或内部代号泄漏。</div>
          )}

          {latestEv?.observations && (
            <ul style={{ margin: 0, paddingLeft: 18, color: "var(--muted)", fontSize: 13.5 }}>
              {latestEv.observations.map((o, i) => (
                <li key={i}>{o}</li>
              ))}
            </ul>
          )}
        </section>
      </div>

      <div className="grid-2">
        <section className="card stack">
          <h3>中途改口 / 修正与记忆</h3>
          <div className="stack" style={{ gap: 8 }}>
            <input
              className="field-input"
              placeholder="例如：别发，先留本地草稿（会立即递增修订号并作废旧待发动作）"
              value={reviseText}
              onChange={(e) => setReviseText(e.target.value)}
            />
            <button type="button" className="btn" onClick={handleRevise} disabled={!reviseText.trim()}>
              提交修订并作废旧待办动作
            </button>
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
          <h3>操作回执账本（幂等防重放）</h3>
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
                    <td>{a.operation}</td>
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
        </section>
      </div>
    </div>
  );
}
