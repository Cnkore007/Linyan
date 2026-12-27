import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { BackupSettingsView } from "../components/BackupSettingsView";
import { LegacyView } from "../components/LegacyView";
import { LocalSourceSettings } from "../components/LocalSourceSettings";
import { ModelSettingsView } from "../components/ModelSettingsView";

function json(data: unknown) {
  return new Response(JSON.stringify(data), { headers: { "Content-Type": "application/json" } });
}

function requestBody(init?: RequestInit) {
  return JSON.parse(String(init?.body));
}

describe("local desktop settings", () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it("adds an explicitly chosen native folder to source preferences", async () => {
    const onSave = vi.fn();
    const choose = vi.fn().mockResolvedValue("/local/weekly-notes");
    vi.stubGlobal("go", { main: { DesktopDialogs: { ChooseDirectory: choose } } });
    render(<LocalSourceSettings sources={[]} onSave={onSave} />);
    fireEvent.change(screen.getByLabelText("来源类型"), { target: { value: "folder" } });
    fireEvent.click(screen.getByRole("button", { name: "选择文件夹…" }));
    await waitFor(() => expect(screen.getByLabelText("来源目录")).toHaveValue("/local/weekly-notes"));
    expect(onSave).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "添加来源" }));
    expect(onSave).toHaveBeenCalledWith([{ kind: "folder", path: "/local/weekly-notes" }]);
  });

  it("retains a saved Keychain key when only the external model changes", async () => {
    const settings = {
      mode: "external",
      local: { runtime: "ollama", endpoint: "http://127.0.0.1:11434", model: "" },
      external: { endpoint: "https://model.example", model: "first", cost_per_call_cents: 3, key_configured: true, keychain_available: true },
    };
    const fetch = vi.spyOn(globalThis, "fetch").mockImplementation(async (_path, init) => {
      if (init?.method === "PUT") return json({ ...settings, external: { ...settings.external, model: "second" } });
      return json(settings);
    });
    render(<ModelSettingsView />);
    const model = await screen.findByLabelText("服务端模型名称");
    fireEvent.change(model, { target: { value: "second" } });
    fireEvent.click(screen.getByRole("button", { name: "保存模型设置" }));
    expect(await screen.findByText("已保存模型设置。")).toBeInTheDocument();
    expect(fetch.mock.calls[1][0]).toBe("/api/settings/models");
    expect(requestBody(fetch.mock.calls[1][1]).external).toEqual({ endpoint: "https://model.example", model: "second", cost_per_call_cents: 3 });
    expect(screen.getByLabelText("API 密钥（本机钥匙串）")).toHaveValue("");
  });

  it("saves the backup schedule only after explicit opt-in and copies no passphrase into the returned form", async () => {
    const settings = { enabled: false, directory: "", interval_minutes: 1440, passphrase_configured: false, keychain_available: true };
    const fetch = vi.spyOn(globalThis, "fetch").mockImplementation(async (_path, init) => {
      if (init?.method === "PUT") return json({ ...settings, enabled: true, directory: "/local/backups", passphrase_configured: true });
      return json(settings);
    });
    render(<BackupSettingsView onArchive={() => {}} />);
    const optIn = await screen.findByLabelText("启用定期加密备份");
    expect(optIn).not.toBeChecked();
    fireEvent.click(optIn);
    fireEvent.change(screen.getByLabelText("备份目录"), { target: { value: "/local/backups" } });
    const save = screen.getByRole("button", { name: "保存备份设置" });
    expect(save).toBeDisabled();
    expect(fetch).toHaveBeenCalledTimes(1);
    const passphrase = screen.getByLabelText("备份口令（本机钥匙串）");
    fireEvent.change(passphrase, { target: { value: "fixture-only-passphrase" } });
    fireEvent.click(save);
    expect(await screen.findByText("已启用定期加密备份。")).toBeInTheDocument();
    expect(requestBody(fetch.mock.calls[1][1])).toEqual({ enabled: true, directory: "/local/backups", interval_minutes: 1440, passphrase: "fixture-only-passphrase" });
    expect(passphrase).toHaveValue("");
  });

  it("adds and lists managed attachments, then refreshes the list after archive restore", async () => {
    const added = { id: "file-1", name: "ledger.bin", bytes: 146800640, sha256: "example" };
    const restored = { id: "file-2", name: "restored.bin", bytes: 1048576, sha256: "example" };
    let attachments: unknown[] = [];
    const fetch = vi.spyOn(globalThis, "fetch").mockImplementation(async (path, init) => {
      if (path === "/api/legacy/backup/settings") return json({ enabled: false, directory: "", interval_minutes: 1440 });
      if (path === "/api/legacy/attachments") {
        if (init?.method === "POST") { attachments = [added]; return json(added); }
        return json(attachments);
      }
      if (path === "/api/legacy/inspect") return json({ snapshot_id: "fixture", encrypted: true, attachment_count: 1 });
      if (path === "/api/legacy/restore") {
        attachments = [added, restored];
        return json({ snapshot_id: "fixture", restored_nodes: 0, paused_items: 0, pending_actions: 0, restored_attachments: 1 });
      }
      if (path === "/api/legacy/attachments/file-2/save") return json({ path: "/local/recovered/restored.bin" });
      throw new Error(`Unexpected request: ${String(path)}`);
    });
    render(<LegacyView onRestored={async () => {}} />);
    await screen.findByText("暂无附件。");
    expect(screen.getByLabelText("启用定期加密备份")).not.toBeChecked();
    fireEvent.change(screen.getByLabelText("待添加文件"), { target: { value: "/local/ledger.bin" } });
    fireEvent.click(screen.getByRole("button", { name: "添加附件" }));
    expect(await screen.findByText("ledger.bin")).toBeInTheDocument();
    const post = fetch.mock.calls.find(([path, init]) => path === "/api/legacy/attachments" && init?.method === "POST");
    expect(requestBody(post?.[1])).toEqual({ path: "/local/ledger.bin" });
    fireEvent.change(screen.getByLabelText("档案路径（.linyan）"), { target: { value: "/local/old.linyan" } });
    expect(screen.getByRole("button", { name: /恢复档案/ })).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: "离线预览与校验" }));
    expect(await screen.findByText("快照 fixture")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /恢复档案/ }));
    expect(await screen.findByText("restored.bin")).toBeInTheDocument();
    expect(screen.getByText(/1 个附件/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "保存 restored.bin 的副本" }));
    fireEvent.change(screen.getByLabelText("副本保存目录"), { target: { value: "/local/recovered" } });
    fireEvent.click(screen.getByRole("button", { name: "保存到此目录" }));
    expect(await screen.findByText("副本已保存到 /local/recovered/restored.bin")).toBeInTheDocument();
    expect(requestBody(fetch.mock.calls.find(([path]) => path === "/api/legacy/attachments/file-2/save")?.[1])).toEqual({ directory: "/local/recovered" });
  });
});
