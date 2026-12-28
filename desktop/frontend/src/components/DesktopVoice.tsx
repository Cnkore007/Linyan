import { Mic, Square } from "lucide-static";
import { useCallback, useEffect, useRef, useState } from "react";

interface VoiceStatus {
  supported: boolean;
  ready: boolean;
  feedbackReady?: boolean;
  state: string;
  message?: string;
}

interface NativeVoice {
  GetVoiceStatus(): Promise<VoiceStatus>;
  StartVoiceCapture(session: string): Promise<void>;
  FinishVoiceCapture(session: string): Promise<string>;
  CancelVoiceCapture(session: string): Promise<void>;
  StopVoicePlayback(): Promise<void>;
  SpeakVoiceFeedback(state: "capture_stopped"): Promise<void>;
}

interface Capture {
  id: string;
  input: string;
  phase: "starting" | "recording" | "transcribing";
}

interface VoiceDraft {
  context: string;
  text: string;
}

function nativeVoice() {
  return (window as Window & { go?: { main?: { DesktopVoice?: NativeVoice } } }).go?.main?.DesktopVoice;
}

function voiceError(cause: unknown, fallback: string) {
  const message = typeof cause === "string" ? cause : cause instanceof Error ? cause.message : "";
  return (message.trim() || fallback).slice(0, 180);
}

function isHoldKey(key: string) {
  return key === " " || key === "Enter";
}

