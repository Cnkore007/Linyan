import type { LegacySkillConflict } from "../api/longTermAssets";
import { VersionText } from "./VersionText";

export function LegacySkillConflicts({ conflicts }: { conflicts: LegacySkillConflict[] }) {
  if (!conflicts.length) return null;
  return (
    <div className="stack">
      <h4>同名技能版本</h4>
      <p className="muted">将保留本机版本和导入分支。恢复完成后，可在技能页复核并启用导入版本。</p>
      {conflicts.map(({ skill_id: skillID, current, incoming }) => (
        <details key={`${skillID}:${incoming.digest}`}>
          <summary>{incoming.skill.name || skillID} · 本机 {current.skill.version} / 导入 {incoming.skill.version}</summary>
          <p className="muted">本机摘要 <code>{current.digest}</code> · 导入摘要 <code>{incoming.digest}</code></p>
          <p className="muted">导入范围 {incoming.skill.scope} · 所需权限 {incoming.skill.required_grants?.join("、") || "无额外权限"}</p>
          <VersionText before={current.skill.body ?? ""} after={incoming.skill.body ?? ""} beforeLabel="本机版本" afterLabel="导入版本" />
        </details>
      ))}
    </div>
  );
}
