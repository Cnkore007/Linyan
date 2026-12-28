import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryView } from "../components/MemoryView";
import { ModelComparisonView } from "../components/ModelComparisonView";
import { SkillVersionReview } from "../components/SkillVersionReview";
import type { MemoryNode, ModelSettings, Skill } from "../types/linyan";

const skill: Skill = {
  id: "review", name: "周报核验", version: "1.0.0", scope: "personal", description: "核对周报",
  body: "逐条核验来源", enabled: true, offline_capable: true, scripts_disabled: true,
};
const node: MemoryNode = {
  id: "memo", title: "项目方向", scope: "project:one", text: "核验正式批准的项目方向",
  version: 1, kind: "semantic", confirmed: true, updated_at: "2026-09-01T00:00:00Z",
};

function json(data: unknown) {
  return new Response(JSON.stringify(data), { headers: { "Content-Type": "application/json" } });
}

afterEach(() => vi.restoreAllMocks());

describe("long-term asset review", () => {
  it("requires reviewing each exact version transition and can switch back across branches", async () => {
    const refresh = vi.fn(async () => {});
    const fetch = vi.spyOn(globalThis, "fetch").mockImplementation(async (_path, options) => {
      if (options?.method === "POST") return json({ ok: true });
      return json({ current_digest: "initial", versions: [
        { digest: "initial", skill },
        { digest: "incoming", imported: true, skill: { ...skill, version: "1.0.0", body: "单独核验每条发布回执" } },
      ] });
    });
    render(<SkillVersionReview skill={skill} onClose={() => {}} onRefresh={refresh} />);
    expect(await screen.findByText("单独核验每条发布回执")).toBeInTheDocument();
    const trial = screen.getByRole("button", { name: "试用此版本" });
    expect(trial).toBeDisabled();
    fireEvent.click(screen.getByRole("checkbox"));
    fireEvent.click(trial);
    expect(fetch.mock.calls[1][0]).toBe("/api/skills/review/versions/activate");
    expect(JSON.parse(String(fetch.mock.calls[1][1]?.body))).toEqual({ digest: "incoming", expected_current_digest: "initial", confirmed: true });
    expect(await screen.findByRole("button", { name: "回滚到此版本" })).toBeDisabled();
    fireEvent.click(screen.getByRole("checkbox"));
    fireEvent.click(screen.getByRole("button", { name: "回滚到此版本" }));
    expect(JSON.parse(String(fetch.mock.calls[2][1]?.body))).toEqual({ digest: "initial", expected_current_digest: "incoming", confirmed: true });
    await waitFor(() => expect(refresh).toHaveBeenCalledTimes(2));
  });

  it("requires a new model comparison after changing the candidate", async () => {
    const settings: ModelSettings = {
      mode: "local",
      local: { runtime: "ollama", endpoint: "http://127.0.0.1:11434", model: "original" },
      external: { endpoint: "", model: "", cost_per_call_cents: 0, key_configured: false, keychain_available: true },
    };
    const candidate = { ...settings.local, model: "candidate" };
    const sample = { task_id: "weekly", artifact_id: "draft", version: 2 };
    const outcome = { passed: true, checks: { rules: true, evidence: true, plan: true, negative_instructions: true } };
    const fetch = vi.spyOn(globalThis, "fetch").mockImplementation(async (path) => {
      if (path === "/api/settings/models/comparison-samples") return json({ samples: [{ ...sample, title: "已采纳周报", scope: "project:one", group: "one" }] });
      if (path === "/api/settings/models/compare") return json({ comparison_id: "compared", eligible: true, samples: [{ sample, old: outcome, candidate: outcome }] });
      throw new Error(`Unexpected request: ${String(path)}`);
    });
    const props = { settings, busy: false, onBusy: vi.fn(), onChanged: vi.fn() };
    const { rerender } = render(<ModelComparisonView {...props} candidate={candidate} />);
    fireEvent.click(screen.getByRole("button", { name: "选择历史样本" }));
    fireEvent.click(await screen.findByRole("checkbox", { name: /已采纳周报/ }));
    const compare = screen.getByRole("button", { name: "运行模型对照" });
    expect(compare).toBeDisabled();
    fireEvent.click(screen.getByRole("checkbox", { name: /允许将选定样本/ }));
    fireEvent.click(compare);
    expect(await screen.findByRole("button", { name: "确认切换到 candidate" })).toBeEnabled();
    expect(JSON.parse(String(fetch.mock.calls[1][1]?.body))).toEqual({ candidate, samples: [sample] });
    rerender(<ModelComparisonView {...props} candidate={{ ...candidate, model: "different" }} />);
    expect(screen.queryByRole("button", { name: /确认切换到/ })).not.toBeInTheDocument();
    expect(compare).toBeDisabled();
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it("shows the backend match reason and requires preview before cascading a forget", async () => {
    const refresh = vi.fn(async () => {});
    const derivation = { ...node, id: "derived", title: "派生流程" };
    const impact = { memory_ids: ["memo", "derived"], edge_count: 1, feedback_count: 1, eval_case_count: 0 };
    const fetch = vi.spyOn(globalThis, "fetch").mockImplementation(async (path, options) => {
      if (path === "/api/memory/search") return json({ all_nodes: [node], edges: [], reasons: { memo: "keyword" } });
      if (path === "/api/memory/memo/explain") return json({ node, edges: [], impact });
      if (path === "/api/memory/memo" && options?.method === "DELETE") return json({ forgotten: "memo", impact });
      throw new Error(`Unexpected request: ${String(path)}`);
    });
    render(<MemoryView nodes={[node, derivation]} edges={[]} tombstones={[]} onRefresh={refresh} />);
    fireEvent.change(screen.getByPlaceholderText("输入关键词"), { target: { value: "项目方向" } });
    fireEvent.click(screen.getByRole("button", { name: "范围检索" }));
    await screen.findByText(/检索结果/);
    fireEvent.click(screen.getByRole("button", { name: "查看项目方向的依据与遗忘范围" }));
    expect(await screen.findByText("关键词与这条记忆匹配。")).toBeInTheDocument();
    expect(await screen.findByText(/移除 2 条记忆/)).toBeInTheDocument();
    expect(fetch.mock.calls.some(([, options]) => options?.method === "DELETE")).toBe(false);
    fireEvent.click(screen.getByRole("button", { name: "确认遗忘" }));
    expect(await screen.findByText(/已遗忘 2 条记忆/)).toBeInTheDocument();
    expect(refresh).toHaveBeenCalledOnce();
  });
});
