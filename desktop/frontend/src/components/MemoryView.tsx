import { useEffect, useRef, useState } from "react";
import { api } from "../api/client";
import type { MemoryEdge, MemoryNode, MemoryTombstone, Project } from "../types/linyan";
import { MemoryReview } from "./MemoryReview";
import type { LiveScreenDraft } from "./DesktopLiveScreen";
import { boundedError } from "./PathField";
import { VirtualList } from "./VirtualList";

const VIRTUALIZE_MEMORY_THRESHOLD = 50;

interface MemoryViewProps {
  projects?: Project[];
  liveScreenDraft?: LiveScreenDraft;
  onLiveScreenDraftFilled?: () => void;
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

export function MemoryView({ projects = [], liveScreenDraft, onLiveScreenDraftFilled, nodes, edges, tombstones, onRefresh }: MemoryViewProps) {
  const [scope, setScope] = useState("personal");
  const [query, setQuery] = useState("");
  const [search, setSearch] = useState<Awaited<ReturnType<typeof api.searchMemory>> | null>(null);
  const searchRequest = useRef<AbortController | null>(null);
  const [reviewID, setReviewID] = useState("");
  const [notice, setNotice] = useState("");
  const [searchError, setSearchError] = useState("");
  const [newTitle, setNewTitle] = useState("");
  const [newText, setNewText] = useState("");
  const newTextInput = useRef<HTMLTextAreaElement>(null);
  const filledLiveScreenDraft = useRef("");
  useEffect(() => {
    if (!liveScreenDraft || filledLiveScreenDraft.current === liveScreenDraft.id) return;
    filledLiveScreenDraft.current = liveScreenDraft.id;
    setNewText((current) => current.trim() ? `${current.trimEnd()}\n${liveScreenDraft.text}` : liveScreenDraft.text);
    newTextInput.current?.focus();
    onLiveScreenDraftFilled?.();
  }, [liveScreenDraft, onLiveScreenDraftFilled]);

  function clearSearch() {
    searchRequest.current?.abort();
    setSearchError("");
    setSearch(null);
    setReviewID("");
  }

  const handleSearch = async () => {
    clearSearch();
    if (!query.trim()) return;
    const request = new AbortController();
    searchRequest.current = request;
    try {
      const result = await api.searchMemory(scope, query.trim(), request.signal);
      if (!request.signal.aborted) setSearch(result);
    } catch (cause) {
      if (!request.signal.aborted) setSearchError(boundedError(cause, "无法检索记忆。"));
    }
  };

  const handleAdd = async () => {
    if (!newText.trim()) return;
    await api.addMemory({ scope, kind: "semantic", title: newTitle.trim() || "手动规则", text: newText.trim() });
    setNewTitle("");
    setNewText("");
    clearSearch();
    await onRefresh();
  };

  const handleForget = async (id: string) => {
    const { impact } = await api.forgetMemory(id);
    clearSearch();
    setNotice(`已遗忘 ${impact?.memory_ids?.length ?? 1} 条记忆（含派生记忆），移除 ${impact?.feedback_count ?? 0} 条反馈与 ${impact?.eval_case_count ?? 0} 个评测样本。`);
    try {
      await onRefresh();
    } catch {
      setNotice((message) => `${message} 请重新打开记忆页刷新列表。`);
    }
  };

  const shown = search ? search.all_nodes ?? [] : nodes;
  const reviewNode = shown.find((node) => node.id === reviewID);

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
          <select className="field-select" value={scope} onChange={(e) => { clearSearch(); setScope(e.target.value); }}>
            <option value="personal">个人空间</option>
            {projects.map((project) => <option key={project.id} value={project.scope}>{project.title}</option>)}
          </select>
          <input
            className="field-input"
            style={{ flex: 1, minWidth: 220 }}
            placeholder="输入关键词"
            value={query}
            onChange={(e) => { clearSearch(); setQuery(e.target.value); }}
          />
          <button type="button" className="btn btn-primary" onClick={handleSearch}>
            范围检索
          </button>
          {search !== null && (
            <button type="button" className="btn" onClick={clearSearch}>
              显示全部
            </button>
          )}
        </div>
        {searchError && <p className="alert danger" role="alert">{searchError}</p>}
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
          <textarea
            className="field-input"
            style={{ flex: 1, minWidth: 260 }}
            rows={2}
            ref={newTextInput}
            placeholder="输入想让灵衍记住的内容"
            value={newText}
            onChange={(e) => setNewText(e.target.value)}
          />
          <button type="button" className="btn btn-primary" onClick={handleAdd} disabled={!newText.trim()}>
            写入 {scope}
          </button>
        </div>
      </section>

      {notice && <p className="alert" role="status">{notice}</p>}
      {reviewNode && <MemoryReview key={reviewNode.id} node={reviewNode} reason={search?.reasons?.[reviewNode.id]}
        matches={(search?.edges ?? []).filter((edge) => edge.from === reviewNode.id || edge.to === reviewNode.id)}
        nodes={nodes} onClose={() => setReviewID("")} onForget={handleForget} />}
      <section className="card">
        <div className="row" style={{ marginBottom: 10 }}>
          <h3>{search !== null ? `检索结果（仅 ${scope} 及个人范围）` : "全部记忆"}</h3>
          {shown.length > VIRTUALIZE_MEMORY_THRESHOLD && (
            <span className="chip">已启用虚拟窗口（共 {shown.length} 条）</span>
          )}
        </div>
        {shown.length === 0 ? (
          <div className="empty-state">{search ? "没有匹配的记忆。" : "还没有记忆。你可以在上方添加已确认的内容。"}</div>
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
                    <button type="button" className="btn" aria-label={`查看${n.title || n.id}的依据与遗忘范围`} onClick={() => setReviewID(n.id)}>
                      依据与遗忘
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
                    <button type="button" className="btn" aria-label={`查看${n.title || n.id}的依据与遗忘范围`} onClick={() => setReviewID(n.id)}>
                      依据与遗忘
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
