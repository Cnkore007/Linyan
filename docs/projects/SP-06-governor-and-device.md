# SP-06 前台退让调度与设备能力发现

## 范围与边界

日常电脑优先保障播放、输入、滚动与通话；只采集粗粒度系统信号（不录屏、不录音、不读窗口标题与按键内容、不采集硬件序列号）。控制指令（暂停/取消/查状态/存回执）始终放行。

## 负责路径

- `internal/governor/`（`governor.go`, `probe_darwin.go`, `probe_linux.go`, `probe_windows.go`, `probe_other.go`, `governor_test.go`）
- `internal/device/`（`profiler.go`, `disk_unix.go`, `disk_windows.go`, `disk_other.go`, `profiler_test.go`）

## 已完成基线（M1）

- 8 种前台活动状态与 4 种手动快捷模式（`none` / `foreground_first` / `pause_30m` / `away`）。
- 多信号叠加取最严保护条件（如听音乐 + 刷短视频同时保护音频与暂停突发下载）。
- 动态内存原子预留公式：`AvailableNewMiB = max(0, FreeMemMiB - InFlightReservedMiB - ForegroundReserveMiB)`。
- 60s 无输入滞回 + 30s 资源稳定窗口；快速收缩（并发档位立即归零）、缓慢升档。
- 温度严重/内存压力告警始终覆盖手动「我已离开」模式。

## 当前阶段任务（M2）

- 实现粗粒度本机画像 `internal/device/profiler.go`（OS、Arch、CPU 核数、内存档位 `8GB`/`16GB`/`24GB+`、可用磁盘 GiB，显式标明无硬件序列号）。
- 实现零副作用合成中文短测 `RunSyntheticShortBench`，缓存结果至 `device_benchmarks` 表。

## 下一阶段任务（M3）

- 接入 macOS 原生桥接（Core Audio `isRunningOutput`、`dispatch_source` 内存压力、热状态、低电量）与 Windows EcoQoS / Job Object CPU 上限。
- 完成 8 GB / 16 GB 真机播放掉帧与 P95 输入延迟对照基准测试。

## 验收标准

- 观影无输入期间重任务被阻塞，同时暂停/取消指令立即执行。
- 跨平台 `CGO_ENABLED=0` 构建（Linux / macOS / Windows）全部通过。
- 短测不读取任何用户私有文档，不触发网络或磁盘副作用。

## 非目标

- 不强停用户自行打开的前台应用或外部推理服务。
