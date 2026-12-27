import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import { LocalSourceSettings } from "./LocalSourceSettings";
import { ModelSettingsView } from "./ModelSettingsView";
import type {
  BaselineMatrix,
  ConsolidationReport,
  DeviceBenchmark,
  DeviceProfile,
  EvalCaseRecord,
  EvalSuiteReport,
  ExpiringQuotaReminder,
  LocalLLMProbeResult,
  LocalLLMRuntime,
  LocalSourceSelection,
  MCPToolSummary,
  ModelSettings,
  MatrixMetric,
  NativeSignals,
  PolicyHistoryEntry,
} from "../types/linyan";

interface SystemViewProps {
  profile: DeviceProfile | null;
  benchmarks: DeviceBenchmark[];
  mcpTools: MCPToolSummary[];
  evalCases: EvalCaseRecord[];
  onRefresh: () => Promise<void>;
  localSources?: LocalSourceSelection[];
  onSaveSources?: (sources: LocalSourceSelection[]) => void;
  onSaveModels?: (settings: ModelSettings) => void;
}

const DEFAULT_ENDPOINTS: Record<LocalLLMRuntime, string> = {
  ollama: "http://127.0.0.1:11434",
  "llama.cpp": "http://127.0.0.1:8080",
  mlx: "http://127.0.0.1:8080",
};

const THERMAL_LABEL: Record<string, string> = {
  nominal: "正常（nominal）",
  fair: "轻度偏热（fair）",
  serious: "明显发热（serious）",
  critical: "过热保护（critical）",
};

const PROBE_STATUS_LABEL: Record<string, string> = {
  available: "本地可用",
  unavailable: "未连通 / 无本地模型",
  rejected_non_local: "已拒绝（非本地或疑似云端）",
  failed: "探测失败",
};

function formatDurationFromNs(ns: number): string {
  const totalMinutes = Math.max(0, Math.round(ns / 60_000_000_000));
  const days = Math.floor(totalMinutes / 1440);
  const hours = Math.floor((totalMinutes % 1440) / 60);
  const mins = totalMinutes % 60;
  if (days > 0) return `${days} 天 ${hours} 小时`;
  if (hours > 0) return `${hours} 小时 ${mins} 分钟`;
  return `${mins} 分钟`;
}

function formatTimestamp(raw?: string): string {
  if (!raw) return "—";
  const d = new Date(raw);
  if (Number.isNaN(d.getTime())) return raw;
  return d.toLocaleString("zh-CN", { hour12: false });
}

function renderMatrixMetric(metric: MatrixMetric) {
  if (metric.status !== "measured" || metric.value === null || metric.value === undefined) {
    return (
      <span className="chip warn" title={metric.note || "需在真机前台场景完成实测"}>
        待真机实测
      </span>
    );
  }
  return (
    <span>
      {metric.value} {metric.unit}
    </span>
  );
}

