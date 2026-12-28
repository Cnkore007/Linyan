import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useDesktopVoice, VoiceControls, VoiceTranscript } from "../components/DesktopVoice";
import { TaskWorkbench } from "../components/TaskWorkbench";

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => { resolve = done; });
  return { promise, resolve };
}

function prepare(onInterrupt?: () => Promise<void>) {
  const bridge = {
    GetVoiceStatus: vi.fn().mockResolvedValue({ supported: true, ready: true, feedbackReady: true, state: "idle" }),
    StartVoiceCapture: vi.fn().mockResolvedValue(undefined),
    FinishVoiceCapture: vi.fn().mockResolvedValue("风险放最前面"),
    CancelVoiceCapture: vi.fn().mockResolvedValue(undefined),
    StopVoicePlayback: vi.fn().mockResolvedValue(undefined),
    SpeakVoiceFeedback: vi.fn().mockResolvedValue(undefined),
  };
  const confirm = vi.fn();
  vi.stubGlobal("go", { main: { DesktopVoice: bridge } });
  vi.stubGlobal("PointerEvent", MouseEvent);
  function Harness() {
    const voice = useDesktopVoice("test-task:1", onInterrupt);
    return <>
      <VoiceControls voice={voice} />
      <VoiceTranscript voice={voice} onConfirm={confirm} />
    </>;
  }
  render(<Harness />);
  return { bridge, confirm };
}

async function holdButton() {
  return screen.findByRole("button", { name: "按住说话" });
}

describe("desktop push-to-talk", () => {
  afterEach(() => vi.unstubAllGlobals());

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
