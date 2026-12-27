import { useState } from "react";
import { api } from "../api/client";
import type { LearningStats, Skill, SkillSelection } from "../types/linyan";

interface SkillsViewProps {
  skills: Skill[];
  learning: LearningStats;
  onRefresh: () => Promise<void>;
}

export function SkillsView({ skills, learning, onRefresh }: SkillsViewProps) {
  const [query, setQuery] = useState("把本周改动整理成客户周报");
  const [selection, setSelection] = useState<SkillSelection | null>(null);

  const handleSimulate = async () => {
    const res = await api.selectSkill("project:qinghe", query);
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
            <h2>功法（SKILL.md 按步骤加载）</h2>
            <p className="muted">当前步骤先过滤范围与授权，只注入候选摘要；选中后才加载正文。脚本默认禁用。</p>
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
            placeholder="测试任务意图，观察按需加载节省的上下文体积"
          />
          <button type="button" className="btn btn-primary" onClick={handleSimulate}>
            模拟渐进选技
          </button>
        </div>

        {selection && (
          <div className="alert">
            选中：<strong>{selection.selected_name || "无须技能（none）"}</strong> · 全量注入 {selection.full_injection_bytes} B →
            摘要 {selection.meta_bytes} B + 正文 {selection.body_bytes} B（节省 <strong>{selection.saved_bytes} B</strong>）
          </div>
        )}
      </section>

      <section className="card">
        <table>
          <thead>
            <tr>
              <th>功法</th>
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
