import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import { isAbsoluteLocalPath } from "../api/localSourcePreferences";
import type { BackupSettings } from "../types/linyan";
import { boundedError, PathField } from "./PathField";

function backupDate(value: string): string {
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value.slice(0, 80) : date.toLocaleString("zh-CN", { hour12: false });
}

export function BackupSettingsView({ onArchive }: { onArchive: (path: string) => void }) {
  const [settings, setSettings] = useState<BackupSettings | null>(null);
  const [enabled, setEnabled] = useState(false);
  const [directory, setDirectory] = useState("");
  const [interval, setInterval] = useState("1440");
  const [passphrase, setPassphrase] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [message, setMessage] = useState("");

  const apply = useCallback((next: BackupSettings) => {
    if (typeof next?.enabled !== "boolean") throw new Error("后台未返回备份设置。");
    setSettings(next);
    setEnabled(next.enabled);
    setDirectory(next.directory || "");
    setInterval(String(next.interval_minutes || 1440));
  }, []);

  const load = useCallback(async () => {
    setBusy(true);
    setError("");
    setMessage("");
    try {
      apply(await api.getBackupSettings());
    } catch (cause) {
      setError(boundedError(cause, "无法读取备份设置。"));
    } finally {
      setBusy(false);
    }
  }, [apply]);

  useEffect(() => { void load(); }, [load]);

  const minutes = Number(interval);
  const intervalValid = Number.isInteger(minutes) && minutes >= 1 && minutes <= 525600;
  const canEnable = !!settings?.keychain_available && (!!passphrase.trim() || settings.passphrase_configured) &&
    isAbsoluteLocalPath(directory.trim()) && intervalValid;
  const canSave = !enabled || canEnable;
  const lastArchivePath = settings?.last_archive_path;

  async function save() {
    if (!settings || !canSave) return;
    const submittedPassphrase = enabled ? passphrase || undefined : undefined;
    setBusy(true);
    setError("");
    setMessage("");
    try {
      const next = await api.saveBackupSettings({
        enabled,
        directory: enabled ? directory.trim() : settings.directory,
        interval_minutes: enabled ? minutes : settings.interval_minutes,
        passphrase: submittedPassphrase,
      });
      apply(next);
      setMessage(next.enabled ? "已启用定期加密备份。" : "已关闭定期备份。");
    } catch (cause) {
      setError(submittedPassphrase ? "无法保存备份设置。请检查目录和钥匙串权限。" : boundedError(cause, "无法保存备份设置。"));
    } finally {
      setPassphrase("");
      setBusy(false);
    }
  }

  return (
    <section className="card stack">
      <div>
        <h2>定期本机备份</h2>
        <p className="muted">开启后，系统会定期将加密的 .linyan 快照写入指定文件夹。请另行妥善保管恢复口令。</p>
      </div>
      {settings ? (
        <>
          <div className="row">
            <span role="status">{settings.enabled ? "定期备份已开启" : "定期备份已关闭"}</span>
            <button type="button" className="btn" disabled={busy} onClick={() => void load()}>刷新备份状态</button>
          </div>
          <form className="stack" onSubmit={(event) => { event.preventDefault(); void save(); }}>
            <label className="toggle">
              <input type="checkbox" checked={enabled} disabled={busy || (!settings.enabled && !settings.keychain_available)} onChange={(event) => setEnabled(event.target.checked)} />
              启用定期加密备份
            </label>
            {enabled && (
              <>
                <PathField label="备份目录" kind="directory" value={directory} onChange={setDirectory} disabled={busy} />
                <div className="grid-2">
                  <label className="stack settings-field muted">
                    备份间隔（分钟）
                    <input className="field-input" type="number" min="1" max="525600" step="1" disabled={busy} value={interval} onChange={(event) => setInterval(event.target.value)} />
                  </label>
                  <label className="stack settings-field muted">
                    备份口令（本机钥匙串）
                    <input className="field-input" type="password" autoComplete="off" disabled={busy || !settings.keychain_available} value={passphrase} onChange={(event) => setPassphrase(event.target.value)} placeholder={settings.passphrase_configured ? "留空保留现有口令" : "输入备份口令"} />
                  </label>
                </div>
              </>
            )}
            {!settings.keychain_available && <div className="alert warn" role="status">定期加密备份需要可用的本机钥匙串。</div>}
            <div><button className="btn btn-primary" disabled={busy || !canSave}>{busy ? "处理中…" : "保存备份设置"}</button></div>
          </form>
          {(settings.last_success_at || settings.next_run_at || settings.last_error || settings.last_archive_path) && (
            <div className="stack settings-field">
              {settings.last_success_at && <div>最近成功 · {backupDate(settings.last_success_at)}</div>}
              {settings.enabled && settings.next_run_at && <div>下次运行 · {backupDate(settings.next_run_at)}</div>}
              {settings.last_error && <div className="alert warn" role="status">最近错误 · {settings.last_error.slice(0, 240)}</div>}
              {lastArchivePath && (
                <div className="row">
                  <code className="settings-path">{lastArchivePath}</code>
                  <button type="button" className="btn" onClick={() => onArchive(lastArchivePath)}>选用最近的备份档案</button>
                </div>
              )}
            </div>
          )}
        </>
      ) : busy ? <div className="muted" role="status">正在读取备份设置…</div> : (
        <div><button type="button" className="btn" onClick={() => void load()}>重新读取备份设置</button></div>
      )}
      {message && <div className="alert" role="status">{message}</div>}
      {error && <div className="alert danger" role="alert">{error}</div>}
    </section>
  );
}
