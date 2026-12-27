import { api } from "../api/client";
import type { GovernorStatus } from "../types/linyan";

interface GovernorViewProps {
  status: GovernorStatus;
  onUpdate: (next: GovernorStatus) => void;
}

const MANUAL_MODES = [
  { id: "none", label: "自动退让" },
  { id: "foreground_first", label: "前台优先" },
  { id: "pause_30m", label: "暂停后台 30 分钟" },
  { id: "away", label: "我已离开" },
];

export function GovernorView({ status, onUpdate }: GovernorViewProps) {
  const total = Math.max(status.free_mem_mib, status.foreground_reserve_mib + status.in_flight_reserved_mib + status.available_new_mib, 1);
  const reservePct = Math.round((status.foreground_reserve_mib / total) * 100);
  const inFlightPct = Math.round((status.in_flight_reserved_mib / total) * 100);
  const freePct = Math.max(0, 100 - reservePct - inFlightPct);

  const setManual = async (mode: string) => {
    const next = await api.setGovernorManual(mode);
    onUpdate(next);
  };

  return (
    <div className="stack">
      <section className="card stack">
        <div className="row">
          <div>
            <h2>前台优先</h2>
            <p className="muted">只处理粗粒度系统信号，不录屏、不录音、不读窗口标题。暂停与取消始终可用。</p>
          </div>
          <span className={`chip ${status.heavy_allowed ? "" : "warn"}`}>
            {status.heavy_allowed ? "允许重任务分批运行" : "已保护前台，暂缓重任务"}
          </span>
        </div>

        <div className={`alert ${status.heavy_allowed ? "" : "warn"}`}>
          <strong>当前结论：</strong>
          {status.reason}
        </div>

        <div>
          <div className="row">
            <strong>动态内存预留轨（可用新增 {status.available_new_mib} MiB）</strong>
            <span className="muted">
              前台预留 {status.foreground_reserve_mib} MiB · 在途 {status.in_flight_reserved_mib} MiB · 系统估计可用 {status.free_mem_mib} MiB
            </span>
          </div>
          <div className="rail" role="img" aria-label="内存预留分配">
            <div className="rail-seg-reserve" style={{ width: `${reservePct}%` }} />
            <div className="rail-seg-inflight" style={{ width: `${inFlightPct}%` }} />
            <div className="rail-seg-free" style={{ width: `${freePct}%` }} />
          </div>
          <div className="grid-3" style={{ fontSize: 13 }}>
            <div>
              <strong>重任务：</strong>
              {status.heavy_allowed ? "允许" : "已暂缓"}
            </div>
            <div>
              <strong>轻量整理：</strong>
              {status.light_allowed ? "允许" : "已暂缓"}
            </div>
            <div>
              <strong>突发下载：</strong>
              {status.burst_download_allowed ? "允许" : "已暂缓"}
            </div>
          </div>
        </div>
      </section>

        <section className="card stack">
          <h3>运行模式</h3>
          <div className="row-left">
            {MANUAL_MODES.map((m) => (
              <button
                key={m.id}
                type="button"
                className={`btn ${status.manual_mode === m.id ? "btn-primary" : ""}`}
                onClick={() => setManual(m.id)}
              >
                {m.label}
              </button>
            ))}
          </div>
          <p className="muted">即使选择「我已离开」，温度与内存压力告警仍会立即收缩后台并发。</p>
        </section>
    </div>
  );
}
