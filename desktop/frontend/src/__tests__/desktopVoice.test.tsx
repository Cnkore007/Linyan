import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useDesktopVoice, VerifiedVoicePlayback, VoiceControls, VoiceTranscript } from "../components/DesktopVoice";
import type { Artifact, Evidence, Run, Task } from "../types/linyan";
import { TaskWorkbench } from "../components/TaskWorkbench";

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => { resolve = done; });
  return { promise, resolve };
}

type TestedVoiceTask = NonNullable<Parameters<typeof useDesktopVoice>[2]>;

type HarnessProps = {
  context?: string;
  inline?: boolean;
  voiceTask?: TestedVoiceTask;
  playback?: { task: Task; artifact: Artifact; run: Run; review?: Evidence };
};

function prepare(onInterrupt?: () => Promise<void>, props: HarnessProps = {}, continuousReady = false) {
  const bridge = {
    GetVoiceStatus: vi.fn().mockResolvedValue({
      supported: true, ready: true, feedbackReady: true, state: "idle", continuousReady,
      continuousMessage: continuousReady ? undefined : "持续对话待真机验证",
    }),
    StartVoiceCapture: vi.fn().mockResolvedValue(undefined),
    FinishVoiceCapture: vi.fn().mockResolvedValue("风险放最前面"),
    CancelVoiceCapture: vi.fn().mockResolvedValue(undefined),
    StopVoicePlayback: vi.fn().mockResolvedValue(undefined),
    SpeakVoiceFeedback: vi.fn().mockResolvedValue(undefined),
    StartContinuousVoice: vi.fn().mockResolvedValue(undefined),
    NextContinuousVoiceEvent: vi.fn(),
    SpeakVerifiedVoice: vi.fn().mockResolvedValue(undefined),
    CancelVerifiedVoice: vi.fn().mockResolvedValue(undefined),
  };
  const confirm = vi.fn();
  vi.stubGlobal("go", { main: { DesktopVoice: bridge } });
  vi.stubGlobal("PointerEvent", MouseEvent);
  if (!props.inline) localStorage.setItem("linyan.voice.input-mode", "hold");
  const submit = vi.fn();
  function Harness({ context = "test-task:1", voiceTask, playback, inline }: HarnessProps) {
    const voice = useDesktopVoice(context, onInterrupt, voiceTask);
    const [text, setText] = useState("写周报");
    return <>
      {inline && <input aria-label="任务要求" value={text} onChange={(event) => setText(event.target.value)} />}
      <VoiceControls voice={voice} onDictation={inline ? (part) => setText((current) => `${current} ${part}`) : undefined} />
      {inline && <button type="button" onClick={() => submit(text)}>提交任务</button>}
      <VoiceTranscript voice={voice} continuousOnly={inline} onConfirm={confirm} />
      {playback && <VerifiedVoicePlayback voice={voice} {...playback} />}
    </>;
  }
  const { rerender } = render(<Harness {...props} />);
  return { bridge, confirm, submit, change: (next: HarnessProps) => rerender(<Harness {...next} />) };
}

async function holdButton() {
  return screen.findByRole("button", { name: "按住说话" });
}

