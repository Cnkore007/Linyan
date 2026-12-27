# 05 · 前端与桌面工作台

## 设计美学与克制原则

1. **单入口主页（`HomeView`）**：只保留一个主对话输入框、一条「等你处理」队列与一组进行中任务卡片。不堆砌模型参数、显卡后端或阵型开关。
2. **按需展开（`TaskWorkbench`）**：点击「展开工作台」才进入多窗格视图，集中展示执行路由、实付成本、上下文开销、盲审可见/隔离边界、修订与记忆修正、操作回执账本。
3. **透明边界**：所有费用与授权状态用中文直白表达；未知余额明确显示「未知（不虚构余额）」。

## 视觉令牌（`desktop/frontend/src/styles/theme.css`）

| 令牌 | 色值 | 用途 |
|---|---|---|
| `--bg` | `#f5f6f1` | 宣纸暖灰底色 |
| `--panel` | `#ffffff` | 卡片表面 |
| `--ink` | `#172d2c` | 松墨主文字与主入口卡片背景 |
| `--muted` | `#536966` | 辅助说明文字 |
| `--green` | `#116957` | 主交互与正常状态强调 |
| `--brand` | `#ceefa9` | 柔青高亮与核心操作按钮 |
| `--warn-ink` / `--warn-bg` | `#864315` / `#fff1df` | 待确认、降级与前台保护提示 |

## 视图结构

- `App.tsx`：顶栏导航（`主工作台` / `记忆` / `功法` / `宗门` / `退让策略` / `传承` / `系统与评测`）与 SSE 实时同步。
- `api/client.ts`：强类型 HTTP 客户端，开发模式由 Vite 代理 `/api` 到 `127.0.0.1:41930`。
- `SystemView.tsx`：汇总本机能力画像、合成短测、离线回放评测、MCP 工具目录与 FluxMem 离线整理，以及 M3 新增的五项克制分区：原生信号快照、本地推理回环探测、档位基准对照矩阵（`real_device_pending` 严格显示为「待真机实测」）、策略变更历史与一键回滚、快过期额度提醒（显式标注「绝不自动消耗」与「未知（不虚构余额）」），保持首页 `HomeView.tsx` 极简不变。
- `SectView.tsx`：存在快过期额度池时展示克制的过期提醒横幅（含「绝不自动消耗」标记）。
- `VirtualList.tsx` 与 `LargeTextPreview.tsx`：零依赖固定行高虚拟滚动组件（支持 overscan、键盘导航与 ARIA 语义），已接入 `MemoryView.tsx`（列表 > 50 项时）与 `TaskWorkbench.tsx`（超过 80 行的交付产物预览与 diff 着色），降低 8 GB 档位长列表渲染开销。

## 兼容 Node 22 与 Wails 桌面壳骨架（`desktop/wails/`）

- CI 使用 Node 22 执行 `npm ci`，禁止依赖仅最新 Node 版本才支持的运行时 API。
- 所有与后台通信的逻辑集中在 `src/api/client.ts`，M3 增量探测/查询接口通过 `reqOptional` 在面对旧版后台（404 / 离线）时优雅降级。
- `desktop/wails/shell_contract.go` 提供纯标准库且无构建标签的托盘菜单、暂停原因展示、快捷键绑定与回环地址校验契约；`desktop/wails/app.go` 受 `//go:build wails` 标签隔离，确保常规 `go build ./...` 与三平台 `CGO_ENABLED=0` 构建不拉取 Wails 依赖。原生安装包构建需在安装 `wails` CLI 的环境完成（详见 `desktop/wails/README.md`）。
