import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { api } from "../api/client";
import { App } from "../App";
import type { Artifact, Overview, TaskDetail } from "../types/linyan";

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it("runs a local first-use task, edits without confirmation, undoes, and binds batch overwrite to its preview", async () => {
  const storage = new Map<string, string>();
  vi.stubGlobal("localStorage", { getItem: (key: string) => storage.get(key) ?? null, setItem: (key: string, value: string) => storage.set(key, value) });
  vi.stubGlobal("EventSource", class { addEventListener() {} close() {} });
  const overview: Overview = {
    projects: [], tasks: [], waiting: [], skill_count: 3, memory_count: 0, persona: null,
    learning: { active_version: "", total_samples: 0, quality_samples: 0, ignored_infra: 0 },
    governor: {
      effective_activity: "idle", activities: [], manual_mode: "none", total_mem_mib: 8192,
      free_mem_mib: 4096, foreground_reserve_mib: 0, in_flight_reserved_mib: 0,
      available_new_mib: 4096, on_ac_power: true, thermal: "nominal", memory_pressure: false,
      heavy_allowed: true, light_allowed: true, burst_download_allowed: false, concurrency_tier: 1, reason: "",
    },
  };
  vi.spyOn(api, "overview").mockResolvedValue(overview);
  vi.spyOn(api, "getModelSettings").mockResolvedValue({ mode: "offline" } as Awaited<ReturnType<typeof api.getModelSettings>>);
  const addProject = vi.spyOn(api, "createProject").mockImplementation(async (title) => {
    const project = { id: "fixture", scope: "project:fixture", title };
    overview.projects = [project];
    return project;
  });
  const period = { start: "2026-10-31", end: "2026-11-02", time_zone: "America/New_York" };
  const create = vi.spyOn(api, "createTask").mockImplementation(async ({ weekly_period }) => {
    detail.task.metadata = { weekly_period };
    return { task: { id: "report" } };
  });
  const original = "# 周报\n导出 已合并 · src-1";
  const initialArtifact: Artifact = { id: "draft", version: 1, scope: "personal", kind: "markdown", title: "本周草稿", content: original, content_sha256: "digest", accepted: false, sources: ["src-1"], created_at: "2026-12-27" };
  let artifact = initialArtifact;
  let revision = 1;
  const older = { ...initialArtifact, id: "older", title: "另一份草稿" };
  const detail: TaskDetail = {
    task: { id: "report", scope: "personal", title: "周报", goal: "写周报", kind: "weekly_report", revision, status: "completed", budget_cap_cents: 0, local_only: true, created_at: "", updated_at: "" },
    artifacts: [artifact, older],
    actions: [], evidences: [], grants: [], runs: [], waiting: [],
  };
  vi.spyOn(api, "getTask").mockImplementation(async () => ({ ...detail, task: { ...detail.task, revision }, artifacts: [artifact, older], unverified_artifact_ids: artifact.content === original ? [] : [artifact.id] }));
  vi.spyOn(api, "getDraftHistory").mockImplementation(async () => ({ can_undo: artifact.content !== original, versions: artifact.version > 1 ? [initialArtifact] : [] }));
  const apply = vi.spyOn(api, "applyDraftEdits").mockImplementation(async (_, { edits }) => {
    artifact = { ...artifact, content: edits[0].content, version: artifact.version + 1 };
    return { artifacts: [artifact] };
  });
  const undo = vi.spyOn(api, "undoDraftEdit").mockImplementation(async () => {
    artifact = { ...artifact, content: original, version: artifact.version + 1 };
    return { artifact };
  });
  const preview = vi.spyOn(api, "previewDraftEdits").mockImplementation(async (_, request) => ({
    preview_token: `token-${request.edits.length}-${request.task_revision}`,
    task_revision: request.task_revision,
    changes: request.edits.map((change) => ({ ...change, title: change.artifact_id, before: original, after: change.content })),
  }));
  const revise = vi.spyOn(api, "reviseTask").mockImplementation(async (_id, goal, _local, _send, weekly) => {
    detail.task.goal = goal;
    if (weekly?.weeklyPeriod !== undefined) detail.task.metadata = { weekly_period: weekly.weeklyPeriod ?? undefined };
    revision++;
  });

  render(<App />);
  fireEvent.click(await screen.findByText("新建项目"));
  fireEvent.change(screen.getByLabelText("项目名称"), { target: { value: "青禾" } });
  fireEvent.click(screen.getByRole("button", { name: "创建项目" }));
  await waitFor(() => expect(screen.getByLabelText("当前空间")).toHaveValue("project:fixture"));
  expect(addProject).toHaveBeenCalledWith("青禾");
  fireEvent.click(screen.getByText("添加本机来源"));
  fireEvent.change(screen.getByLabelText("来源类型"), { target: { value: "folder" } });
  fireEvent.change(screen.getByLabelText("来源目录"), { target: { value: "/local/reports" } });
  fireEvent.click(screen.getByRole("button", { name: "添加来源" }));
  fireEvent.click(screen.getByRole("checkbox", { name: "文件夹 · /local/reports" }));
  fireEvent.change(screen.getByLabelText("主对话输入框"), { target: { value: "写周报" } });
  fireEvent.click(screen.getByRole("checkbox", { name: "指定日期和时区" }));
  fireEvent.change(screen.getByLabelText("开始日期"), { target: { value: period.start } });
  fireEvent.change(screen.getByLabelText("结束日期"), { target: { value: "2026-10-30" } });
  expect(screen.getByRole("button", { name: "开始处理" })).toBeDisabled();
  fireEvent.change(screen.getByLabelText("结束日期"), { target: { value: period.end } });
  fireEvent.change(screen.getByLabelText("周报时区"), { target: { value: period.time_zone } });
  fireEvent.click(screen.getByRole("button", { name: "开始处理" }));
  await screen.findByRole("button", { name: "编辑草稿" });
  expect(create).toHaveBeenCalledWith(expect.objectContaining({ auto_run: true, local_only: true, scope: "project:fixture", weekly_period: period, local_sources: [{ kind: "folder", path: "/local/reports" }] }));
  expect(screen.getByText(/2026-10-31 至 2026-11-02 · America\/New_York/)).toBeVisible();
  expect(screen.getByText("资料来源（1）")).toBeVisible();

  fireEvent.click(screen.getByRole("button", { name: "编辑草稿" }));
  fireEvent.change(screen.getByLabelText("编辑草稿正文"), { target: { value: "第一稿" } });
  fireEvent.change(screen.getByLabelText("编辑草稿正文"), { target: { value: "第二稿" } });
  fireEvent.click(screen.getByRole("button", { name: "保存草稿" }));
  expect(await screen.findByText("正文已修改，当前草稿尚未核验。")).toBeVisible();
  expect(preview).not.toHaveBeenCalled();
  expect(apply).toHaveBeenCalledWith("report", { task_revision: 1, edits: [{ artifact_id: "draft", expected_version: 1, content: "第二稿" }] });
  fireEvent.click(await screen.findByRole("button", { name: "撤销上次编辑" }));
  await waitFor(() => expect(screen.queryByText("正文已修改，当前草稿尚未核验。")).not.toBeInTheDocument());
  expect(undo).toHaveBeenCalledWith("report", { task_revision: 1, artifact_id: "draft", expected_version: 2 });

  fireEvent.click(screen.getByText("批量替换"));
  fireEvent.change(screen.getByLabelText("查找原文"), { target: { value: "导出" } });
  fireEvent.change(screen.getByLabelText("替换为"), { target: { value: "数据导出" } });
  fireEvent.click(screen.getByRole("checkbox", { name: "本周草稿 · v3" }));
  fireEvent.click(screen.getByRole("checkbox", { name: "另一份草稿 · v1" }));
  fireEvent.click(screen.getByRole("button", { name: "预览替换" }));
  await screen.findByRole("button", { name: "确认覆盖所选草稿" });
  expect(apply).toHaveBeenCalledTimes(1);
  fireEvent.click(screen.getByRole("checkbox", { name: "另一份草稿 · v1" }));
  expect(screen.queryByRole("button", { name: "确认覆盖所选草稿" })).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "预览替换" }));
  await screen.findByRole("button", { name: "确认覆盖所选草稿" });

  fireEvent.change(screen.getByLabelText("修改任务目标"), { target: { value: "别发" } });
  fireEvent.click(screen.getByRole("button", { name: "保存目标并撤销旧授权" }));
  await screen.findByText(/新目标已保存/);
  expect(revise).toHaveBeenCalledWith("report", "别发", true, true);
  expect(screen.queryByRole("button", { name: "确认覆盖所选草稿" })).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "预览替换" }));
  fireEvent.click(await screen.findByRole("button", { name: "确认覆盖所选草稿" }));
  expect(apply).toHaveBeenLastCalledWith("report", { task_revision: 2, preview_token: "token-1-2", edits: [{ artifact_id: "draft", expected_version: 3, content: "# 周报\n数据导出 已合并 · src-1" }] });
  expect(await screen.findByText("任务结果 · v4")).toBeVisible();
  expect(screen.getByText("已保存 1 份草稿的替换。")).toBeVisible();

  fireEvent.click(screen.getByRole("checkbox", { name: "指定日期和时区" }));
  fireEvent.click(screen.getByRole("button", { name: "保存修订并撤销旧授权" }));
  await screen.findByText(/任务修订已保存/);
  expect(revise).toHaveBeenLastCalledWith("report", "别发", true, true, { revision: 2, weeklyPeriod: null });
  expect(screen.getByText("周报日期 · 最近七天（UTC）")).toBeVisible();
});

