import { useEffect, useRef, useState } from "react";
import {
  evolutionAPI, type EvolutionCandidate, type EvolutionModel, type EvolutionSelection,
  type GeneratedProposals, type ProposalEvidence, type ProposalPreview,
} from "../api/evolution";
import { boundedError } from "./PathField";

const evidenceLabels: Record<keyof ProposalEvidence, string> = {
  development_cases: "开发样本",
  verification_cases: "有核验记录的开发样本",
  rework_cases: "已返工样本",
  correction_cases: "有确认纠偏的开发样本",
  risk_first_correction_cases: "确认风险前置的开发样本",
  change_rows: "变更条目",
  pending_rows: "待处理条目",
  conflict_rows: "冲突条目",
  checked_jobs: "已核验的检查项",
  release_receipts: "发布回执",
};

const operations: Record<EvolutionCandidate["operation"], string> = {
  keep_baseline: "保留原版",
  review_risks: "加入风险复核步骤",
  review_evidence: "加入证据复核步骤",
  risk_first: "优先展示风险",
  prefer_local_writer: "优先使用本机撰稿路径",
  reuse_adopted_layout: "复用同范围已采纳的周报结构",
};

const categories: Record<EvolutionCandidate["type"], string> = {
  no_change: "保持现状",
  workflow_template: "任务流程",
  skill_revision: "功法修订",
  route_preference: "路由偏好",
  scoped_memory: "范围内记忆",
};

export function CandidateEffects({ candidates }: { candidates: EvolutionCandidate[] }) {
  return <ul>{candidates.map((candidate) => (
    <li key={candidate.kind}>{candidate.kind === "general" ? "通用" : "领域"} · {categories[candidate.type]} · {operations[candidate.operation]}</li>
  ))}</ul>;
}

const blockedReasons: Record<string, string> = {
  no_consistent_confirmed_development_layout: "开发样本没有一致且已确认的周报结构",
  needs_exact_paired_writer_contrast: "缺少同输入的撰稿路径配对结果",
  unsupported_operation: "当前复盘无法执行此修订",
  conflicting_layout_candidates: "候选修订要求不同的首节",
};

export function VariantEffects({ category, actions, blocked }: { category?: EvolutionCandidate["type"]; actions?: EvolutionCandidate["operation"][]; blocked?: string }) {
  const labels = [category && categories[category], ...(actions ?? []).map((action) => operations[action])].filter(Boolean);
  return <>
    {labels.length > 0 && <p className="muted">{labels.join(" · ")}</p>}
    {blocked && <p className="alert warn">{blockedReasons[blocked] ?? "此候选未达到试用条件。"}</p>}
  </>;
}

interface ProposalProps {
  selection: EvolutionSelection;
  disabled: boolean;
  onReplay: (token: string) => void;
}

