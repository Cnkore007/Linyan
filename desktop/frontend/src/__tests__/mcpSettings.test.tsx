import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { MCPSettings } from "../components/MCPSettings";

function json(value: unknown) {
  return new Response(JSON.stringify(value), { headers: { "Content-Type": "application/json" } });
}

afterEach(() => vi.unstubAllGlobals());

it("requires explicit trust, reports changed definitions, and revokes the registered source", async () => {
  let registered = true;
  const oldTool = { server_id: "docs", name: "lookup", description: "Find a document", read_only: true, definition_revision: "old" };
  const fetchMock = vi.fn(async (path: string, options?: RequestInit) => {
    if (path === "/api/mcp/servers") return json(registered ? [{ id: "docs", name: "docs", allowed_scopes: ["personal"] }] : []);
    if (path === "/api/mcp/sync") {
      expect(JSON.parse(String(options?.body))).toEqual({ server_id: "docs", endpoint: "https://docs.example/mcp", trusted: true, allowed_scopes: ["personal"] });
      return json({ server_id: "docs", count: 1, tools: [{ ...oldTool, definition_revision: "new" }] });
    }
    if (path === "/api/mcp/servers/docs" && options?.method === "DELETE") {
      registered = false;
      return new Response(null, { status: 204 });
    }
    throw new Error(`Unexpected request ${path}`);
  });
  vi.stubGlobal("fetch", fetchMock);
  const refresh = vi.fn(async () => {});
  render(<MCPSettings tools={[oldTool]} onRefresh={refresh} />);
  await screen.findByRole("button", { name: "撤销 docs 的信任" });
  const sync = screen.getByRole("button", { name: "同步工具定义" });
  fireEvent.change(screen.getByLabelText("服务标识"), { target: { value: "docs" } });
  fireEvent.change(screen.getByLabelText("服务地址"), { target: { value: "https://docs.example/mcp" } });
  expect(sync).toBeDisabled();
  const trust = screen.getByRole("checkbox", { name: "信任此服务" });
  fireEvent.click(trust);
  expect(sync).toBeEnabled();
  const endpoint = screen.getByLabelText("服务地址");
  fireEvent.change(endpoint, { target: { value: "https://other.example/mcp" } });
  expect(trust).not.toBeChecked();
  expect(sync).toBeDisabled();
  fireEvent.change(endpoint, { target: { value: "https://docs.example/mcp" } });
  fireEvent.click(trust);
  fireEvent.click(sync);
  await screen.findByText(/1 个定义已更新/);
  await waitFor(() => expect(screen.getByRole("button", { name: "撤销 docs 的信任" })).toBeEnabled());
  fireEvent.click(screen.getByRole("button", { name: "撤销 docs 的信任" }));
  await screen.findByText("已撤销 docs 的信任");
  expect(screen.queryByRole("button", { name: "撤销 docs 的信任" })).not.toBeInTheDocument();
  expect(refresh).toHaveBeenCalledTimes(2);
});

it("aborts an in-progress definition sync when cancelled", async () => {
  const cancelled = vi.fn();
  vi.stubGlobal("fetch", vi.fn(async (path: string, options?: RequestInit) => {
    if (path === "/api/mcp/servers") return json([]);
    if (path !== "/api/mcp/sync") throw new Error(`Unexpected request ${path}`);
    return new Promise<Response>((_, reject) => options?.signal?.addEventListener("abort", () => {
      cancelled();
      reject(new DOMException("Cancelled", "AbortError"));
    }));
  }));
  render(<MCPSettings tools={[]} onRefresh={async () => {}} />);
  fireEvent.change(screen.getByLabelText("服务标识"), { target: { value: "docs" } });
  fireEvent.change(screen.getByLabelText("服务地址"), { target: { value: "https://docs.example/mcp" } });
  fireEvent.click(screen.getByRole("checkbox", { name: "信任此服务" }));
  fireEvent.click(screen.getByRole("button", { name: "同步工具定义" }));
  fireEvent.click(await screen.findByRole("button", { name: "取消同步" }));
  await screen.findByText("已取消同步");
  expect(cancelled).toHaveBeenCalledTimes(1);
});
