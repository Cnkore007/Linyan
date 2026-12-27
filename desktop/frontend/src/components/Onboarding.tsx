import { ArrowRight, Palette, ShieldCheck } from "lucide-static";
import { useEffect, useRef, useState } from "react";
import type {
  LocalSourceSelection,
  ModelSettings,
  Overview,
} from "../types/linyan";
import { api } from "../api/client";
import { setupReport, type SetupReport } from "../appearance/adapt";
import { ModelSettingsView } from "./ModelSettingsView";
import { LocalSourceSettings } from "./LocalSourceSettings";

const key = "linyan.onboarding.v1";
const titles = ["检测结果与权限", "设定模型", "从哪里开始？"];

export function initialGuide(overview: Overview): number | null {
  if (
    overview.tasks.length ||
    overview.waiting.length ||
    overview.projects.length ||
    overview.memory_count ||
    overview.persona
  )
    return null;
  try {
    const saved = localStorage.getItem(key);
    if (saved === "done") return null;
    if (saved === "1" || saved === "2") return Number(saved);
  } catch {
    /* A session can continue without persistent preferences. */
  }
  return 0;
}

export function completeGuide() {
  try {
    localStorage.setItem(key, "done");
  } catch {
    /* Session only. */
  }
}

interface Props {
  report?: SetupReport;
  onModelSaved: (settings: ModelSettings) => void;
  step: number;
  setStep: (step: number) => void;
  sources: LocalSourceSelection[];
  onSave: (sources: LocalSourceSelection[]) => void;
  mode?: ModelSettings["mode"];
  onFinish: (page: "home" | "system" | "legacy") => void;
}

export function Onboarding({
  report,
  onModelSaved,
  step,
  setStep,
  sources,
  onSave,
  mode,
  onFinish,
}: Props) {
  const [fresh, setFresh] = useState<SetupReport>();
  const [failed, setFailed] = useState(false);
  const [access, setAccess] = useState("");
  const [choosing, setChoosing] = useState(false);
  const dialogs = (
    window as Window & {
      go?: {
        main?: {
          DesktopDialogs?: { ChooseReadableDirectory: () => Promise<string> };
        };
      };
    }
  ).go?.main?.DesktopDialogs;
  async function authorize() {
    if (!dialogs?.ChooseReadableDirectory) {
      setEditing(true);
      return;
    }
    setChoosing(true);
    setAccess("");
    try {
      const path = await dialogs.ChooseReadableDirectory();
      if (!path) return;
      if (
        !sources.some((item) => item.kind === "folder" && item.path === path)
      ) {
        try {
          onSave([...sources, { kind: "folder", path }]);
        } catch {
          setAccess("所选目录可读，但无法保存路径。");
          return;
        }
      }
      setAccess(`当前可读 · ${path.split(/[\\/]/).pop() || path}`);
    } catch {
      setAccess("无法访问所选目录。可重新选择，或稍后在系统里设置。");
    } finally {
      setChoosing(false);
    }
  }
  useEffect(() => {
    if (report) return;
    const controller = new AbortController();
    const read = () => {
      const signal = controller.signal;
      Promise.all([api.getDevice(signal), api.getSetup(signal)])
        .then(([{ profile }, info]) => {
          if (
            !profile?.os ||
            !Array.isArray(info.agents) ||
            !Array.isArray(info.runtimes)
          )
            throw Error();
          if (!signal.aborted) setFresh(setupReport(profile, info));
        })
        .catch(() => {
          if (!signal.aborted) setFailed(true);
        });
    };
    if (
      document.body.classList.contains("ready") ||
      !document.querySelector("#adapt")
    )
      read();
    else window.addEventListener("linyan:ready", read, { once: true });
    return () => {
      controller.abort();
      window.removeEventListener("linyan:ready", read);
    };
  }, [report]);
  const result = report ?? fresh;
  const [enabled, setEnabled] = useState(false);
  const offer = enabled ? undefined : result?.offer;
  const job = useRef<AbortController | null>(null);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState("");
  useEffect(
    () => () => {
      job.current?.abort();
    },
    [],
  );
  async function enable() {
    if (!offer || job.current) return;
    const controller = new AbortController();
    job.current = controller;
    setBusy(true);
    setMessage("");
    try {
      const result = await api.enableLocal(
        offer.local,
        offer.download,
        controller.signal,
      );
      if (!result.enabled) throw Error();
      window.dispatchEvent(new Event("linyan:model-changed"));
      setEnabled(true);
      setMessage("已启用本机模型");
    } catch {
      setMessage(
        controller.signal.aborted
          ? "已停止等待"
          : "未能启用，可稍后在系统里重试",
      );
    } finally {
      job.current = null;
      setBusy(false);
    }
  }
  const [editing, setEditing] = useState(false);
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => {
    heading.current?.closest("main")?.scrollTo?.(0, 0);
    heading.current?.focus({ preventScroll: true });
  }, [step]);
  function move(next: number, page: Parameters<Props["onFinish"]>[0] = "home") {
    if (next === 3) {
      completeGuide();
      onFinish(page);
    } else {
      setStep(next);
    }
  }
  return (
    <section className="guide" aria-labelledby="guide-title">
      <div className="row">
        <div
          className="guide-progress"
          aria-label={`第 ${step + 1} 步，共 3 步`}
        >
          {titles.map((name, i) => (
            <i key={name} className={i <= step ? "lit" : ""} />
          ))}
          {step + 1} / 3
        </div>
        <button
          disabled={busy || choosing}
          className="btn"
          onClick={() => move(3)}
        >
          跳过引导
        </button>
      </div>
      <div key={step} className="guide-body stack">
        <h2 id="guide-title" ref={heading} tabIndex={-1}>
          {titles[step]}
        </h2>
        {step === 0 && (
          <>
            {result ? (
              <DetectionResults result={result} />
            ) : (
              <p role="status">
                {failed
                  ? "无法读取检测结果，可重新检测或直接设定模型。"
                  : "正在读取本机信息…"}
              </p>
            )}
            <div className="guide-line">
              <span
                aria-hidden
                dangerouslySetInnerHTML={{ __html: ShieldCheck }}
              />
              <div>
                文件夹访问 · 可选
                <p className="muted">
                  基础检测无需额外授权。选择后仅检查目录能否读取并在本机保存路径。创建任务时由你选择使用哪些资料。
                </p>
                {!!sources.length && <p>已添加 {sources.length} 个本机来源</p>}
                {access && <p role="status">{access}</p>}
              </div>
              <button
                className="btn"
                disabled={choosing}
                onClick={() => void authorize()}
              >
                {dialogs?.ChooseReadableDirectory
                  ? "选择并授权文件夹"
                  : "添加本机来源"}
              </button>
            </div>
            {editing && (
              <LocalSourceSettings sources={sources} onSave={onSave} />
            )}
          </>
        )}
        {step === 1 && (
          <>
            <p className="muted">
              可离线使用，也可以连接本机模型或外部
              API。每次调用前确认服务、上传内容和付费授权。
            </p>
            {offer && (
              <div className="guide-line">
                <div>
                  {offer.local.model}
                  <p className="muted">
                    {offer.download ? "下载约 1.4 GB，" : ""}
                    仅用内置短句在本机试运行，通过后启用。
                  </p>
                </div>
                <button
                  className="btn"
                  onClick={() => (busy ? job.current?.abort() : void enable())}
                >
                  {busy ? "取消" : offer.download ? "下载并启用" : "试用并启用"}
                </button>
              </div>
            )}
            {message && <p role="status">{message}</p>}
            <fieldset disabled={busy} className="guide-model">
              <ModelSettingsView
                key={String(enabled)}
                onSaved={(settings) => {
                  onModelSaved(settings);
                  move(2);
                }}
              />
            </fieldset>
          </>
        )}
        {step === 2 && (
          <>
            <p>
              {mode
                ? `当前模式为${{ offline: "离线", local: "本机模型", external: "外部模型" }[mode]}。`
                : "可在「系统」查看模型配置。"}
              开始对话后，输入目标并点击「开始处理」才会创建任务。
            </p>
            <div className="guide-line">
              <span aria-hidden dangerouslySetInnerHTML={{ __html: Palette }} />
              <div>
                点击粒子团收起或展开，拖动它可以移动窗口。
                <p className="muted">
                  在「设定」里调整字体、主题色和粒子动效。
                </p>
              </div>
              <button
                className="btn"
                onClick={() =>
                  window.dispatchEvent(new Event("linyan:appearance"))
                }
              >
                调整外观
              </button>
            </div>
            <button className="guide-link" onClick={() => move(3, "legacy")}>
              <span>
                从备份恢复<small>前往「备份与恢复」，先预览本机备份</small>
              </span>
              <span
                aria-hidden
                dangerouslySetInnerHTML={{ __html: ArrowRight }}
              />
            </button>
          </>
        )}
      </div>
      <div className="row guide-actions">
        {step === 0 && (failed || (result && !result.connectivity)) && (
          <button
            className="btn"
            onClick={() => window.dispatchEvent(new Event("linyan:detect"))}
          >
            重新检测本机
          </button>
        )}
        {step > 0 ? (
          <button
            disabled={busy}
            className="btn"
            onClick={() => move(step - 1)}
          >
            上一步
          </button>
        ) : (
          <span />
        )}
        <button
          disabled={busy || choosing}
          className="btn guide-next"
          onClick={() => move(step + 1)}
        >
          {step === 2
            ? "开始对话"
            : step === 1
              ? "沿用当前设置"
              : "下一步 · 设定模型"}
          <span aria-hidden dangerouslySetInnerHTML={{ __html: ArrowRight }} />
        </button>
      </div>
    </section>
  );
}

