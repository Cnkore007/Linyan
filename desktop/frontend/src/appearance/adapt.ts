import { api } from "../api/client";

export type SetupOffer = {
  local: NonNullable<Awaited<ReturnType<typeof api.getSetup>>["candidate"]>;
  download: boolean;
};
export function setupReport(
  profile: Awaited<ReturnType<typeof api.getDevice>>["profile"],
  info: Awaited<ReturnType<typeof api.getSetup>>,
  connectivity?: Awaited<ReturnType<typeof api.checkConnectivity>>,
) {
  const disk = profile.free_disk_gib;
  const download =
    connectivity?.ollama === true &&
    info.ollama_ready &&
    info.model_state === "missing" &&
    disk >= 4;
  const local = download
    ? {
        runtime: "ollama" as const,
        endpoint: "http://127.0.0.1:11434",
        model: "qwen3:1.7b",
      }
    : info.candidate;

  const offer: SetupOffer | undefined = local ? { local, download } : undefined;
  return { profile, info, connectivity, offer };
}
export type SetupReport = ReturnType<typeof setupReport>;
export const tickDuration = 185;
const key = "linyan.adapt.confirmed.v2";
const pause = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));
export async function adapt(
  panel: HTMLElement,
  progress: (value: number, label?: string, gather?: boolean) => void,
  applyDisplay: (cpus: number) => void,
  manual = false,
) {
  try {
    if (!manual && localStorage.getItem(key) === "done") return false;
  } catch {
    /* Session only. */
  }
  const title = panel.querySelector("strong")!,
    status = panel.querySelector("small")!,
    actions = panel.querySelector("div")!;
  const [retry, finish] = Array.from(actions.querySelectorAll("button"));

  function display(percent: number, label: string, gather = false) {
    title.textContent = gather ? "" : `${percent}%`;
    if (status.textContent !== label) status.textContent = label;
    progress(percent / 100, label, gather);
  }
  async function count(start: number, label: string, end = start + 19) {
    for (let n = start; n <= end; n++) {
      display(n, label);
      await pause(tickDuration);
    }
  }
  function choose(failed = false) {
    retry.hidden = !failed;
    finish.textContent = failed ? "继续" : "检测完成";
    panel.classList.toggle("complete", !failed);
    actions.hidden = false;
    if (failed) retry.focus({ preventScroll: true });
    return new Promise<boolean>((resolve) => {
      retry.onclick = () => resolve(false);
      finish.onclick = () => resolve(true);
    }).finally(() => {
      actions.hidden = true;
    });
  }
  // Present the intact orb before its particles settle into type.
  await pause(650);
  for (;;) {
    panel.hidden = false;
    actions.hidden = true;
    const controller = new AbortController();
    let timeout = setTimeout(() => controller.abort(), 12000);
    try {
      const system = manual ? "正在检查系统信息" : "首次使用，正在检查系统信息";
      display(0, system);
      const { profile } = await api.getDevice(controller.signal);
      clearTimeout(timeout);
      if (
        !profile.os ||
        !profile.arch ||
        !Number.isInteger(profile.num_cpu) ||
        profile.num_cpu < 1
      )
        throw Error();
      await pause(1900);
      await count(1, system, 19);

      const network = "正在检查网络环境";
      display(20, network);
      const probe = new AbortController();
      timeout = setTimeout(() => probe.abort(), 4500);
      const [connectivity] = await Promise.all([
        api.checkConnectivity(probe.signal).catch(() => undefined),
        pause(tickDuration).then(() => count(21, network, 39)),
      ]);
      clearTimeout(timeout);
      const dependencies = "正在检查系统依赖";
      display(40, dependencies);
      timeout = setTimeout(() => controller.abort(), 12000);
      const [info] = await Promise.all([
        api.getSetup(controller.signal, true).catch(() => undefined),
        pause(tickDuration).then(() => count(41, dependencies, 59)),
      ]);
      clearTimeout(timeout);
      if (
        !info ||
        !Number.isInteger(info.skills) ||
        !Array.isArray(info.runtimes)
      )
        throw Error();
      const tools = "正在检查 Agent 工具";
      display(60, tools);
      timeout = setTimeout(() => controller.abort(), 12000);
      const [agents] = await Promise.all([
        api.getAgents(controller.signal).catch(() => undefined),
        pause(tickDuration).then(() => count(61, tools, 79)),
      ]);
      clearTimeout(timeout);
      if (!Array.isArray(agents)) throw Error();
      applyDisplay(profile.num_cpu);
      const report = setupReport(profile, { ...info, agents }, connectivity);
      await count(80, "最后准备");
      display(100, "检测完成");
      await pause(1100);
      display(100, "检测完成", true);
      await pause(1480);

      await choose();
      window.dispatchEvent(
        new CustomEvent("linyan:setup-guide", { detail: report }),
      );
      progress(0);
      await pause(950);
      panel.classList.remove("complete");
      try {
        localStorage.setItem(key, "done");
      } catch {
        /* Session only. */
      }
      return true;
    } catch {
      progress(0);
      title.textContent = "暂时无法读取本机配置";
      status.textContent = "可重试，或使用当前设置继续";
      panel.classList.add("failed");
    } finally {
      clearTimeout(timeout);
    }
    const answer = await choose(true);
    panel.classList.remove("failed");
    if (answer) return true;
  }
}
