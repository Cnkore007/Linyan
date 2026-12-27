import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { SystemView } from "../components/SystemView";
import { SectView } from "../components/SectView";
import type {
  BaselineMatrix,
  ExpiringQuotaReminder,
  LocalLLMProbeResult,
  NativeSignals,
  PolicyHistoryEntry,
} from "../types/linyan";

const sampleNative: NativeSignals = {
  thermal: "fair",
  memory_pressure: false,
  on_ac_power: true,
  low_power_mode: false,
  audio_output_active: true,
  eco_qos_supported: false,
  source: "darwin_pmset",
  observed_at: "2026-12-27T05:00:00Z",
};

const sampleBaseline: BaselineMatrix = {
  device_tier: "16GB",
  os: "darwin",
  arch: "arm64",
  total_mem_mib: 16384,
  generated_at: "2026-12-27T05:00:00Z",
  contains_fabricated_metrics: false,
  rows: [
    {
      tier: "8GB",
      target_device: false,
      recommended_reserve_mib: 2560,
      max_heavy_concurrency: 1,
      measured_bench_count: 0,
      passed_bench_count: 0,
      synthetic_bench_status: "real_device_pending",
      frame_drop_rate: { name: "frame_drop_rate", status: "real_device_pending", value: null, unit: "%" },
      input_latency_p95_ms: { name: "input_latency_p95_ms", status: "real_device_pending", value: null, unit: "ms" },
    },
    {
      tier: "16GB",
      target_device: true,
      recommended_reserve_mib: 4096,
      max_heavy_concurrency: 2,
      measured_bench_count: 2,
      passed_bench_count: 2,
      best_latency_ms: 14,
      peak_mem_mib: 96,
      synthetic_bench_status: "measured",
      frame_drop_rate: { name: "frame_drop_rate", status: "real_device_pending", value: null, unit: "%" },
      input_latency_p95_ms: { name: "input_latency_p95_ms", status: "real_device_pending", value: null, unit: "ms" },
    },
    {
      tier: "24GB+",
      target_device: false,
      recommended_reserve_mib: 6144,
      max_heavy_concurrency: 2,
      measured_bench_count: 0,
      passed_bench_count: 0,
      synthetic_bench_status: "real_device_pending",
      frame_drop_rate: { name: "frame_drop_rate", status: "real_device_pending", value: null, unit: "%" },
      input_latency_p95_ms: { name: "input_latency_p95_ms", status: "real_device_pending", value: null, unit: "ms" },
    },
  ],
};

const sampleExpiring: ExpiringQuotaReminder[] = [
  {
    entitlement_id: "ent-1",
    provider: "demo-provider",
    product: "api-credits",
    quota_pool_id: "pool-dec",
    remaining_units: null,
    unit_name: "credits",
    expires_at: "2026-12-30T00:00:00Z",
    remaining_time: 72 * 3600 * 1_000_000_000,
    never_auto_consume: true,
    message: "demo-provider / api-credits（池 pool-dec）即将到期，实时余额未知；仅作提醒，不会自动消耗。",
  },
];

const initialHistory: PolicyHistoryEntry[] = [
  {
    id: "ph-1",
    policy_id: "policy-project:qinghe",
    scope: "project:qinghe",
    version: 1,
    policy: {
      id: "policy-project:qinghe",
      scope: "project:qinghe",
      version: 1,
      allow_upload: false,
      allow_paid_call: false,
      allow_download: false,
      local_only: true,
      budget_cap_cents: 0,
      updated_at: "2026-12-27T01:00:00Z",
    },
    snapshot_json: "{}",
    snapshot_sha256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    actor: "user",
    reason: "初始严格本地策略",
    created_at: "2026-12-27T01:00:00Z",
  },
  {
    id: "ph-2",
    policy_id: "policy-project:qinghe",
    scope: "project:qinghe",
    version: 2,
    policy: {
      id: "policy-project:qinghe",
      scope: "project:qinghe",
      version: 2,
      allow_upload: true,
      allow_paid_call: false,
      allow_download: false,
      local_only: false,
      budget_cap_cents: 0,
      updated_at: "2026-12-27T02:00:00Z",
    },
    snapshot_json: "{}",
    snapshot_sha256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
    actor: "user",
    reason: "临时允许评估外发",
    created_at: "2026-12-27T02:00:00Z",
  },
];

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