function DetectionResults({ result }: { result: SetupReport }) {
  const { profile: p, info, connectivity } = result;
  const model = {
    configured: "已配置",
    available: "可试用",
    absent: "未检测到运行环境",
    unreachable: "服务未连接",
    missing: "尚未安装模型",
    external: "已选外部服务，未探测本机模型",
  }[info.model_state];
  const rows = [
    [
      "系统与处理器",
      `${p.os === "darwin" ? "macOS" : p.os} · ${p.arch} · ${p.num_cpu} 线程`,
    ],
    [
      "内存与储存",
      [
        p.total_mem_mib > 0
          ? `${+(p.total_mem_mib / 1024).toFixed(1)} GiB 内存`
          : null,
        p.free_disk_gib >= 0
          ? `${Math.floor(p.free_disk_gib)} GiB 可用空间`
          : null,
      ]
        .filter(Boolean)
        .join(" · ") || "未知",
    ],
    [
      "网络环境",
      connectivity
        ? `GitHub ${connectivity.github ? "可访问" : "未连通"} · Ollama 仓库${connectivity.ollama ? "可访问" : "未连通"}`
        : "外网连接未验证",
    ],
    ["本机 Agent", info.agents.join("、") || "未检测到"],
    [
      "本机模型",
      [info.candidate?.model || info.runtimes.join("、"), model]
        .filter(Boolean)
        .join(" · ") || "未知",
    ],
    ["内置技能", `${info.skills} 项`],
  ];
  return (
    <dl className="guide-results">
      {rows.map(([label, value]) => (
        <div key={label}>
          <dt>{label}</dt>
          <dd>{value}</dd>
        </div>
      ))}
    </dl>
  );
}