export function useDesktopVoice(context: string, onInterrupt?: () => Promise<void>) {
  const native = nativeVoice();
  const capture = useRef<Capture | null>(null);
  const interaction = useRef(0);
  const playback = useRef(0);
  const speaking = useRef(false);
  const [status, setStatus] = useState<VoiceStatus>();
  const [phase, setPhase] = useState<Capture["phase"] | "idle">("idle");
  const [draftValue, setDraft] = useState<VoiceDraft | null>(null);
  const draft = draftValue?.context === context ? draftValue : null;
  const [notice, setNotice] = useState("");
  const [failure, setFailure] = useState("");
  const [interruptState, setInterruptState] = useState<"idle" | "pausing" | "paused" | "failed">("idle");

  useEffect(() => {
    if (!native) return;
    let current = true;
    const refresh = () => {
      void native.GetVoiceStatus().then((next) => {
        if (current) setStatus(next);
      }, () => {
        if (current) setStatus({ supported: false, ready: false, state: "unavailable", message: "无法连接本机语音服务。" });
      });
    };
    refresh();
    window.addEventListener("focus", refresh);
    return () => {
      current = false;
      window.removeEventListener("focus", refresh);
    };
  }, [native]);

  const cancel = useCallback((showNotice = true) => {
    const current = capture.current;
    if (!current || !native) return;
    capture.current = null;
    setPhase("idle");
    if (showNotice) setNotice("收音已取消");
    void native.CancelVoiceCapture(current.id).catch(() => {});
  }, [native]);

  const silence = useCallback(() => {
    playback.current++;
    if (!speaking.current || !native) return;
    speaking.current = false;
    void native.StopVoicePlayback().catch(() => {});
  }, [native]);

  const resetAudio = useCallback(() => {
    cancel(false);
    interaction.current++;
    silence();
  }, [cancel, silence]);

  useEffect(() => {
    if (!native || phase !== "recording") return;
    const current = capture.current;
    const timer = window.setInterval(() => {
      void native.GetVoiceStatus().then((next) => {
        if (!current || capture.current !== current || current.phase !== "recording" || next.state === "recording") return;
        cancel(false);
        setNotice("收音已停止，请重新按住说话");
      }, () => {});
    }, 1000);
    return () => window.clearInterval(timer);
  }, [native, phase, cancel]);

  useEffect(() => {
    const cancelCapture = () => {
      cancel();
      silence();
    };
    const onVisibility = () => {
      if (document.hidden) cancelCapture();
    };
    const onEscape = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || !capture.current) return;
      event.preventDefault();
      event.stopImmediatePropagation();
      cancel();
    };
    window.addEventListener("blur", cancelCapture);
    window.addEventListener("linyan:voice-inactive", cancelCapture);
    document.addEventListener("visibilitychange", onVisibility);
    window.addEventListener("keydown", onEscape, true);
    return () => {
      window.removeEventListener("blur", cancelCapture);
      window.removeEventListener("linyan:voice-inactive", cancelCapture);
      document.removeEventListener("visibilitychange", onVisibility);
      window.removeEventListener("keydown", onEscape, true);
      resetAudio();
    };
  }, [cancel, resetAudio, silence]);

  useEffect(() => {
    resetAudio();
    setDraft(null);
    setNotice("");
    setFailure("");
    setInterruptState("idle");
  }, [context, resetAudio]);

  function interrupt() {
    if (!onInterrupt) return;
    const version = ++interaction.current;
    setInterruptState("pausing");
    void onInterrupt().then(() => {
      if (version === interaction.current) setInterruptState("paused");
    }, () => {
      if (version === interaction.current) setInterruptState("failed");
    });
  }

  async function start(input: string) {
    if (!native || !status?.supported || capture.current || draft) return;
    const id = Array.from(crypto.getRandomValues(new Uint32Array(4)), (value) => value.toString(16).padStart(8, "0")).join("");
    const current: Capture = { id, input, phase: "starting" };
    capture.current = current;
    playback.current++;
    speaking.current = false;
    setNotice("");
    setFailure("");
    setPhase("starting");
    const starting = native.StartVoiceCapture(current.id);
    interrupt();
    try {
      await starting;
      if (capture.current !== current) return;
      current.phase = "recording";
      setPhase("recording");
    } catch (cause) {
      if (capture.current !== current) return;
      capture.current = null;
      setPhase("idle");
      setFailure(voiceError(cause, "无法启动麦克风。"));
    }
  }

  async function finish(input: string) {
    const current = capture.current;
    if (!native || !current || current.input !== input) return;
    if (current.phase === "starting") {
      cancel();
      return;
    }
    if (current.phase !== "recording") return;
    current.phase = "transcribing";
    setPhase("transcribing");
    try {
      const text = (await native.FinishVoiceCapture(current.id)).trim();
      if (capture.current !== current) return;
      if (text) {
        setDraft({ context, text });
        setNotice("请核对转写");
        if (status?.feedbackReady) {
          const version = ++playback.current;
          speaking.current = true;
          void native.SpeakVoiceFeedback("capture_stopped").catch(() => {}).finally(() => {
            if (version === playback.current) speaking.current = false;
          });
        }
      } else {
        setNotice("未识别到语音，请重试");
      }
    } catch (cause) {
      if (capture.current === current) setFailure(voiceError(cause, "本机转写失败。"));
    } finally {
      if (capture.current === current) {
        capture.current = null;
        setPhase("idle");
      }
    }
  }

  async function stop() {
    cancel(false);
    setFailure("");
    setNotice("");
    const version = ++playback.current;
    speaking.current = false;
    const stopping = native?.StopVoicePlayback();
    interrupt();
    if (!stopping) return;
    try {
      await stopping;
      if (version === playback.current) setNotice("播报已停止");
    } catch (cause) {
      if (version === playback.current) setFailure(voiceError(cause, "无法停止本机播报。"));
    }
  }

  function cancelHold(input?: string) {
    const current = capture.current;
    if (current && current.phase !== "transcribing" && (!input || current.input === input)) cancel();
  }

  const updateDraft = (text: string) => setDraft({ context, text });
  const clearDraft = () => {
    setDraft(null);
    setNotice("");
  };
  return { status, phase, draft, updateDraft, clearDraft, notice, failure, interruptState, start, finish, cancelHold, stop };
}

export type DesktopVoiceState = ReturnType<typeof useDesktopVoice>;

