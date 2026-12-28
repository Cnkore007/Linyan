import { useEffect, useState } from "react";
import { api } from "../api/client";
import type { Artifact, DraftHistory, Task } from "../types/linyan";
import { LargeTextPreview } from "./LargeTextPreview";
import { boundedError } from "./PathField";

const evidenceLinkPattern = /\[([^\]\n[]+)\]\((https:\/\/[^\s<>()\]\\[]+)\)/g;

function evidenceDestination(raw: string) {
  try {
    const url = new URL(raw);
    if (url.protocol === "https:" && url.hostname && !url.username && !url.password) return url.href;
  } catch {
    // Keep invalid links as text.
  }
}

function renderEvidenceLinks(text: string, approvedSources: ReadonlySet<string>) {
  const parts = [];
  let offset = 0;
  for (const match of text.matchAll(evidenceLinkPattern)) {
    const [source, label, rawURL] = match;
    const href = approvedSources.has(source) ? evidenceDestination(rawURL) : undefined;
    if (!href) continue;
    parts.push(text.slice(offset, match.index));
    parts.push(
      <a key={match.index} href={href} target="_blank" rel="noopener noreferrer" onClick={(event) => {
        const native = (window as Window & { runtime?: { BrowserOpenURL?: (url: string) => void } }).runtime;
        if (native?.BrowserOpenURL) {
          event.preventDefault();
          native.BrowserOpenURL(href);
        }
      }}>{label}</a>,
    );
    offset = match.index + source.length;
  }
  parts.push(text.slice(offset));
  return parts;
}

export function DraftComparison({ before, after }: { before: string; after: string }) {
  const oldLines = before.split("\n");
  const newLines = after.split("\n");
  let start = 0;
  while (start < oldLines.length && start < newLines.length && oldLines[start] === newLines[start]) start++;
  let oldEnd = oldLines.length;
  let newEnd = newLines.length;
  while (oldEnd > start && newEnd > start && oldLines[oldEnd - 1] === newLines[newEnd - 1]) {
    oldEnd--;
    newEnd--;
  }
  return (
    <div className="grid-2 draft-comparison">
      <div className="stack">
        <strong>原文 · 第 {start + 1} 行起</strong>
        <LargeTextPreview text={oldLines.slice(start, oldEnd).join("\n")} emptyText="无原文" ariaLabel="改动前" />
      </div>
      <div className="stack">
        <strong>改后 · 第 {start + 1} 行起</strong>
        <LargeTextPreview text={newLines.slice(start, newEnd).join("\n")} emptyText="无替换文字" ariaLabel="改动后" />
      </div>
    </div>
  );
}

interface Props {
  task: Task;
  artifact: Artifact;
  adopted: boolean;
  onRefresh: () => Promise<void>;
}

