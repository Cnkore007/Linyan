# SP-08 工作台界面与原生桌面壳

## 范围与边界

坚持克制、安静的单入口体验：首页只有主对话、「等你处理」队列与进行中任务卡片；展开任一任务才进入多窗格工作台。同一套 React + TypeScript 界面同时服务 Web 工作台与未来 Wails 原生桌面壳。

## 负责路径

- `desktop/frontend/`

## 已完成基线（M1）

- 统一松墨 / 宣纸视觉变量（`#f5f6f1`、`#ffffff`、`#172d2c`、`#116957`、`#ceefa9`、`#864315`）。
- 完整视图：`HomeView`、`TaskWorkbench`、`MemoryView`、`SkillsView`、`SectView`、`GovernorView`、`LegacyView`。
- 强类型 API 客户端（`src/api/client.ts`）与 SSE 实时事件订阅（`/api/events`）。
- ESLint 9、TypeScript 严格模式、Vitest + Testing Library 测试与 Vite 生产构建全通过。

## 当前阶段任务（M2）

- 新增克制的「系统与评测」（`SystemView.tsx`）视图（保持 `HomeView` 极简不变）：
  - 本机粗粒度能力画像与一键合成中文短测
  - 离线回放评测运行器（展示通过率、断言结果与回退建议）
  - MCP 可信工具摘要目录与按需过滤视图
  - 一键触发 FluxMem 离线整理与结果摘要

## 下一阶段任务（M3）

- 接入 Wails 系统 WebView 壳与可选用户会话助手（托盘暂停原因提示与快捷键）。
- 为长列表与大产物预览增加虚拟滚动，优化 8 GB 档内存占用。

## 验收标准

- `npm run lint`、`npm run typecheck`、`npm run test`、`npm run build` 零错误零警告。
- 工作台在断网或无生成模型条件下正常展示全部本地功能与决策依据。

## 非目标

- 不在首页堆积复杂参数面板、模型名选择器或多智能体阵型配置。