describe("desktop push-to-talk", () => {
  afterEach(() => {
    localStorage.removeItem("linyan.voice.input-mode");
    vi.unstubAllGlobals();
  });

  it("appends toggle and shortcut dictation directly, waiting for the exact task pause before insertion", async () => {
    const pause = deferred<void>();
    const { bridge, submit } = prepare(() => pause.promise, { inline: true });
    const editor = screen.getByRole("textbox", { name: "任务要求" });
    fireEvent.click(await screen.findByRole("button", { name: "开始听写" }));
    await screen.findByText("正在收音 · 再按一次结束");
    fireEvent.click(screen.getByRole("button", { name: "结束听写" }));
    await waitFor(() => expect(bridge.FinishVoiceCapture).toHaveBeenCalledOnce());
    expect(editor).toHaveValue("写周报");
    await act(async () => pause.resolve());
    expect(editor).toHaveValue("写周报 风险放最前面");
    expect(screen.queryByRole("textbox", { name: "本机转写" })).not.toBeInTheDocument();

    bridge.FinishVoiceCapture.mockResolvedValueOnce("别发");
    const shortcut = { ctrlKey: true, shiftKey: true, code: "Digit9" };
    fireEvent.keyDown(editor, shortcut);
    await screen.findByText("正在收音 · 再按一次结束");
    fireEvent.keyDown(editor, { ...shortcut, repeat: true });
    expect(bridge.FinishVoiceCapture).toHaveBeenCalledOnce();
    fireEvent.keyDown(editor, shortcut);
    await waitFor(() => expect(editor).toHaveValue("写周报 风险放最前面 别发"));
    expect(submit).not.toHaveBeenCalled();
    fireEvent.change(editor, { target: { value: "先核对风险，别发" } });
    fireEvent.click(screen.getByRole("button", { name: "提交任务" }));
    expect(submit).toHaveBeenCalledWith("先核对风险，别发");
  });

  it("keeps continuous voice closed by default and waits for an explicit opt-in", async () => {
    const { bridge } = prepare();
    const continuous = await screen.findByRole("button", { name: "开启持续对话" });
    expect(continuous).toBeDisabled();
    expect(continuous).toHaveAccessibleDescription("持续对话待真机验证");
    fireEvent.click(continuous);
    expect(bridge.StartContinuousVoice).not.toHaveBeenCalled();
  });

  it("keeps continuous transcripts pending until the selected revision is frozen and preserves manual edits", async () => {
    const freezeRefresh = deferred<void>();
    const refreshAfterPause = vi.fn().mockReturnValueOnce(freezeRefresh.promise).mockResolvedValue(undefined);
    const { bridge, confirm } = prepare(undefined, { voiceTask: { id: "report", revision: 12, refreshAfterPause } }, true);
    const onset = deferred<{ kind: "speech_started" }>();
    const first = deferred<{ kind: "segment"; text: string }>();
    const nextOnset = deferred<{ kind: "speech_started" }>();
    const second = deferred<{ kind: "segment"; text: string }>();
    bridge.NextContinuousVoiceEvent.mockResolvedValueOnce({ kind: "idle" }).mockReturnValueOnce(onset.promise).mockReturnValueOnce(first.promise)
      .mockReturnValueOnce(nextOnset.promise).mockReturnValueOnce(second.promise).mockReturnValue(new Promise(() => {}));
    const enable = await screen.findByRole("button", { name: "开启持续对话" });
    expect(bridge.StartContinuousVoice).not.toHaveBeenCalled();
    fireEvent.click(enable);
    await screen.findByText("持续收音中");
    const [session] = bridge.StartContinuousVoice.mock.calls[0];
    expect(bridge.StartContinuousVoice).toHaveBeenCalledWith(session, "report", 12);
    await act(async () => onset.resolve({ kind: "speech_started" }));
    expect(screen.getByText("正在暂停任务")).toBeInTheDocument();
    await act(async () => first.resolve({ kind: "segment", text: "风险放最前面" }));
    expect(refreshAfterPause).toHaveBeenCalledOnce();
    expect(screen.queryByRole("textbox", { name: "本机转写" })).not.toBeInTheDocument();
    await act(async () => freezeRefresh.resolve());
    const editor = await screen.findByRole("textbox", { name: "本机转写" });
    fireEvent.change(editor, { target: { value: "先列风险。" } });
    await act(async () => nextOnset.resolve({ kind: "speech_started" }));
    expect(screen.getByRole("button", { name: "采用转写" })).toBeDisabled();
    await act(async () => second.resolve({ kind: "segment", text: "别发给客户" }));
    expect(editor).toHaveValue("先列风险。\n别发给客户");
    expect(confirm).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "采用转写" }));
    expect(confirm).toHaveBeenCalledWith("先列风险。\n别发给客户");
    expect(bridge.CancelVoiceCapture).toHaveBeenCalledWith(session);
  });

  it("closes continuous capture when the native pause cannot be confirmed", async () => {
    const refreshed = vi.fn();
    const { bridge, confirm } = prepare(undefined, { voiceTask: { id: "report", revision: 5, refreshAfterPause: refreshed } }, true);
    const terminal = deferred<{ kind: "ended"; message: string }>();
    bridge.NextContinuousVoiceEvent.mockResolvedValueOnce({ kind: "speech_started" }).mockReturnValueOnce(terminal.promise);
    fireEvent.click(await screen.findByRole("button", { name: "开启持续对话" }));
    await screen.findByText("正在暂停任务");
    await act(async () => terminal.resolve({ kind: "ended", message: "无法确认当前任务已冻结，请检查任务状态后重试。" }));
    expect(bridge.CancelVoiceCapture).toHaveBeenCalledWith(bridge.StartContinuousVoice.mock.calls[0][0]);
    expect(screen.getByRole("alert")).toHaveTextContent("暂停任务失败");
    expect(screen.queryByRole("textbox", { name: "本机转写" })).not.toBeInTheDocument();
    expect(refreshed).not.toHaveBeenCalled();
    expect(confirm).not.toHaveBeenCalled();
  });

  it("drops late continuous results on native inactivity and on task revision changes", async () => {
    const unsubscribe = vi.fn();
    const eventsOnMultiple = vi.fn().mockReturnValue(unsubscribe);
    vi.stubGlobal("runtime", { EventsOnMultiple: eventsOnMultiple });
    const refreshAfterPause = vi.fn().mockResolvedValue(undefined);
    const { bridge, change } = prepare(undefined, { voiceTask: { id: "report", revision: 1, refreshAfterPause } }, true);
    const pending = deferred<{ kind: "segment"; text: string }>();
    bridge.NextContinuousVoiceEvent.mockReturnValueOnce(pending.promise);
    fireEvent.click(await screen.findByRole("button", { name: "开启持续对话" }));
    await screen.findByText("持续收音中");
    expect(eventsOnMultiple).toHaveBeenCalledWith("linyan:voice-inactive", expect.any(Function), -1);
    await act(async () => { eventsOnMultiple.mock.calls[0][1](); });
    expect(bridge.CancelVoiceCapture).toHaveBeenCalledWith(bridge.StartContinuousVoice.mock.calls[0][0]);
    expect(bridge.GetVoiceStatus).toHaveBeenCalledTimes(2);
    await act(async () => pending.resolve({ kind: "segment", text: "迟到语段" }));
    const stale = deferred<{ kind: "speech_started" }>();
    bridge.NextContinuousVoiceEvent.mockReturnValueOnce(stale.promise);
    fireEvent.click(screen.getByRole("button", { name: "开启持续对话" }));
    await screen.findByText("持续收音中");
    change({ context: "report:2", voiceTask: { id: "report", revision: 2, refreshAfterPause } });
    expect(bridge.CancelVoiceCapture).toHaveBeenCalledWith(bridge.StartContinuousVoice.mock.calls[1][0]);
    await act(async () => stale.resolve({ kind: "speech_started" }));
    expect(refreshAfterPause).not.toHaveBeenCalled();
    expect(screen.queryByRole("textbox", { name: "本机转写" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "开启持续对话" })).toHaveAttribute("aria-pressed", "false");
  });

  it("speaks only an exact, current independent pass and cancels the selected session when its evidence changes", async () => {
    const task: Task = { id: "report", title: "周报", goal: "写周报", scope: "personal", kind: "weekly_report", status: "completed", revision: 3,
      budget_cap_cents: 0, local_only: true, active_run_id: "active-run", created_at: "", updated_at: "" };
    const artifact: Artifact = { id: "draft", run_id: "active-run", version: 2, scope: "personal", kind: "markdown_draft", title: "周报",
      content: "仅展示原文", content_sha256: "draft-digest", accepted: true, created_at: "" };
    const run: Run = { id: "active-run", task_id: task.id, task_revision: 3, engine_id: "local", executor_id: "writer", epoch: 1, status: "completed",
      cost_cents: 0, context_stats: { routing_bytes: 0, skill_meta_bytes: 0, skill_body_bytes: 0, tool_schema_bytes: 0, retry_bytes: 0 }, started_at: "" };
    const review: Evidence = { id: "evidence", artifact_id: artifact.id, artifact_version: artifact.version,
      artifact_content_sha256: artifact.content_sha256, run_id: run.id, check_method: "independent", input_digest: "input-digest",
      verdict: "pass", independent_review: true, created_at: "" };
    const { bridge, change } = prepare(undefined, { playback: { task, artifact, run, review: { ...review, independent_review: false } } });
    await holdButton();
    expect(screen.queryByRole("button", { name: "朗读已核验内容" })).not.toBeInTheDocument();
    change({ playback: { task, artifact, run, review: { ...review, artifact_version: 1 } } });
    expect(screen.queryByRole("button", { name: "朗读已核验内容" })).not.toBeInTheDocument();
    change({ playback: { task: { ...task, revision: 4 }, artifact, run, review } });
    expect(screen.queryByRole("button", { name: "朗读已核验内容" })).not.toBeInTheDocument();
    change({ playback: { task, artifact: { ...artifact, kind: "weekly_report" }, run, review } });
    expect(screen.queryByRole("button", { name: "朗读已核验内容" })).not.toBeInTheDocument();
    change({ playback: { task, artifact, run: { ...run, status: "running" }, review } });
    expect(screen.queryByRole("button", { name: "朗读已核验内容" })).not.toBeInTheDocument();
    change({ playback: { task, artifact, run, review: { ...review, input_digest: "" } } });
    expect(screen.queryByRole("button", { name: "朗读已核验内容" })).not.toBeInTheDocument();
    change({ playback: { task, artifact, run, review: { ...review, findings: [{ severity: "warn", code: "fixture", message: "待确认" }] } } });
    expect(screen.queryByRole("button", { name: "朗读已核验内容" })).not.toBeInTheDocument();
    change({ playback: { task, artifact, run, review } });
    const pending = deferred<void>();
    bridge.SpeakVerifiedVoice.mockReturnValueOnce(pending.promise);
    fireEvent.click(await screen.findByRole("button", { name: "朗读已核验内容" }));
    const [session] = bridge.SpeakVerifiedVoice.mock.calls[0];
    expect(bridge.SpeakVerifiedVoice).toHaveBeenCalledWith(session, task.id, task.revision, artifact.id, artifact.version, artifact.content_sha256);
    expect(screen.getByRole("button", { name: "停止朗读" })).toBeInTheDocument();
    change({ playback: { task, artifact, run, review: { ...review, verdict: "warn" } } });
    expect(bridge.CancelVerifiedVoice).toHaveBeenCalledWith(session);
    await act(async () => pending.resolve());
    expect(screen.queryByRole("button", { name: "停止朗读" })).not.toBeInTheDocument();

    change({ playback: { task, artifact, run, review } });
    const next = deferred<void>();
    bridge.SpeakVerifiedVoice.mockReturnValueOnce(next.promise);
    fireEvent.click(screen.getByRole("button", { name: "朗读已核验内容" }));
    fireEvent.click(screen.getByRole("button", { name: "停止朗读" }));
    expect(bridge.CancelVerifiedVoice).toHaveBeenLastCalledWith(bridge.SpeakVerifiedVoice.mock.calls[1][0]);
    expect(bridge.StopVoicePlayback).toHaveBeenCalledOnce();
    await act(async () => next.resolve());
    expect(screen.queryByRole("button", { name: "停止朗读" })).not.toBeInTheDocument();
  });

  it("uses one capture session per pointer hold and applies only edited, confirmed text", async () => {
    const { bridge, confirm } = prepare();
    const hold = await holdButton();
    expect(bridge.StartVoiceCapture).not.toHaveBeenCalled();
    fireEvent.pointerDown(hold, { button: 0 });
    await screen.findByText("正在收音 · 松手结束");
    fireEvent.pointerUp(hold, { button: 0 });
    fireEvent.lostPointerCapture(hold);
    const editable = await screen.findByRole("textbox", { name: "本机转写" });
    expect(editable).toHaveValue("风险放最前面");
    expect(bridge.FinishVoiceCapture).toHaveBeenCalledWith(bridge.StartVoiceCapture.mock.calls[0][0]);
    expect(bridge.CancelVoiceCapture).not.toHaveBeenCalled();
    expect(confirm).not.toHaveBeenCalled();
    fireEvent.change(editable, { target: { value: "风险放最前面，先给我看。" } });
    fireEvent.click(screen.getByRole("button", { name: "采用转写" }));
    expect(confirm).toHaveBeenCalledOnce();
    expect(confirm).toHaveBeenCalledWith("风险放最前面，先给我看。");
  });

  it("cancels a pending permission/start immediately on blur and ignores the late start", async () => {
    const { bridge } = prepare();
    const pending = deferred<void>();
    bridge.StartVoiceCapture.mockReturnValueOnce(pending.promise);
    const hold = await holdButton();
    fireEvent.keyDown(hold, { key: " " });
    fireEvent.keyDown(hold, { key: " ", repeat: true });
    fireEvent.blur(window);
    expect(bridge.StartVoiceCapture).toHaveBeenCalledOnce();
    expect(bridge.CancelVoiceCapture).toHaveBeenCalledWith(bridge.StartVoiceCapture.mock.calls[0][0]);
    await act(async () => pending.resolve());
    fireEvent.keyUp(hold, { key: " " });
    expect(bridge.FinishVoiceCapture).not.toHaveBeenCalled();
    expect(screen.getByText("收音已取消")).toBeInTheDocument();
  });

  it("keeps sending restrictions distinct from switching an external task to local-only", async () => {
    const revise = vi.fn().mockResolvedValue(undefined);
    render(<TaskWorkbench
      detail={{
        task: { id: "report", title: "周报", goal: "写周报", scope: "personal", kind: "weekly_report", revision: 1, status: "paused", budget_cap_cents: 10, local_only: false, created_at: "", updated_at: "" },
        actions: [], artifacts: [], evidences: [], grants: [], runs: [], waiting: [],
      }}
      onBack={() => {}}
      onRefresh={async () => {}}
      onPause={async () => {}}
      onCancel={async () => {}}
      onRevise={revise}
      onCorrection={async () => {}}
    />);
    const goal = screen.getByLabelText("修改任务目标");
    const localOnly = screen.getByRole("checkbox", { name: "改为仅本机处理" });
    const save = screen.getByRole("button", { name: "保存目标并撤销旧授权" });
    fireEvent.change(goal, { target: { value: "别发给客户，先给我看" } });
    expect(localOnly).not.toBeChecked();
    fireEvent.click(save);
    await screen.findByText(/新目标已保存/);
    expect(revise).toHaveBeenLastCalledWith("report", "别发给客户，先给我看", false, true);
    fireEvent.change(goal, { target: { value: "只在本机处理" } });
    expect(localOnly).toBeChecked();
    fireEvent.click(save);
    await screen.findByText(/新目标已保存/);
    expect(revise).toHaveBeenLastCalledWith("report", "只在本机处理", true, false);
  });

  it("dispatches stop and task pause independently of transcription and discards late text", async () => {
    const paused = deferred<void>();
    const interrupt = vi.fn().mockReturnValue(paused.promise);
    const { bridge, confirm } = prepare(interrupt);
    const transcription = deferred<string>();
    bridge.FinishVoiceCapture.mockReturnValueOnce(transcription.promise);
    const hold = await holdButton();
    fireEvent.keyDown(hold, { key: "Enter" });
    expect(interrupt).toHaveBeenCalledOnce();
    expect(bridge.FinishVoiceCapture).not.toHaveBeenCalled();
    await screen.findByText("正在收音 · 松手结束");
    fireEvent.keyUp(hold, { key: "Enter" });
    await screen.findByText("本机转写中");
    fireEvent.click(screen.getByRole("button", { name: "停止播报" }));
    expect(bridge.StopVoicePlayback).toHaveBeenCalledOnce();
    expect(bridge.CancelVoiceCapture).toHaveBeenCalledOnce();
    expect(interrupt).toHaveBeenCalledTimes(2);
    await act(async () => {
      transcription.resolve("尚未确认的转写");
      paused.resolve();
    });
    await waitFor(() => expect(screen.getByText("任务已暂停")).toBeInTheDocument());
    expect(screen.queryByRole("textbox", { name: "本机转写" })).not.toBeInTheDocument();
    expect(bridge.SpeakVoiceFeedback).not.toHaveBeenCalled();
    expect(confirm).not.toHaveBeenCalled();
  });
});
