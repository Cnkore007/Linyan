import { useState } from "react";
import { api } from "../api/client";
import type { MemoryEdge, MemoryNode, MemoryTombstone } from "../types/linyan";
import { VirtualList } from "./VirtualList";

const VIRTUALIZE_MEMORY_THRESHOLD = 50;

interface MemoryViewProps {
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

export function MemoryView({ nodes, edges, tombstones, onRefresh }: MemoryViewProps) {
  const [scope, setScope] = useState("project:qinghe");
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
            <h2>记忆（FluxMem 三层图谱）</h2>
            <p className="muted">先按权限与范围硬过滤，再执行中文 FTS5 检索与 GroundEdge / DistillEdge 关联展开。</p>
          </div>
          <span className="chip">
            节点 {nodes.length} · 关系 {edges.length} · 已遗忘墓碑 {tombstones.length}
          </span>
        </div>
        <div className="row-left">
          <select className="field-select" value={scope} onChange={(e) => setScope(e.target.value)}>
            <option value="project:qinghe">project:qinghe</option>
            <option value="project:xinglan">project:xinglan</option>
            <option value="personal">personal</option>
          </select>
          <input
            className="field-input"
            style={{ flex: 1, minWidth: 220 }}
            placeholder="输入中文或英文关键词测试范围隔离检索（如：风险 周报）"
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
        <h3>新增已确认事实 / 口径</h3>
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
            placeholder="例如：该客户周报只使用中文日期格式"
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
          <h3>{filtered !== null ? `检索结果（仅 ${scope} 及个人范围）` : "全部记忆节点"}</h3>
          {shown.length > VIRTUALIZE_MEMORY_THRESHOLD && (
            <span className="chip">已启用虚拟窗口（共 {shown.length} 条）</span>
          )}
        </div>
        {shown.length === 0 ? (
          <div className="empty-state">无匹配记录（已排除越界范围与已遗忘节点）。</div>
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
