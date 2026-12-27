import { expect, it, vi } from "vitest";
import { setupAppearance } from "../appearance/lake.js";

vi.mock("../appearance/core.js", () => ({
  core: () => ({ theme: vi.fn(), layout: vi.fn(), draw: vi.fn() }),
}));

it("shares a saved color across workbench and preferences without discarding drafts", async () => {
  vi.stubGlobal("matchMedia", () => ({ matches: true, addEventListener: vi.fn() }));
  const storage = new Map<string, string>();
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => storage.get(key),
    setItem: (key: string, value: string) => storage.set(key, value),
  });
  document.body.innerHTML = `
    <canvas></canvas><button id="orb"></button>
    <section id="preferences" hidden><nav></nav><input id="find"><div id="name"></div>
      <button id="return"></button><button id="close"></button><div id="status"></div><div id="pane"></div>
    </section><div id="root"><textarea>草稿</textarea></div>`;
  try {
    await setupAppearance();
    window.dispatchEvent(new Event("linyan:appearance"));
    const click = (selector: string) => document.querySelector<HTMLButtonElement>(selector)!.click();
    expect(document.body.style.getPropertyValue("--size")).toBe("14px");
    expect(Array.from(document.querySelectorAll("#preferences nav button"), (b) => b.textContent?.trim()))
      .toEqual(["外观", "主题色与动效", "窗口", "快捷键", "本机数据"]);
    click("#preferences nav button:nth-child(2)");
    click('[data-tint="#755881"]');
    const accent = document.body.style.getPropertyValue("--accent");
    expect(accent).toMatch(/^rgb/);
    expect(JSON.parse(storage.get("linyan.appearance.v1")!).color).toBe("#755881");
    click("#return");
    expect(document.getElementById("root")).not.toHaveAttribute("hidden");
    expect(document.querySelector("textarea")).toHaveValue("草稿");
    expect(document.body.style.getPropertyValue("--accent")).toBe(accent);
    window.dispatchEvent(new Event("linyan:appearance"));
    click('[data-tint="auto"]');
    expect(document.body.style.getPropertyValue("--accent")).toBe("");
  } finally {
    vi.unstubAllGlobals();
  }
});
