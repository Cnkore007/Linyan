import { useRef, useState } from "react";
import { api } from "../api/client";
import type { LegacyInspectReport } from "../types/linyan";
import { BackupSettingsView } from "./BackupSettingsView";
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
        const result = await api.exportLegacy(passphrase);
        setArchivePath(result.output_path);
        setMessage(`已导出${result.encrypted ? "加密" : "未加密"}快照 ${result.snapshot_id}，共 ${result.file_count} 个文件。`);
      } else if (action === "inspect") {
        setReport(await api.inspectLegacy(archivePath.trim(), passphrase));
      } else {
        const result = await api.restoreLegacy(archivePath.trim(), passphrase);
        setMessage(result.skipped_duplicate_snapshot
          ? `快照 ${result.snapshot_id} 已恢复过。`
          : `已恢复快照 ${result.snapshot_id}，包含 ${result.restored_nodes} 条记忆、${result.restored_attachments ?? 0} 个附件和 ${result.paused_items} 项已暂停任务。待自动执行动作 ${result.pending_actions} 个。`);
        setAttachmentRevision((value) => value + 1);
        await onRestored();
      }
    } catch (cause) {
      setError(boundedError(cause, "无法处理传承档案。"));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="stack">
      <section ref={archiveSection} className="card stack">
        <div>
          <h2>传承（离线备份与换机）</h2>
          <p className="muted">快照可离线导出和恢复，包含已添加的附件。导出时填写口令即可加密档案。</p>
        </div>

        <div className="grid-2">
          <label className="stack settings-field muted">
            加密或恢复口令（留空导出未加密档案）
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

        <div className="row-left">
          <button type="button" className="btn btn-primary" disabled={busy} onClick={() => void runArchiveAction("export")}>
            创建传承快照
          </button>
          <button type="button" className="btn" onClick={() => void runArchiveAction("inspect")} disabled={busy || !archivePath.trim()}>
            离线预览与校验
          </button>
          <button type="button" className="btn" onClick={() => void runArchiveAction("restore")} disabled={busy || !archivePath.trim()}>
            恢复档案（保留冲突）
          </button>
        </div>

        {busy && <div className="muted" role="status">正在处理传承档案…</div>}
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
            <div>功法 · {report.skill_count}</div>
            <div>任务（恢复后暂停） · {report.task_count}</div>
            <div>历史回执 · {report.receipt_count}</div>
            <div>附件 · {report.attachment_count ?? 0}</div>
          </div>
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
