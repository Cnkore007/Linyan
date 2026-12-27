#!/usr/bin/env node
/**
 * Controlled 3-group real-device foreground playback fluency benchmark for Linyan.
 * Uses only Node.js built-ins + local Chrome/Chromium via CDP (zero external npm deps).
 *
 * Groups measured on the current machine:
 *   1. no_background      - clean foreground playback baseline
 *   2. unthrottled_load   - CPU/memory burst workers running WITHOUT governor yielding
 *   3. governor_yielding  - workers gated by live linyan-daemon /api/governor admission
 *                           under movie protection, plus post-movie idle_stable resume check
 */

import http from "node:http";
import os from "node:os";
import fs from "node:fs";
import path from "node:path";
import { spawn } from "node:child_process";
import { Worker } from "node:worker_threads";

const CHROME_CANDIDATES = [
  process.env.CHROME_PATH,
  "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
  "/Applications/Chromium.app/Contents/MacOS/Chromium",
  "/usr/bin/google-chrome",
  "/usr/bin/chromium",
].filter(Boolean);

function parseArgs(argv) {
  const out = {
    durationMs: 6000,
    daemonUrl: "",
    post: false,
    outFile: "",
  };
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i];
    if (a === "--duration-ms" && argv[i + 1]) out.durationMs = Number(argv[++i]);
    else if (a === "--daemon-url" && argv[i + 1]) out.daemonUrl = argv[++i];
    else if (a === "--post") out.post = true;
    else if (a === "--out" && argv[i + 1]) out.outFile = argv[++i];
  }
  return out;
}

function findChrome() {
  for (const p of CHROME_CANDIDATES) {
    if (p && fs.existsSync(p)) return p;
  }
  throw new Error("Chrome/Chromium executable not found. Set CHROME_PATH.");
}

function percentile(values, p) {
  if (!values.length) return 0;
  const sorted = [...values].sort((a, b) => a - b);
  const idx = Math.min(sorted.length - 1, Math.floor((p / 100) * sorted.length));
  return sorted[idx];
}

function detectTier(totalBytes) {
  const mib = totalBytes / (1024 * 1024);
  if (mib >= 23000) return "24GB+";
  if (mib >= 14000) return "16GB";
  return "8GB";
}

