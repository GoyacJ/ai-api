# 套餐市场审计修复执行记录

日期：2026-10-16。基线提交：`80c895607f56096a0144e103ffe7f8b68e777887`。工作区原有改动保留，未重置、提交或清理。

## 本地实现与自动验收

- 修复计划 M1—M5、G1 已在代码中实现。F1—F5、G1 的主要回归由根模块全量测试和下列隔离数据库矩阵覆盖。
- `GOWORK=off go test -p 1 -count=1 ./...`：所有有测试的根模块 package 均通过。
- `GOWORK=off go vet ./...`、`GOWORK=off go build ./...`：通过。
- `cd relaykit && GOWORK=off go build ./...`：通过；tokenkit 未修改。
- `cd web && bun run test --pool=forks --maxWorkers=1 --no-file-parallelism`：210 个测试文件、2419 个测试通过，耗时 279.33 秒。
- `cd web && bun run typecheck`、`bun run build`：通过。
- 所有 88 个改动的 TS/TSX 文件通过 `oxlint -c web/.oxlintrc.json` 和 `oxfmt -c web/.oxfmtrc.json --check`。个人模型定价编辑器最终定向回归 44/44 通过。`git diff --check` 通过。
- 本轮没有运行全仓 `bun run lint`；此前验收记录已指出全仓存在本任务之外的 lint 问题。本轮改动的 TS/TSX 文件已逐个范围检查。

## 三数据库 gate

完整输出：[package-marketplace-db-20261016T134431Z.log](package-marketplace-db-20261016T134431Z.log)。

- SQLite GORM runtime 3.50.4，MySQL 8.4.11，PostgreSQL 16.15；运行环境 Go 1.26.5 darwin/arm64。
- 跨库矩阵实际执行了套餐模型索引与旧数据迁移、个人定价、渠道归属与未完成权益兼容、购买凭证、市场/权益/订单数据库分页、时间套餐停服边界结算和报价/购买/退款结算。
- 对照官方最新发布 API 返回的 `v1.0.0-rc.44` macOS artifact，SHA256 为 `f5227b4516434e2b38f7677b172f8cfe7e2ca9f8c60c348ad33799813411a889`。新库启动两次，代表旧版本库升级后启动两次；保留原数据与索引，确认第二次启动没有 `ALTER TABLE`。当前 legacy listing、quota/时间套餐状态和 token outstanding reserve 在三库迁移后重复启动且余额不变。MySQL、PostgreSQL 独立日志库重复启动通过。
- 基线版本只用于升级测试。它不包含 F1/v2 回退兼容，不能作为回退成功证据。真实最低支持版本与 ClickHouse 未纳入本矩阵。
- 有一次更早的 gate 在 GitHub API 返回 `IncompleteRead` 后中止；网络重试后，本节引用的完整 gate 全部通过。

## 外部验收仍缺证据

本机相关历史平台资源表为空，隔离开发数据盘点见既有 D1 记录；没有生产数据库、生产订单/账本/停服恢复事件和提现数据。因此 M0 的真实历史异常盘点、逐单资金差额核算和任何资金补偿均未执行。

此前 HTTPS、浏览器和双网关验收使用隔离合成账户及合成上游。没有真实付费供应商交易；WebSocket 逐消息测试未走完整浏览器 TokenAuth；双网关没有实测“请求正在上游处理时另一实例停服”的并发时间线。

没有单独构建的 B1 修复兼容 artifact。`v1.0.0-rc.44` 升级启动通过，但该构建不兼容新履约修复和 v2 快照，所以没有执行或宣称 B1→B2→B1 回退通过。

本轮新增平台模板 API 的访问 scope 测试覆盖允许 `model_pricing_self:read`、拒绝无关 scope 和路由清单一致性。安全依据：OWASP ASVS 5.0.0 V8.2.1、V8.2.2、V8.2.3、V8.3.1、V8.4.1；该范围结果不代表全应用 ASVS 合规。