export function DraftResult({ task, artifact, adopted, onRefresh }: Props) {
  const [editing, setEditing] = useState<{ version: number; revision: number; content: string }>();
  const [historyResult, setHistoryResult] = useState<{ version: number; history?: DraftHistory; error?: string }>();
  const [comparing, setComparing] = useState<number>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [message, setMessage] = useState("");
  const history = historyResult?.version === artifact.version ? historyResult.history : undefined;
  const historicalVersion = history?.versions?.find((entry) => entry.version === comparing);
  const stale = editing && (editing.version !== artifact.version || editing.revision !== task.revision);
  const editTarget = { artifact_id: artifact.id, expected_version: artifact.version };
  const editable = !artifact.accepted && task.status !== "cancelled";
  const approvedSources = task.kind === "weekly_report" ? new Set(artifact.sources) : undefined;
  const displayedSources = (artifact.sources ?? []).filter((source) =>
    !approvedSources || (!source.startsWith("artifact:") && !source.startsWith("memory:")));
  const nativeClipboard = (window as Window & { runtime?: { ClipboardSetText?: (text: string) => Promise<boolean> } }).runtime;

  async function copyDraft() {
    if (nativeClipboard?.ClipboardSetText) {
      if (await nativeClipboard.ClipboardSetText(artifact.content)) return;
      throw new Error("无法写入系统剪贴板。");
    }
    await navigator.clipboard.writeText(artifact.content);
  }

  useEffect(() => {
    const controller = new AbortController();
    void api.getDraftHistory(task.id, artifact.id, controller.signal).then(
      (value) => {
        if (!controller.signal.aborted) setHistoryResult({ version: artifact.version, history: value });
      },
      (cause) => {
        if (!controller.signal.aborted) setHistoryResult({ version: artifact.version, error: boundedError(cause, "无法读取版本历史。") });
      },
    );
    return () => controller.abort();
  }, [artifact.id, artifact.version, task.id]);

  async function run(action: () => Promise<unknown>, success: string, changed = true) {
    setBusy(true);
    setError("");
    setMessage("");
    try {
      await action();
      if (changed) {
        setEditing(undefined);
        setComparing(undefined);
        await onRefresh();
      }
      setMessage(success);
    } catch (cause) {
      setError(boundedError(cause, "无法完成此次操作。"));
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      {editing ? (
        <label className="stack">
          编辑草稿正文
          <textarea className="field-input draft-textarea" spellCheck={false} value={editing.content} disabled={busy}
            onChange={(event) => setEditing({ ...editing, content: event.target.value })} />
        </label>
      ) : (
        <LargeTextPreview text={artifact.content} emptyText="草稿为空" ariaLabel="任务结果预览"
          renderText={approvedSources ? (text) => renderEvidenceLinks(text, approvedSources) : undefined} />
      )}
      <div className="row-left">
        {editing ? (
          <>
            <button type="button" className="btn btn-primary" disabled={busy || stale || !editing.content.trim() || editing.content === artifact.content}
              onClick={() => void run(() => api.applyDraftEdits(task.id, {
                task_revision: editing.revision,
                edits: [{ ...editTarget, expected_version: editing.version, content: editing.content }],
              }), "已保存草稿和上一版本。")}>保存草稿</button>
            <button type="button" className="btn" disabled={busy} onClick={() => setEditing(undefined)}>放弃当前编辑</button>
          </>
        ) : (
          <>
            {editable && <button type="button" className="btn btn-primary" disabled={busy}
              onClick={() => setEditing({ version: artifact.version, revision: task.revision, content: artifact.content })}>编辑草稿</button>}
            {editable && history?.can_undo && <button type="button" className="btn" disabled={busy}
              onClick={() => void run(() => api.undoDraftEdit(task.id, { ...editTarget, task_revision: task.revision }), "已恢复上一次保存前的正文。")}>撤销上次编辑</button>}
            {(nativeClipboard?.ClipboardSetText || navigator.clipboard) && <button type="button" className="btn" disabled={busy}
              onClick={() => void run(copyDraft, "已复制草稿。", false)}>复制</button>}
            {task.kind === "weekly_report" && task.scope !== "personal" && task.status !== "cancelled" && (
              <button type="button" className="btn" disabled={busy || adopted}
                onClick={() => void run(() => api.adoptArtifact(task.id, artifact.id, task.revision, artifact.version), "已采纳此版本为本项目的终稿。")}>{adopted ? "已采纳此版本" : "采纳为本项目终稿"}</button>
            )}
          </>
        )}
      </div>
      {stale && <p className="alert warn" role="status">任务或草稿已更新。可复制当前编辑的文字，再打开最新版本。</p>}
      {message && <p className="alert" role="status">{message}</p>}
      {error && <p className="alert danger" role="alert">{error}</p>}
      {displayedSources.length ? (
        <details className="advanced">
          <summary>资料来源（{displayedSources.length}）</summary>
          <ul className="draft-sources">{displayedSources.map((source, index) => <li key={`${source}:${index}`}>{approvedSources ? renderEvidenceLinks(source, approvedSources) : source}</li>)}</ul>
        </details>
      ) : !approvedSources && <p className="muted">本稿无已记录的资料来源。</p>}
      {(!!history?.versions?.length || historyResult?.error) && (
        <details className="advanced">
          <summary>版本记录</summary>
          {historyResult?.error && <p className="alert warn">{historyResult.error}</p>}
          <div className="row-left">
            {history?.versions?.filter(({ version }) => version !== artifact.version).map(({ version }) => (
              <button type="button" className="btn" key={version} aria-pressed={version === comparing}
                onClick={() => setComparing(comparing === version ? undefined : version)}>比较 v{version}</button>
            ))}
          </div>
          {historicalVersion && <DraftComparison before={historicalVersion.content} after={artifact.content} />}
        </details>
      )}
    </>
  );
}