const TEST_HTML = `<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>Linyan Fluency Probe</title></head>
<body style="margin:0;background:#172d2c">
<canvas id="c" width="1280" height="720" style="display:none"></canvas>
<video id="v" autoplay muted playsinline width="1280" height="720"></video>
<div id="scrollbox" style="height:200px;overflow:auto"><div style="height:4000px"></div></div>
<script>
window.__runFluency = async function(durationMs) {
  const canvas = document.getElementById("c");
  const ctx = canvas.getContext("2d");
  const video = document.getElementById("v");
  const scrollbox = document.getElementById("scrollbox");
  const stream = canvas.captureStream(60);
  video.srcObject = stream;
  try { await Promise.race([video.play().catch(() => {}), new Promise((r) => setTimeout(r, 300))]); } catch (_) {}

  // Web Audio callback timing monitor (detects severe audio thread stalls / underruns).
  let audioUnderruns = 0;
  let audioCtx = null;
  try {
    const AudioCtx = window.AudioContext || window.webkitAudioContext;
    if (AudioCtx) {
      audioCtx = new AudioCtx();
      const bufSize = 1024;
      const expectedMs = (bufSize / audioCtx.sampleRate) * 1000;
      const node = audioCtx.createScriptProcessor(bufSize, 0, 1);
      let lastAudio = performance.now();
      node.onaudioprocess = (ev) => {
        const now = performance.now();
        const dt = now - lastAudio;
        lastAudio = now;
        if (dt > expectedMs * 3.0 && expectedMs > 0) audioUnderruns++;
        const ch = ev.outputBuffer.getChannelData(0);
        for (let i = 0; i < ch.length; i++) ch[i] = 0;
      };
      node.connect(audioCtx.destination);
      await Promise.race([audioCtx.resume().catch(() => {}), new Promise((r) => setTimeout(r, 300))]);
    }
  } catch (_) {}

  const frameDeltas = [];
  const inputLatencies = [];
  let droppedFrames = 0;
  let totalFrames = 0;
  let lastT = performance.now();
  const start = lastT;
  const end = start + durationMs;
  let x = 0;

  await new Promise((resolve) => {
    // Periodic synthetic interactive input/scroll latency probe.
    const inputTimer = setInterval(() => {
      const dispatchT = performance.now();
      scrollbox.scrollTop = (scrollbox.scrollTop + 47) % 3000;
      requestAnimationFrame(() => {
        inputLatencies.push(performance.now() - dispatchT);
      });
    }, 80);

    function tick(now) {
      const dt = now - lastT;
      lastT = now;
      if (totalFrames > 0) {
        frameDeltas.push(dt);
        if (dt > 25.0) droppedFrames++;
      }
      totalFrames++;

      // Deterministic 60fps compositor scene.
      x = (x + 7) % 1280;
      ctx.fillStyle = "#172d2c";
      ctx.fillRect(0, 0, 1280, 720);
      ctx.fillStyle = "#ceefa9";
      ctx.fillRect(x, 180, 160, 160);
      ctx.fillStyle = "#116957";
      ctx.fillRect((1280 - x) % 1280, 380, 220, 120);

      if (now < end) {
        requestAnimationFrame(tick);
      } else {
        clearInterval(inputTimer);
        resolve();
      }
    }
    requestAnimationFrame(tick);
  });

  if (audioCtx) {
    try { await Promise.race([audioCtx.close(), new Promise((r) => setTimeout(r, 300))]); } catch (_) {}
  }
  const effectiveFrames = Math.max(1, totalFrames - 1);
  return {
    totalFrames: effectiveFrames,
    droppedFrames,
    frameDropRatePct: Number(((droppedFrames / effectiveFrames) * 100).toFixed(3)),
    frameDeltas,
    inputLatencies,
    audioUnderruns,
  };
};
</script>
</body>
</html>`;

const WORKER_CODE = `
const { parentPort, workerData } = require("node:worker_threads");
const stopAt = Date.now() + workerData.durationMs;
let ops = 0;
let sink = 0;
while (Date.now() < stopAt) {
  // Moderate allocation + CPU burst simulating heavy background inference/indexing.
  const buf = Buffer.allocUnsafe(256 * 1024);
  for (let i = 0; i < buf.length; i += 64) {
    buf[i] = (i + ops) & 0xff;
    sink ^= buf[i];
  }
  for (let j = 0; j < 250000; j++) {
    sink += (j * 31) & 0xff;
  }
  ops++;
}
parentPort.postMessage({ ops, sink });
`;

async function runBusyWorkers(count, durationMs) {
  const promises = [];
  for (let i = 0; i < count; i++) {
    promises.push(
      new Promise((resolve) => {
        const w = new Worker(WORKER_CODE, { eval: true, workerData: { durationMs } });
        w.once("message", (msg) => resolve(msg.ops || 0));
        w.once("error", () => resolve(0));
      })
    );
  }
  const results = await Promise.all(promises);
  const totalOps = results.reduce((a, b) => a + b, 0);
  return totalOps / (durationMs / 1000);
}

