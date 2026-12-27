import { useState } from "react";
import { formatCents, taskStatusLabel } from "../api/client";
import type { LocalSourceSelection, Overview, Task } from "../types/linyan";
import { boundedError } from "./PathField";

interface HomeViewProps {
  overview: Overview;
  localSources?: LocalSourceSelection[];
  externalCostCents?: number;
  externalService?: string;
  externalSettingsRevision?: string;
  onCreateTask: (
    goal: string,
    scope: string,
    localOnly: boolean,
    localSources?: LocalSourceSelection[],
    externalBudgetCents?: number,
  ) => Promise<void>;
  onOpenTask: (taskId: string) => void;
  onPauseTask: (taskId: string) => Promise<void>;
  onCancelTask: (taskId: string) => Promise<void>;
  onResolveWaiting: (id: string, resolution: string, promote: boolean) => Promise<void>;
  onSeedDemo: () => Promise<void>;
}

const STARTERS = [
  {
    label: "客户周报（不发）",
    goal: "把本周的改动整理成客户周报，跟上周一样，不要出现内部代号，先别发。",
    scope: "project:qinghe",
  },
  {
    label: "报销精确核算",
    goal: "核对本月差旅报销并按分精确汇总，标记重复和缺票据异常项。",
    scope: "project:qinghe",
  },
  {
    label: "15 秒短片准备",
    goal: "在已有订阅内准备一条 15 秒产品短片，不额外花钱，也不要发布。",
    scope: "project:qinghe",
  },
];

