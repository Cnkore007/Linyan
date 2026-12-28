import { useEffect, useState } from "react";
import { assetAPI, type ForgetImpact, type MemoryMatchReason } from "../api/longTermAssets";
import type { MemoryEdge, MemoryNode } from "../types/linyan";
import { boundedError } from "./PathField";

const relationshipLabels: Record<string, string> = {
  ground: "事实依据",
  distill: "经验提炼",
  supersedes: "替换",
  revokes: "撤回",
};

export function MemoryReview({ node, reason, matches, nodes, onClose, onForget }: {
  node: MemoryNode;
  reason?: MemoryMatchReason;
  matches: MemoryEdge[];
  nodes: MemoryNode[];
  onClose: () => void;
  onForget: (id: string) => Promise<void>;
}) {
  const [explanation, setExplanation] = useState<{ node: MemoryNode; edges: MemoryEdge[]; impact: ForgetImpact }>();
  const [error, setError] = useState("");
  const [forgetting, setForgetting] = useState(false);
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    let current = true;
    void assetAPI.explainMemory(node.id).then((details) => {
      if (current) setExplanation(details);
    }).catch((cause: unknown) => {
      if (current) setError(boundedError(cause, "无法读取命中依据与遗忘影响。"));
    });
    return () => { current = false; };
  }, [node.id, attempt]);

  const relatedEdges = reason === "relation" ? matches : explanation?.edges ?? [];
  const titleFor = (id: string) => nodes.find((entry) => entry.id === id)?.title || id;
  const impact = explanation?.impact;

  async function forget() {
    setForgetting(true);
    setError("");
    try {
      await onForget(node.id);
    } catch (cause) {
      setError(boundedError(cause, "无法遗忘这条记忆。"));
      setForgetting(false);
    }
  }

  return (
    <section className="card stack" aria-label="记忆依据与遗忘">
      <div className="row">
        <h3>{node.title || node.id}</h3>
        <button type="button" className="btn" disabled={forgetting} onClick={onClose}>关闭记忆详情</button>
      </div>
      {reason === "keyword" && <p>关键词与这条记忆匹配。</p>}
      {reason === "scope" && <p>这条记忆属于本次检索范围。</p>}
      {reason === "rule" && <p>这条已确认规则适用于本次检索范围。</p>}
      {reason === "relation" && <p>这条记忆由本次命中的有关记忆引出。</p>}
      <p className="muted">范围 {node.scope} · {node.confirmed ? "已确认" : "推断待审"}{explanation?.node.source && ` · 来源 ${explanation.node.source}`}</p>
      {relatedEdges.length > 0 && (
        <ul aria-label="引用关系">
          {relatedEdges.map((edge) => (
            <li key={edge.id}>{titleFor(edge.from)} → {titleFor(edge.to)}（{relationshipLabels[edge.type] ?? edge.type}）</li>
          ))}
        </ul>
      )}
      {impact && (
        <div className="stack">
          <p>遗忘会移除 {impact.memory_ids?.length ?? 0} 条记忆（含派生记忆）、{impact.edge_count ?? 0} 条关系、{impact.feedback_count ?? 0} 条反馈、{impact.eval_case_count ?? 0} 个评测样本和 {impact.waiting_count ?? 0} 项待处理事项。</p>
          {(impact.memory_ids ?? []).some((id) => id !== node.id) && (
            <details>
              <summary>受影响的派生记忆</summary>
              <ul>{impact.memory_ids?.filter((id) => id !== node.id).map((id) => <li key={id}>{titleFor(id)}</li>)}</ul>
            </details>
          )}
          <div><button type="button" className="btn btn-danger" disabled={forgetting} onClick={() => void forget()}>{forgetting ? "正在遗忘…" : "确认遗忘"}</button></div>
        </div>
      )}
      {!explanation && !error && <p className="muted" role="status">正在核对引用和遗忘影响…</p>}
      {error && (
        <div className="alert danger" role="alert">
          {error}{!explanation && <button type="button" className="btn" onClick={() => { setError(""); setAttempt(attempt + 1); }}>重新读取</button>}
        </div>
      )}
    </section>
  );
}
