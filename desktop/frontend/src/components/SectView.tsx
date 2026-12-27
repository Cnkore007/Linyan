import { useEffect, useState } from "react";
import { api } from "../api/client";
import type { Entitlement, ExpiringQuotaReminder, RouteDecision } from "../types/linyan";

interface SectViewProps {
  entitlements: Entitlement[];
}

const VERIFY_LABEL: Record<string, string> = {
  verified_live: "实测可用",
  user_confirmed: "用户确认",
  plan_inferred: "套餐推测（未核实）",
  unknown: "未知",
  expired: "已过期",
};

export function SectView({ entitlements }: SectViewProps) {
  const [billingEntity, setBillingEntity] = useState("personal");
  const [allowUpload, setAllowUpload] = useState(false);
  const [budgetCap, setBudgetCap] = useState(0);
  const [decision, setDecision] = useState<RouteDecision | null>(null);
  const [expiring, setExpiring] = useState<ExpiringQuotaReminder[]>([]);

  useEffect(() => {
    let active = true;
    void api.getExpiringQuotas(168).then((items) => {
      if (active && Array.isArray(items)) {
        setExpiring(items);
      }
    });
    return () => {
      active = false;
    };
  }, []);

  const handleEvaluate = async () => {
    const res = await api.evaluateSect({
      billing_entity: billingEntity,
      allow_upload: allowUpload,
      budget_cap_cents: budgetCap,
    });
    setDecision(res);
  };

  return (
    <div className="stack">
      {expiring.length > 0 && (
        <section className="alert warn row" aria-label="快过期额度提醒">
          <div>
            <strong>快过期额度提醒（{expiring.length} 项）</strong>
            <div style={{ fontSize: 13 }}>
              {expiring[0].message}
              {expiring.length > 1 ? `（另有 ${expiring.length - 1} 项即将到期）` : ""}
            </div>
          </div>
          <span className="chip warn">绝不自动消耗</span>
        </section>
      )}
      <section className="card stack">
        <div>
          <h2>宗门（账号、订阅与额度证据目录）</h2>
          <p className="muted">实时余额未知时以「未知」表达；无法证明严格零追加支出时绝不自动发起可能计费的调用。</p>
        </div>

        <div className="row-left">
          <select className="field-select" value={billingEntity} onChange={(e) => setBillingEntity(e.target.value)}>
            <option value="personal">个人结算主体（personal）</option>
            <option value="company">公司结算主体（company）</option>
          </select>
          <select className="field-select" value={budgetCap} onChange={(e) => setBudgetCap(Number(e.target.value))}>
            <option value={0}>严格零追加支出（¥0.00）</option>
            <option value={500}>允许本次最高 ¥5.00</option>
          </select>
          <label className="toggle">
            <input type="checkbox" checked={allowUpload} onChange={(e) => setAllowUpload(e.target.checked)} />
            允许上传本次对外素材
          </label>
          <button type="button" className="btn btn-primary" onClick={handleEvaluate}>
            评估可用路线
          </button>
        </div>

        {decision && (
          <div className={`alert ${decision.mode === "authorized_cloud" ? "" : "warn"} stack`} style={{ gap: 6 }}>
            <div>
              <strong>路由结果：{decision.selected}</strong>（{decision.mode}）
            </div>
            <div>为什么选择：{decision.why_chosen}</div>
            <div>可能扣哪里：{decision.potential_charge_source}</div>
            {decision.missing_items && decision.missing_items.length > 0 && (
              <div>还缺什么：{decision.missing_items.join("；")}</div>
            )}
          </div>
        )}
      </section>

      <section className="card">
        <table>
          <thead>
            <tr>
              <th>服务 / 产品</th>
              <th>入口类型</th>
              <th>证据状态</th>
              <th>结算主体</th>
              <th>剩余额度</th>
              <th>说明</th>
            </tr>
          </thead>
          <tbody>
            {entitlements.map((e) => (
              <tr key={e.id}>
                <td>
                  <strong>
                    {e.provider} / {e.product}
                  </strong>
                  <div className="muted">{e.plan_name}</div>
                </td>
                <td>{e.entry_type === "web_only" ? "仅网页" : e.entry_type === "api" ? "API" : "本地"}</td>
                <td>
                  <span className={`chip ${e.verification_state === "verified_live" ? "" : "warn"}`}>
                    {VERIFY_LABEL[e.verification_state] ?? e.verification_state}
                  </span>
                </td>
                <td>
                  <code>{e.billing_entity}</code>
                </td>
                <td>{e.remaining_units === null ? "未知（不虚构余额）" : `${e.remaining_units} ${e.unit_name}`}</td>
                <td className="muted">{e.notes || "—"}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </section>
    </div>
  );
}
