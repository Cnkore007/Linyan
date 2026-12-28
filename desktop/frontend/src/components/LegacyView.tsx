import { useRef, useState } from "react";
import { api } from "../api/client";
import type { LegacyInspectReport } from "../types/linyan";
import { BackupSettingsView } from "./BackupSettingsView";
import { LegacySkillConflicts } from "./LegacySkillConflicts";
import { LegacyAttachments } from "./LegacyAttachments";
import { boundedError, PathField } from "./PathField";

interface LegacyViewProps {
  onRestored: () => Promise<void>;
}

type ArchiveAction = "export" | "inspect" | "restore";

export function LegacyView({ onRestored }: LegacyViewProps) {
  const archiveSection = useRef<HTMLElement>(null);
  const [passphrase, setPassphrase] = useState("");
  const [archivePath, setArchivePath] = useState("");
  const [includeAttachments, setIncludeAttachments] = useState(true);
  const [message, setMessage] = useState("");
  const [error, setError] = useState("");
  const [report, setReport] = useState<LegacyInspectReport | null>(null);
  const [busy, setBusy] = useState(false);
  const [attachmentRevision, setAttachmentRevision] = useState(0);

  function selectArchive(path: string) {
    setArchivePath(path);
    setReport(null);
    setMessage("");
    setError("");
  }

  async function runArchiveAction(action: ArchiveAction) {
    setError("");
    setMessage("");
    setReport(null);
    setBusy(true);
    try {
      if (action === "export") {
        const result = await api.exportLegacy(passphrase, "", !includeAttachments);
        setArchivePath(result.output_path);
        const omitted = result.excluded_attachment_count ? `有 ${result.excluded_attachment_count} 个本机附件未纳入快照。` : "";
        setMessage(`已导出加密快照 ${result.snapshot_id}，共 ${result.file_count} 个文件。${omitted}`);
      } else if (action === "inspect") {
        setReport(await api.inspectLegacy(archivePath.trim(), passphrase));
      } else {
        const result = await api.restoreLegacy(archivePath.trim(), passphrase, report?.snapshot_id);
        const restoredReplays = result.restored_evolution_replays ? `已归档 ${result.restored_evolution_replays} 条复盘记录，可在对应项目查阅。` : "";
        setMessage(result.skipped_duplicate_snapshot
          ? `快照 ${result.snapshot_id} 已恢复过。`
          : `已恢复快照 ${result.snapshot_id}，包含 ${result.restored_nodes} 条记忆、${result.restored_attachments ?? 0} 个附件和 ${result.paused_items} 项已暂停任务。待自动执行动作 ${result.pending_actions} 个。${restoredReplays}`);
        setAttachmentRevision((value) => value + 1);
        await onRestored();
      }
    } catch (cause) {
      setError(boundedError(cause, "无法处理备份文件。"));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="stack">
      <section ref={archiveSection} className="card stack">
        <div>
          <h2>离线备份与换机</h2>
          <p className="muted">创建加密快照，或预览并恢复已有档案。</p>
        </div>

        <div className="grid-2">
          <label className="stack settings-field muted">
            加密或恢复口令
            <input
              type="password"
              className="field-input"
              autoComplete="off"
              disabled={busy}
              value={passphrase}
              onChange={(event) => { setPassphrase(event.target.value); setReport(null); }}
            />
          </label>
          <PathField label="档案路径（.linyan）" kind="file" value={archivePath} onChange={selectArchive} disabled={busy} />
        </div>

        <label className="toggle">
          <input type="checkbox" checked={includeAttachments} disabled={busy} onChange={(event) => setIncludeAttachments(event.target.checked)} />
          备份包含已添加的附件
        </label>
        <div className="row-left">
          <button type="button" className="btn btn-primary" disabled={busy || !passphrase.trim()} onClick={() => void runArchiveAction("export")}>
            创建备份快照
          </button>
          <button type="button" className="btn" onClick={() => void runArchiveAction("inspect")} disabled={busy || !archivePath.trim()}>
            离线预览与校验
          </button>
          <button type="button" className="btn" onClick={() => void runArchiveAction("restore")} disabled={busy || !report || report.already_imported}>
            恢复档案（保留冲突）
          </button>
        </div>

        {busy && <div className="muted" role="status">正在处理备份文件…</div>}
        {message && <div className="alert" role="status">{message}</div>}
        {error && <div className="alert danger" role="alert">{error}</div>}
      </section>

      {report && (
        <section className="card stack">
          <div className="row">
            <h3 className="settings-path">快照 {report.snapshot_id}</h3>
            <span className="chip">{report.encrypted ? "已加密" : "未加密"}</span>
          </div>
          <div className="grid-3">
            <div>记忆节点 · {report.node_count}</div>
            <div>关系边 · {report.edge_count}</div>
            <div>已遗忘墓碑 · {report.tombstone_count}</div>
            <div>技能 · {report.skill_count}</div>
            {report.skill_version_count !== undefined && <div>技能版本 · {report.skill_version_count}</div>}
            {report.feedback_count !== undefined && <div>历史反馈 · {report.feedback_count}</div>}
            {!!report.evolution_replay_count && <div>归档复盘 · {report.evolution_replay_count}</div>}
            <div>任务（恢复后暂停） · {report.task_count}</div>
            <div>历史回执 · {report.receipt_count}</div>
            <div>附件 · {report.attachment_count ?? 0}</div>
            {!!report.excluded_attachment_count && <div>未纳入快照的附件 · {report.excluded_attachment_count}</div>}
            {report.artifact_version_count !== undefined && <div>历史草稿版本 · {report.artifact_version_count}</div>}
            {report.payload_bytes !== undefined && <div>资料大小 · {report.payload_bytes.toLocaleString("zh-CN")} 字节</div>}
            {report.attachment_bytes !== undefined && <div>附件大小 · {report.attachment_bytes.toLocaleString("zh-CN")} 字节</div>}
          </div>
          <LegacySkillConflicts conflicts={report.skill_conflicts ?? []} />
          {!!report.model_inventory?.length && (
            <details>
              <summary>本机模型清单</summary>
              <ul>{report.model_inventory.map((model) => (
                <li key={`${model.runtime}:${model.id}`} className="settings-path">
                  {model.id} · {model.runtime}{model.version && ` · ${model.version}`} · {model.acquisition}
                  {model.sha256 && <> · 摘要 <code>{model.sha256}</code></>}
                </li>
              ))}</ul>
            </details>
          )}
          {!!report.files?.length && (
            <details>
              <summary>文件校验记录</summary>
              <ul>{report.files.map((file) => <li key={file.path} className="settings-path">{file.path} · {file.bytes.toLocaleString("zh-CN")} 字节 · <code>{file.sha256}</code></li>)}</ul>
            </details>
          )}
          {!!report.conflicts?.length && <ul aria-label="恢复冲突">{report.conflicts.map((item) => <li key={item}>{item}</li>)}</ul>}
          {!!report.warnings?.length && <ul aria-label="恢复提示">{report.warnings.map((item) => <li key={item}>{item}</li>)}</ul>}
          {!!report.reauth_items?.length && (
            <div className="alert warn">
              <strong>恢复后需本人重新确认</strong>
              <ul>
                {report.reauth_items.map((item, index) => <li key={index}>{item}</li>)}
              </ul>
            </div>
          )}
        </section>
      )}
      <LegacyAttachments revision={attachmentRevision} archiveBusy={busy} />
      <BackupSettingsView onArchive={(path) => {
        if (busy) return;
        selectArchive(path);
        archiveSection.current?.scrollIntoView?.({ block: "start" });
      }} />
    </div>
  );
}
