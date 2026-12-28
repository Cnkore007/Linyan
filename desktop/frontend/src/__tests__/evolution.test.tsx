import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { EvolutionWorkspace } from "../components/EvolutionReview";

const tasks = [
  { id: "dev", title: "开发周报", revision: 4, week: "2026-10-05", group: 1 },
  { id: "hold-a", title: "核验甲周报", revision: 2, week: "2026-10-12", group: 1 },
  { id: "hold-b", title: "核验乙周报", revision: 3, week: "2026-10-19", group: 1 },
  { id: "other", title: "另一客户周报", revision: 1, week: "2026-10-26", group: 2 },
];

function json(data: unknown) {
  return new Response(JSON.stringify(data), { headers: { "Content-Type": "application/json" } });
}

function expand(label: string) {
  const details = screen.getByText(label).closest("details")!;
  details.open = true;
  fireEvent(details, new Event("toggle"));
}

afterEach(() => vi.restoreAllMocks());

it("separately confirms exact model evidence and the candidate replay, and discards old model consent", async () => {
  const expiry = new Date(Date.now() + 60_000).toISOString();
  const fetch = vi.spyOn(globalThis, "fetch").mockImplementation(async (path, init) => {
    switch (path) {
      case "/api/evolution?project_id=weekly": return json({ tasks, replays: [{
        id: "imported-history", state: "archived", historical_state: "provisional", decision: "eligible",
        selected: "general", variants: [], created_at: "2026-10-20T12:00:00Z",
      }] });
      case "/api/evolution/proposals/models": return json({ models: [{ id: "first", label: "第一模型" }, { id: "second", label: "第二模型" }] });
      case "/api/evolution/proposals/preview": {
        const input = JSON.parse(String(init?.body));
        return json({ preview_token: `preview-${input.model_id}`, expires_at: expiry, model_id: input.model_id, evidence: {
          development_cases: 1, verification_cases: 1, rework_cases: 0, change_rows: 10,
          pending_rows: 5, conflict_rows: 1, checked_jobs: 42, release_receipts: 2,
        } });
      }
      case "/api/evolution/proposals": return json({ proposal_token: "generated-second", expires_at: expiry, candidates: [
        { kind: "general", type: "workflow_template", operation: "review_risks", digest: "one" },
        { kind: "domain", type: "skill_revision", operation: "risk_first", digest: "two" },
      ] });
      case "/api/evolution/replay": return new Response(JSON.stringify({ error: "候选许可已过期" }), { status: 409 });
      default: throw new Error(`Unexpected request: ${String(path)}`);
    }
  });
  render(<EvolutionWorkspace projects={[{ id: "weekly", title: "周报项目", scope: "project:weekly" }]} />);
  expand("项目复盘");
  fireEvent.change(await screen.findByRole("combobox", { name: /开发周报/ }), { target: { value: "development" } });
  expand(screen.getByText(/复盘 ·.*已归档/).textContent!);
  expect(screen.getByText("曾试用 · 传承记录仅供查阅。")).toBeVisible();
  expect(screen.queryByRole("button", { name: /确认试用|回滚试用/ })).not.toBeInTheDocument();
  expect(screen.getByRole("combobox", { name: /另一客户周报/ })).toBeDisabled();
  fireEvent.change(screen.getByRole("combobox", { name: /核验甲周报/ }), { target: { value: "holdout" } });
  fireEvent.change(screen.getByRole("combobox", { name: /核验乙周报/ }), { target: { value: "holdout" } });
  expand("用本机模型提出修订");
  const models = await screen.findByRole("combobox", { name: "提案模型" });
  fireEvent.change(models, { target: { value: "first" } });
  fireEvent.click(screen.getByRole("button", { name: "预览模型输入" }));
  expect(await screen.findByText("42")).toBeInTheDocument();
  const allowModel = /同意把这次预览中的汇总计数/;
  expect(screen.getByRole("button", { name: "生成候选修订" })).toBeDisabled();
  fireEvent.click(screen.getByRole("checkbox", { name: allowModel }));
  fireEvent.change(models, { target: { value: "second" } });
  expect(screen.queryByRole("button", { name: "生成候选修订" })).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "预览模型输入" }));
  const generate = await screen.findByRole("button", { name: "生成候选修订" });
  expect(generate).toBeDisabled();
  fireEvent.click(screen.getByRole("checkbox", { name: allowModel }));
  fireEvent.click(generate);
  expect(await screen.findByText(/加入风险复核步骤/)).toBeInTheDocument();
  const replay = screen.getByRole("button", { name: "复盘模型候选" });
  expect(replay).toBeDisabled();
  fireEvent.click(screen.getByRole("checkbox", { name: /同意用所选开发与留出样本/ }));
  fireEvent.click(replay);
  const selection = { project_id: "weekly", development_task_ids: ["dev"], holdout_task_ids: ["hold-a", "hold-b"], expected_revisions: { dev: 4, "hold-a": 2, "hold-b": 3 } };
  const post = fetch.mock.calls.filter(([, init]) => init?.method === "POST");
  expect(post.map(([path, init]) => [path, JSON.parse(String(init?.body))])).toEqual([
    ["/api/evolution/proposals/preview", { ...selection, model_id: "first" }],
    ["/api/evolution/proposals/preview", { ...selection, model_id: "second" }],
    ["/api/evolution/proposals", { preview_token: "preview-second", confirmed: true }],
    ["/api/evolution/replay", { ...selection, proposal_token: "generated-second", confirmed: true }],
  ]);
  expect(await screen.findByRole("button", { name: "刷新复盘记录" })).toBeEnabled();
  await waitFor(() => expect(screen.queryByRole("button", { name: "复盘模型候选" })).not.toBeInTheDocument());
  expect(screen.getByRole("button", { name: "运行内置方案复盘" })).toBeDisabled();
});
