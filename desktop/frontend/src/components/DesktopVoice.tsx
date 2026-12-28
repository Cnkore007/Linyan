import { Mic, Square } from "lucide-static";
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import type { Artifact, Evidence, Run, Task } from "../types/linyan";

interface VoiceStatus {
  supported: boolean;
  ready: boolean;
  feedbackReady?: boolean;
  continuousReady?: boolean;
  continuousMessage?: string;
  microphoneState?: "available" | "permission_required" | "permission_denied" | "device_missing";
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
  StartContinuousVoice?(session: string, taskId: string, taskRevision: number): Promise<void>;
  NextContinuousVoiceEvent?(session: string): Promise<ContinuousVoiceEvent>;
  SpeakVerifiedVoice?(session: string, taskId: string, taskRevision: number, artifactId: string, artifactVersion: number, contentSHA256: string): Promise<void>;
  CancelVerifiedVoice?(session: string): Promise<void>;
}

type ContinuousVoiceEvent =
  | { kind: "idle" }
  | { kind: "speech_started" }
  | { kind: "segment"; text?: string }
  | { kind: "ended"; message?: string };

interface VoiceTask {
  id: string;
  revision: number;
  refreshAfterPause?: () => Promise<void>;
}

interface VerifiedVoiceTarget {
  key: string;
  taskId: string;
  taskRevision: number;
  artifactId: string;
  artifactVersion: number;
  contentSHA256: string;
}

interface Capture {
  id: string;
  input: string;
  phase: "starting" | "recording" | "transcribing" | "listening" | "segmenting";
  continuous?: boolean;
}

interface VoiceDraft {
  context: string;
  text: string;
  continuous?: boolean;
}

type VoiceInputMode = "toggle" | "hold";
const voiceInputModeKey = "linyan.voice.input-mode";
const dictationShortcut = "Control+Shift+9 Meta+Shift+9";

