import { expect, it, vi } from "vitest";
import { adapt } from "../appearance/adapt";
import { api } from "../api/client";

it("respects existing onboarding progress and does not mark a failed probe complete", async () => {
  const store = new Map([["linyan.adapt.confirmed.v2", "done"]]);
  vi.stubGlobal("localStorage", {
    getItem: (k: string) => store.get(k),
    setItem: (k: string, v: string) => store.set(k, v),
  });
  const getDevice = vi
    .spyOn(api, "getDevice")
    .mockRejectedValue(new Error("offline"));
  const panel = document.createElement("section");
  panel.innerHTML =
    "<strong></strong><small></small><div><button></button><button></button></div>";
  const progress = vi.fn();
  const run = () => adapt(panel, progress, vi.fn());
  try {
    expect(await run()).toBe(false);
    expect(getDevice).not.toHaveBeenCalled();
    store.clear();
    store.set("linyan.onboarding.v1", "done");
    store.set("linyan.adapt.v1", "done");
    const result = run();
    await vi.waitFor(() => expect(panel.textContent).toContain("重试"));
    panel.querySelectorAll("button")[1].click();
    expect(await result).toBe(true);
    expect(store.has("linyan.adapt.confirmed.v2")).toBe(false);
    expect(store.get("linyan.onboarding.v1")).toBe("done");
    expect(progress).toHaveBeenCalledWith(0);
    expect(progress).not.toHaveBeenCalledWith(1);
  } finally {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  }
});

it("counts every percent, shows only stage titles and gathers after 100", async () => {
  vi.useFakeTimers();
  const panel = document.createElement("section");
  panel.innerHTML =
    "<header><strong></strong><small></small></header><div><button></button><button></button></div>";
  const ticks: number[] = [];
  const labels = new Set<string>();
  vi.spyOn(api, "getDevice").mockResolvedValue({
    profile: {
      os: "darwin",
      arch: "arm64",
      num_cpu: 8,
      total_mem_mib: 8192,
      memory_tier: "",
      free_disk_gib: 80,
      has_deterministic_engine: false,
      no_hardware_serial: true,
      collected_at: "",
    },
    benchmarks: null,
  });
  vi.spyOn(api, "getAgents").mockResolvedValue([]);
  const check = vi
    .spyOn(api, "checkConnectivity")
    .mockResolvedValue({ github: true, ollama: false });
  vi.spyOn(api, "getSetup").mockResolvedValue({
    network_available: false,
    agents: [],
    runtimes: [],
    skills: 3,
    model_state: "absent",
    ollama_ready: false,
  });
  vi.stubGlobal("localStorage", { setItem: vi.fn() });
  try {
    const result = adapt(
      panel,
      (value, label, gather) => {
        if (!label) return;
        if (!gather) ticks.push(Math.round(value * 100));
        labels.add(panel.querySelector("small")!.textContent!);
      },
      vi.fn(),
      true,
    );
    await vi.runAllTimersAsync();
    expect(ticks).toEqual(Array.from({ length: 101 }, (_, i) => i));
    expect(check).toHaveBeenCalledOnce();
    expect([...labels]).toEqual([
      "正在检查系统信息",
      "正在检查网络环境",
      "正在检查系统依赖",
      "正在检查 Agent 工具",
      "最后准备",
      "检测完成",
    ]);
    expect(panel.querySelector("button")!.hidden).toBe(true);
    expect(panel.querySelectorAll("button")[1].textContent).toBe("检测完成");
    expect(panel.querySelector("header")!.textContent).toBe("检测完成");
    panel.querySelectorAll("button")[1].click();
    await vi.runAllTimersAsync();
    expect(await result).toBe(true);
  } finally {
    vi.useRealTimers();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  }
});