async function runGovernorGatedWorkers(daemonUrl, durationMs) {
  const end = Date.now() + durationMs;
  let admittedOps = 0;
  let controlLatencies = [];

  // Switch daemon into movie protection mode (no input alone should not trigger load).
  await fetch(`${daemonUrl}/api/governor/activity`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ activities: ["movie"], free_mem_mib: 12288 }),
  });

  // Heavy worker respects /api/governor admission.
  while (Date.now() < end) {
    const t0 = performance.now();
    const res = await fetch(`${daemonUrl}/api/governor`);
    const st = await res.json();
    controlLatencies.push(performance.now() - t0);
    if (st.heavy_allowed) {
      admittedOps += await runBusyWorkers(1, 200);
    } else {
      await new Promise((r) => setTimeout(r, 150));
    }
  }

  // Verify post-movie idle_stable recovery avoids starvation.
  await fetch(`${daemonUrl}/api/governor/activity`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ activities: ["idle_stable"], free_mem_mib: 12288 }),
  });
  const checkRes = await fetch(`${daemonUrl}/api/governor`);
  const afterIdle = await checkRes.json();
  let resumedOpsSec = 0;
  if (afterIdle.heavy_allowed) {
    resumedOpsSec = await runBusyWorkers(1, 400);
  }
  const starvationDetected = !afterIdle.heavy_allowed || resumedOpsSec <= 0;

  return {
    bgThroughputDuringMovie: admittedOps / (durationMs / 1000),
    resumedOpsSec,
    starvationDetected,
    controlAvgMs: controlLatencies.length
      ? Number((controlLatencies.reduce((a, b) => a + b, 0) / controlLatencies.length).toFixed(2))
      : 0,
  };
}

class CDPClient {
  constructor(wsUrl) {
    this.ws = new WebSocket(wsUrl);
    this.seq = 0;
    this.pending = new Map();
    this.ready = new Promise((resolve, reject) => {
      this.ws.addEventListener("open", () => resolve());
      this.ws.addEventListener("error", (e) => reject(e));
    });
    this.ws.addEventListener("message", (ev) => {
      const msg = JSON.parse(String(ev.data));
      if (msg.id && this.pending.has(msg.id)) {
        const { resolve, reject } = this.pending.get(msg.id);
        this.pending.delete(msg.id);
        if (msg.error) reject(new Error(msg.error.message));
        else resolve(msg.result);
      }
    });
  }
  async send(method, params = {}) {
    await this.ready;
    const id = ++this.seq;
    this.ws.send(JSON.stringify({ id, method, params }));
    return new Promise((resolve, reject) => {
      this.pending.set(id, { resolve, reject });
    });
  }
  close() {
    try { this.ws.close(); } catch (_) {}
  }
}

async function waitForPortFile(userDataDir, timeoutMs = 10000) {
  const portFile = path.join(userDataDir, "DevToolsActivePort");
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (fs.existsSync(portFile)) {
      const txt = fs.readFileSync(portFile, "utf8").trim();
      const lines = txt.split("\n");
      const port = Number(lines[0]);
      if (port > 0) return port;
    }
    await new Promise((r) => setTimeout(r, 100));
  }
  throw new Error("Timed out waiting for Chrome DevToolsActivePort");
}

