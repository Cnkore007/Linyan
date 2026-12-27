import { afterEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import { formatCents, taskStatusLabel } from "../api/client";
import { HomeView } from "../components/HomeView";
import { GovernorView } from "../components/GovernorView";
import { SystemView } from "../components/SystemView";
import type { GovernorStatus, Overview } from "../types/linyan";

const sampleGovernor: GovernorStatus = {
  effective_activity: "movie",
  activities: ["movie"],
  manual_mode: "none",
  total_mem_mib: 16384,
  free_mem_mib: 11264,
  foreground_reserve_mib: 4096,
  in_flight_reserved_mib: 1024,
  available_new_mib: 6144,
  on_ac_power: true,
  thermal: "nominal",
  memory_pressure: false,
  heavy_allowed: false,
  light_allowed: true,
  burst_download_allowed: false,
  concurrency_tier: 0,
  reason: "观影保护：暂缓重推理、大模型加载与大文件读写",
};

const sampleOverview: Overview = {
  persona: { id: "p1", name: "小禾", style: "简洁", tone: "直接", interrupt_rule: "仅必要时打断" },
  projects: [{ id: "pr1", title: "青禾", scope: "project:qinghe" }],
  tasks: [
    {
      id: "t1",
      scope: "project:qinghe",
      title: "青禾客户周报",
      goal: "整理本周改动，先别发",
      kind: "weekly_report",
      revision: 1,
      status: "waiting_user",
      budget_cap_cents: 0,
      local_only: true,
      created_at: "2026-12-27T00:00:00Z",
      updated_at: "2026-12-27T00:00:00Z",
    },
  ],
  waiting: [
    {
      id: "w1",
      task_id: "t1",
      scope: "project:qinghe",
      kind: "reconcile_receipt",
      title: "历史同步请求状态未知",
      detail: "不会自动重放",
      resolved: false,
      created_at: "2026-12-27T00:00:00Z",
    },
  ],
  memory_count: 3,
  skill_count: 3,
  sect_count: 2,
  governor: sampleGovernor,
  learning: { active_version: "baseline-v1", total_samples: 0, quality_samples: 0, ignored_infra: 0 },
};

describe("Linyan workbench core UI", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("formats cents and task status labels accurately", () => {
    expect(formatCents(0)).toBe("¥0.00");
    expect(formatCents(40150)).toBe("¥401.50");
    expect(taskStatusLabel("waiting_user")).toBe("等你确认");
  });

  it("renders restrained HomeView with waiting queue and task controls", () => {
    render(
      <HomeView
        overview={sampleOverview}
        onCreateTask={async () => {}}
        onOpenTask={() => {}}
        onPauseTask={async () => {}}
        onCancelTask={async () => {}}
        onResolveWaiting={async () => {}}
        onSeedDemo={async () => {}}
      />
    );
    expect(screen.getByText(/永久免费/)).toBeInTheDocument();
    expect(screen.getByText(/等你处理（1）/)).toBeInTheDocument();
    expect(screen.getByText("历史同步请求状态未知")).toBeInTheDocument();
    expect(screen.getByText("青禾客户周报")).toBeInTheDocument();
    expect(screen.getByText("展开工作台")).toBeInTheDocument();
  });

  it("displays foreground protection reason and reserve breakdown in GovernorView", () => {
    render(<GovernorView status={sampleGovernor} onUpdate={() => {}} />);
    expect(screen.getByText(/观影保护/)).toBeInTheDocument();
    expect(screen.getByText(/可用新增 6144 MiB/)).toBeInTheDocument();
  });

  it("renders SystemView with device privacy note, MCP catalog, and eval cases", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.includes("/api/policy/history") || url.includes("/api/sect/expiring")) {
        return new Response("[]", { status: 200, headers: { "Content-Type": "application/json" } });
      }
      return new Response("{}", { status: 404, headers: { "Content-Type": "application/json" } });
    });

    render(
      <SystemView
        profile={{
          os: "darwin",
          arch: "arm64",
          num_cpu: 8,
          total_mem_mib: 16384,
          memory_tier: "16GB",
          free_disk_gib: 120,
          has_deterministic_engine: true,
          no_hardware_serial: true,
          collected_at: "2026-12-27T00:00:00Z",
        }}
        benchmarks={[]}
        mcpTools={[
          { server_id: "builtin-local", name: "read_local_commits", description: "read commits", read_only: true },
        ]}
        evalCases={[
          { id: "eval-1", version: 1, scope: "project:qinghe", kind: "weekly_report", input: "无发布回执" },
        ]}
        onRefresh={async () => {}}
      />
    );
    await waitFor(() => {
      expect(screen.getByText(/无硬件序列号/)).toBeInTheDocument();
      expect(screen.getByText("read_local_commits")).toBeInTheDocument();
      expect(screen.getByText("eval-1")).toBeInTheDocument();
      expect(screen.getByText(/暂未提供原生信号接口/)).toBeInTheDocument();
    });
  });
});