export function VoiceControls({ voice, canInterrupt = false, disabled = false, taskPaused = true }: {
  voice: DesktopVoiceState;
  canInterrupt?: boolean;
  disabled?: boolean;
  taskPaused?: boolean;
}) {
  const { status, phase, draft, notice, failure, interruptState, start, finish, cancelHold, stop } = voice;
  const supported = Boolean(status?.supported);
  const statusText = phase === "starting" ? "正在打开麦克风"
    : phase === "recording" ? "正在收音 · 松手结束"
    : phase === "transcribing" ? "本机转写中"
    : failure || notice || (status?.ready ? "麦克风已关闭" : status?.message) || "麦克风已关闭";

  useEffect(() => {
    const orb = document.getElementById("orb");
    if (!orb || phase === "idle") return;
    orb.dataset.voice = phase;
    return () => { delete orb.dataset.voice; };
  }, [phase]);

  if (!status && !canInterrupt && interruptState === "idle") return null;
  return (
    <div className="voice-controls" data-phase={phase} role="group" aria-label="语音控制">
      <div className="voice-buttons">
        {status && (
          <button
            type="button"
            className="voice-hold"
            disabled={!supported || disabled || Boolean(draft) || phase === "transcribing"}
            aria-describedby="voice-status"
            aria-keyshortcuts="Space Enter"
            onPointerDown={(event) => {
              if (event.button !== 0 || event.isPrimary === false) return;
              event.currentTarget.setPointerCapture?.(event.pointerId);
              void start(`pointer:${event.pointerId}`);
            }}
            onPointerUp={(event) => { void finish(`pointer:${event.pointerId}`); }}
            onPointerCancel={(event) => cancelHold(`pointer:${event.pointerId}`)}
            onLostPointerCapture={(event) => cancelHold(`pointer:${event.pointerId}`)}
            onKeyDown={(event) => {
              if (!isHoldKey(event.key)) return;
              event.preventDefault();
              if (!event.repeat) void start(`key:${event.key}`);
            }}
            onKeyUp={(event) => {
              if (!isHoldKey(event.key)) return;
              event.preventDefault();
              void finish(`key:${event.key}`);
            }}
            onBlur={() => cancelHold()}
          >
            <span aria-hidden="true" dangerouslySetInnerHTML={{ __html: Mic }} />
            按住说话
          </button>
        )}
        {(supported || canInterrupt) && (
          <button type="button" className="voice-stop" title={supported && canInterrupt ? "停止播报并暂停当前任务" : undefined} onClick={() => { void stop(); }}>
            <span aria-hidden="true" dangerouslySetInnerHTML={{ __html: Square }} />
            {supported ? "停止播报" : "暂停任务"}
          </button>
        )}
      </div>
      {status && <div id="voice-status" role="status">{statusText}</div>}
      {interruptState === "pausing" && <div role="status">正在暂停任务</div>}
      {interruptState === "paused" && taskPaused && <div role="status">任务已暂停</div>}
      {interruptState === "failed" && <div role="alert">暂停任务失败，请核对任务状态。</div>}
    </div>
  );
}

export function VoiceTranscript({ voice, onConfirm, label = "采用转写", disabled = false }: {
  voice: DesktopVoiceState;
  onConfirm: (text: string) => void;
  label?: string;
  disabled?: boolean;
}) {
  if (!voice.draft) return null;
  const canConfirm = !disabled && Boolean(voice.draft.text.trim()) && voice.interruptState !== "pausing";
  return (
    <section className="voice-transcript" aria-label="转写确认">
      <label className="stack">
        本机转写
        <textarea value={voice.draft.text} onChange={(event) => voice.updateDraft(event.target.value)} />
      </label>
      <div className="row-left">
        <button type="button" className="btn btn-primary" disabled={!canConfirm} onClick={() => {
          if (!canConfirm || !voice.draft) return;
          onConfirm(voice.draft.text.trim());
          voice.clearDraft();
        }}>{label}</button>
        <button type="button" className="btn" onClick={voice.clearDraft}>舍弃转写</button>
      </div>
    </section>
  );
}