function microphoneMessage(status?: VoiceStatus) {
  switch (status?.microphoneState) {
    case "device_missing": return "未找到麦克风";
    case "permission_denied": return "请在系统设置中开启麦克风权限";
    case "permission_required": return "首次收音需确认麦克风权限";
    default: return "";
  }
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

function voiceSessionId() {
  return Array.from(crypto.getRandomValues(new Uint32Array(4)), (value) => value.toString(16).padStart(8, "0")).join("");
}

export function useDesktopVoice(context: string, onInterrupt?: () => Promise<void>, task?: VoiceTask) {
  const native = nativeVoice();
  const capture = useRef<Capture | null>(null);
  const interaction = useRef(0);
  const playback = useRef(0);
  const speaking = useRef(false);
  const verifiedSpeaking = useRef<{ key: string; session: string } | null>(null);
  const stoppingPlayback = useRef<Promise<void> | null>(null);
  const [verifiedPlaying, setVerifiedPlaying] = useState<string | null>(null);
  const [continuous, setContinuous] = useState(false);
  const [inputMode, setInputMode] = useState<VoiceInputMode>(() =>
    localStorage.getItem(voiceInputModeKey) === "hold" ? "hold" : "toggle");
  function saveInputMode(mode: VoiceInputMode) {
    localStorage.setItem(voiceInputModeKey, mode);
    setInputMode(mode);
  }
  const [status, setStatus] = useState<VoiceStatus>();
  const [phase, setPhase] = useState<Capture["phase"] | "idle">("idle");
  const [draftValue, setDraft] = useState<VoiceDraft | null>(null);
  const draft = draftValue?.context === context ? draftValue : null;
  const [notice, setNotice] = useState("");
  const [failure, setFailure] = useState("");
  const [interruptState, setInterruptState] = useState<"idle" | "pausing" | "paused" | "failed">("idle");

  useEffect(() => {
    if (!native) return;
    let statusRequest = 0;
    const refresh = () => {
      const request = ++statusRequest;
      void native.GetVoiceStatus().then((next) => {
        if (request === statusRequest) setStatus(next);
      }, () => {
        if (request === statusRequest) setStatus({ supported: false, ready: false, state: "unavailable", message: "无法连接本机语音服务。" });
      });
    };
    refresh();
    window.addEventListener("focus", refresh);
    window.addEventListener("linyan:voice-inactive", refresh);
    return () => {
      statusRequest++;
      window.removeEventListener("focus", refresh);
      window.removeEventListener("linyan:voice-inactive", refresh);
    };
  }, [native]);

  const cancel = useCallback((showNotice = true) => {
    const current = capture.current;
    if (!current || !native) return;
    capture.current = null;
    setPhase("idle");
    setContinuous(false);
    if (current.continuous) setInterruptState((state) => state === "pausing" ? "failed" : state);
    if (showNotice) setNotice(current.continuous ? "持续收音已关闭" : "收音已取消");
    void native.CancelVoiceCapture(current.id).catch(() => {});
  }, [native]);

  const clearPlayback = useCallback(() => {
    playback.current++;
    speaking.current = false;
    verifiedSpeaking.current = null;
    setVerifiedPlaying(null);
  }, []);

  const silence = useCallback((force = false) => {
    const wasSpeaking = speaking.current;
    const verified = verifiedSpeaking.current;
    clearPlayback();
    if (!native || (!wasSpeaking && !force)) return;
    const cancelled = verified && native.CancelVerifiedVoice?.(verified.session);
    const stopped = force || !cancelled ? native.StopVoicePlayback() : undefined;
    const stopping = Promise.all([cancelled, stopped]).then(() => undefined);
    stoppingPlayback.current = stopping;
    const release = () => {
      if (stoppingPlayback.current === stopping) stoppingPlayback.current = null;
    };
    void stopping.then(release, release);
    return stopping;
  }, [clearPlayback, native]);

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
        setNotice("收音已停止，请重新开启听写");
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
      if (event.key !== "Escape" || (!capture.current && !speaking.current)) return;
      event.preventDefault();
      event.stopImmediatePropagation();
      cancelCapture();
    };
    window.addEventListener("blur", cancelCapture);
    window.addEventListener("linyan:voice-inactive", cancelCapture);
    const runtime = (window as Window & { runtime?: {
      EventsOnMultiple?: (event: string, callback: () => void, maxCallbacks: number) => () => void;
    } }).runtime;
    const unsubscribe = runtime?.EventsOnMultiple?.("linyan:voice-inactive", () => {
      window.dispatchEvent(new Event("linyan:voice-inactive"));
    }, -1);
    document.addEventListener("visibilitychange", onVisibility);
    window.addEventListener("keydown", onEscape, true);
    return () => {
      window.removeEventListener("blur", cancelCapture);
      window.removeEventListener("linyan:voice-inactive", cancelCapture);
      unsubscribe?.();
      document.removeEventListener("visibilitychange", onVisibility);
      window.removeEventListener("keydown", onEscape, true);
      resetAudio();
    };
  }, [cancel, resetAudio, silence]);

  useLayoutEffect(() => {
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
    if (!native || !status?.supported || !status.ready || capture.current || draft) return;
    const current: Capture = { id: voiceSessionId(), input, phase: "starting" };
    capture.current = current;
    silence();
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
    if (!native || !current || current.continuous || current.input !== input) return;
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
        setNotice("");
        if (status?.feedbackReady && !stoppingPlayback.current) {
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

  async function toggleDictation() {
    const current = capture.current;
    if (!current) await start("toggle");
    else if (current.input === "toggle") await finish("toggle");
  }

  async function stop() {
    cancel(false);
    setFailure("");
    setNotice("");
    const stopping = silence(true);
    const version = playback.current;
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
    if (current && !current.continuous && current.phase !== "transcribing" && (!input || current.input === input)) cancel();
  }

  const continuousReady = Boolean(status?.continuousReady && native?.StartContinuousVoice && native.NextContinuousVoiceEvent);

  async function toggleContinuous() {
    if (capture.current?.continuous) {
      cancel();
      return;
    }
    if (!continuousReady || !native?.StartContinuousVoice || !native.NextContinuousVoiceEvent || capture.current || draft) return;
    const current: Capture = { id: voiceSessionId(), input: "continuous", phase: "starting", continuous: true };
    capture.current = current;
    silence();
    setContinuous(true);
    setNotice("");
    setFailure("");
    setPhase("starting");
    try {
      await native.StartContinuousVoice(current.id, task?.id ?? "", task?.revision ?? 0);
      if (capture.current !== current) return;
      current.phase = "listening";
      setPhase(current.phase);
      let pendingOnsets = 0;
      while (capture.current === current) {
        const event = await native.NextContinuousVoiceEvent(current.id);
        if (capture.current !== current) return;
        if (event.kind === "idle") continue;
        if (event.kind === "ended") {
          setNotice(event.message ? voiceError(event.message, "持续收音已关闭") : "持续收音已关闭");
          return;
        }
        if (event.kind === "speech_started") {
          pendingOnsets++;
          silence();
          current.phase = "segmenting";
          setPhase(current.phase);
          if (task?.refreshAfterPause) setInterruptState("pausing");
          continue;
        }
        pendingOnsets = Math.max(0, pendingOnsets - 1);
        if (task?.refreshAfterPause) {
          await task.refreshAfterPause();
          if (capture.current !== current) return;
          setInterruptState(pendingOnsets ? "pausing" : "paused");
        }
        const text = event.text?.trim();
        if (text) {
          setDraft((previous) => ({ context, continuous: true, text: previous?.context === context && previous.text ? `${previous.text}\n${text}` : text }));
        }
        current.phase = pendingOnsets ? "segmenting" : "listening";
        setPhase(current.phase);
      }
    } catch (cause) {
      if (capture.current === current) setFailure(voiceError(cause, "持续收音已停止。"));
    } finally {
      if (capture.current === current) cancel(false);
    }
  }

  const stopVerified = useCallback((key: string) => {
    if (verifiedSpeaking.current?.key === key) silence();
  }, [silence]);

  const canSpeakVerified = Boolean(status?.feedbackReady && native?.SpeakVerifiedVoice && native.CancelVerifiedVoice);

  async function speakVerified(target: VerifiedVoiceTarget) {
    if (!canSpeakVerified || !native?.SpeakVerifiedVoice || speaking.current || stoppingPlayback.current ||
      (capture.current && capture.current.phase !== "listening")) return;
    const version = ++playback.current;
    const session = voiceSessionId();
    speaking.current = true;
    verifiedSpeaking.current = { key: target.key, session };
    setVerifiedPlaying(target.key);
    setNotice("");
    setFailure("");
    try {
      await native.SpeakVerifiedVoice(session, target.taskId, target.taskRevision, target.artifactId, target.artifactVersion, target.contentSHA256);
    } catch {
      if (version === playback.current) setFailure("无法播放当前已核验内容，请查看原文。");
    } finally {
      if (version === playback.current) clearPlayback();
    }
  }

  const updateDraft = (text: string) => setDraft((current) => current?.context === context ? { ...current, text } : current);
  const clearDraft = () => {
    if (capture.current?.continuous) cancel(false);
    setDraft(null);
    setNotice("");
  };
  return {
    status, phase, continuous, continuousReady, toggleContinuous, draft, updateDraft, clearDraft, notice, failure, interruptState,
    inputMode, saveInputMode, toggleDictation, cancel,
    start, finish, cancelHold, stop, speakVerified, stopVerified, canSpeakVerified, verifiedPlaying,
  };
}

export type DesktopVoiceState = ReturnType<typeof useDesktopVoice>;

export function VoiceControls({ voice, canInterrupt = false, disabled = false, taskPaused = true, onDictation }: {
  voice: DesktopVoiceState;
  canInterrupt?: boolean;
  disabled?: boolean;
  taskPaused?: boolean;
  onDictation?: (text: string) => void;
}) {
  const { status, phase, continuous, continuousReady, toggleContinuous, draft, notice, failure, interruptState, start, finish, cancelHold, stop, verifiedPlaying } = voice;
  const supported = Boolean(status?.supported);
  const { inputMode, toggleDictation, clearDraft, cancel } = voice;
  const hold = inputMode === "hold";
  const micStatus = microphoneMessage(status);
  const micDisabled = !supported || !status?.ready || disabled || continuous || Boolean(draft) || phase === "transcribing";
  const micActive = !continuous && (phase === "starting" || phase === "recording");
  const statusText = phase === "starting" ? "正在打开麦克风"
    : phase === "recording" ? (hold ? "正在收音 · 松手结束" : "正在收音 · 再按一次结束")
    : phase === "transcribing" ? "本机转写中"
    : phase === "listening" ? "持续收音中"
    : phase === "segmenting" ? "检测到说话 · 本机转写"
    : verifiedPlaying ? "正在播报已核验内容"
    : failure || notice || (status?.ready ? micStatus : status?.message);
  const inserted = useRef<VoiceDraft | null>(null);

  useLayoutEffect(() => {
    if (!onDictation || !draft || draft.continuous || inserted.current === draft || disabled ||
      interruptState === "pausing" || interruptState === "failed") return;
    inserted.current = draft;
    onDictation(draft.text);
    clearDraft();
  }, [onDictation, draft, disabled, interruptState, clearDraft]);

  useEffect(() => {
    function shortcut(event: KeyboardEvent) {
      if (micDisabled || event.defaultPrevented || event.isComposing || event.altKey || !event.shiftKey ||
        (!event.metaKey && !event.ctrlKey) || event.code !== "Digit9") return;
      event.preventDefault();
      if (event.repeat) return;
      if (hold) void start("shortcut");
      else void toggleDictation();
    }
    function release(event: KeyboardEvent) {
      if (hold && event.code === "Digit9") void finish("shortcut");
    }
    window.addEventListener("keydown", shortcut);
    window.addEventListener("keyup", release);
    return () => {
      window.removeEventListener("keydown", shortcut);
      window.removeEventListener("keyup", release);
    };
  }, [micDisabled, hold, start, finish, toggleDictation]);

  useEffect(() => {
    const orb = document.getElementById("orb");
    if (!orb || (phase === "idle" && !verifiedPlaying)) return;
    orb.dataset.voice = phase === "listening" || phase === "segmenting" ? "recording" : phase === "idle" ? "speaking" : phase;
    return () => { delete orb.dataset.voice; };
  }, [phase, verifiedPlaying]);

  if (!status && !canInterrupt && interruptState === "idle") return null;
  return (
    <div className="voice-controls" data-phase={phase} role="group" aria-label="语音控制">
      <div className="voice-buttons">
        {status && (
          <button
            type="button"
            className="voice-hold"
            disabled={micDisabled}
            aria-describedby={statusText ? "voice-status" : undefined}
            aria-keyshortcuts={dictationShortcut}
            aria-pressed={micActive}
            title="⌘ 或 Ctrl + Shift + 9"
            onClick={hold ? undefined : () => { void toggleDictation(); }}
            onPointerDown={(event) => {
              if (!hold || event.button !== 0 || event.isPrimary === false) return;
              event.currentTarget.setPointerCapture?.(event.pointerId);
              void start(`pointer:${event.pointerId}`);
            }}
            onPointerUp={(event) => { void finish(`pointer:${event.pointerId}`); }}
            onPointerCancel={(event) => cancelHold(`pointer:${event.pointerId}`)}
            onLostPointerCapture={(event) => cancelHold(`pointer:${event.pointerId}`)}
            onKeyDown={(event) => {
              if (!hold || !isHoldKey(event.key)) return;
              event.preventDefault();
              if (!event.repeat) void start(`key:${event.key}`);
            }}
            onKeyUp={(event) => {
              if (!hold || !isHoldKey(event.key)) return;
              event.preventDefault();
              void finish(`key:${event.key}`);
            }}
            onBlur={() => { if (hold) cancelHold(); }}
          >
            <span aria-hidden="true" dangerouslySetInnerHTML={{ __html: Mic }} />
            {hold ? "按住说话" : micActive ? "结束听写" : "开始听写"}
          </button>
        )}
        {!continuous && (micActive || phase === "transcribing") && (
          <button type="button" onClick={() => cancel()}>取消听写</button>
        )}
        {supported && (status?.continuousMessage || continuousReady || continuous) && (
          <button
            type="button"
            disabled={!continuous && (!continuousReady || disabled || Boolean(draft) || phase !== "idle")}
            title={!continuousReady ? status?.continuousMessage : undefined}
            aria-describedby={!continuousReady ? "continuous-voice-status" : statusText ? "voice-status" : undefined}
            aria-pressed={continuous}
            onClick={() => { void toggleContinuous(); }}
          >
            {continuous ? "关闭持续收音" : "开启持续对话"}
          </button>
        )}
        {(canInterrupt || verifiedPlaying || (!onDictation && supported)) && (
          <button type="button" className="voice-stop" title={supported && canInterrupt ? "停止播报并暂停当前任务" : undefined} onClick={() => { void stop(); }}>
            <span aria-hidden="true" dangerouslySetInnerHTML={{ __html: Square }} />
            {supported ? "停止播报" : "暂停任务"}
          </button>
        )}
      </div>
      {statusText && <div id="voice-status" className="dictation-status" role="status">
        {(micActive || continuous) && <span className="dictation-dot" aria-hidden="true" />}
        {statusText}
      </div>}
      {supported && !continuousReady && status?.continuousMessage && (
        <span id="continuous-voice-status" hidden>{status.continuousMessage}</span>
      )}
      {interruptState === "pausing" && <div role="status">正在暂停任务</div>}
      {interruptState === "paused" && taskPaused && <div role="status">任务已暂停</div>}
      {interruptState === "failed" && <div role="alert">暂停任务失败，请核对任务状态。</div>}
    </div>
  );
}

export function VerifiedVoicePlayback({ voice, task, artifact, run, review }: {
  voice: DesktopVoiceState;
  task: Task;
  artifact: Artifact;
  run?: Run;
  review?: Evidence;
}) {
  const exact = (task.status === "completed" || task.status === "waiting_user") &&
    artifact.kind === "markdown_draft" && artifact.scope === task.scope && Boolean(artifact.content_sha256) &&
    run?.id === task.active_run_id && run?.task_id === task.id && run.id === artifact.run_id && run.task_revision === task.revision &&
    (run.status === "completed" || run.status === "waiting_user") &&
    review?.independent_review && review.verdict === "pass" && Boolean(review.input_digest) && !review.unverified_items?.length &&
    !review.findings?.some((finding) => finding.severity !== "info") &&
    review.run_id === run.id && review.artifact_id === artifact.id && review.artifact_version === artifact.version &&
    review.artifact_content_sha256 === artifact.content_sha256;
  const key = exact && voice.canSpeakVerified
    ? JSON.stringify([task.id, task.revision, artifact.id, artifact.version, artifact.content_sha256, review.id]) : null;
  const { stopVerified } = voice;
  useLayoutEffect(() => () => { if (key) stopVerified(key); }, [key, stopVerified]);
  if (!key) return null;
  const playing = voice.verifiedPlaying === key;
  const canPlay = voice.phase === "idle" || voice.phase === "listening";
  return (
    <div className="row-left">
      <button type="button" className="btn" disabled={!playing && (!canPlay || Boolean(voice.verifiedPlaying))} onClick={() => {
        if (playing) void voice.stop();
        else void voice.speakVerified({ key, taskId: task.id, taskRevision: task.revision, artifactId: artifact.id, artifactVersion: artifact.version, contentSHA256: artifact.content_sha256 });
      }}>{playing ? "停止朗读" : "朗读已核验内容"}</button>
    </div>
  );
}

export function VoiceSettings({ voice }: { voice: DesktopVoiceState }) {
  const { status, inputMode, saveInputMode } = voice;
  if (!status) return null;
  return (
    <section className="card stack">
      <h2>本机语音</h2>
      <div className="row">
        <span>听写模型</span>
        <span>{status.ready ? "SenseVoice · 就绪" : status.message || "本机语音模型不可用"}</span>
      </div>
      {microphoneMessage(status) && <p className="muted">{microphoneMessage(status)}</p>}
      {status.supported && <>
        <label className="row">
          <span>听写方式</span>
          <select className="field-select" value={inputMode} onChange={(event) =>
            saveInputMode(event.target.value === "hold" ? "hold" : "toggle")}>
            <option value="toggle">点按开始和结束</option>
            <option value="hold">按住说话</option>
          </select>
        </label>
        <div className="row"><span>窗口内快捷键</span><kbd>⌘ 或 Ctrl + Shift + 9</kbd></div>
      </>}
    </section>
  );
}

export function VoiceTranscript({ voice, onConfirm, label = "采用转写", disabled = false, continuousOnly = false }: {
  voice: DesktopVoiceState;
  onConfirm: (text: string) => void;
  label?: string;
  disabled?: boolean;
  continuousOnly?: boolean;
}) {
  if (!voice.draft || (continuousOnly && !voice.draft.continuous && voice.interruptState !== "failed")) return null;
  const canConfirm = !disabled && Boolean(voice.draft.text.trim()) && voice.interruptState !== "pausing" &&
    voice.interruptState !== "failed" && voice.phase !== "segmenting";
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
