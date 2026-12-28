import { useCallback, useEffect, useState } from "react";
import { assetAPI, type SkillVersion, type SkillVersions } from "../api/longTermAssets";
import type { Skill } from "../types/linyan";
import { boundedError } from "./PathField";
import { VersionText } from "./VersionText";

function versionDetails(version: SkillVersion) {
  const { skill } = version;
  return [
    `用途：${skill.description || "—"}`,
    `适用范围：${skill.scope}`,
    `触发词：${skill.triggers?.join("、") || "—"}`,
    `反触发词：${skill.anti_triggers?.join("、") || "—"}`,
    `能力：${skill.required_capabilities?.join("、") || "—"}`,
    `权限：${skill.required_grants?.join("、") || "—"}`,
    `离线：${skill.offline_capable ? "支持" : "需联网"}`,
    `脚本：${skill.scripts_disabled ? "已禁用" : "已启用"}`,
    "",
    skill.body || "",
  ].join("\n");
}

export function SkillVersionReview({ skill, onClose, onRefresh }: { skill: Skill; onClose: () => void; onRefresh: () => Promise<void> }) {
  const [history, setHistory] = useState<SkillVersions>();
  const [digest, setDigest] = useState("");
  const [confirmed, setConfirmed] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [message, setMessage] = useState("");

  const load = useCallback(async () => {
    setBusy(true);
    setError("");
    setConfirmed(false);
    try {
      const next = await assetAPI.skillVersions(skill.id);
      setHistory(next);
      setDigest(next.previous_digest || (next.versions ?? []).find((version) => version.digest !== next.current_digest)?.digest || next.current_digest);
    } catch (cause) {
      setHistory(undefined);
      setError(boundedError(cause, "无法读取技能版本。"));
    } finally {
      setBusy(false);
    }
  }, [skill.id]);

  useEffect(() => { void load(); }, [load]);

  const current = history?.versions?.find((version) => version.digest === history.current_digest);
  const target = history?.versions?.find((version) => version.digest === digest);
  const ancestorDigests = new Set<string>();
  let ancestor = current?.parent_digest;
  while (ancestor && !ancestorDigests.has(ancestor)) {
    ancestorDigests.add(ancestor);
    ancestor = history?.versions?.find((version) => version.digest === ancestor)?.parent_digest;
  }
  const rollback = !!target && (target.digest === history?.previous_digest || ancestorDigests.has(target.digest) || (current?.imported && !target.imported));
  const changeLabel = rollback ? "回滚到此版本" : "试用此版本";

  async function activate() {
    if (!history || !current || !target || target.digest === current.digest || !confirmed) return;
    setBusy(true);
    setError("");
    setMessage("");
    setConfirmed(false);
    try {
      await assetAPI.activateSkillVersion(skill.id, target.digest, current.digest);
      setHistory({ ...history, current_digest: target.digest, previous_digest: current.digest });
      setDigest(current.digest);
      setMessage(`已切换到 ${target.skill.version}（${target.digest.slice(0, 12)}）。`);
      await onRefresh();
    } catch (cause) {
      setError(boundedError(cause, "无法切换版本，请重新读取版本列表。"));
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="card stack" aria-label={`${skill.name}的技能版本`}>
      <div className="row">
        <h3>{skill.name} · 版本对照</h3>
        <button className="btn" type="button" onClick={onClose}>关闭版本对照</button>
      </div>
      {history?.versions?.length ? (
        <>
          <label className="stack settings-field muted">
            对照版本
            <select className="field-select" disabled={busy} value={digest} onChange={(event) => {
              setDigest(event.target.value);
              setConfirmed(false);
              setMessage("");
            }}>
              {history.versions.map((version) => (
                <option key={version.digest} value={version.digest}>
                  {version.skill.version} · {version.digest.slice(0, 12)}{version.digest === history.current_digest ? " · 当前版本" : ""}{version.imported ? " · 导入" : ""}
                </option>
              ))}
            </select>
          </label>
          {current && target && target.digest !== current.digest ? (
            <>
              <VersionText before={versionDetails(current)} after={versionDetails(target)} beforeLabel={`当前 · ${current.skill.version}`} afterLabel={`对照 · ${target.skill.version}`} />
              <label className="toggle">
                <input type="checkbox" checked={confirmed} disabled={busy} onChange={(event) => setConfirmed(event.target.checked)} />
                我已核对正文、适用范围和所需权限
              </label>
              <div><button className="btn btn-primary" type="button" disabled={busy || !confirmed} onClick={() => void activate()}>{changeLabel}</button></div>
            </>
          ) : <p className="muted">{history.versions.length === 1 ? "目前只有一个版本。" : "请选择另一版本查看差异。"}</p>}
        </>
      ) : !busy && !error && <p className="muted">暂无版本记录。</p>}
      {busy && <p role="status">正在处理技能版本…</p>}
      {message && <p role="status" className="alert">{message}</p>}
      {error && <div role="alert" className="alert danger">{error} <button className="btn" type="button" onClick={() => void load()}>重新读取版本</button></div>}
    </section>
  );
}
