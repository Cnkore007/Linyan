import { useState } from "react";
import { api } from "../api/client";
import type { LearningStats, Skill, SkillSelection } from "../types/linyan";

import { SkillVersionReview } from "./SkillVersionReview";

interface SkillsViewProps {
  skills: Skill[];
  learning: LearningStats;
  onRefresh: () => Promise<void>;
}

export function SkillsView({ skills, learning, onRefresh }: SkillsViewProps) {
  const [reviewID, setReviewID] = useState("");
  const reviewSkill = skills.find((skill) => skill.id === reviewID);
  const [query, setQuery] = useState("");
  const [selection, setSelection] = useState<SkillSelection | null>(null);

  const handleSelect = async () => {
    const res = await api.selectSkill("personal", query);
    setSelection(res);
  };

  const handleToggle = async (id: string, enabled: boolean) => {
    await api.toggleSkill(id, enabled);
    await onRefresh();
  };

  const handleResetLearning = async () => {
    await api.resetLearning();
    await onRefresh();
  };

  return (
    <div className="stack">
      <section className="card stack">
        <div className="row">
          <div>
            <h2>可用技能</h2>
            <p className="muted">每一步只显示已授权的技能摘要，选中后才读取全文。脚本默认关闭。</p>
          </div>
          <div className="row-left">
            <span className="chip">
              排序器：{learning.active_version}（样本 {learning.quality_samples}，已忽略基础设施异常 {learning.ignored_infra}）
            </span>
            <button type="button" className="btn" onClick={handleResetLearning}>
              清空学习记录
            </button>
          </div>
        </div>

        <div className="row-left">
          <input
            className="field-input"
            style={{ flex: 1, minWidth: 260 }}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="描述要完成的任务"
          />
          <button type="button" className="btn btn-primary" disabled={!query.trim()} onClick={handleSelect}>
            查找技能
          </button>
        </div>

        {selection && (
          <div className="alert">
            {selection.selected_name ? <>推荐技能 <strong>{selection.selected_name}</strong></> : "这项任务无需额外技能"}
          </div>
        )}
      </section>

      {reviewSkill && <SkillVersionReview key={reviewSkill.id} skill={reviewSkill} onClose={() => setReviewID("")} onRefresh={onRefresh} />}
      <section className="card">
        <table>
          <thead>
            <tr>
              <th>技能</th>
              <th>说明</th>
              <th>离线</th>
              <th>脚本边界</th>
              <th>启用</th>
            </tr>
          </thead>
          <tbody>
            {skills.map((sk) => (
              <tr key={sk.id}>
                <td>
                  <strong>{sk.name}</strong>
                  <div className="muted">
                    <code>{sk.id}</code> v{sk.version}
                  </div>
                </td>
                <td>{sk.description}</td>
                <td>{sk.offline_capable ? "支持" : "需联网"}</td>
                <td>{sk.scripts_disabled ? "已禁用（安全默认）" : "已审核"}</td>
                <td>
                  <button type="button" className="btn" aria-label={`查看${sk.name}的版本`} onClick={() => setReviewID(sk.id)}>查看版本</button>
                  <button type="button" className="btn" onClick={() => handleToggle(sk.id, !sk.enabled)}>
                    {sk.enabled ? "禁用" : "启用"}
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </section>
    </div>
  );
}
