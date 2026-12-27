import { useEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import { api } from "../api/client";
import type { MCPServerSummary, MCPToolSummary } from "../types/linyan";

interface MCPSettingsProps {
  tools: MCPToolSummary[];
  onRefresh: () => Promise<void>;
}

export function MCPSettings({ tools, onRefresh }: MCPSettingsProps) {
  const [servers, setServers] = useState<MCPServerSummary[]>([]);
  const [serverID, setServerID] = useState("");
  const [endpoint, setEndpoint] = useState("");
  const [bearer, setBearer] = useState("");
  const [scope, setScope] = useState("personal");
  const [trusted, setTrusted] = useState(false);
  const [busy, setBusy] = useState(false);
  const [syncing, setSyncing] = useState(false);
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");
  const currentSync = useRef<AbortController | null>(null);

  useEffect(() => {
    const controller = new AbortController();
    void api.listMCPServers(controller.signal).then((list) => {
      if (!controller.signal.aborted) setServers(Array.isArray(list) ? list : []);
    }).catch((err: unknown) => {
      if (!controller.signal.aborted) setError((err as Error).message);
    });
    return () => {
      controller.abort();
      currentSync.current?.abort();
    };
  }, []);

  async function refresh() {
    const [list] = await Promise.all([api.listMCPServers(), onRefresh()]);
    setServers(Array.isArray(list) ? list : []);
  }

  async function sync(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!trusted || !serverID.trim() || !endpoint.trim() || !scope.trim()) return;
    const id = serverID.trim();
    const previous = new Map(tools.filter((tool) => tool.server_id === id).map((tool) => [tool.name, tool.definition_revision]));
    const controller = new AbortController();
    currentSync.current = controller;
    setBusy(true);
    setSyncing(true);
    setError("");
    setNotice("");
    try {
      const synced = await api.syncMCPServer({
        server_id: id, endpoint: endpoint.trim(), allowed_scopes: [scope.trim()], trusted,
        headers: bearer.trim() ? { Authorization: `Bearer ${bearer.trim()}` } : undefined,
      }, controller.signal);
      const changed = synced.tools.filter((tool) => previous.has(tool.name) && previous.get(tool.name) !== tool.definition_revision).length;
      const removed = [...previous.keys()].filter((name) => !synced.tools.some((tool) => tool.name === name)).length;
      setNotice(`已同步 ${synced.count} 个工具${changed ? ` · ${changed} 个定义已更新，使用前需重新确认` : ""}${removed ? ` · 已移除 ${removed} 个工具` : ""}`);
    } catch (err) {
      if (controller.signal.aborted) setNotice("已取消同步");
      else setError((err as Error).message);
    } finally {
      try {
        await refresh();
      } catch (err) {
        setError((err as Error).message);
      }
      currentSync.current = null;
      setTrusted(false);
      setBearer("");
      setSyncing(false);
      setBusy(false);
    }
  }

  async function revoke(id: string) {
    setBusy(true);
    setNotice("");
    setError("");
    try {
      await api.revokeMCPServer(id);
      await refresh();
      setNotice(`已撤销 ${id} 的信任`);
    } catch (err) {
      setError((err as Error).message);
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="card stack">
      <h3>MCP 工具目录</h3>
      <p className="muted">本地第三方程序的执行隔离当前不可用。你可以同步已信任服务的工具定义。</p>
      <form className="stack" onSubmit={(event) => void sync(event)}>
        <fieldset className="stack" disabled={busy} onChange={(event) => {
          if (event.target instanceof HTMLInputElement && event.target.type !== "checkbox") setTrusted(false);
        }}>
          <div className="row-left">
            <label>服务标识 <input className="field-input" value={serverID} onChange={(event) => setServerID(event.target.value)} required /></label>
            <label>服务地址 <input type="url" className="field-input" value={endpoint} onChange={(event) => setEndpoint(event.target.value)} placeholder="https://example.com/mcp" required /></label>
            <label>允许范围 <input className="field-input" value={scope} onChange={(event) => setScope(event.target.value)} required /></label>
          </div>
          <label>访问令牌（选填） <input type="password" className="field-input" autoComplete="off" value={bearer} onChange={(event) => setBearer(event.target.value)} /></label>
          <label className="row-left"><input type="checkbox" checked={trusted} onChange={(event) => setTrusted(event.target.checked)} /> 信任此服务</label>
          <div className="row-left">
            <button type="submit" className="btn" disabled={!trusted || !serverID.trim() || !endpoint.trim() || !scope.trim()}>同步工具定义</button>
          </div>
        </fieldset>
        {syncing && <button type="button" className="btn" onClick={() => currentSync.current?.abort()}>取消同步</button>}
      </form>
      {notice && <p role="status" className="muted">{notice}</p>}
      {error && <p role="alert" className="alert danger">{error}</p>}
      {servers.map((server) => (
        <div className="row" key={server.id}>
          <div>
            <strong>{server.name || server.id}</strong>
            <p className="muted">{server.allowed_scopes?.join("、") || "所有范围"}</p>
          </div>
          <button type="button" className="btn" disabled={busy} onClick={() => void revoke(server.id)} aria-label={`撤销 ${server.id} 的信任`}>撤销信任</button>
        </div>
      ))}
      {tools.length === 0 ? (
        <p className="muted">暂无工具定义。</p>
      ) : (
        <table>
          <thead>
            <tr><th>工具名</th><th>来源</th><th>说明</th><th>读写属性</th><th>所需授权</th></tr>
          </thead>
          <tbody>
            {tools.map((tool) => (
              <tr key={`${tool.server_id}:${tool.name}`}>
                <td><code title={tool.definition_digest}>{tool.name}</code></td>
                <td>{tool.server_id}</td>
                <td>{tool.description}</td>
                <td><span className={`chip ${tool.read_only ? "" : "warn"}`}>{tool.read_only ? "声明只读" : "可能有外部影响"}</span></td>
                <td>{tool.required_grants?.join("、") || "—"}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </section>
  );
}
