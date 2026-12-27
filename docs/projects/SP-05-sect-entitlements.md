# SP-05 宗门权益与费用边界目录

## 范围与边界

管理用户已有的账号、订阅、抵扣额度与本地资源使用权。严守「不虚构余额、不跨结算主体扣款、未核实不称零现金支出」三项铁律。

## 负责路径

- `internal/sect/sect.go`
- `internal/sect/sect_test.go`
- `internal/sect/connector.go`
- `internal/sect/connector_test.go`

## 已完成基线（M1）

- 区分入口类型（`web_only` / `api` / `local`）与五档证据状态（`verified_live` / `user_confirmed` / `plan_inferred` / `unknown` / `expired`）。
- 实时余额未知时以 `RemainingUnits == nil` 显式表达。
- 原子 SQLite 事务预留（`ReserveQuota` / `CommitReservation` / `ReleaseReservation`），防止并发任务超扣同一额度池。
- `EvaluateRoute` 严格核对结算主体（阻止公司项目误用个人抵扣）、上传授权、预付账户激活状态与零追加支出条件，并输出「为什么选择 / 可能扣哪里 / 还缺什么」三项决策说明。

## 已完成基线（M3 已落地）

- `internal/sect/sect.go`：`Entitlement` 新增可选来源元数据字段（`Source`、`FetchedAt`、`EffectiveAt`、`EvidenceMeta`）。
- `internal/sect/connector.go` / `internal/sect/connector_test.go`：
  - 定义严格只读的 `ReadOnlyConnector` 接口（无任何购买/写入方法）与 `HTTPReadOnlyConnector` 实现（仅 `GET`）。
  - 强制要求 `ExplicitlyAuthorized == true` 且非空 `SourceURL`（仅允许 HTTPS，单测除外允许回环 `127.0.0.1`/`localhost`），拒绝 URL 内嵌凭据及跨源/降级重定向，并对敏感元数据脱敏。
  - 载荷缺失余额时保持 `RemainingUnits == nil` 并诚实降级证据状态为 `unknown`（与显式余额 `0` 严格区分，绝不虚构无限或零值）。
  - 新增 `FindExpiringQuotas` 返回快过期额度池提醒（固定 `NeverAutoConsume: true`，绝不触发自动消耗）。

## 待外部实接与验收项

- 接入用户本人显式授权的真实外部 OAuth 凭据与官方只读权益 API 进行端到端联调（当前仅通过本地回环 `httptest.Server` 合约测试）。

## 验收标准

- `Flow` 仅网页可用且云抵扣未核实时，自动降级为手动生成包并列出缺项。
- 两个并发任务同时申请超总额度的预留时，严格只有 1 个成功、1 个返回 `ErrInsufficientQuota`。
- 禁止把网盘容量或登录态推断为 AI 订阅凭据。

## 非目标

- 不实现自动购买、自动续费或擅自变更结算账号。
