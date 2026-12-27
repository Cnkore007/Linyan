# SP-08 工作台界面与原生桌面壳

## 范围与边界

坚持克制、安静的单入口体验：首页只有主对话、「等你处理」队列与进行中任务卡片；展开任一任务才进入多窗格工作台。同一套 React + TypeScript 界面同时服务 Web 工作台与未来 Wails 原生桌面壳。

## 负责路径

- `desktop/frontend/`
- `desktop/wails/`（`wails.json`, `shell_contract.go`, `shell_contract_test.go`, `app.go`, `README.md`）

## 已完成基线（M1）

- 统一松墨 / 宣纸视觉变量（`#f5f6f1`、`#ffffff`、`#172d2c`、`#116957`、`#ceefa9`、`#864315`）。
- 完整视图：`HomeView`、`TaskWorkbench`、`MemoryView`、`SkillsView`、`SectView`、`GovernorView`、`LegacyView`。
- 强类型 API 客户端（`src/api/client.ts`）与 SSE 实时事件订阅（`/api/events`）。
- ESLint 9、TypeScript 严格模式、Vitest + Testing Library 测试与 Vite 生产构建全通过。

## 已完成基线（M2 已落地）

- 新增克制的「系统与评测」（`SystemView.tsx`）视图（保持 `HomeView` 极简不变）：
  - 本机粗粒度能力画像与一键合成中文短测
  - 离线回放评测运行器（展示通过率、断言结果与回退建议）
  - MCP 可信工具摘要目录与按需过滤视图
  - 一键触发 FluxMem 离线整理与结果摘要

## 已完成基线（M3 骨架与虚拟滚动已落地）

- `desktop/wails/`：
  - 新增 `wails.json`、`app.go`（`//go:build wails` 构建标签隔离，强制回环启动后台、轮询 `/api/governor` 托盘状态与注册全局快捷键接口，避免污染常规 `go build ./...` 与 `CGO_ENABLED=0` 交叉构建）。
  - 新增纯标准库 `shell_contract.go` / `shell_contract_test.go`（`TrayStatus`、`ShortcutBinding`、`DefaultShortcuts`、`ValidateLoopbackAddr`、`BuildTrayMenu`、`BuildOfflineTrayMenu`），在退让/暂停状态下仍保持所有控制动作可用。
  - 补充 `desktop/wails/README.md` 构建说明。
- `desktop/frontend/`：
  - 新增零依赖虚拟滚动组件 `src/components/VirtualList.tsx`（固定行高窗口化、overscan、键盘滚动与 ARIA 语义）与大产物预览组件 `src/components/LargeTextPreview.tsx`（超过 80 行启用虚拟化并兼容 diff 着色）。
  - 已在 `MemoryView.tsx`（列表超过 50 项时）与 `TaskWorkbench.tsx`（交付产物预览）接入虚拟滚动，并补齐 `src/__tests__/virtualList.test.tsx`，同时保持 `HomeView.tsx` 极简不变。
  - 已在 `SystemView.tsx` 接入 M3 五项视图（原生信号快照、本地推理探测、档位基准对照矩阵、策略变更历史与回滚、快过期额度提醒），并在 `SectView.tsx` 接入快过期额度提醒横幅（显式标注「绝不自动消耗」与「待真机实测」）。

## 待真机打包与验收项

- 在安装 Wails CLI 的环境完成 macOS / Windows 原生系统 WebView 打包、签名、托盘菜单与全局快捷键真机联调（当前环境未安装 `wails` CLI，`app.go` 仅完成 `-tags wails` 静态 `go vet` 检查）。
- 在 8 GB 档真机上实测长列表与大产物滚动时的内存占用、掉帧率与 P95 响应延迟。

## 验收标准

- `npm run lint`、`npm run typecheck`、`npm run test`、`npm run build` 零错误零警告。
- 工作台在断网或无生成模型条件下正常展示全部本地功能与决策依据。

## 非目标

- 不在首页堆积复杂参数面板、模型名选择器或多智能体阵型配置。