export function HomeView({
  overview,
  localSources = [],
  externalCostCents,
  externalService,
  externalSettingsRevision,
  onCreateTask,
  onOpenTask,
  onPauseTask,
  onCancelTask,
  onResolveWaiting,
  onSeedDemo,
}: HomeViewProps) {
  const [goal, setGoal] = useState("");
  const [scope, setScope] = useState("project:qinghe");
  const [localOnly, setLocalOnly] = useState(true);
  const [submitting, setSubmitting] = useState(false);
  const [selectedSources, setSelectedSources] = useState<string[]>([]);
  const [externalApproval, setExternalApproval] = useState("");
  const [submitError, setSubmitError] = useState("");
  const sourceKey = ({ kind, path }: LocalSourceSelection) => `${kind}:${path}`;
  const activeSources = localSources.filter((source) => selectedSources.includes(sourceKey(source)));
  const staysLocal = localOnly || activeSources.length > 0;
  const externalEligible = !staysLocal && externalCostCents !== undefined && externalCostCents > 0 &&
    Boolean(externalSettingsRevision) && goal.trim() !== "" && !/周报|report|报销|核算|发票|短片|视频|分镜/.test(goal);
  const approvalKey = JSON.stringify([goal, scope, externalCostCents, externalService, externalSettingsRevision]);
  const approvedBudget = externalEligible && externalApproval === approvalKey ? externalCostCents : undefined;

  const submit = async (text = goal, sc = scope, approveExternal = false) => {
    if (!text.trim()) return;
    setSubmitting(true);
    setSubmitError("");
    setExternalApproval("");
    try {
      await onCreateTask(text.trim(), sc, staysLocal, activeSources, approveExternal ? approvedBudget : undefined);
      setGoal("");
      setSelectedSources([]);
    } catch (cause) {
      setSubmitError(boundedError(cause, "任务处理失败，请检查输入与本机来源。"));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="stack">
      <section className="hero-card">
        <div className="row">
          <span className="mono">主脑 · 唯一入口</span>
          <div className="row-left">
            <span className="chip dark">永久免费 · 无会员门槛</span>
            <span className="chip dark">本次调用费用上限 {formatCents(approvedBudget ?? 0)}</span>
          </div>
        </div>
        <h2 style={{ marginTop: 8, fontSize: 22, fontWeight: 560 }}>
          {overview.persona ? `${overview.persona.name}随时待命` : "想把什么事做完？"}
        </h2>
        <textarea
          aria-label="主对话输入框"
          placeholder="例如：把本周的改动整理成客户周报，跟上周一样，不要出现内部代号，先别发。"
          value={goal}
          onChange={(e) => {
            setGoal(e.target.value);
            setExternalApproval("");
          }}
        />
        {localSources.length > 0 && (
          <fieldset className="stack" style={{ marginTop: 12 }}>
            <legend>此任务的本地来源</legend>
            {localSources.map((source) => {
              const key = sourceKey(source);
              const selected = selectedSources.includes(key);
              return (
                <label className="toggle" key={key} style={{ overflowWrap: "anywhere" }}>
                  <input
                    type="checkbox"
                    checked={selected}
                    disabled={submitting || (!selected && activeSources.length >= 4)}
                    onChange={(event) => {
                      setSelectedSources((current) => event.target.checked
                        ? [...current, key] : current.filter((item) => item !== key));
                      setExternalApproval("");
                    }}
                  />
                  {source.kind === "git" ? "Git" : "文件夹"} · {source.path}
                </label>
              );
            })}
          </fieldset>
        )}
        {externalEligible && (
          <label className="toggle" style={{ marginTop: 12 }}>
            <input
              type="checkbox"
              checked={externalApproval === approvalKey}
              disabled={submitting}
              onChange={(event) => setExternalApproval(event.target.checked ? approvalKey : "")}
            />
            允许将此任务目标上传至 {externalService || "所配置的外部服务"} 并付费调用一次（预计 {formatCents(externalCostCents ?? 0)}，按此金额设定任务上限）
          </label>
        )}
        <div className="row" style={{ marginTop: 12 }}>
          <div className="row-left">
            <label className="toggle" style={{ color: "#d9efdf" }}>
              <input
                type="checkbox"
                checked={staysLocal}
                disabled={submitting || activeSources.length > 0}
                onChange={(event) => {
                  setLocalOnly(event.target.checked);
                  setExternalApproval("");
                }}
              />
              仅本机处理
            </label>
            <select
              className="field-select"
              value={scope}
              onChange={(e) => {
                setScope(e.target.value);
                setExternalApproval("");
              }}
              style={{ padding: "4px 10px", fontSize: 13 }}
            >
              <option value="project:qinghe">青禾（project:qinghe）</option>
              <option value="project:xinglan">星岚（隔离示例）</option>
              <option value="personal">个人空间</option>
            </select>
          </div>
          <div className="row-left">
            {STARTERS.map((s) => (
              <button
                key={s.label}
                type="button"
                className="btn btn-ghost"
                disabled={submitting}
                onClick={() => submit(s.goal, s.scope)}
              >
                {s.label}
              </button>
            ))}
            <button type="button" className="btn btn-brand" disabled={submitting || !goal.trim()} onClick={() => submit(goal, scope, true)}>
              {submitting ? "执行中…" : "开始处理"}
            </button>
          </div>
        </div>
        {submitError && <p className="alert danger" role="alert">{submitError}</p>}
      </section>

      {overview.waiting.length > 0 && (
        <section className="card">
          <div className="row" style={{ marginBottom: 12 }}>
            <h3>等你处理（{overview.waiting.length}）</h3>
            <span className="chip warn">需本人确认后才生效</span>
          </div>
          <div className="stack" style={{ gap: 10 }}>
            {overview.waiting.map((item) => (
              <div key={item.id} className="alert warn row">
                <div style={{ flex: 1, minWidth: 220 }}>
                  <strong>{item.title}</strong>
                  <div style={{ fontSize: 13, marginTop: 2 }}>{item.detail}</div>
                </div>
                <div className="row-left">
                  {item.kind === "confirm_preference" ? (
                    <>
                      <button
                        type="button"
                        className="btn btn-primary"
                        onClick={() => onResolveWaiting(item.id, "记住该规则", true)}
                      >
                        记住规则
                      </button>
                      <button type="button" className="btn" onClick={() => onResolveWaiting(item.id, "仅本次", false)}>
                        仅本次
                      </button>
                    </>
                  ) : (
                    <button
                      type="button"
                      className="btn"
                      onClick={() => onResolveWaiting(item.id, "已核实知晓", false)}
                    >
                      已核实 / 关闭
                    </button>
                  )}
                  {item.task_id && (
                    <button type="button" className="btn" onClick={() => onOpenTask(item.task_id!)}>
                      查看任务
                    </button>
                  )}
                </div>
              </div>
            ))}
          </div>
        </section>
      )}

      <section className="card">
        <div className="row" style={{ marginBottom: 14 }}>
          <div>
            <h3>正在进行与近期任务</h3>
            <p className="muted">展开任一任务才进入多窗格工作台；暂停与取消始终可响应。</p>
          </div>
          {overview.tasks.length === 0 && (
            <button type="button" className="btn" onClick={onSeedDemo}>
              加载虚构演示数据
            </button>
          )}
        </div>

        {overview.tasks.length === 0 ? (
          <div className="empty-state">
            暂无任务。可点击上方快捷体验，或加载虚构演示场景（青禾周报 / 报销核算 / 产品短片）。
          </div>
        ) : (
          <div className="stack" style={{ gap: 12 }}>
            {overview.tasks.map((t: Task) => (
              <article
                key={t.id}
                style={{
                  border: "1px solid var(--line)",
                  borderRadius: 14,
                  padding: "14px 18px",
                  display: "grid",
                  gap: 8,
                }}
              >
                <div className="row">
                  <div className="row-left">
                    <strong>{t.title}</strong>
                    <span className={`chip ${t.status === "waiting_user" ? "warn" : t.status === "cancelled" ? "danger" : ""}`}>
                      {taskStatusLabel(t.status)}
                    </span>
                    <span className="muted" style={{ fontSize: 12 }}>
                      {t.scope} · 修订 v{t.revision} · 预算上限 {formatCents(t.budget_cap_cents)}
                    </span>
                  </div>
                  <div className="row-left">
                    {t.status !== "cancelled" && t.status !== "paused" && (
                      <button type="button" className="btn" onClick={() => onPauseTask(t.id)}>
                        暂停
                      </button>
                    )}
                    {t.status !== "cancelled" && (
                      <button type="button" className="btn btn-danger" onClick={() => onCancelTask(t.id)}>
                        取消
                      </button>
                    )}
                    <button type="button" className="btn btn-primary" onClick={() => onOpenTask(t.id)}>
                      展开工作台
                    </button>
                  </div>
                </div>
                <p className="muted">{t.goal}</p>
              </article>
            ))}
          </div>
        )}
      </section>
    </div>
  );
}
