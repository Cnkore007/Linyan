import { useState } from "react";
import { isAbsoluteLocalPath } from "../api/localSourcePreferences";
import type { LocalSourceSelection } from "../types/linyan";
import { PathField } from "./PathField";

interface LocalSourceSettingsProps {
  sources: LocalSourceSelection[];
  embedded?: boolean;
  onSave: (sources: LocalSourceSelection[]) => void;
}

export function LocalSourceSettings({ sources, onSave, embedded = false }: LocalSourceSettingsProps) {
  const [kind, setKind] = useState<LocalSourceSelection["kind"]>("git");
  const [path, setPath] = useState("");
  const [message, setMessage] = useState("");
  const [error, setError] = useState("");

  function save(next: LocalSourceSelection[], status: string): boolean {
    setMessage("");
    setError("");
    try {
      onSave(next);
      setMessage(status);
      return true;
    } catch {
      setError("无法保存本机来源设置。");
      return false;
    }
  }

  function add() {
    const nextPath = path.trim();
    setMessage("");
    if (!isAbsoluteLocalPath(nextPath)) {
      setError("请选择目录或填写绝对路径。");
      return;
    }
    if (sources.some((source) => source.kind === kind && source.path === nextPath)) {
      setError("已添加此来源。");
      return;
    }
    if (save([...sources, { kind, path: nextPath }], "已添加来源。")) setPath("");
  }

  return (
    <section className={embedded ? "stack local-source-form" : "card stack"}>
      <div>
        {!embedded && <h2>本机来源</h2>}
        <p className="muted">添加 Git 仓库或文件夹后，可在对话中按需选择。使用本机来源的任务只在本机处理。</p>
      </div>
      <form className="stack" onSubmit={(event) => { event.preventDefault(); add(); }}>
        <div className="grid-2">
          <label className="stack settings-field muted">
            来源类型
            <select className="field-select" value={kind} onChange={(event) => setKind(event.target.value as LocalSourceSelection["kind"])}>
              <option value="git">Git 仓库</option>
              <option value="folder">文件夹</option>
            </select>
          </label>
          <PathField label="来源目录" kind="directory" value={path} onChange={setPath} />
        </div>
        <div><button className="btn btn-primary" disabled={!path.trim()}>添加来源</button></div>
      </form>
      {!!sources.length && (
        <ul className="settings-list">
          {sources.map((source) => (
            <li className="row" key={`${source.kind}:${source.path}`}>
              <span className="settings-path"><strong>{source.kind === "git" ? "Git 仓库" : "文件夹"}</strong> <code>{source.path}</code></span>
              <button
                type="button"
                className="btn"
                aria-label={`移除来源 ${source.path}`}
                onClick={() => save(sources.filter((entry) => entry !== source), "已移除来源。")}
              >移除</button>
            </li>
          ))}
        </ul>
      )}
      {message && <div className="alert" role="status">{message}</div>}
      {error && <div className="alert danger" role="alert">{error}</div>}
    </section>
  );
}
