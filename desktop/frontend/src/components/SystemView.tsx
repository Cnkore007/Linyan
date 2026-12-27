import { useState } from "react";
import { api } from "../api/client";
import type {
  ConsolidationReport,
  DeviceBenchmark,
  DeviceProfile,
  EvalCaseRecord,
  EvalSuiteReport,
  MCPToolSummary,
} from "../types/linyan";

interface SystemViewProps {
  profile: DeviceProfile | null;
  benchmarks: DeviceBenchmark[];
  mcpTools: MCPToolSummary[];
  evalCases: EvalCaseRecord[];
  onRefresh: () => Promise<void>;
}

export function SystemView({ profile, benchmarks, mcpTools, evalCases, onRefresh }: SystemViewProps) {
  const [evalReport, setEvalReport] = useState<EvalSuiteReport | null>(null);
  const [consReport, setConsReport] = useState<ConsolidationReport | null>(null);
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);

  const runBench = async () => {
    setBusy(true);
    setNotice("");
    try {
      const b = await api.runDeviceBench("weekly_report");
      setNotice(`合成中文短测完成：${b.passed ? "通过" : "未通过"}（${b.latency_ms} ms，未读取任何私人文件）。`);
      await onRefresh();
    } finally {
      setBusy(false);
    }
  };

  const runEval = async () => {
    setBusy(true);
    setNotice("");
    try {
      const rep = await api.runEval(1.0);
      setEvalReport(rep);
    } finally {
      setBusy(false);
    }
  };

  const runConsolidate = async () => {
    setBusy(true);
    setNotice("");
    try {
      const rep = await api.consolidateMemory("project:qinghe", true);
      setConsReport(rep);
      await onRefresh();
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="stack">
      <section className="card stack">
        <div className="row">
          <div>
            <h2>本机能力画像与合成短测</h2>
            <p className="muted">仅采集粗粒度兼容性特征，不读取硬件序列号、MAC 地址或用户私有文档。</p>
          </div>
          <button type="button" className="btn btn-primary" disabled={busy} onClick={runBench}>
            运行零副作用短测
          </button>
        </div>
        {profile ? (
          <div className="grid-3">
            <div className="alert">
              <strong>系统与架构</strong>
              <div>
                {profile.os} / {profile.arch}（{profile.num_cpu} 核）
              </div>
            </div>
            <div className="alert">
              <strong>内存档位与磁盘</strong>
              <div>
                {profile.memory_tier}（{profile.total_mem_mib} MiB） · 可用 {profile.free_disk_gib >= 0 ? `${profile.free_disk_gib} GiB` : "未知"}
              </div>
            </div>
            <div className="alert">
              <strong>隐私声明</strong>
              <div>{profile.no_hardware_serial ? "✓ 无硬件序列号" : "需核查"} · 已缓存短测 {benchmarks.length} 条</div>
            </div>
          </div>
        ) : (
          <p className="muted">正在加载设备画像…</p>
        )}
        {notice && <div className="alert">{notice}</div>}
      </section>

      <div className="grid-2">
        <section className="card stack">
          <div className="row">
            <div>
              <h3>离线回放评测（Eval Harness）</h3>
              <p className="muted">使用安全替身运行 {evalCases.length} 条回归样例（零外发、零扣费）。</p>
            </div>
            <button type="button" className="btn btn-primary" disabled={busy} onClick={runEval}>
              运行回归评测
            </button>
          </div>
          {evalReport ? (
            <div className={`alert ${evalReport.rollback_recommended ? "danger" : ""}`}>
              <strong>
                通过 {evalReport.passed}/{evalReport.total}（{Math.round(evalReport.pass_rate * 100)}%）
              </strong>
              <div>
                上下文合计 {evalReport.total_context_bytes} B ·{" "}
                {evalReport.rollback_recommended ? "检测到回归，建议回滚" : "未出现回归"}
              </div>
            </div>
          ) : (
            <ul style={{ margin: 0, paddingLeft: 18, color: "var(--muted)", fontSize: 13.5 }}>
              {evalCases.map((c) => (
                <li key={c.id}>
                  <code>{c.id}</code>：{c.input}
                </li>
              ))}
            </ul>
          )}
        </section>

        <section className="card stack">
          <div className="row">
            <div>
              <h3>FluxMem 离线整理</h3>
              <p className="muted">仅同范围去重与计算收敛度，新规则必须经你确认后才会启用。</p>
            </div>
            <button type="button" className="btn" disabled={busy} onClick={runConsolidate}>
              整理青禾记忆
            </button>
          </div>
          {consReport && (
            <div className="alert warn">
              去重 {consReport.deduplicated_count} 条 · 经历 {consReport.episode_count} 条（反例 {consReport.counterexample_count} 条）·
              稳定性 {Math.round(consReport.stability_score * 100)}%
              <div style={{ fontSize: 12.5, marginTop: 4 }}>{consReport.effectiveness_note}</div>
            </div>
          )}
        </section>
      </div>

      <section className="card stack">
        <h3>MCP 可信工具目录（按步骤加载）</h3>
        {mcpTools.length === 0 ? (
          <p className="muted">暂无已索引的 MCP 工具摘要。</p>
        ) : (
          <table>
            <thead>
              <tr>
                <th>工具名</th>
                <th>来源</th>
                <th>说明</th>
                <th>读写属性</th>
                <th>所需授权</th>
              </tr>
            </thead>
            <tbody>
              {mcpTools.map((t) => (
                <tr key={`${t.server_id}:${t.name}`}>
                  <td>
                    <code>{t.name}</code>
                  </td>
                  <td>{t.server_id}</td>
                  <td>{t.description}</td>
                  <td>
                    <span className={`chip ${t.read_only ? "" : "warn"}`}>{t.read_only ? "只读" : "有外部影响"}</span>
                  </td>
                  <td>{t.required_grants?.join(", ") || "无"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </section>
    </div>
  );
}
