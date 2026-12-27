import { useState } from "react";
import { api } from "../api/client";
import type { Artifact, DraftEditPreview, DraftEditRequest, Task } from "../types/linyan";
import { DraftComparison } from "./DraftResult";
import { boundedError } from "./PathField";

interface Props {
  task: Task;
  artifacts: Artifact[];
  onRefresh: () => Promise<void>;
}

export function BatchDraftEditor({ task, artifacts, onRefresh }: Props) {
  const [query, setQuery] = useState("");
  const [replacement, setReplacement] = useState("");
  const [selected, setSelected] = useState<string[]>([]);
  const [pending, setPending] = useState<{ request: DraftEditRequest; preview: DraftEditPreview }>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [message, setMessage] = useState("");
  const targets = artifacts.filter((artifact) => !artifact.accepted);
  const edits = query ? targets.flatMap((artifact) => {
    if (!selected.includes(artifact.id)) return [];
    const content = artifact.content.split(query).join(replacement);
    return content === artifact.content ? [] : [{ artifact_id: artifact.id, expected_version: artifact.version, content }];
  }) : [];
  const request = { task_revision: task.revision, edits };
  const currentPreview = pending && JSON.stringify(pending.request) === JSON.stringify(request) ? pending : undefined;

  function resetPreview() {
    setPending(undefined);
    setMessage("");
    setError("");
  }

  async function run(confirm: boolean) {
    resetPreview();
    setBusy(true);
    try {
      if (confirm && currentPreview) {
        const result = await api.applyDraftEdits(task.id, { ...currentPreview.request, preview_token: currentPreview.preview.preview_token });
        setSelected([]);
        setMessage(`已保存 ${result.artifacts.length} 份草稿的替换。`);
        await onRefresh();
      } else {
        const preview = await api.previewDraftEdits(task.id, request);
        setPending({ request, preview });
      }
    } catch (cause) {
      setError(boundedError(cause, "无法处理批量替换。"));
    } finally {
      setBusy(false);
    }
  }

  if (task.status === "cancelled" || !targets.length) return null;
  return (
    <details className="advanced">
      <summary>批量替换</summary>
      <fieldset className="stack batch-editor" disabled={busy}>
        <div className="grid-2">
          <label className="stack">查找原文<input className="field-input" value={query} onChange={(event) => { setQuery(event.target.value); resetPreview(); }} /></label>
          <label className="stack">替换为<input className="field-input" value={replacement} onChange={(event) => { setReplacement(event.target.value); resetPreview(); }} /></label>
        </div>
        {targets.map((artifact) => (
          <label className="toggle" key={artifact.id}>
            <input type="checkbox" checked={selected.includes(artifact.id)} onChange={(event) => {
              setSelected(event.target.checked ? [...selected, artifact.id] : selected.filter((id) => id !== artifact.id));
              resetPreview();
            }} />
            {artifact.title} · v{artifact.version}
          </label>
        ))}
        {query && !!selected.length && !edits.length && <p className="muted">所选草稿没有匹配的改动。</p>}
        {currentPreview && (
          <div className="stack" aria-label="批量替换预览">
            {currentPreview.preview.changes.map((change) => (
              <section className="card stack" key={change.artifact_id}>
                <h4>{change.title} · v{change.expected_version}</h4>
                <DraftComparison before={change.before} after={change.after} />
              </section>
            ))}
          </div>
        )}
        <div className="row-left">
          {currentPreview ? (
            <>
              <button type="button" className="btn btn-primary" onClick={() => void run(true)}>确认覆盖所选草稿</button>
              <button type="button" className="btn" onClick={resetPreview}>取消本批</button>
            </>
          ) : (
            <button type="button" className="btn" disabled={!edits.length} onClick={() => void run(false)}>预览替换</button>
          )}
        </div>
      </fieldset>
      {message && <p className="alert" role="status">{message}</p>}
      {error && <p className="alert danger" role="alert">{error}</p>}
    </details>
  );
}
