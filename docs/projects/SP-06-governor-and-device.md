# SP-06 前台退让调度与设备能力发现

## 范围与边界

日常电脑优先保障播放、输入、滚动与通话；只采集粗粒度系统信号（不录屏、不录音、不读窗口标题与按键内容、不采集硬件序列号）。控制指令（暂停/取消/查状态/存回执）始终放行。

## 负责路径

- `internal/governor/`（`governor.go`, `probe_darwin.go`, `probe_linux.go`, `probe_windows.go`, `probe_other.go`, `native_bridge.go`, `native_darwin.go`, `native_windows.go`, `native_other.go`, `governor_test.go`, `native_test.go`）
- `internal/device/`（`profiler.go`, `disk_unix.go`, `disk_windows.go`, `disk_other.go`, `local_llm.go`, `bench_matrix.go`, `profiler_test.go`, `local_llm_test.go`, `bench_matrix_test.go`）

## 已完成基线（M1）

- 8 种前台活动状态与 4 种手动快捷模式（`none` / `foreground_first` / `pause_30m` / `away`）。
- 多信号叠加取最严保护条件（如听音乐 + 刷短视频同时保护音频与暂停突发下载）。
- 动态内存原子预留公式：`AvailableNewMiB = max(0, FreeMemMiB - InFlightReservedMiB - ForegroundReserveMiB)`。
- 60s 无输入滞回 + 30s 资源稳定窗口；快速收缩（并发档位立即归零）、缓慢升档。
- 温度严重/内存压力告警始终覆盖手动「我已离开」模式。

## 已完成基线（M2 已落地）

- 实现粗粒度本机画像 `internal/device/profiler.go`（OS、Arch、CPU 核数、内存档位 `8GB`/`16GB`/`24GB+`、可用磁盘 GiB，显式标明无硬件序列号）。
- 实现零副作用合成中文短测 `RunSyntheticShortBench`，缓存结果至 `device_benchmarks` 表。

## 已完成基线（M3 已落地）

- `internal/governor/native_bridge.go`、`native_darwin.go`、`native_windows.go`、`native_other.go`、`native_test.go`：
  - 定义跨平台 `NativeSignals`、`EcoQoSStatus`、`JobObjectCPULimit` 与 `CollectNativeSignals` / `ApplyEcoQoS` / `(*Governor).ApplyNativeSignals`，全程纯 Go `CGO_ENABLED=0` 可交叉编译。
  - macOS 分支通过带超时 `pmset`、`memory_pressure`、`ioreg` 采集粗粒度热状态、电源/低电量、内存压力与音频输出信号，并附跨平台可测解析函数（零录屏、零窗口标题、零硬件序列号、零私有文件）。
  - Windows 分支提供纯 Go `syscall` `SetProcessInformation` EcoQoS 契约；不支持或被拒绝时诚实返回 `Applied: false` 与原因。
- `internal/device/local_llm.go` / `local_llm_test.go`：
  - 实现 `ProbeLocalRuntime` 与 `RunLocalLLMShortBench`，支持 `ollama`、`llama.cpp`、`mlx` 回环 API 探测与短测；严格拦截非回环地址、重定向与 `:cloud`/代理模型名。
- `internal/device/bench_matrix.go` / `bench_matrix_test.go`：
  - 实现 `BuildBaselineMatrixWithFluency` 与 `EvaluateFluencyTargets`；已实测档位显示 `measured`，未测档位在代码中仍严格保持 `real_device_pending`（`Value: nil`，绝不虚构真机指标）。
- **本机 Apple M4 16 GB 真机三组流畅度验收已完成（`scripts/bench-fluency.mjs`）**：
  - `governor_yielding` 相对基线：`+0.00pp` 丢帧（≤ `0.5pp`）、`+1.80 ms` P95 延迟（≤ `10 ms`）、`0` 次音频欠载、观影中重后台吞吐 `0.00 ops/s`、切空闲后恢复 `2265.00 ops/s`（无饥饿），控制接口均值 `1.52 ms`。

## 范围说明与后续可选验证

- 以本机 **Apple M4 16 GB（`darwin/arm64`）** 作为定案的真机流畅度验收基线，**不再单独安排 8 GB / 24 GB+ 真机测试**（代码中未测档位保持 `real_device_pending`）。
- 后续按需项：在 Windows 真机验证 EcoQoS 与 Job Object CPU 上限生效行为，以及面向真实本机安装的 Ollama / llama.cpp / MLX 服务执行端到端中文合成短测。

## 验收标准

- 观影无输入期间重任务被阻塞，同时暂停/取消指令立即执行。
- 跨平台 `CGO_ENABLED=0` 构建（Linux / macOS / Windows）全部通过。
- 短测不读取任何用户私有文档，不触发网络或磁盘副作用。

## 非目标

- 不强停用户自行打开的前台应用或外部推理服务。