export function SystemView({ profile, benchmarks, mcpTools, evalCases, onRefresh, localSources = [], onSaveSources, onSaveModels }: SystemViewProps) {
  const [evalReport, setEvalReport] = useState<EvalSuiteReport | null>(null);
  const [consReport, setConsReport] = useState<ConsolidationReport | null>(null);
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);

  const [nativeSignals, setNativeSignals] = useState<NativeSignals | null>(null);
  const [baseline, setBaseline] = useState<BaselineMatrix | null>(null);
  const [expiringQuotas, setExpiringQuotas] = useState<ExpiringQuotaReminder[]>([]);

  const [policyScope, setPolicyScope] = useState("project:qinghe");
  const [policyHistory, setPolicyHistory] = useState<PolicyHistoryEntry[]>([]);
  const [rollbackTarget, setRollbackTarget] = useState<number | null>(null);
  const [rollbackReason, setRollbackReason] = useState("");
  const [rollbackNotice, setRollbackNotice] = useState("");
  const [rollbackError, setRollbackError] = useState("");
  const [rollbackBusy, setRollbackBusy] = useState(false);

  const [probeRuntime, setProbeRuntime] = useState<LocalLLMRuntime>("ollama");
  const [probeEndpoint, setProbeEndpoint] = useState(DEFAULT_ENDPOINTS.ollama);
  const [probeModel, setProbeModel] = useState("");
  const [probeResult, setProbeResult] = useState<LocalLLMProbeResult | null>(null);
  const [probeError, setProbeError] = useState("");
  const [probeBusy, setProbeBusy] = useState(false);

  const loadPolicyHistory = useCallback(async (scope: string) => {
    const entries = await api.getPolicyHistory(scope);
    setPolicyHistory(Array.isArray(entries) ? entries : []);
  }, []);

  const loadM3Data = useCallback(async () => {
    const [signals, matrix, expiring, history] = await Promise.all([
      api.getNativeSignals(),
      api.getDeviceBaseline(),
      api.getExpiringQuotas(168),
      api.getPolicyHistory(policyScope),
    ]);
    setNativeSignals(signals);
    setBaseline(matrix);
    setExpiringQuotas(Array.isArray(expiring) ? expiring : []);
    setPolicyHistory(Array.isArray(history) ? history : []);
  }, [policyScope]);

  useEffect(() => {
    let active = true;
    const init = async () => {
      const [signals, matrix, expiring, history] = await Promise.all([
        api.getNativeSignals(),
        api.getDeviceBaseline(),
        api.getExpiringQuotas(168),
        api.getPolicyHistory("project:qinghe"),
      ]);
      if (!active) return;
      setNativeSignals(signals);
      setBaseline(matrix);
      setExpiringQuotas(Array.isArray(expiring) ? expiring : []);
      setPolicyHistory(Array.isArray(history) ? history : []);
    };
    void init();
    return () => {
      active = false;
    };
  }, []);

  const runBench = async () => {
    setBusy(true);
    setNotice("");
    try {
      const b = await api.runDeviceBench("weekly_report");
      setNotice(`合成中文短测完成：${b.passed ? "通过" : "未通过"}（${b.latency_ms} ms，未读取任何私人文件）。`);
      await Promise.all([onRefresh(), loadM3Data()]);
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

  const handleRuntimeChange = (next: LocalLLMRuntime) => {
    setProbeRuntime(next);
    setProbeEndpoint(DEFAULT_ENDPOINTS[next]);
  };

  const handleProbe = async () => {
    setProbeBusy(true);
    setProbeError("");
    setProbeResult(null);
    try {
      const res = await api.probeLocalLLM({
        runtime: probeRuntime,
        endpoint: probeEndpoint.trim(),
        model: probeModel.trim() || undefined,
      });
      setProbeResult(res);
    } catch (e) {
      setProbeError((e as Error).message);
    } finally {
      setProbeBusy(false);
    }
  };

  const handleLoadHistory = async () => {
    setRollbackTarget(null);
    setRollbackError("");
    setRollbackNotice("");
    await loadPolicyHistory(policyScope.trim() || "project:qinghe");
  };

  const handleConfirmRollback = async (targetVersion: number) => {
    const scope = policyScope.trim() || "project:qinghe";
    const reason = rollbackReason.trim() || `恢复至 v${targetVersion}`;
    setRollbackBusy(true);
    setRollbackError("");
    setRollbackNotice("");
    try {
      const res = await api.rollbackPolicy({ scope, target_version: targetVersion, reason });
      setRollbackNotice(`已将 ${scope} 回滚为新版本 v${res.entry.version}（保留全部审计历史）。`);
      setRollbackTarget(null);
      setRollbackReason("");
      await loadPolicyHistory(scope);
    } catch (e) {
      setRollbackError((e as Error).message);
    } finally {
      setRollbackBusy(false);
    }
  };

  const latestVersion = policyHistory.length > 0 ? Math.max(...policyHistory.map((h) => h.version)) : 0;

  return (
    <div className="stack">
      <ModelSettingsView onSaved={onSaveModels} />
      {onSaveSources && <LocalSourceSettings sources={localSources} onSave={onSaveSources} />}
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
              <h3>原生信号快照</h3>
              <p className="muted">仅采集粗粒度状态，不读硬件序列号、不做录屏或窗口标题抓取。</p>
            </div>
            <button type="button" className="btn" onClick={() => void api.getNativeSignals().then(setNativeSignals)}>
              刷新信号
            </button>
          </div>
          {nativeSignals ? (
            <div className="stack" style={{ gap: 10 }}>
              <div className="grid-2" style={{ gap: 10 }}>
                <div className={`alert ${nativeSignals.thermal === "serious" || nativeSignals.thermal === "critical" ? "warn" : ""}`}>
                  <strong>温控状态</strong>
                  <div>{THERMAL_LABEL[nativeSignals.thermal] ?? nativeSignals.thermal}</div>
                </div>
                <div className={`alert ${nativeSignals.memory_pressure ? "warn" : ""}`}>
                  <strong>内存压力</strong>
                  <div>{nativeSignals.memory_pressure ? "承压中（保守让出资源）" : "正常"}</div>
                </div>
                <div className={`alert ${nativeSignals.on_ac_power ? "" : "warn"}`}>
                  <strong>供电来源</strong>
                  <div>{nativeSignals.on_ac_power ? "外接电源（AC）" : "电池供电"}</div>
                </div>
                <div className={`alert ${nativeSignals.low_power_mode ? "warn" : ""}`}>
                  <strong>低电量模式</strong>
                  <div>{nativeSignals.low_power_mode ? "已开启（暂缓重任务）" : "未开启"}</div>
                </div>
                <div className="alert">
                  <strong>音频输出状态</strong>
                  <div>{nativeSignals.audio_output_active ? "检测到播放中" : "空闲"}</div>
                </div>
                <div className="alert">
                  <strong>EcoQoS 支持</strong>
                  <div>{nativeSignals.eco_qos_supported ? "支持能效模式" : "当前平台不支持"}</div>
                </div>
              </div>
              <div className="muted">
                来源：<code>{nativeSignals.source}</code> · 观测时间：{formatTimestamp(nativeSignals.observed_at)}
                {nativeSignals.notes && nativeSignals.notes.length > 0 ? ` · ${nativeSignals.notes.join("；")}` : ""}
              </div>
            </div>
          ) : (
            <p className="muted">当前后台暂未提供原生信号接口或正在等待数据。</p>
          )}
        </section>

        <section className="card stack">
          <div>
            <h3>本地推理探测</h3>
            <p className="muted">显式探测本机回环端点；非回环地址与 `:cloud` / 代理模型会被立即拒绝。</p>
          </div>
          <div className="row-left">
            <select
              className="field-select"
              aria-label="本地推理运行时"
              value={probeRuntime}
              onChange={(e) => handleRuntimeChange(e.target.value as LocalLLMRuntime)}
            >
              <option value="ollama">ollama</option>
              <option value="llama.cpp">llama.cpp</option>
              <option value="mlx">mlx</option>
            </select>
            <input
              type="text"
              className="field-input"
              aria-label="回环端点地址"
              style={{ flex: "1 1 200px" }}
              value={probeEndpoint}
              onChange={(e) => setProbeEndpoint(e.target.value)}
              placeholder="http://127.0.0.1:11434"
            />
          </div>
          <div className="row-left">
            <input
              type="text"
              className="field-input"
              aria-label="可选模型名"
              style={{ flex: "1 1 180px" }}
              value={probeModel}
              onChange={(e) => setProbeModel(e.target.value)}
              placeholder="模型名（可选，留空自动探测）"
            />
            <button type="button" className="btn btn-primary" disabled={probeBusy || !probeEndpoint.trim()} onClick={() => void handleProbe()}>
              {probeBusy ? "探测中…" : "探测回环端点"}
            </button>
          </div>
          {probeError && <div className="alert danger">{probeError}</div>}
          {probeResult && (
            <div className={`alert ${probeResult.status === "available" ? "" : probeResult.status === "rejected_non_local" ? "danger" : "warn"} stack`} style={{ gap: 6 }}>
              <div className="row">
                <strong>{PROBE_STATUS_LABEL[probeResult.status] ?? probeResult.status}</strong>
                <span className={`chip ${probeResult.locality_verified ? "" : "danger"}`}>
                  {probeResult.locality_verified ? "locality_verified: 已验证本地" : "locality_verified: 未验证"}
                </span>
              </div>
              <div>
                状态：<code>{probeResult.status}</code> · 延迟：{probeResult.latency_ms} ms
                {probeResult.model ? (
                  <>
                    {" "}
                    · 模型：<code>{probeResult.model}</code>
                  </>
                ) : null}
              </div>
              {probeResult.available_models && probeResult.available_models.length > 0 && (
                <div style={{ fontSize: 12.5 }}>已发现本地模型：{probeResult.available_models.join("、")}</div>
              )}
              {probeResult.reason && <div style={{ fontSize: 13 }}>原因：{probeResult.reason}</div>}
            </div>
          )}
        </section>
      </div>

      <section className="card stack">
        <div className="row">
          <div>
            <h3>档位基准对照矩阵</h3>
            <p className="muted">对照 8GB / 16GB / 24GB+ 资源保护目标；未在真机完成实测的指标一律标为「待真机实测」。</p>
          </div>
          {baseline && (
            <span className="chip">
              当前档位：{baseline.device_tier} · {baseline.contains_fabricated_metrics ? "含模拟值" : "零虚构指标"}
            </span>
          )}
        </div>
        {baseline && baseline.rows.length > 0 ? (
          <table>
            <thead>
              <tr>
                <th>内存档位</th>
                <th>建议前台预留</th>
                <th>重任务并发上限</th>
                <th>合成短测</th>
                <th>掉帧率</th>
                <th>P95 输入延迟</th>
              </tr>
            </thead>
            <tbody>
              {baseline.rows.map((row) => (
                <tr key={row.tier}>
                  <td>
                    <strong>{row.tier}</strong>{" "}
                    {row.target_device && <span className="chip">本机</span>}
                  </td>
                  <td>{row.recommended_reserve_mib} MiB</td>
                  <td>{row.max_heavy_concurrency}</td>
                  <td>
                    {row.synthetic_bench_status === "measured" ? (
                      <span>
                        通过 {row.passed_bench_count}/{row.measured_bench_count}
                        {row.best_latency_ms != null ? ` · 最快 ${row.best_latency_ms} ms` : ""}
                        {row.peak_mem_mib != null ? ` · 峰值 ${row.peak_mem_mib} MiB` : ""}
                      </span>
                    ) : (
                      <span className="chip warn">待真机实测</span>
                    )}
                  </td>
                  <td>{renderMatrixMetric(row.frame_drop_rate)}</td>
                  <td>{renderMatrixMetric(row.input_latency_p95_ms)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        ) : (
          <p className="muted">暂无基准对照矩阵数据（待后台提供 <code>/api/device/baseline</code>）。</p>
        )}
      </section>

      <div className="grid-2">
        <section className="card stack">
          <div className="row">
            <div>
              <h3>策略变更历史与回滚</h3>
              <p className="muted">追加式不可篡改审计链；回滚只会新增更高版本，绝不抹除历史记录。</p>
            </div>
          </div>
          <div className="row-left">
            <input
              type="text"
              className="field-input"
              aria-label="策略作用域"
              value={policyScope}
              onChange={(e) => setPolicyScope(e.target.value)}
              placeholder="project:qinghe"
            />
            <button type="button" className="btn" onClick={() => void handleLoadHistory()}>
              查看历史
            </button>
          </div>
          {rollbackNotice && <div className="alert">{rollbackNotice}</div>}
          {rollbackError && <div className="alert danger">{rollbackError}</div>}
          {policyHistory.length === 0 ? (
            <p className="muted">该作用域暂无已记录的策略版本。</p>
          ) : (
            <table>
              <thead>
                <tr>
                  <th>版本</th>
                  <th>操作者 / 原因</th>
                  <th>约束摘要</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {policyHistory.map((entry) => {
                  const isCurrent = entry.version === latestVersion;
                  const isConfirming = rollbackTarget === entry.version;
                  return (
                    <tr key={entry.id}>
                      <td>
                        <strong>v{entry.version}</strong>{" "}
                        {isCurrent && <span className="chip">当前</span>}
                        {entry.rollback_from_version != null && (
                          <div className="muted" style={{ fontSize: 12 }}>
                            回滚自 v{entry.rollback_from_version}
                          </div>
                        )}
                      </td>
                      <td>
                        <div>{entry.actor || "—"}</div>
                        <div className="muted" style={{ fontSize: 12.5 }}>
                          {entry.reason || "—"}
                        </div>
                        <div className="muted" style={{ fontSize: 11.5 }}>
                          <code>{entry.snapshot_sha256.slice(0, 12)}</code> · {formatTimestamp(entry.created_at)}
                        </div>
                      </td>
                      <td style={{ fontSize: 12.5 }}>
                        <div>{entry.policy.local_only ? "仅本地" : "允许评估云端"}</div>
                        <div className="muted">
                          上传 {entry.policy.allow_upload ? "开" : "关"} · 付费 {entry.policy.allow_paid_call ? "开" : "关"}
                        </div>
                      </td>
                      <td>
                        {isCurrent ? (
                          <span className="muted">—</span>
                        ) : isConfirming ? (
                          <div className="stack" style={{ gap: 6 }}>
                            <input
                              type="text"
                              className="field-input"
                              aria-label="回滚原因"
                              placeholder={`恢复至 v${entry.version}`}
                              value={rollbackReason}
                              onChange={(e) => setRollbackReason(e.target.value)}
                              style={{ fontSize: 12.5, padding: "5px 8px" }}
                            />
                            <div className="row-left" style={{ gap: 6 }}>
                              <button
                                type="button"
                                className="btn btn-primary"
                                disabled={rollbackBusy}
                                onClick={() => void handleConfirmRollback(entry.version)}
                              >
                                确认回滚
                              </button>
                              <button
                                type="button"
                                className="btn"
                                disabled={rollbackBusy}
                                onClick={() => {
                                  setRollbackTarget(null);
                                  setRollbackReason("");
                                }}
                              >
                                取消
                              </button>
                            </div>
                          </div>
                        ) : (
                          <button
                            type="button"
                            className="btn"
                            onClick={() => {
                              setRollbackTarget(entry.version);
                              setRollbackReason(`恢复至 v${entry.version}`);
                              setRollbackError("");
                              setRollbackNotice("");
                            }}
                          >
                            回滚至 v{entry.version}
                          </button>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          )}
        </section>

        <section className="card stack">
          <div className="row">
            <div>
              <h3>快过期额度提醒</h3>
              <p className="muted">仅作只读到期提示，绝不自动消耗任何额度或触发计费调用。</p>
            </div>
            <span className="chip warn">绝不自动消耗</span>
          </div>
          {expiringQuotas.length === 0 ? (
            <div className="alert">未来 7 天内暂无快过期的额度池（绝不自动消耗）。</div>
          ) : (
            <div className="stack" style={{ gap: 10 }}>
              {expiringQuotas.map((item) => (
                <div key={`${item.entitlement_id}:${item.quota_pool_id}`} className="alert warn stack" style={{ gap: 4 }}>
                  <div className="row">
                    <strong>
                      {item.provider} / {item.product}（{item.quota_pool_id}）
                    </strong>
                    <span className="chip warn">{item.never_auto_consume ? "绝不自动消耗" : "需人工确认"}</span>
                  </div>
                  <div>
                    剩余：
                    {item.remaining_units === null
                      ? "未知（不虚构余额）"
                      : `${item.remaining_units} ${item.unit_name || "units"}`}
                    {" · "}
                    距过期：{formatDurationFromNs(item.remaining_time)}（{formatTimestamp(item.expires_at)}）
                  </div>
                  <div style={{ fontSize: 12.5 }}>{item.message}</div>
                </div>
              ))}
            </div>
          )}
        </section>
      </div>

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
