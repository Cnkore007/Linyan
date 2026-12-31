import { afterEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { App } from "../App";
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
  governor: sampleGovernor,
  learning: { active_version: "baseline-v1", total_samples: 0, quality_samples: 0, ignored_infra: 0 },
};

describe("Linyan workbench core UI", () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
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
      />
    );
    expect(screen.queryByText(/永久免费|费用上限|预算上限/)).not.toBeInTheDocument();
    expect(screen.getByText(/等你处理（1）/)).toBeInTheDocument();
    expect(screen.getByText("历史同步请求状态未知")).toBeInTheDocument();
    expect(screen.getByText("青禾客户周报")).toBeInTheDocument();
    expect(screen.getByText("查看详情")).toBeInTheDocument();
  });

  it("opens the workbench when an older daemon returns null for empty lists", async () => {
    const storage = new Map<string, string>();
    vi.stubGlobal("localStorage", { getItem: (key: string) => storage.get(key) ?? null, setItem: (key: string, value: string) => storage.set(key, value) });
    vi.stubGlobal("EventSource", class {
      addEventListener() {}
      close() {}
    });
    vi.spyOn(globalThis, "fetch").mockImplementation(async (path) => {
      const payload = path === "/api/overview" ? { ...sampleOverview, projects: null, tasks: null, waiting: null, persona: null, memory_count: 0 } : { mode: "offline" };
      return new Response(JSON.stringify(payload), { status: 200 });
    });
    render(<App />);
    expect(await screen.findByLabelText("主对话输入框")).toHaveValue("");
    expect(screen.getByText("添加本机来源")).toBeVisible();
    expect(screen.getByRole("button", { name: "从备份恢复" })).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "跳过引导" }));
    expect(screen.queryByRole("button", { name: "跳过引导" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "新手引导" }));
    expect(await screen.findByText("检测结果与权限")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "跳过引导" }));
    expect(screen.getByLabelText("主对话输入框")).toHaveValue("");
    expect(screen.queryByText("载入示例任务")).toBeNull();
    expect(await screen.findByText(/暂无任务/)).toBeInTheDocument();
    expect(screen.getByLabelText("主对话输入框")).toBeInTheDocument();
  });

  it("collapses only after native audio starts and stages voice drafts without writing tasks or memory", async () => {
    vi.stubGlobal("EventSource", class {
      addEventListener() {}
      close() {}
    });
    let onDraft: (() => void) | undefined;
    let onAction: ((action: string) => void) | undefined;
    const idle = { active: false, ready: false, status: "", hasDraft: false };
    let onSession: ((state: typeof idle) => void) | undefined;
    let pending = { id: "", text: "" };
    const open = vi.fn(async () => {});
    vi.stubGlobal("go", { main: { DesktopLiveScreen: {
      GetLiveScreenStatus: async () => ({ supported: true, installed: true, message: "" }),
      OpenLiveScreen: open,
      GetLiveScreenSession: async () => idle,
      GetLiveScreenDraft: async () => pending,
      DismissLiveScreenDraft: async (id: string) => {
        if (pending.id !== id) return false;
        pending = { id: "", text: "" };
        return true;
      },
    } } });
    vi.stubGlobal("runtime", { EventsOnMultiple: (event: string, callback: (payload?: unknown) => void) => {
      if (event === "linyan:live-session") {
        onSession = callback;
        return () => { onSession = undefined; };
      }
      if (event === "linyan:live-app-action") {
        onAction = callback;
        return () => { onAction = undefined; };
      }
      if (event !== "linyan:live-screen-draft") return () => {};
      onDraft = callback;
      return () => { onDraft = undefined; };
    } });
    const fetch = vi.spyOn(globalThis, "fetch").mockImplementation(async (path) => new Response(JSON.stringify(
      path === "/api/overview" ? sampleOverview : { mode: "offline", nodes: [], edges: [], tombstones: [] },
    ), { status: 200 }));

    render(<App />);
    const launch = await screen.findByRole("button", { name: "本地语音指令" });
    expect(open).not.toHaveBeenCalled();
    const collapse = vi.fn();
    window.addEventListener("linyan:collapse", collapse, { once: true });
    fireEvent.click(launch);
    await waitFor(() => expect(open).toHaveBeenCalledWith(false, false, false));
    act(() => onSession?.({ ...idle, active: true }));
    expect(collapse).not.toHaveBeenCalled();
    act(() => onSession?.({ ...idle, status: "无法启动麦克风。" }));
    expect(screen.getByText("无法启动麦克风。")).toBeVisible();
    expect(collapse).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "同意并开启 Magpie 语音对话" }));
    await waitFor(() => expect(open).toHaveBeenNthCalledWith(2, true, false, false));
    act(() => onSession?.({ ...idle, active: true, ready: true }));
    expect(collapse).toHaveBeenCalledTimes(1);
    const expand = vi.fn();
    window.addEventListener("linyan:expand", expand, { once: true });
    act(() => onAction?.("memory"));
    expect(await screen.findByPlaceholderText("输入想让灵衍记住的内容")).toBeInTheDocument();
    expect(expand).toHaveBeenCalledTimes(1);
    act(() => onAction?.("home"));
    const goal = screen.getByLabelText("主对话输入框");
    fireEvent.change(goal, { target: { value: "已有草稿" } });
    await act(async () => {
      pending = { id: "task-draft", text: "实时视听任务" };
      onDraft?.();
    });
    expect(goal).toHaveValue("已有草稿");
    fireEvent.click(screen.getByRole("button", { name: "加入任务输入框" }));
    await waitFor(() => expect(goal).toHaveValue("已有草稿\n实时视听任务"));
    expect(screen.getByLabelText("仅本机处理")).toBeChecked();

    await act(async () => {
      pending = { id: "memory-draft", text: "待确认的实时视听记忆" };
      onDraft?.();
    });
    fireEvent.click(screen.getByRole("button", { name: "填入记忆草稿" }));
    expect(await screen.findByPlaceholderText("输入想让灵衍记住的内容")).toHaveValue("待确认的实时视听记忆");
    expect(fetch.mock.calls.some(([, init]) => init?.method === "POST")).toBe(false);
  });

  it("binds an explicitly approved external run to the displayed model settings revision", async () => {
    vi.stubGlobal("EventSource", class {
      addEventListener() {}
      close() {}
    });
    const fetch = vi.spyOn(globalThis, "fetch").mockImplementation(async (path) => {
      const replies: Record<string, unknown> = {
        "/api/overview": sampleOverview,
        "/api/settings/models": {
          mode: "external",
          external: { endpoint: "https://model.example", model: "test-model", cost_per_call_cents: 5, key_configured: true, keychain_available: true, settings_revision: "rev-fixture" },
        },
        "/api/tasks": { id: "approval-task" },
        "/api/tasks/approval-task": {
          task: { ...sampleOverview.tasks[0], id: "approval-task", kind: "general", status: "pending", local_only: false, budget_cap_cents: 15 },
          runs: [], artifacts: [], actions: [], evidences: [], grants: [], waiting: [],
        },
        "/api/tasks/approval-task/external-preview": {
          approval_token: "approval-fixture", task_revision: 1, settings_revision: "rev-fixture", endpoint: "https://model.example",
          model: "test-model", prompt: "帮我起草一段简介", budget_cap_cents: 15, estimated_cost_cents: 5,
          step: "planning", operation_id: "planning-op", purpose: "规划当前任务", fields: [{ name: "任务文字", value: "帮我起草一段简介" }],
        },
        "/api/tasks/approval-task/run": {},
      };
      return new Response(JSON.stringify(replies[String(path)]), { status: 200 });
    });
    render(<App />);
    const goal = await screen.findByLabelText("主对话输入框");
    expect(screen.queryByText(/账号与订阅|永久免费/)).not.toBeInTheDocument();
    fireEvent.change(goal, { target: { value: "帮我起草一段简介" } });
    fireEvent.click(screen.getByLabelText("仅本机处理"));
    expect(fetch.mock.calls.some(([url]) => url === "/api/tasks")).toBe(false);
    fireEvent.click(await screen.findByRole("button", { name: "查看外部调用" }));
    fireEvent.click(await screen.findByRole("button", { name: "预览上传内容与费用" }));
    expect(await screen.findByText("用途 · 规划当前任务")).toBeVisible();
    const upload = await screen.findByLabelText(/允许向以上服务上传/);
    const paid = screen.getByLabelText(/允许调用一次/);
    const confirm = screen.getByRole("button", { name: "确认并调用" });
    expect(upload).not.toBeChecked();
    expect(paid).not.toBeChecked();
    fireEvent.click(upload);
    expect(confirm).toBeDisabled();
    fireEvent.click(paid);
    fireEvent.click(confirm);
    await waitFor(() => expect(fetch.mock.calls.some(([url]) => url === "/api/tasks/approval-task/run")).toBe(true));
    const create = fetch.mock.calls.find(([url]) => url === "/api/tasks");
    const run = fetch.mock.calls.find(([url]) => url === "/api/tasks/approval-task/run");
    expect(JSON.parse(String(create?.[1]?.body))).toMatchObject({ auto_run: false, budget_cap_cents: 15, local_only: false });
    const preview = fetch.mock.calls.find(([url]) => url === "/api/tasks/approval-task/external-preview");
    expect(JSON.parse(String(preview?.[1]?.body))).toEqual({ budget_cap_cents: 15, step: "planning" });
    expect(JSON.parse(String(run?.[1]?.body))).toEqual({
      PreferredEngineID: "configured-external",
      AllowUpload: true,
      AllowPaidCall: true,
      BudgetCapCents: 15,
      ExpectedModelSettingsRevision: "rev-fixture",
      ExternalApprovalToken: "approval-fixture",
      external_step: "planning",
    });
  });

  it("displays foreground protection reason and reserve breakdown in GovernorView", () => {
    render(<GovernorView status={sampleGovernor} onUpdate={() => {}} />);
    expect(screen.getByText(/观影保护/)).toBeInTheDocument();
    expect(screen.getByText(/可用新增 6144 MiB/)).toBeInTheDocument();
  });

  it("renders SystemView with device privacy note, MCP catalog, and eval cases", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.includes("/api/policy/history")) {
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