function ProposalReview({ selection, disabled, onReplay, modelID }: ProposalProps & { modelID: string }) {
  const [preview, setPreview] = useState<ProposalPreview>();
  const [generated, setGenerated] = useState<GeneratedProposals>();
  const [confirmed, setConfirmed] = useState(false);
  const [confirmedReplay, setConfirmedReplay] = useState(false);
  const [expiredToken, setExpiredToken] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const request = useRef<AbortController | null>(null);
  const token = generated?.proposal_token ?? preview?.preview_token;
  const expiry = generated?.expires_at ?? preview?.expires_at;
  const expired = !!expiry && (expiredToken === token || !(Date.parse(expiry) > Date.now()));

  useEffect(() => () => request.current?.abort(), []);
  useEffect(() => {
    if (!expiry || !token) return;
    const timer = window.setTimeout(() => setExpiredToken(token), Math.max(0, Date.parse(expiry) - Date.now()));
    return () => window.clearTimeout(timer);
  }, [expiry, token]);

  async function send(action: (signal: AbortSignal) => Promise<void>, fallback: string) {
    if (disabled || request.current) return;
    const controller = new AbortController();
    request.current = controller;
    setBusy(true);
    setError("");
    try {
      await action(controller.signal);
    } catch (cause) {
      if (!controller.signal.aborted) setError(boundedError(cause, fallback));
    } finally {
      if (!controller.signal.aborted) {
        request.current = null;
        setBusy(false);
      }
    }
  }

  function loadPreview() {
    setPreview(undefined);
    setGenerated(undefined);
    setConfirmed(false);
    setConfirmedReplay(false);
    void send(async (signal) => {
      const result = await evolutionAPI.previewProposal(selection, modelID, signal);
      if (result.model_id !== modelID) throw new Error("预览的模型与当前选择不符。");
      if (!signal.aborted) setPreview(result);
    }, "无法预览本次模型输入。");
  }

  function generate() {
    if (!preview || !confirmed || !(Date.parse(preview.expires_at) > Date.now())) return;
    const previewToken = preview.preview_token;
    setPreview(undefined);
    setConfirmed(false);
    void send(async (signal) => {
      const result = await evolutionAPI.generateProposals(previewToken, signal);
      if (!signal.aborted) setGenerated(result);
    }, "无法生成候选修订，请重新预览后再试。");
  }

  function replay() {
    if (!generated || !confirmedReplay || !(Date.parse(generated.expires_at) > Date.now())) return;
    setGenerated(undefined);
    setConfirmedReplay(false);
    onReplay(generated.proposal_token);
  }

  return (
    <div className="stack">
      <div><button type="button" className="btn" disabled={disabled || busy} onClick={loadPreview}>预览模型输入</button></div>
      {preview && <>
        <p className="muted">所选本机模型将收到以下开发样本汇总计数。留出样本只参与后续隔离复盘。</p>
        <dl>{(Object.keys(evidenceLabels) as Array<keyof ProposalEvidence>).map((field) => (
          preview.evidence[field] !== undefined && <div key={field}><dt>{evidenceLabels[field]}</dt><dd>{preview.evidence[field]}</dd></div>
        ))}</dl>
        <label className="toggle"><input type="checkbox" disabled={disabled || busy || expired} checked={confirmed} onChange={(event) => setConfirmed(event.target.checked)} />同意把这次预览中的汇总计数交给所选本机模型</label>
        <div><button type="button" className="btn" disabled={disabled || busy || expired || !confirmed} onClick={generate}>生成候选修订</button></div>
      </>}
      {generated && <>
        <CandidateEffects candidates={generated.candidates} />
        <label className="toggle"><input type="checkbox" disabled={disabled || expired} checked={confirmedReplay} onChange={(event) => setConfirmedReplay(event.target.checked)} />同意用所选开发与留出样本隔离复盘这批候选</label>
        <div><button type="button" className="btn btn-primary" disabled={disabled || expired || !confirmedReplay} onClick={replay}>复盘模型候选</button></div>
      </>}
      {busy && <p className="muted" role="status">正在处理模型候选…</p>}
      {expired && <p className="alert warn" role="status">本次确认已过期，请重新预览。</p>}
      {error && <p className="alert danger" role="alert">{error}</p>}
    </div>
  );
}

function ProposalModels(props: ProposalProps) {
  const [models, setModels] = useState<EvolutionModel[]>();
  const [modelID, setModelID] = useState("");
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    void evolutionAPI.proposalModels(controller.signal).then((result) => {
      if (!controller.signal.aborted) setModels(result.models ?? []);
    }).catch((cause: unknown) => {
      if (!controller.signal.aborted) setError(boundedError(cause, "无法读取本机模型。"));
    });
    return () => controller.abort();
  }, [attempt]);
  return (
    <div className="stack">
      {error && <div className="alert warn" role="alert">{error} <button type="button" className="btn" onClick={() => { setError(""); setAttempt(attempt + 1); }}>重试</button></div>}
      {!models && !error && <p className="muted" role="status">正在读取本机模型…</p>}
      {models?.length === 0 && <p className="muted">暂无可用的本机提案模型。可运行内置方案复盘。</p>}
      {!!models?.length && <label className="stack settings-field">提案模型
        <select className="field-select" value={modelID} disabled={props.disabled} onChange={(event) => setModelID(event.target.value)}>
          <option value="">选择本机模型</option>
          {models.map((model) => <option key={model.id} value={model.id}>{model.label}</option>)}
        </select>
      </label>}
      {modelID && <ProposalReview key={modelID} {...props} modelID={modelID} />}
    </div>
  );
}

export function EvolutionProposals({ eligible, ...props }: ProposalProps & { eligible: boolean }) {
  const [open, setOpen] = useState(false);
  return (
    <details onToggle={(event) => setOpen(event.currentTarget.open)}>
      <summary>用本机模型提出修订</summary>
      {open && (eligible ? <ProposalModels {...props} /> : <p className="muted">请先选择同一客户组的开发与留出样本。</p>)}
    </details>
  );
}
