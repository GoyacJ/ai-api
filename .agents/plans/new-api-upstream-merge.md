# new-api 上游完整合并计划

## 目标与范围

- 共同基线：`972aed1972820389ea0b603ca58f03f846fbf790`。
- 固定上游：`63cecab824bad1a421d19950004c309bb2054c09`，2026-10-13。
- 本项目起点：`8070272e5d7ea501aaee45fc5e07c8cd05c43ec1`，`feature/token-marketplace`。
- 合并共同基线之后的全部 137 个上游提交。仅保留本项目品牌资源和全部 README 文件，不采用对应上游改动。
- 预扣配置及输入费用倍率、逐渠道 TLS 开关、体验功能、依赖升级和上游测试调整全部纳入。
- 保留市场渠道、订单、账本、投诉、提现、权限及当前 25 项未提交修改。使用独立工作树；原工作区在验证完成前不改动。

## 执行阶段

### 1. 固定输入与恢复点

- [x] 导入固定上游对象，确认共同祖先、137 个提交及完整文件清单。
- [x] 保存原工作区二进制补丁、未跟踪文件和内容校验值，记录恢复步骤。
- [x] 记录品牌/README 排除路径，确保只排除对应内容。

### 2. 完整合并

- [x] 使用真正的 Git merge 保留上游祖先关系，解决全部文本冲突。
- [x] 合并 Go 1.26、tokenkit、moejs、构建脚本、依赖和第三方许可。
- [x] 合并协议转换、搜索、任务插件、认证、日志、国际化与全部体验改动。
- [x] 通过项目翻译脚本合并七种语言，保留市场文案；执行 i18n:sync。
- [x] 合并后核对全部上游文件差异，每一处保留差异都有本项目业务或品牌/README依据。

### 3. 市场功能适配

- [x] Scoped access token 为市场自助路由声明授权，管理员路由继续同时受 Casbin 与 token scope 限制。
- [x] 市场订单价格快照、订单预留、退款、卖家收入与账本守恒保持有效。
- [x] 新 tokenkit 接入市场本地计量，覆盖工具、多模态、流式断开与重试后的文本快照。
- [x] 新搜索/图像结算不将平台价格或附加费叠加进市场订单。
- [x] 自定义卖家渠道始终使用拨号时 SSRF 防护；TLS 选项和插件请求不得绕过该边界。
- [x] 国际化消息及日志契约覆盖市场 API；日志导出保留市场字段和可见性限制。
- [x] 恢复当前未提交修改并验证与上游的组合结果。

### 4. 代码与安全验证

- [x] 根模块、relaykit、tokenkit 分别执行 GOWORK=off build/vet/test。
- [x] 运行市场、认证/权限、协议转换、预扣/退款、任务插件和日志回归。
- [x] 按 OWASP ASVS 5.0.0 与 Authentication/Session Management 及适用 MFA/CSRF/OAuth 指南验证服务端二次验证、单次证明、失效、权限拒绝和审计脱敏。
- [x] 前端执行依赖安装、typecheck、涉及文件的 lint / format、完整测试与 production build；全仓已有 lint 问题单独记录。
- [x] 检查公共组件复用、接口语言转换和七种语言键一致性。
- [x] Electron 执行对应可在当前主机运行的构建/依赖检查。

### 5. 真实数据库与端到端验证

- [x] 使用隔离 SQLite、MySQL、PostgreSQL 实例，不访问生产数据。
- [x] 新建库及升级库分别启动两次，验证迁移幂等、数据、索引、约束、唯一性和大插件源码完整性。
- [x] 升级输入覆盖最新发布版和本项目合并前版本；覆盖独立日志数据库。
- [x] 运行三数据库模型回归；涉及最低版本语义的路径覆盖 MySQL 5.7 / PostgreSQL 9.6。
- [x] 运行市场购买、消费、退款、投诉、提现和账本守恒的真实网关 E2E。
- [x] 记录精确引擎版本、命令、结果和未解决限制。任何必需验证未通过，目标不标记完成。

### 6. 交付

- [x] 核对原工作区内容未被覆盖；确认未提交修改的恢复与兼容结果。
- [x] 完成合并提交与必要适配提交，记录上游截止 SHA、排除清单和验证证据。
- [x] 将已验证结果安全同步回项目分支，保留用户修改状态。
- [x] 更新本计划各项状态并交付可审查差异；不自动推送、发布或部署。

## 验证记录

首轮记录：合并提交 `95459c39f` 已纳入全部 137 个上游提交；scope 回归通过；前端首轮 198 文件 / 2318 用例通过；市场组件及导出回归 53 用例通过；原版本升级矩阵 30/30，上游 rc.44 升级及最低版本矩阵 30/30；市场 E2E 105/105。最终检查仍在执行。

