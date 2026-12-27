import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import { isAbsoluteLocalPath } from "../api/localSourcePreferences";
import type { LegacyAttachment } from "../types/linyan";
import { boundedError, PathField } from "./PathField";

export function LegacyAttachments({ revision, archiveBusy }: { revision: number; archiveBusy: boolean }) {
  const [items, setItems] = useState<LegacyAttachment[] | null>(null);
  const [path, setPath] = useState("");
  const [copyTarget, setCopyTarget] = useState<LegacyAttachment | null>(null);
  const [copyDirectory, setCopyDirectory] = useState("");
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState("");
  const [error, setError] = useState("");

  const refresh = useCallback(async () => {
    setBusy(true);
    setError("");
    try {
      const data = await api.listLegacyAttachments();
      if (!Array.isArray(data)) throw new Error("后台未返回附件清单。");
      setItems(data);
    } catch (cause) {
      setError(boundedError(cause, "无法读取附件清单。"));
    } finally {
      setBusy(false);
    }
  }, []);

  useEffect(() => { void refresh(); }, [refresh, revision]);

  async function add() {
    if (!isAbsoluteLocalPath(path.trim())) {
      setError("请选择文件或填写绝对路径。");
      return;
    }
    setBusy(true);
    setError("");
    setMessage("");
    try {
      const attachment = await api.addLegacyAttachment(path.trim());
      setItems((previous) => [attachment, ...(previous ?? []).filter((entry) => entry.id !== attachment.id)]);
      setPath("");
      setMessage(`已添加附件 ${attachment.name.slice(0, 120)}。`);
    } catch (cause) {
      setError(boundedError(cause, "无法添加附件。"));
    } finally {
      setBusy(false);
    }
  }

  async function saveCopy() {
    if (!copyTarget || busy || archiveBusy) return;
    if (!isAbsoluteLocalPath(copyDirectory.trim())) {
      setError("请选择保存目录或填写绝对路径。");
      return;
    }
    setBusy(true);
    setError("");
    setMessage("");
    try {
      const result = await api.saveLegacyAttachment(copyTarget.id, copyDirectory.trim());
      setMessage(`副本已保存到 ${result.path}`);
      setCopyTarget(null);
    } catch (cause) {
      setError(boundedError(cause, "无法保存附件副本。"));
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="card stack">
      <div>
        <h2>传承附件</h2>
        <p className="muted">添加文件的本机副本。以后导出的 .linyan 档案会包含这些附件。</p>
      </div>
      <form className="stack" onSubmit={(event) => { event.preventDefault(); void add(); }}>
        <PathField label="待添加文件" kind="file" value={path} onChange={setPath} disabled={busy || archiveBusy} />
        <div className="row-left">
          <button className="btn btn-primary" disabled={busy || archiveBusy || !path.trim()}>添加附件</button>
          <button type="button" className="btn" disabled={busy || archiveBusy} onClick={() => void refresh()}>刷新附件清单</button>
        </div>
      </form>
      {busy && <div className="muted" role="status">正在处理附件…</div>}
      {message && <div className="alert" role="status">{message}</div>}
      {error && <div className="alert danger" role="alert">{error}</div>}
      {items && (items.length ? (
        <ul className="settings-list">
          {items.map((item) => (
            <li className="row" key={item.id}>
              <strong className="settings-path">{item.name}</strong>
              <div className="row-left">
                <span className="muted">{new Intl.NumberFormat("zh-CN").format(item.bytes)} B</span>
                <button
                  type="button"
                  className="btn"
                  aria-label={`保存 ${item.name} 的副本`}
                  disabled={busy || archiveBusy}
                  onClick={() => { setCopyTarget(item); setError(""); setMessage(""); }}
                >保存副本</button>
              </div>
            </li>
          ))}
        </ul>
      ) : <div className="muted">暂无附件。</div>)}
      {copyTarget && (
        <form className="stack settings-field" onSubmit={(event) => { event.preventDefault(); void saveCopy(); }}>
          <strong className="settings-path">保存 {copyTarget.name} 的副本</strong>
          <PathField label="副本保存目录" kind="directory" value={copyDirectory} onChange={setCopyDirectory} disabled={busy || archiveBusy} />
          <div className="row-left">
            <button className="btn btn-primary" disabled={busy || archiveBusy || !copyDirectory.trim()}>保存到此目录</button>
            <button type="button" className="btn" disabled={busy} onClick={() => setCopyTarget(null)}>取消</button>
          </div>
        </form>
      )}
    </section>
  );
}