it("links only registered weekly evidence and keeps Markdown editable", async () => {
  const { DraftResult } = await import("../components/DraftResult");
  const browserOpen = vi.fn();
  vi.stubGlobal("runtime", { BrowserOpenURL: browserOpen });
  vi.spyOn(api, "getDraftHistory").mockResolvedValue({ versions: [{version: 1, content: "周报", created_at: ""}], can_undo: false });
  const task: TaskDetail["task"] = {
    id: "report", revision: 1, scope: "personal", title: "周报", goal: "先列风险", kind: "weekly_report",
    status: "completed", budget_cap_cents: 0, local_only: true, created_at: "", updated_at: "",
  };
  const evidence = "[PR17](https://github.com/example/repo/pull/17)";
  const unsafe = "[其他](https://example.org/wrong) [脚本](javascript:alert(1))";
  const artifact: Artifact = {
    id: "draft", version: 1, scope: task.scope, kind: "markdown_draft", title: "周报草稿", accepted: false,
    sources: [evidence], content: `# 周报\n## 风险与待确认\n${evidence}\n${unsafe}`, content_sha256: "digest", created_at: "",
  };
  render(<DraftResult task={task} artifact={artifact} adopted={false} onRefresh={async () => {}} />);
  await screen.findByText("版本记录");
  const preview = screen.getByRole("region", { name: "任务结果预览" });
  const link = within(preview).getByRole("link", { name: "PR17" });
  expect(link).toHaveAttribute("rel", "noopener noreferrer");
  fireEvent.click(link);
  expect(browserOpen).toHaveBeenCalledWith("https://github.com/example/repo/pull/17");
  expect(within(preview).getAllByRole("link")).toHaveLength(1);
  expect(preview).toHaveTextContent(unsafe);
  fireEvent.click(screen.getByRole("button", { name: "编辑草稿" }));
  expect(screen.getByLabelText("编辑草稿正文")).toHaveValue(artifact.content);
});
