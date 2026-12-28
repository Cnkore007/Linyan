import { useState } from "react";
import { comparisonAPI, type ComparisonSample, type LocalModel, type ModelComparison, type ModelSampleResult, type SampleRef } from "../api/modelComparison";
import type { ModelSettings } from "../types/linyan";
import { LargeTextPreview } from "./LargeTextPreview";
import { boundedError } from "./PathField";

const checks = [
  ["rules", "规则加载"],
  ["evidence", "证据关联"],
  ["plan", "计划核验"],
  ["negative_instructions", "否定指令"],
] as const;

function sampleKey(sample: SampleRef) {
  return `${sample.task_id}:${sample.artifact_id}:${sample.version}`;
}

function CheckResult({ result }: { result: ModelSampleResult }) {
  return (
    <div>
      <strong>{result.passed ? "通过" : "未通过"}</strong>
      <ul>{checks.map(([field, label]) => <li key={field}>{label} · {result.checks?.[field] ? "通过" : "未通过"}</li>)}</ul>
      {!!result.findings?.length && <p className="muted">核验记录 {result.findings.join("、")}</p>}
      {(!!result.plan?.length || result.draft) && <details>
        <summary>查看计划与草稿</summary>
        {!!result.plan?.length && <ol>{result.plan.map((step, index) => <li key={index}>{step}</li>)}</ol>}
        {result.draft && <LargeTextPreview text={result.draft} ariaLabel="模型对照草稿" />}
      </details>}
    </div>
  );
}

