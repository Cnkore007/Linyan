# SP-05 宗门权益与费用边界目录

## 范围与边界

管理用户已有的账号、订阅、抵扣额度与本地资源使用权。严守「不虚构余额、不跨结算主体扣款、未核实不称零现金支出」三项铁律。

## 负责路径

- `internal/sect/sect.go`
- `internal/sect/sect_test.go`

## 已完成基线（M1）

- 区分入口类型（`web_only` / `api` / `local`）与五档证据状态（`verified_live` / `user_confirmed` / `plan_inferred` / `unknown` / `expired`）。
- 实时余额未知时以 `RemainingUnits == nil` 显式表达。
- 原子 SQLite 事务预留（`ReserveQuota` / `CommitReservation` / `ReleaseReservation`），防止并发任务超扣同一额度池。
- `EvaluateRoute` 严格核对结算主体（阻止公司项目误用个人抵扣）、上传授权、预付账户激活状态与零追加支出条件，并输出「为什么选择 / 可能扣哪里 / 还缺什么」三项决策说明。

## 下一阶段任务（M3）

- 接入经用户显式授权的官方只读权益/用量查询连接器（带生效时间与来源记录）。
- 增加快过期额度提醒（但绝不为了清空额度而主动消耗）。

## 验收标准

- `Flow` 仅网页可用且云抵扣未核实时，自动降级为手动生成包并列出缺项。
- 两个并发任务同时申请超总额度的预留时，严格只有 1 个成功、1 个返回 `ErrInsufficientQuota`。
- 禁止把网盘容量或登录态推断为 AI 订阅凭据。

## 非目标

- 不实现自动购买、自动续费或擅自变更结算账号。
