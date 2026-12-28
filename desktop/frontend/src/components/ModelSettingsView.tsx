import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import type { LocalLLMProbeResult, ModelSettings, ModelSettingsInput } from "../types/linyan";
import { ModelComparisonView } from "./ModelComparisonView";
import { boundedError } from "./PathField";

const localEndpoints = { ollama: "http://127.0.0.1:11434", mlx: "http://127.0.0.1:8080" };
const modeLabels = { offline: "离线", local: "本机模型", external: "外部 API" };

type ModelSettingsViewProps = { onSaved?: (settings: ModelSettings) => void };

export function ModelSettingsView({ onSaved }: ModelSettingsViewProps) {
  const [settings, setSettings] = useState<ModelSettings | null>(null);
  const [mode, setMode] = useState<ModelSettingsInput["mode"]>("offline");
  const [local, setLocal] = useState<ModelSettingsInput["local"]>({ runtime: "ollama", endpoint: localEndpoints.ollama, model: "" });
  const [endpoint, setEndpoint] = useState("");
  const [model, setModel] = useState("");
  const [cost, setCost] = useState("");
  const [key, setKey] = useState("");
  const [probe, setProbe] = useState<LocalLLMProbeResult | null>(null);
  const [busy, setBusy] = useState(false);
  const [comparing, setComparing] = useState(false);
  const blocked = busy || comparing;
  const [error, setError] = useState("");
  const [message, setMessage] = useState("");

  const applySettings = useCallback((next: ModelSettings) => {
    if (!next?.local || !next.external || !Object.hasOwn(modeLabels, next.mode)) throw new Error("后台未返回模型设置。");
    const runtime = next.local.runtime === "mlx" ? "mlx" : "ollama";
    setSettings(next);
    setMode(next.mode);
    setLocal({ runtime, endpoint: next.local.endpoint || localEndpoints[runtime], model: next.local.model || "" });
    setEndpoint(next.external.endpoint || "");
    setModel(next.external.model || "");
    setCost(next.external.cost_per_call_cents ? String(next.external.cost_per_call_cents) : "");
    setKey("");
  }, []);

  const load = useCallback(async () => {
    setBusy(true);
    setError("");
    try {
      applySettings(await api.getModelSettings());
    } catch (cause) {
      setError(boundedError(cause, "无法读取模型设置。"));
    } finally {
      setBusy(false);
    }
  }, [applySettings]);

  useEffect(() => { void load(); }, [load]);

  const normalizedLocal = { runtime: local.runtime, endpoint: local.endpoint.trim(), model: local.model.trim() };

  async function save(clear = false) {
    if (!settings) return;
    setError("");
    setMessage("");
    setBusy(true);
    const apiKey = clear ? "" : mode === "external" ? key.trim() || undefined : undefined;
    try {
      const external = !clear && mode === "external"
        ? { endpoint: endpoint.trim(), model: model.trim(), cost_per_call_cents: Number(cost) }
        : { endpoint: settings.external.endpoint, model: settings.external.model, cost_per_call_cents: settings.external.cost_per_call_cents };
      const next = await api.saveModelSettings({
        mode: clear ? "offline" : mode,
        local: mode === "local" ? normalizedLocal : settings.local,
        external: { ...external, api_key: apiKey },
      });
      applySettings(next);
      onSaved?.(next);
      setMessage(clear ? "已从本机钥匙串移除 API 密钥。" : "已保存模型设置。");
    } catch (cause) {
      setError(apiKey ? "无法保存模型设置。请检查服务地址、费用和钥匙串权限。" : boundedError(cause, "无法保存模型设置。"));
    } finally {
      setKey("");
      setBusy(false);
    }
  }

  async function testConnection() {
    setError("");
    setMessage("");
    setProbe(null);
    setBusy(true);
    try {
      setProbe(await api.probeConfiguredLocalModel(normalizedLocal));
    } catch (cause) {
      setError(boundedError(cause, "无法探测本机模型。"));
    } finally {
      setBusy(false);
    }
  }

  const costValid = Number.isSafeInteger(Number(cost)) && Number(cost) > 0;
  const localValid = !!normalizedLocal.endpoint && !!normalizedLocal.model;
  const endpointChanged = endpoint.trim().replace(/\/+$/, "").replace(/\/v1$/, "") !== settings?.external.endpoint;
  const canReuseKey = !!settings?.external.key_configured && !endpointChanged;
  const externalValid = endpoint.trim().startsWith("https://") && !!model.trim() && costValid &&
    settings?.external.keychain_available && (!!key.trim() || canReuseKey);
  const localChange = mode === "local" && settings?.mode === "local" && (
    settings.local.runtime !== normalizedLocal.runtime || settings.local.model !== normalizedLocal.model ||
    settings.local.endpoint.replace(/\/+$/, "") !== normalizedLocal.endpoint.replace(/\/+$/, "")
  );
  const canSave = mode === "offline" || (mode === "local" ? localValid && !localChange : externalValid);

  return (
    <section className="card stack">
      <div>
        <h2>任务模型</h2>
        {settings && <p className="muted">当前模式 · {modeLabels[settings.mode]}</p>}
      </div>
      {settings ? (
        <form className="stack" onSubmit={(event) => { event.preventDefault(); if (canSave && !blocked) void save(); }}>
          <label className="stack settings-field muted">
            推理模式
            <select className="field-select" disabled={blocked} value={mode} onChange={(event) => {
              setMode(event.target.value as ModelSettingsInput["mode"]);
              setProbe(null);
              setKey("");
              setMessage("");
              setError("");
            }}>
              <option value="offline">离线</option>
              <option value="local">本机模型 · Ollama 或 MLX</option>
              <option value="external">外部 API · 按任务授权</option>
            </select>
          </label>
          {mode === "local" && (
            <div className="stack">
              <div className="grid-3">
                <label className="stack settings-field muted">
                  本机运行时
                  <select className="field-select" disabled={blocked} value={local.runtime} onChange={(event) => {
                    const runtime = event.target.value as ModelSettingsInput["local"]["runtime"];
                    setLocal({ runtime, endpoint: localEndpoints[runtime], model: "" });
                    setProbe(null);
                  }}>
                    <option value="ollama">Ollama</option>
                    <option value="mlx">MLX</option>
                  </select>
                </label>
                <label className="stack settings-field muted">
                  回环服务地址
                  <input className="field-input" disabled={blocked} value={local.endpoint} onChange={(event) => {
                    setLocal({ ...local, endpoint: event.target.value });
                    setProbe(null);
                  }} />
                </label>
                <label className="stack settings-field muted">
                  已安装的模型名称
                  <input className="field-input" disabled={blocked} value={local.model} onChange={(event) => {
                    setLocal({ ...local, model: event.target.value });
                    setProbe(null);
                  }} />
                </label>
              </div>
              <div><button type="button" className="btn" disabled={blocked || !normalizedLocal.endpoint} onClick={() => void testConnection()}>验证本机模型</button></div>
              {probe && (
                <div className={`alert ${probe.locality_verified && probe.status === "available" ? "" : "warn"}`} role="status">
                  {probe.locality_verified && probe.status === "available" ? "已连接本机运行时。" : "未验证本机运行时。"}
                  {probe.reason && ` ${probe.reason.slice(0, 240)}`}
                  {!!probe.available_models?.length && ` 可用模型：${probe.available_models.join("、").slice(0, 360)}`}
                </div>
              )}
            </div>
          )}
          {mode === "external" && (
            <div className="stack">
              <p className="muted">使用兼容 OpenAI 的 HTTPS 服务。调用前请确认服务、上传内容和付费授权。单次预估仅用于授权校验，实际费用由服务商结算。</p>
              <div className="grid-2">
                <label className="stack settings-field muted">
                  服务地址（HTTPS）
                  <input className="field-input" disabled={blocked} value={endpoint} onChange={(event) => setEndpoint(event.target.value)} placeholder="https://api.example.com/v1" />
                </label>
                <label className="stack settings-field muted">
                  服务端模型名称
                  <input className="field-input" disabled={blocked} value={model} onChange={(event) => setModel(event.target.value)} />
                </label>
                <label className="stack settings-field muted">
                  单次调用预估费用（分）
                  <input className="field-input" type="number" min="1" step="1" disabled={blocked} value={cost} onChange={(event) => setCost(event.target.value)} />
                </label>
                <label className="stack settings-field muted">
                  API 密钥（本机钥匙串）
                  <input className="field-input" type="password" autoComplete="off" disabled={blocked || !settings.external.keychain_available} value={key} onChange={(event) => setKey(event.target.value)} placeholder={canReuseKey ? "留空保留现有密钥" : "输入此服务的 API 密钥"} />
                </label>
              </div>
              {!settings.external.keychain_available && <div className="alert warn" role="status">当前后台无法使用本机钥匙串。启用外部 API 需要可用的钥匙串。</div>}
              {settings.external.key_configured && (
                <div><button type="button" className="btn" disabled={blocked || !settings.external.keychain_available} onClick={() => void save(true)}>移除密钥并切换到离线</button></div>
              )}
            </div>
          )}
          {!localChange && <div><button className="btn btn-primary" disabled={blocked || !canSave}>{busy ? "处理中…" : "保存模型设置"}</button></div>}
        </form>
      ) : busy ? <div className="muted" role="status">正在读取模型设置…</div> : (
        <div><button type="button" className="btn" onClick={() => void load()}>重新读取模型设置</button></div>
      )}
      {settings && ((localChange && localValid) || settings.rollback || !!settings.quality?.length || comparing) && (
        <ModelComparisonView settings={settings} candidate={localChange && localValid ? normalizedLocal : null} busy={blocked}
          onBusy={setComparing} onChanged={(next) => { applySettings(next); onSaved?.(next); }} />
      )}
      {comparing && <div role="status" className="muted">正在处理模型对照与切换…</div>}
      {message && <div className="alert" role="status">{message}</div>}
      {error && <div className="alert danger" role="alert">{error}</div>}
    </section>
  );
}