现有环境：Go 1.26.5、Bun 1.4.2、Docker 29.7.2；隔离 MySQL 8.4.11 / 5.7.44、PostgreSQL 16.15 / 9.6.24 已启动。

## 当前状态

目标已完成。已同步到 `feature/token-marketplace`，原 25 项修改仍未提交，逐文件内容与验证工作树一致。独立工作树保留供审查：`/Users/goya/.codex/worktrees/merge-new-api-upstream/ai-api`。

## 已执行验证命令与版本

- 工具链：Go 1.26.5、Bun 1.4.2、Docker 29.7.2。
- `GOWORK=off go test ./...` / `go vet ./...`：根模块通过；relaykit、tokenkit 独立 build/vet/test 通过。
- `bun install --frozen-lockfile`、`bun run typecheck`、`bun run test`：200 个文件、2328 个用例通过。
- 对本次涉及的 297 个前端源码执行 `bunx oxlint -c .oxlintrc.json <files>`：通过。全仓 lint 有既有错误，本次未改动文件的错误不纳入这次上游合并。
- `MARKETPLACE_MAIN_WORKTREE=<合并前源码> MARKETPLACE_MYSQL_CONTAINER=ai-api-upstream-mysql MARKETPLACE_DB_GATE_PORT=13199 TEST_MYSQL_DSN=<隔离 13386> TEST_POSTGRES_DSN=<隔离 15436> bash scripts/marketplace-db-gate.sh`：SQLite、MySQL 8.4.11、PostgreSQL 16.15，30 通过、0 失败、0 跳过。
- 同一脚本，以上游标签 `v1.0.0-rc.44` / `633b4c5b1` 作升级起点，使用 MySQL 5.7.44 / 13357、PostgreSQL 9.6.24 / 15496、端口 13299：30 通过、0 失败、0 跳过。覆盖独立 PostgreSQL 日志库。
- 配置 `TEST_MYSQL_DSN` / `TEST_POSTGRES_DSN` 运行三数据库 `TestTaskPluginLargeSourceMigrationDatabaseMatrix`：旧 TEXT 源码与图标保留、超过 64 KiB 的完整读写、两次迁移无 DDL、插件版本唯一性通过。
- `TestMarketplaceSettlementDatabaseMatrix`：现代版本和最低版本 MySQL/PostgreSQL 均通过，SQLite 同时通过。日志导出使用独立的 `AUDIT_MYSQL_DSN` / `AUDIT_POSTGRES_DSN` / `AUDIT_CLICKHOUSE_DSN`：SQLite 3.50.4、MySQL 8.4.11 / 5.7.44、PostgreSQL 16.15 / 9.6.24、ClickHouse 25.8.33.6 均通过；完整现代四数据库导出矩阵无跳过。
- `MARKETPLACE_E2E_PORT=13111 bash scripts/marketplace-e2e.sh`：105 通过、0 失败。
- 安全参考：OWASP ASVS 5.0.0、Authentication / Session Management / MFA / CSRF / OAuth2 Cheat Sheets；认证、scope、过期/撤销、二次验证和审计回归由根模块测试覆盖。此记录不声称整个项目通过 ASVS 认证。

## 有意保留的差异

- 所有 README 保持本项目起点内容；不加入 tokenkit/README.md；不保留仅用于上游 README 更新的八张新增截图。
- 保留 electron 四种品牌图标、web/public/logo.png / favicon.ico，以及原有 HTML 图标引用；不采用 rsbuild 的新 favicon 配置。
- 保留市场新增文件和字段、快照计费、资金来源、卖家结算、拨号时 SSRF、本地计量、路由和前端公共字段复用。
- 市场 self scope、导出订单 ID、tokenkit 调用点和结构化日志是合并适配，不是上游功能的排除。
- 上游移出协议转换测试的提交已纳入；保留本项目市场回归及本次必要适配回归。

插件元数据审查：新增数字项均为计费主体 + 单价，单位在 unit；布尔、枚举与英文/中文描述含义一致，无数字价格或尾随标点。schema / d.ts 的新能力、retainResult、upstreams 与文档已核对，插件测试通过。

前端最终检查：301 个涉及文件 format 通过，297 个涉及源码 lint 通过，typecheck 通过，production build 通过；无遗漏的上游功能差异。`95459c39f` 为合并提交，`9c9feac09` 为后续适配提交。原 25 项工作区修改目前在工作树保持未提交状态。