export function ModelComparisonView({ settings, candidate, busy, onBusy, onChanged }: {
  settings: ModelSettings;
  candidate: LocalModel | null;
  busy: boolean;
  onBusy: (busy: boolean) => void;
  onChanged: (settings: ModelSettings) => void;
}) {
  const [samples, setSamples] = useState<ComparisonSample[]>();
  const [sampleIDs, setSampleIDs] = useState<string[]>([]);
  const [comparison, setComparison] = useState<ModelComparison>();
  const [approvedInput, setApprovedInput] = useState("");
  const [comparedInput, setComparedInput] = useState("");
  const [message, setMessage] = useState("");
  const [error, setError] = useState("");
  const selectedTasks = new Set(samples?.filter((sample) => sampleIDs.includes(sampleKey(sample))).map((sample) => sample.task_id));
  const selectedSample = samples?.find((sample) => sampleKey(sample) === sampleIDs[0]);
  const switchID = settings.rollback?.switch_id;
  const input = JSON.stringify({ candidate, sampleIDs, current: settings.local });
  const currentResult = comparedInput === input ? comparison : undefined;

  async function run(action: () => Promise<void>, fallback: string) {
    setError("");
    setMessage("");
    onBusy(true);
    try {
      await action();
    } catch (cause) {
      setError(boundedError(cause, fallback));
    } finally {
      onBusy(false);
    }
  }

  function loadSamples() {
    void run(async () => {
      const next = await comparisonAPI.samples();
      setSamples(next.samples ?? []);
      setSampleIDs([]);
      setComparison(undefined);
      setApprovedInput("");
    }, "无法读取可用于对照的历史样本。");
  }

  function compare() {
    if (!candidate || !sampleIDs.length || approvedInput !== input) return;
    setComparison(undefined);
    void run(async () => {
      const selected = (samples ?? []).filter((sample) => sampleIDs.includes(sampleKey(sample)));
      setComparison(await comparisonAPI.compare(candidate, selected.map(({ task_id, artifact_id, version }) => ({ task_id, artifact_id, version }))));
      setComparedInput(input);
    }, "模型对照未完成，请核对本机模型和样本。");
  }

  function activate() {
    if (!currentResult?.eligible) return;
    void run(async () => {
      onChanged(await comparisonAPI.activate(currentResult.comparison_id));
      setComparison(undefined);
      setApprovedInput("");
      setMessage("已切换模型。新模型使用独立质量记录，相关任务需重新确认授权。");
    }, "无法切换模型。请重新运行对照并核对结果。");
  }

  function rollback(switchID: string) {
    void run(async () => {
      onChanged(await comparisonAPI.rollback(switchID));
      setComparison(undefined);
      setApprovedInput("");
      setMessage("已切回上一模型。相关任务需重新确认授权。");
    }, "无法切回上一模型。请重新读取模型设置。");
  }

  return (
    <div className="stack" aria-label="模型对照与回滚">
      <h3>模型对照与回滚</h3>
      {switchID && <div><button type="button" className="btn" disabled={busy} onClick={() => rollback(switchID)}>切回上一模型</button></div>}
      {candidate && <>
        <p className="muted">对照将在本机读取你选定的同一项目历史样本，分别运行 {settings.local.model} 和 {candidate.model}。</p>
        <div><button type="button" className="btn" disabled={busy} onClick={loadSamples}>{samples ? "刷新历史样本" : "选择历史样本"}</button></div>
        {samples && (samples.length ? (
          <fieldset className="stack">
            <legend>历史交付样本</legend>
            {samples.map((sample) => {
              const key = sampleKey(sample);
              const selected = sampleIDs.includes(key);
              const anotherScope = selectedSample && (selectedSample.scope !== sample.scope || selectedSample.group !== sample.group);
              return (
                <label className="toggle" key={key}>
                  <input type="checkbox" checked={selected} disabled={busy || !!anotherScope || (!selected && (sampleIDs.length >= 5 || selectedTasks.has(sample.task_id)))} onChange={(event) => {
                    setSampleIDs(event.target.checked ? [...sampleIDs, key] : sampleIDs.filter((id) => id !== key));
                    setApprovedInput("");
                    setComparison(undefined);
                  }} />
                  {sample.title} · {sample.scope} · 交付版本 {sample.version}
                </label>
              );
            })}
          </fieldset>
        ) : <p className="muted">暂无可对照的已采纳或已核验周报。</p>)}
        {!!sampleIDs.length && <>
          <label className="toggle">
            <input type="checkbox" disabled={busy} checked={approvedInput === input} onChange={(event) => setApprovedInput(event.target.checked ? input : "")} />
            允许将选定样本在两个本机模型中隔离对照
          </label>
          <div><button type="button" className="btn" disabled={busy || approvedInput !== input} onClick={compare}>运行模型对照</button></div>
        </>}
        {currentResult && <>
          <p className="alert" role="status">{currentResult.eligible ? "候选模型通过切换条件。" : "对照发现未通过的条件，保留当前模型。"}</p>
          <table>
            <thead><tr><th>样本</th><th>当前模型 · {settings.local.model}</th><th>候选模型 · {candidate.model}</th></tr></thead>
            <tbody>{currentResult.samples.map(({ sample, old, candidate: result }) => (
              <tr key={sampleKey(sample)}>
                <td>{samples?.find((entry) => sampleKey(entry) === sampleKey(sample))?.title ?? sample.artifact_id}</td>
                <td><CheckResult result={old} /></td>
                <td><CheckResult result={result} /></td>
              </tr>
            ))}</tbody>
          </table>
          {currentResult.eligible && <div><button type="button" className="btn btn-primary" disabled={busy || approvedInput !== input} onClick={activate}>确认切换到 {candidate.model}</button></div>}
        </>}
      </>}
      {!!settings.quality?.length && (
        <details>
          <summary>历史模型对照结果</summary>
          <ul>{settings.quality.map(({ model, trials, passed }) => (
            <li key={`${model.runtime}:${model.endpoint}:${model.model}`}>{model.model}（{model.runtime}）· {passed}/{trials} 次核验通过</li>
          ))}</ul>
        </details>
      )}
      {message && <p className="alert" role="status">{message}</p>}
      {error && <p className="alert danger" role="alert">{error}</p>}
    </div>
  );
}