describe("SystemView and SectView M3 integrations", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("renders native signals, baseline matrix real_device_pending badges, and never_auto_consume reminders", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.includes("/api/governor/native")) return jsonResponse(sampleNative);
      if (url.includes("/api/device/baseline")) return jsonResponse(sampleBaseline);
      if (url.includes("/api/sect/expiring")) return jsonResponse(sampleExpiring);
      if (url.includes("/api/policy/history")) return jsonResponse(initialHistory);
      return jsonResponse({}, 404);
    });

    render(
      <SystemView
        profile={null}
        benchmarks={[]}
        mcpTools={[]}
        evalCases={[]}
        onRefresh={async () => {}}
      />
    );

    await waitFor(() => {
      expect(screen.getByText(/轻度偏热/)).toBeInTheDocument();
    });
    expect(screen.getByText(/检测到播放中/)).toBeInTheDocument();
    expect(screen.getByText(/不做录屏或窗口标题抓取/)).toBeInTheDocument();

    // Baseline matrix shows all 3 tiers and marks unmeasured real-device metrics as 待真机实测
    expect(screen.getByText("8GB")).toBeInTheDocument();
    expect(screen.getByText("16GB")).toBeInTheDocument();
    expect(screen.getByText("24GB+")).toBeInTheDocument();
    expect(screen.getByText(/通过 2\/2/)).toBeInTheDocument();
    expect(screen.getByText(/零虚构指标/)).toBeInTheDocument();
    expect(screen.getAllByText("待真机实测").length).toBeGreaterThanOrEqual(6);

    // Expiring quota reminders always display 绝不自动消耗 and unknown balance honestly
    expect(screen.getAllByText("绝不自动消耗").length).toBeGreaterThanOrEqual(2);
    expect(screen.getByText(/未知（不虚构余额）/)).toBeInTheDocument();

    expect(fetchMock).toHaveBeenCalled();
  });

  it("triggers policy rollback with reason and refreshes immutable history", async () => {
    let historyCalls = 0;
    const rolledBackEntry: PolicyHistoryEntry = {
      ...initialHistory[0],
      id: "ph-3",
      version: 3,
      policy: { ...initialHistory[0].policy, version: 3 },
      reason: "撤销外发权限",
      rollback_from_version: 1,
      snapshot_sha256: "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
      created_at: "2026-12-27T03:00:00Z",
    };

    const fetchMock = vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.includes("/api/governor/native")) return jsonResponse(sampleNative);
      if (url.includes("/api/device/baseline")) return jsonResponse(sampleBaseline);
      if (url.includes("/api/sect/expiring")) return jsonResponse([]);
      if (url.includes("/api/policy/history")) {
        historyCalls += 1;
        return jsonResponse(historyCalls === 1 ? initialHistory : [...initialHistory, rolledBackEntry]);
      }
      if (url.includes("/api/policy/rollback") && init?.method === "POST") {
        return jsonResponse({ policy: rolledBackEntry.policy, entry: rolledBackEntry });
      }
      return jsonResponse({}, 404);
    });

    render(
      <SystemView
        profile={null}
        benchmarks={[]}
        mcpTools={[]}
        evalCases={[]}
        onRefresh={async () => {}}
      />
    );

    const rollbackBtn = await screen.findByRole("button", { name: "回滚至 v1" });
    fireEvent.click(rollbackBtn);

    const reasonInput = screen.getByLabelText("回滚原因");
    fireEvent.change(reasonInput, { target: { value: "撤销外发权限" } });
    fireEvent.click(screen.getByRole("button", { name: "确认回滚" }));

    await waitFor(() => {
      expect(screen.getByText(/回滚为新版本 v3/)).toBeInTheDocument();
    });

    const rollbackCall = fetchMock.mock.calls.find(([u]) => String(u).includes("/api/policy/rollback"));
    expect(rollbackCall).toBeDefined();
    expect(JSON.parse(String(rollbackCall?.[1]?.body))).toEqual({
      scope: "project:qinghe",
      target_version: 1,
      reason: "撤销外发权限",
    });
    expect(screen.getByText(/回滚自 v1/)).toBeInTheDocument();
  });

  it("displays honest rejection reason when probing a non-local or cloud model", async () => {
    const rejected: LocalLLMProbeResult = {
      runtime: "ollama",
      endpoint: "http://127.0.0.1:11434",
      status: "rejected_non_local",
      model: "llama3:cloud",
      latency_ms: 0,
      locality_verified: false,
      reason: 'model "llama3:cloud" rejected due to cloud/proxy marker ":cloud"',
      probed_at: "2026-12-27T05:00:00Z",
    };

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.includes("/api/device/local-llm/probe")) return jsonResponse(rejected);
      return jsonResponse({}, 404);
    });

    render(
      <SystemView
        profile={null}
        benchmarks={[]}
        mcpTools={[]}
        evalCases={[]}
        onRefresh={async () => {}}
      />
    );

    fireEvent.change(screen.getByLabelText("可选模型名"), { target: { value: "llama3:cloud" } });
    fireEvent.click(screen.getByRole("button", { name: "探测回环端点" }));

    await waitFor(() => {
      expect(screen.getByText(/locality_verified: 未验证/)).toBeInTheDocument();
    });
    expect(screen.getByText(/rejected_non_local/)).toBeInTheDocument();
    expect(screen.getByText(/cloud\/proxy marker/)).toBeInTheDocument();
  });

  it("renders concise expiring-quota banner in SectView with never_auto_consume notice", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.includes("/api/sect/expiring")) return jsonResponse(sampleExpiring);
      return jsonResponse({}, 404);
    });

    render(<SectView entitlements={[]} />);

    await waitFor(() => {
      expect(screen.getByLabelText("快过期额度提醒")).toBeInTheDocument();
    });
    expect(screen.getByText("绝不自动消耗")).toBeInTheDocument();
  });
});
