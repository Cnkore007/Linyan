import { useCallback, useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { boundedError } from "./PathField";

export interface LiveScreenDraft {
  id: string;
  text: string;
}

interface LiveScreenStatus {
  supported: boolean;
  installed: boolean;
  message: string;
}

interface LiveScreenSession {
  active: boolean;
  ready: boolean;
  status: string;
  hasDraft: boolean;
}

interface NativeLiveScreen {
  GetLiveScreenStatus(): Promise<LiveScreenStatus>;
  OpenLiveScreen(cloud: boolean, screen: boolean, observe: boolean): Promise<void>;
  GetLiveScreenSession(): Promise<LiveScreenSession>;
  StopLiveScreen(): Promise<void>;
  StageLiveScreenDraft(): Promise<void>;
  GetLiveScreenDraft(): Promise<LiveScreenDraft>;
  DismissLiveScreenDraft(id: string): Promise<boolean>;
}

export type LiveAppAction = "expand" | "collapse" | "home" | "memory" | "skills" | "system" | "draft";

type LiveScreenRuntime = Window & {
  go?: { main?: { DesktopLiveScreen?: NativeLiveScreen } };
  runtime?: {
    EventsOnMultiple?(name: "linyan:live-session", callback: (state: LiveScreenSession) => void, count: number): () => void;
    EventsOnMultiple?(name: "linyan:live-screen-draft", callback: () => void, count: number): () => void;
    EventsOnMultiple?(name: "linyan:live-app-action", callback: (action: LiveAppAction) => void, count: number): () => void;
  };
};

export function useDesktopLiveScreen(onAppAction: (action: LiveAppAction) => void) {
  const { go, runtime } = window as LiveScreenRuntime;
  const native = go?.main?.DesktopLiveScreen;
  const [status, setStatus] = useState<LiveScreenStatus>();
  const [draft, setDraft] = useState<LiveScreenDraft>();
  const [opening, setOpening] = useState(false);
  const collapseOnReady = useRef(false);
  const [session, setSession] = useState<LiveScreenSession>();
  const [notice, setNotice] = useState("");
  const [handling, setHandling] = useState(false);

  const refreshDraft = useCallback(async () => {
    if (!native) return;
    const next = await native.GetLiveScreenDraft();
    setDraft(next.id ? next : undefined);
  }, [native]);

  useEffect(() => {
    if (!native) return;
    const refresh = () => void refreshDraft().catch(() => {});
    const stopAction = runtime?.EventsOnMultiple?.("linyan:live-app-action", onAppAction, -1);
    const stop = runtime?.EventsOnMultiple?.("linyan:live-screen-draft", refresh, -1);
    let current = true;
    let received = false;
    const stopSession = runtime?.EventsOnMultiple?.("linyan:live-session", next => {
      received = true;
      setSession(next);
      if (collapseOnReady.current && (next.ready || !next.active)) {
        collapseOnReady.current = false;
        if (next.ready) window.dispatchEvent(new Event("linyan:collapse"));
      }
    }, -1);
    void native.GetLiveScreenSession().then(next => {
      if (current && !received) setSession(next);
    }).catch(() => {});
    void native.GetLiveScreenStatus().then(setStatus).catch(() => {});
    refresh();
    return () => {
      current = false;
      stop?.();
      stopAction?.();
      stopSession?.();
    };
  }, [native, onAppAction, refreshDraft, runtime]);

  useEffect(() => {
    if (!native || !session?.active) return;
    const stop = (event: KeyboardEvent) => {
      if (event.key === "Escape" && !event.defaultPrevented) {
        void native.StopLiveScreen().catch(() => {});
      }
    };
    window.addEventListener("keydown", stop);
    return () => window.removeEventListener("keydown", stop);
  }, [native, session?.active]);

  async function open(cloud: boolean) {
    if (!native || opening || session?.active) return;
    setNotice("");
    setOpening(true);
    try {
      const current = await native.GetLiveScreenStatus();
      setStatus(current);
      if (!current.installed) {
        setNotice(current.message);
        return;
      }
      collapseOnReady.current = true;
      await native.OpenLiveScreen(cloud, false, false);
    } catch (error) {
      collapseOnReady.current = false;
      setNotice(boundedError(error, "未能打开实时语音。"));
    } finally {
      setOpening(false);
    }
  }

  async function handleDraft(accept?: (draft: LiveScreenDraft) => void) {
    if (!native || !draft || handling) return;
    setHandling(true);
    try {
      if (await native.DismissLiveScreenDraft(draft.id)) accept?.(draft);
      await refreshDraft();
    } catch (error) {
      setNotice(boundedError(error, "未能处理实时语音草稿。"));
    } finally {
      setHandling(false);
    }
  }

  async function sessionAction(action: "StopLiveScreen" | "StageLiveScreenDraft") {
    if (!native) return;
    try {
      setNotice("");
      await native[action]();
    } catch (error) {
      setNotice(boundedError(error, "实时语音操作未完成。"));
    }
  }

  return { status, draft, opening, notice, handling, open, handleDraft, session, sessionAction };
}

type DesktopLiveScreenState = ReturnType<typeof useDesktopLiveScreen>;

function LiveScreenSessionActions({ liveScreen, compact = false }: {
  liveScreen: DesktopLiveScreenState;
  compact?: boolean;
}) {
  if (!liveScreen.session?.active) return null;
  return (
    <div className="row-left">
      {!compact && liveScreen.session.hasDraft && <button type="button" className="btn" onClick={() => void liveScreen.sessionAction("StageLiveScreenDraft")}>将上一句话作为草稿</button>}
      <button type="button" className="btn" onClick={() => void liveScreen.sessionAction("StopLiveScreen")}>结束语音</button>
    </div>
  );
}

export function LiveScreenParticle({ liveScreen }: { liveScreen: DesktopLiveScreenState }) {
  const lake = document.getElementById("lake");
  if (!lake || !liveScreen.session?.status) return null;
  return createPortal(
    <section className="live-screen-particle" aria-label="粒子团实时语音">
      <span role="status">{liveScreen.session.status}</span>
      <LiveScreenSessionActions liveScreen={liveScreen} compact />
    </section>,
    lake,
  );
}

export function LiveScreenLaunch({ liveScreen }: { liveScreen: DesktopLiveScreenState }) {
  if (!liveScreen.status?.supported) return null;
  return (
    <div className="stack">
      {liveScreen.session?.active ? <LiveScreenSessionActions liveScreen={liveScreen} /> : (
        <div className="stack">
          <div className="row-left">
            <button type="button" className="btn" disabled={liveScreen.opening} onClick={() => void liveScreen.open(false)}>
              本地语音指令
            </button>
            <button type="button" className="btn" disabled={liveScreen.opening} aria-describedby="magpie-voice-consent" onClick={() => void liveScreen.open(true)}>
              同意并开启 Magpie 语音对话
            </button>
          </div>
          <span id="magpie-voice-consent">录音在本机处理。开启 Magpie 对话后，对话文字和近期上下文会发给 StepFun 的 DeepSeek V4.1 Flash，费用按 Magpie 所用账号结算。说「关闭云端对话」可切回本地指令。</span>
          {liveScreen.opening && <span role="status">正在打开实时语音…</span>}
        </div>
      )}
      {(liveScreen.notice || liveScreen.session?.status) && <span role="status">{liveScreen.notice || liveScreen.session?.status}</span>}
    </div>
  );
}

export function LiveScreenDraftReview({ liveScreen, onTask, onMemory }: {
  liveScreen: DesktopLiveScreenState;
  onTask: (draft: LiveScreenDraft) => void;
  onMemory: (draft: LiveScreenDraft) => void;
}) {
  if (!liveScreen.draft) return null;
  return (
    <section className="card stack" aria-label="实时语音草稿">
      <h3>实时语音草稿</h3>
      <textarea className="field-input" aria-label="待确认的实时语音文字" readOnly value={liveScreen.draft.text} />
      <div className="row-left">
        <button type="button" className="btn btn-primary" disabled={liveScreen.handling} onClick={() => void liveScreen.handleDraft(onTask)}>加入任务输入框</button>
        <button type="button" className="btn" disabled={liveScreen.handling} onClick={() => void liveScreen.handleDraft(onMemory)}>填入记忆草稿</button>
        <button type="button" className="btn" disabled={liveScreen.handling} onClick={() => void liveScreen.handleDraft()}>丢弃草稿</button>
      </div>
    </section>
  );
}
