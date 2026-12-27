import { useState } from "react";
import { api } from "../api/client";
import type { LegacyInspectReport } from "../types/linyan";

interface LegacyViewProps {
  onRestored: () => Promise<void>;
}

export function LegacyView({ onRestored }: LegacyViewProps) {
  const [passphrase, setPassphrase] = useState("");
  const [archivePath, setArchivePath] = useState("");
  const [message, setMessage] = useState("");
  const [error, setError] = useState("");
  const [report, setReport] = useState<LegacyInspectReport | null>(null);

  const handleExport = async () => {
    setError("");
    setMessage("");
    try {
      const res = await api.exportLegacy(passphrase);
      setArchivePath(res.output_path);
      setMessage(
        `已导出一致快照 ${res.snapshot_id}（${res.encrypted ? "AEAD 加密" : "未加密演示模式"}，${res.file_count} 个文件，${res.bytes} B）：${res.output_path}`
      );
    } catch (e) {
      setError((e as Error).message);
    }
  };

  const handleInspect = async () => {
    setError("");
    setMessage("");
    try {
      const rep = await api.inspectLegacy(archivePath.trim(), passphrase);
      setReport(rep);
    } catch (e) {
      setReport(null);
      setError((e as Error).message);
    }
  };

  const handleRestore = async () => {
    setError("");
    setMessage("");
    try {
      const res = await api.restoreLegacy(archivePath.trim(), passphrase);
      setMessage(
        res.skipped_duplicate_snapshot
          ? `快照 ${res.snapshot_id} 已导入过，已幂等跳过（未产生重复记录）。`
          : `已恢复快照 ${res.snapshot_id}：记忆 ${res.restored_nodes} 条，已暂停任务 ${res.paused_items} 项，待自动执行动作 ${res.pending_actions} 个。`
      );
      await onRestored();
    } catch (e) {
      setError((e as Error).message);
    }
  };

  return (
    <div className="stack">
      <section className="card stack">
        <div>
          <h2>传承（离线加密备份与换机）</h2>
          <p className="muted">无需账号与网络。使用 Argon2id + XChaCha20-Poly1305 认证加密，不包含 API 密钥、密码或会话令牌。</p>
        </div>

        <div className="grid-2">
          <div className="stack" style={{ gap: 8 }}>
            <label className="muted">备份加密 / 解密口令（留空则导出未加密档案）</label>
            <input
              type="password"
              className="field-input"
              value={passphrase}
              onChange={(e) => setPassphrase(e.target.value)}
              placeholder="输入用户自保管的口令"
            />
          </div>
          <div className="stack" style={{ gap: 8 }}>
            <label className="muted">档案路径（.linyan）</label>
            <input
              className="field-input"
              value={archivePath}
              onChange={(e) => setArchivePath(e.target.value)}
              placeholder="导出后自动填充，或填入已有 .linyan 路径"
            />
          </div>
        </div>

        <div className="row-left">
          <button type="button" className="btn btn-primary" onClick={handleExport}>
            创建传承快照
          </button>
          <button type="button" className="btn" onClick={handleInspect} disabled={!archivePath.trim()}>
            离线预览与校验
          </button>
          <button type="button" className="btn" onClick={handleRestore} disabled={!archivePath.trim()}>
            幂等恢复（保留冲突）
          </button>
        </div>

        {message && <div className="alert">{message}</div>}
        {error && <div className="alert danger">{error}</div>}
      </section>

      {report && (
        <section className="card stack">
          <div className="row">
            <h3>预览报告：{report.snapshot_id}</h3>
            <span className="chip">{report.encrypted ? "已加密 AEAD" : "未加密"}</span>
          </div>
          <div className="grid-3">
            <div>记忆节点：{report.node_count}</div>
            <div>关系边：{report.edge_count}</div>
            <div>已遗忘墓碑：{report.tombstone_count}</div>
            <div>功法：{report.skill_count}</div>
            <div>任务（恢复默认暂停）：{report.task_count}</div>
            <div>历史回执：{report.receipt_count}</div>
          </div>
          <div className="alert warn">
            <strong>恢复后需本人重新确认：</strong>
            <ul style={{ margin: "6px 0 0", paddingLeft: 18 }}>
              {report.reauth_items.map((item, i) => (
                <li key={i}>{item}</li>
              ))}
            </ul>
          </div>
        </section>
      )}
    </div>
  );
}