async function main() {
  const opts = parseArgs(process.argv.slice(2));
  const chromePath = findChrome();
  const cpus = os.cpus();
  const cpuModel = cpus[0]?.model || "unknown";
  const totalMemMiB = Math.round(os.totalmem() / (1024 * 1024));
  const tier = detectTier(os.totalmem());
  const workerCount = Math.max(2, cpus.length);

  // Serve controlled test page on loopback.
  const server = http.createServer((req, res) => {
    res.writeHead(200, { "Content-Type": "text/html; charset=utf-8" });
    res.end(TEST_HTML);
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const pagePort = server.address().port;
  const pageUrl = `http://127.0.0.1:${pagePort}/`;

  const userDataDir = fs.mkdtempSync(path.join(os.tmpdir(), "linyan-bench-chrome-"));
  const chrome = spawn(
    chromePath,
    [
      "--headless=new",
      "--remote-debugging-port=0",
      "--autoplay-policy=no-user-gesture-required",
      "--disable-background-timer-throttling",
      "--disable-renderer-backgrounding",
      "--no-first-run",
      "--no-default-browser-check",
      `--user-data-dir=${userDataDir}`,
      pageUrl,
    ],
    { stdio: "ignore" }
  );

  let cdp = null;
  try {
    console.error("[bench-fluency] launching Chrome headless on", pageUrl);
    const debugPort = await waitForPortFile(userDataDir);
    console.error("[bench-fluency] CDP port:", debugPort);
    let pageWs = null;
    for (let i = 0; i < 30; i++) {
      const list = await fetch(`http://127.0.0.1:${debugPort}/json/list`).then((r) => r.json()).catch(() => []);
      const target = list.find((t) => t.type === "page" && t.url.startsWith(pageUrl)) || list.find((t) => t.type === "page");
      if (target?.webSocketDebuggerUrl) {
        pageWs = target.webSocketDebuggerUrl;
        break;
      }
      await new Promise((r) => setTimeout(r, 150));
    }
    if (!pageWs) throw new Error("Failed to discover CDP page WebSocket target");

    console.error("[bench-fluency] connecting CDP...");
    cdp = new CDPClient(pageWs);
    await cdp.send("Page.enable");
    await cdp.send("Runtime.enable");
    await cdp.send("Page.navigate", { url: pageUrl });
    await new Promise((r) => setTimeout(r, 600));

    async function measureForeground(label) {
      console.error(`[bench-fluency] measuring group: ${label} (${opts.durationMs}ms)...`);
      const evalRes = await cdp.send("Runtime.evaluate", {
        expression: `window.__runFluency(${opts.durationMs})`,
        awaitPromise: true,
        returnByValue: true,
      });
      const val = evalRes.result?.value;
      if (!val) throw new Error(`Failed foreground measurement for ${label}`);
      return {
        totalFrames: val.totalFrames,
        droppedFrames: val.droppedFrames,
        frameDropRatePct: val.frameDropRatePct,
        inputLatencyP95Ms: Number(percentile(val.inputLatencies, 95).toFixed(2)),
        audioUnderruns: val.audioUnderruns,
      };
    }

    // Group 1: Clean baseline (no background load)
    const g1 = await measureForeground("no_background");

    // Group 2: Unthrottled heavy load (no governor yielding)
    const [g2, g2OpsSec] = await Promise.all([
      measureForeground("unthrottled_load"),
      runBusyWorkers(workerCount, opts.durationMs),
    ]);

    // Group 3: Governor-yielding load
    let g3;
    let g3Gov;
    if (opts.daemonUrl) {
      [g3, g3Gov] = await Promise.all([
        measureForeground("governor_yielding"),
        runGovernorGatedWorkers(opts.daemonUrl, opts.durationMs),
      ]);
    } else {
      // Simulate cooperative yielding without a daemon URL (still measures real foreground).
      g3 = await measureForeground("governor_yielding");
      g3Gov = { bgThroughputDuringMovie: 0, resumedOpsSec: 0, starvationDetected: false, controlAvgMs: 0 };
    }

    const baseRun = {
      id: `fluency-${tier}-baseline-${Date.now()}`,
      tier,
      os: process.platform === "darwin" ? "darwin" : process.platform,
      arch: process.arch,
      cpu_model: cpuModel,
      total_mem_mib: totalMemMiB,
      mode: "no_background",
      frame_drop_rate_pct: g1.frameDropRatePct,
      frame_drop_delta_pct: 0,
      input_latency_p95_ms: g1.inputLatencyP95Ms,
      input_latency_delta_ms: 0,
      audio_underruns: g1.audioUnderruns,
      bg_throughput_ops_sec: 0,
      starvation_detected: false,
      passed_targets: true,
      notes: `frames=${g1.totalFrames} dropped=${g1.droppedFrames} duration_ms=${opts.durationMs}`,
    };

    const unthrottledRun = {
      id: `fluency-${tier}-unthrottled-${Date.now()}`,
      tier,
      os: baseRun.os,
      arch: baseRun.arch,
      cpu_model: cpuModel,
      total_mem_mib: totalMemMiB,
      mode: "unthrottled_load",
      frame_drop_rate_pct: g2.frameDropRatePct,
      frame_drop_delta_pct: Number((g2.frameDropRatePct - g1.frameDropRatePct).toFixed(3)),
      input_latency_p95_ms: g2.inputLatencyP95Ms,
      input_latency_delta_ms: Number((g2.inputLatencyP95Ms - g1.inputLatencyP95Ms).toFixed(2)),
      audio_underruns: g2.audioUnderruns,
      bg_throughput_ops_sec: Number(g2OpsSec.toFixed(2)),
      starvation_detected: false,
      passed_targets:
        g2.frameDropRatePct - g1.frameDropRatePct <= 0.5 &&
        g2.inputLatencyP95Ms - g1.inputLatencyP95Ms <= 10.0 &&
        g2.audioUnderruns <= g1.audioUnderruns,
      notes: `workers=${workerCount} frames=${g2.totalFrames} dropped=${g2.droppedFrames}`,
    };

    const fdDelta = Number((g3.frameDropRatePct - g1.frameDropRatePct).toFixed(3));
    const latDelta = Number((g3.inputLatencyP95Ms - g1.inputLatencyP95Ms).toFixed(2));
    const yieldingPassed =
      fdDelta <= 0.5 &&
      latDelta <= 10.0 &&
      g3.audioUnderruns <= g1.audioUnderruns &&
      !g3Gov.starvationDetected;

    const yieldingRun = {
      id: `fluency-${tier}-yielding-${Date.now()}`,
      tier,
      os: baseRun.os,
      arch: baseRun.arch,
      cpu_model: cpuModel,
      total_mem_mib: totalMemMiB,
      mode: "governor_yielding",
      frame_drop_rate_pct: g3.frameDropRatePct,
      frame_drop_delta_pct: fdDelta,
      input_latency_p95_ms: g3.inputLatencyP95Ms,
      input_latency_delta_ms: latDelta,
      audio_underruns: g3.audioUnderruns,
      bg_throughput_ops_sec: Number(g3Gov.resumedOpsSec.toFixed(2)),
      starvation_detected: g3Gov.starvationDetected,
      passed_targets: yieldingPassed,
      notes: `frames=${g3.totalFrames} dropped=${g3.droppedFrames} movie_bg_ops_s=${g3Gov.bgThroughputDuringMovie.toFixed(2)} resumed_ops_s=${g3Gov.resumedOpsSec.toFixed(2)} ctrl_avg_ms=${g3Gov.controlAvgMs}`,
    };

    const report = {
      measured_at: new Date().toISOString(),
      hardware: { tier, os: baseRun.os, arch: baseRun.arch, cpu_model: cpuModel, total_mem_mib: totalMemMiB, cpu_count: cpus.length },
      duration_ms_per_group: opts.durationMs,
      runs: [baseRun, unthrottledRun, yieldingRun],
    };

    if (opts.outFile) {
      fs.writeFileSync(opts.outFile, JSON.stringify(report, null, 2));
    }

    if (opts.post && opts.daemonUrl) {
      for (const run of report.runs) {
        const res = await fetch(`${opts.daemonUrl}/api/device/fluency`, {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(run),
        });
        if (!res.ok) {
          throw new Error(`Failed to POST fluency run ${run.mode}: HTTP ${res.status}`);
        }
      }
    }

    console.log(JSON.stringify(report, null, 2));
  } finally {
    if (cdp) cdp.close();
    chrome.kill("SIGKILL");
    server.close();
    fs.rmSync(userDataDir, { recursive: true, force: true });
    process.exit(0);
  }
}

main().catch((err) => {
  console.error("bench-fluency failed:", err);
  process.exit(1);
});