Electron：`npm ci --ignore-scripts` 与 main.js / preload.js 语法检查通过；Electron 41.10.6 运行时校验通过；`CSC_IDENTITY_AUTO_DISCOVERY=false npm run build -- --mac --dir --config.electronDist=node_modules/electron/dist` 本机 arm64 打包通过。未签名、未发布；打包后的网关二进制 SHA256 与 PGO 构建产物一致。

最终交付：`feature/token-marketplace` 已快进到已验证的合并分支。原 25 项修改恢复且未被纳入合并提交；恢复后逐文件比较一致，暂存区为空。原项目依赖安装、typecheck 通过，production build 已通过；此前并行构建在前端重建 dist 时遇到 embed 文件暂缺，前端完成后顺序重跑 Go 构建通过。测试容器及其匿名卷已清理。原工作区补丁和恢复校验清单保存在 `/tmp/ai-api-upstream-audit.IDBOP6/local-backup`。

## 数据库命令的完整参数

```sh
# 本项目合并前版本升级 + 现代数据库
MARKETPLACE_MAIN_WORKTREE=/tmp/ai-api-upstream-audit.IDBOP6/premerge MARKETPLACE_MYSQL_CONTAINER=ai-api-upstream-mysql MARKETPLACE_DB_GATE_PORT=13199 TEST_MYSQL_DSN='root:upstream_test@tcp(127.0.0.1:13386)/upstream_test?charset=utf8mb4&parseTime=True&loc=Local' TEST_POSTGRES_DSN='postgres://postgres:upstream_test@127.0.0.1:15436/upstream_test?sslmode=disable' bash scripts/marketplace-db-gate.sh
# 上游 rc.44 升级 + 最低支持版本
MARKETPLACE_MAIN_WORKTREE=/tmp/ai-api-upstream-audit.IDBOP6/released MARKETPLACE_MYSQL_CONTAINER=ai-api-upstream-mysql57 MARKETPLACE_DB_GATE_PORT=13299 TEST_MYSQL_DSN='root:upstream_test@tcp(127.0.0.1:13357)/upstream_test?charset=utf8mb4&parseTime=True&loc=Local' TEST_POSTGRES_DSN='postgres://postgres:upstream_test@127.0.0.1:15496/upstream_test?sslmode=disable' bash scripts/marketplace-db-gate.sh
# 插件源码升级及结算合同；分别使用上面两组 TEST_* DSN
TEST_MYSQL_DSN='root:upstream_test@tcp(127.0.0.1:13357)/upstream_test?charset=utf8mb4&parseTime=True&loc=Local' TEST_POSTGRES_DSN='postgres://postgres:upstream_test@127.0.0.1:15496/upstream_test?sslmode=disable' GOWORK=off go test ./model ./service -run 'TestMigrationSchemaStability|TestUserSessionPreviousRefreshHashMigrationConfiguredDatabases|TestMarketplaceSettlementDatabaseMatrix|TestTaskPlugin' -count=1
TEST_MYSQL_DSN='root:upstream_test@tcp(127.0.0.1:13386)/upstream_test?charset=utf8mb4&parseTime=True&loc=Local' TEST_POSTGRES_DSN='postgres://postgres:upstream_test@127.0.0.1:15436/upstream_test?sslmode=disable' GOWORK=off go test ./model ./controller ./service -run 'TestTaskPluginLargeSourceMigrationDatabaseMatrix|TestLogExportDatabaseMatrix|TestMarketplaceSettlementDatabaseMatrix' -count=1
# 日志导出最低版本矩阵
AUDIT_MYSQL_DSN='root:upstream_test@tcp(127.0.0.1:13357)/upstream_test?charset=utf8mb4&parseTime=True&loc=Local' AUDIT_POSTGRES_DSN='postgres://postgres:upstream_test@127.0.0.1:15496/upstream_test?sslmode=disable' GOWORK=off go test ./controller -run TestLogExportDatabaseMatrix -v -count=1
# 日志导出四数据库完整矩阵
AUDIT_MYSQL_DSN='root:upstream_test@tcp(127.0.0.1:13386)/upstream_test?charset=utf8mb4&parseTime=True&loc=Local' AUDIT_POSTGRES_DSN='postgres://postgres:upstream_test@127.0.0.1:15436/upstream_test?sslmode=disable' AUDIT_CLICKHOUSE_DSN='clickhouse://default:upstream_test@127.0.0.1:19090/default' GOWORK=off go test ./controller -run TestLogExportDatabaseMatrix -v -count=1
```

以上容器属于本次合并验证，均已清理；日志与构建记录位于 `/tmp/ai-api-upstream-audit.IDBOP6/`。
