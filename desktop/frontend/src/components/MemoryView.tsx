import { useState } from "react";
import { api } from "../api/client";
import type { MemoryEdge, MemoryNode, MemoryTombstone, Project } from "../types/linyan";
import { VirtualList } from "./VirtualList";

const VIRTUALIZE_MEMORY_THRESHOLD = 50;

interface MemoryViewProps {
  projects?: Project[];
  nodes: MemoryNode[];
  edges: MemoryEdge[];
  tombstones: MemoryTombstone[];
  onRefresh: () => Promise<void>;
}

const KIND_LABEL: Record<string, string> = {
  semantic: "语义记忆",
  episodic: "情景记忆",
  procedural: "程序记忆",
};

export function MemoryView({ projects = [], nodes, edges, tombstones, onRefresh }: MemoryViewProps) {
  const [scope, setScope] = useState("personal");
  const [query, setQuery] = useState("");
  const [filtered, setFiltered] = useState<MemoryNode[] | null>(null);
  const [newTitle, setNewTitle] = useState("");
  const [newText, setNewText] = useState("");

  const handleSearch = async () => {
    if (!query.trim()) {
      setFiltered(null);
      return;
    }
    const res = await api.searchMemory(scope, query.trim());
    setFiltered(res.all_nodes ?? []);
  };

  const handleAdd = async () => {
    if (!newText.trim()) return;
    await api.addMemory({ scope, kind: "semantic", title: newTitle.trim() || "手动规则", text: newText.trim() });
    setNewTitle("");
    setNewText("");
    setFiltered(null);
    await onRefresh();
  };

  const handleForget = async (id: string) => {
    await api.forgetMemory(id);
    setFiltered((prev) => (prev ? prev.filter((n) => n.id !== id) : null));
    await onRefresh();
  };

  const shown = filtered ?? nodes;

  return (
    <div className="stack">
      <section className="card stack">
        <div className="row">
          <div>
            <h2>查找记忆</h2>
            <p className="muted">仅在你有权访问的范围内查找，并显示相关记忆。</p>
          </div>
          <span className="chip">
            节点 {nodes.length} · 关系 {edges.length} · 已遗忘 {tombstones.length}
          </span>
        </div>
        <div className="row-left">
          <select className="field-select" value={scope} onChange={(e) => setScope(e.target.value)}>
            <option value="personal">个人空间</option>
            {projects.map((project) => <option key={project.id} value={project.scope}>{project.title}</option>)}
          </select>
          <input
            className="field-input"
            style={{ flex: 1, minWidth: 220 }}
            placeholder="输入关键词"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
          <button type="button" className="btn btn-primary" onClick={handleSearch}>
            范围检索
          </button>
          {filtered !== null && (
            <button type="button" className="btn" onClick={() => setFiltered(null)}>
              显示全部
            </button>
          )}
        </div>
      </section>

      <section className="card stack">
        <h3>添加已确认的记忆</h3>
        <div className="row-left">
          <input
            className="field-input"
            placeholder="标题（可选）"
            value={newTitle}
            onChange={(e) => setNewTitle(e.target.value)}
          />
          <input
            className="field-input"
            style={{ flex: 1, minWidth: 260 }}
            placeholder="输入想让灵衍记住的内容"
            value={newText}
            onChange={(e) => setNewText(e.target.value)}
          />
          <button type="button" className="btn btn-primary" onClick={handleAdd} disabled={!newText.trim()}>
            写入 {scope}
          </button>
        </div>
      </section>

      <section className="card">
        <div className="row" style={{ marginBottom: 10 }}>
          <h3>{filtered !== null ? `检索结果（仅 ${scope} 及个人范围）` : "全部记忆"}</h3>
          {shown.length > VIRTUALIZE_MEMORY_THRESHOLD && (
            <span className="chip">已启用虚拟窗口（共 {shown.length} 条）</span>
          )}
        </div>
        {shown.length === 0 ? (
          <div className="empty-state">{filtered ? "没有匹配的记忆。" : "还没有记忆。你可以在上方添加已确认的内容。"}</div>
        ) : shown.length > VIRTUALIZE_MEMORY_THRESHOLD ? (
          <div>
            <div className="memory-virtual-header" aria-hidden="true">
              <span>层级</span>
              <span>范围</span>
              <span>内容</span>
              <span>状态</span>
              <span>操作</span>
            </div>
            <VirtualList
              items={shown}
              itemHeight={74}
              height={460}
              overscan={5}
              ariaLabel="记忆节点列表"
              getItemKey={(n) => n.id}
              renderItem={(n) => (
                <div className="memory-virtual-row">
                  <div>
                    <span className="chip">{KIND_LABEL[n.kind] ?? n.kind}</span>
                  </div>
                  <div>
                    <code>{n.scope}</code>
                  </div>
                  <div className="memory-virtual-text" title={n.text}>
                    <strong>{n.title || n.id}</strong>
                    <div className="muted">{n.text}</div>
                  </div>
                  <div>{n.confirmed ? "已确认" : "推断待审"}</div>
                  <div>
                    <button type="button" className="btn btn-danger" onClick={() => handleForget(n.id)}>
                      忘掉这条
                    </button>
                  </div>
                </div>
              )}
            />
          </div>
        ) : (
          <table>
            <thead>
              <tr>
                <th>层级</th>
                <th>范围</th>
                <th>内容</th>
                <th>状态</th>
                <th>操作</th>
              </tr>
            </thead>
            <tbody>
              {shown.map((n) => (
                <tr key={n.id}>
                  <td>
                    <span className="chip">{KIND_LABEL[n.kind] ?? n.kind}</span>
                  </td>
                  <td>
                    <code>{n.scope}</code>
                  </td>
                  <td>
                    <strong>{n.title || n.id}</strong>
                    <div className="muted">{n.text}</div>
                  </td>
                  <td>{n.confirmed ? "已确认" : "推断待审"}</td>
                  <td>
                    <button type="button" className="btn btn-danger" onClick={() => handleForget(n.id)}>
                      忘掉这条
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </section>
    </div>
  );
}
