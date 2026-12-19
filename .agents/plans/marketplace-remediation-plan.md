# 个人渠道交易闭环修复计划（marketplace-e2e-completion 的补齐实施）

状态：S0–S5 修复及本地回归已完成；G2 购买/单位/迁移门禁、G3 relay/限流/并发/财务回归门禁已通过。为安全停止新订单而不关闭现有订单的服务和退款通道，新增独立的 `purchases_enabled` 配置与运营开关；幂等重试仍可回放已提交订单。S6 双普通用户浏览器闭环、G4 公网 HTTPS 上游调用和完整三模式回滚仍未通过，整体未完成。上一轮 R9 只作为历史记录，不作为当前门禁证据。目标仍来自 [交易闭环实施计划](./marketplace-e2e-completion.md) 和项目强制规则。

本轮只修复审计确认的 6 项代码缺陷、购买幂等接线和浏览器验收缺口。保留私人路由、三种套餐、固定价累计结算和 legacy quota 的业务契约。保留已有未提交改动。每阶段记录失败用例、实现差异、执行命令和结果；未通过对应门禁，不把状态改为完成。

## 本轮修复方案

### 2026-10-16 当前实施与验收状态（权威记录）

S0–S5 已实施，F1–F7 的回归已并入现有测试；F8 浏览器脚本从两个无商品、无订单的普通用户开始，通过 CDP 鼠标事件和真实键盘文本输入创建渠道、令牌、挂单、套餐和订单。脚本覆盖买卖双方隔离登录、模型拉取、发布前后自用、三种套餐购买与调用、精确钱包/账本/usage 对账、伪造组和跨用户拒绝、暂停/恢复、退款终态、移动端布局、键盘登录及七种语言；脱敏证据会在成功或中断时写出。Chrome 155 的 CDP 输入烟测验证了目标激活、鼠标聚焦、文本替换和数字字段输入；脚本语法与仓库差异检查通过。`http://127.0.0.1:3000` 虽返回页面且 `/api/status` 为 200，但对应 `go-build` 临时二进制于 10 月 13 日启动，早于本轮修复，不能用作本轮验收目标；以该地址做的脚本预检在启动 Chrome 前退出，未请求网关。F6 复核进一步发现 relay HTTP 请求没有继承 Gin 请求上下文：租约取消虽已发出，却不能终止已建立的上游调用。`DoApiRequest` / `DoFormRequest` 已改用 `http.NewRequestWithContext`，新回归验证订单到期与客户端断开都会关闭上游连接；多实例 Redis 不可用时也会在上游调用前拒绝。最新代码已通过隔离 PostgreSQL/Redis 双网关进程验收，包含跨实例暂停拒绝、恢复期间旧缓存 fail-closed 和重启重建后恢复路由；仍缺普通用户浏览器实跑、真实上游凭据、受控公网 HTTPS/443 上游和完整回滚演练，不能将整项计划标记为完成。

- Go 全量回归：`env -u TEST_MYSQL_DSN -u TEST_POSTGRES_DSN -u TEST_MYSQL_LOG_DSN -u TEST_POSTGRES_LOG_DSN GOWORK=off go test -p 1 -count=1 ./...` 通过；`GOWORK=off go vet ./...`、`GOWORK=off go build ./...`、`(cd relaykit && GOWORK=off go build ./...)` 通过。controller 全套测试在修正临时数据库复用订单 ID 导致的跨用例缓存污染后通过。
- 命令与退出状态留档见 [`marketplace-code-gates-20261016.log`](../evidence/marketplace-code-gates-20261016.log)。
- 本轮复核新增的 S4/F6 定向测试与全量 Go 回归通过；`go vet`、`go build`、`relaykit` / `tokenkit` 独立构建、`gofmt`、`git diff --check` 均通过。`bash scripts/marketplace-e2e.sh` 再次通过 22 项、0 失败，2 项因缺少公网 HTTPS/443 上游跳过。详细命令见代码门禁日志。
- S6 的暂停/恢复回归在启用内存路由缓存时检查市场路由撤销与恢复，并在每次状态后调用启动期 `InitChannelCache` 重建，确认私人路由保持可用。controller 全套测试通过。另将真实进程重启纳入双网关演练：B 在暂停状态重启后拒绝市场请求；恢复数据库状态但保留 B 的暂停缓存时仍 fail-closed；再次重启后重建缓存并成功 relay。它证明跨进程缓存恢复，不替代普通用户浏览器闭环。
- 重新逐项核对浏览器脚本与 A1–A7 后，发现它本身尚未执行 tokens 余额耗尽拒绝、流取消、time RPM/并发和实际到期；相应后端证据目前来自 `TestMarketplaceOrderRejectsRequestWithoutOrderBalance` / `TestMarketplaceTokensRejectsUnboundedPromptBeforeUpstream`、`TestMarketplaceTimeOrderCancellationReachesUpstream`、`TestMarketplaceTimeOrderRateLimitStopsUpstreamCall` / `TestMarketplaceTimeOrderConcurrencyStopsUpstreamCall`、`TestExpiredTimeOrderRefundsUnservedTime`、结算耗尽测试及双网关 Redis 演练，不是浏览器闭环证据。S6 仍需把这些检查纳入可运行的验收或清楚关联可复核的独立门禁后再通过。
- 时间套餐 Redis 原语回归使用运行中的真实 Redis，两个独立 Redis 客户端共同争用同一订单槽位与每分钟窗口；`TestMarketplaceOrderLimitRedisPaths` 和崩溃租约回收测试均通过。双网关完整 relay 演练见下一项。
- 已使用 `.env` 配置的 PostgreSQL 18.1 与 Redis 8.4.0 完成双网关进程验收：临时 PostgreSQL schema 迁移后启动两个独立网关，购买一张并发上限为 1 的时间订单。A 实例经本地延迟上游 relay 时，B 返回 429 且没有命中上游；A 响应结束后 Redis 槽位清零，B 随后 relay 成功。另在 A 持有慢请求时 SIGKILL A，B 在租约有效期内继续拒绝请求；租约按真实 120 秒 TTL 到期后，B 才重新 relay 成功。随后完成购买事务两个断点的 SIGKILL 原子性检查。该证据覆盖 G2 进程中断及 G3 多实例准入、释放和崩溃回收路径，不等同于真实公网 HTTPS 上游调用。最新复跑退出码 0；唯一 Redis 键和临时 schema 均已清理。详细记录见 [`marketplace-multigateway-e2e-20261016.log`](../evidence/marketplace-multigateway-e2e-20261016.log)。
- 同一隔离双网关演练新增了 G2 购买进程中断注入：PostgreSQL 触发器分别在钱包扣款后/订单插入前，以及订单、专用 Token、账本写入后/卖家余额更新前暂停事务；SIGKILL 对应网关后，钱包、订单、Token、账本和卖家余额均保持提交前状态。首个中断使用相同幂等键重试并再次回放，最终只有一单和一次扣款。加上三模式购买及字段单位断言、重复购买、并发/事务失败回归和三库新建/升级矩阵，G2 门禁通过。临时触发器、函数、schema 与网关进程均已清理。详细结果见双网关证据文件。
- 前端：`bun run i18n:sync`、`bun run typecheck`、marketplace 与 keys 目录 Vitest（20 文件、166 项）、`bun run build` 均通过。
- 本地 HTTP E2E：`bash scripts/marketplace-e2e.sh` 通过 22 项、0 失败；2 项因 loopback 上游不能满足用户渠道的 HTTPS/443 公网校验而跳过。该脚本直接在数据库播种账号，不能替代普通用户浏览器操作。
- 数据库：[`marketplace-db-gate-20261016-pass.log`](../evidence/marketplace-db-gate-20261016-pass.log) 记录 35 passed / 0 failed / 0 skipped。引擎为 SQLite 3.51.0、MySQL 8.4.11、PostgreSQL 16.15。基线为 `v1.0.0-rc.44`，SHA-256 `f5227b4516434e2b38f7677b172f8cfe7e2ca9f8c60c348ad33799813411a889`。覆盖新库启动和二次幂等、该发布版旧库升级与数据保留、独立 PostgreSQL 日志库。历史订单结构由三库定向 schema 回归覆盖。
- G4 外部上游：`GOWORK=off go test -p 1 -v ./controller -run 'TestG4' -count=1` 六个测试均因 `G4_UPSTREAM_URL` 未设置而跳过。命令退出成功不代表 G4 通过。
- 浏览器闭环：`node --check scripts/browser-acceptance/marketplace-browser-e2e.mjs` 和 `git diff --check` 通过。本机 `http://127.0.0.1:3000/` 返回页面、`/api/status` 返回 200，但监听者是 10 月 13 日构建的旧 `go-build` 二进制；不可把它作为当前改动的验收证据。以此 URL 做的脚本预检返回退出码 2，缺少卖家/买家用户名与密码及 `MARKETPLACE_E2E_UPSTREAM_API_KEY`，且预检在启动 Chrome 前结束，没有请求该网关。`.env` 只配置数据库与 Redis；G4 仍缺 `G4_UPSTREAM_URL`。脚本不会伪造这些凭据。
- 已对升级后的 SQLite 副本做实际备份/恢复，并启动由 `HEAD` (`80c895607f56096a0144e103ffe7f8b68e777887`) 构建的旧版后端。空市场探针中 `/api/status` 返回 200，数据库计数不变。随后在隔离副本插入三种合成套餐和订单；旧版公开接口将 quota 正常返回为 `quota=5000`，却把 tokens/time 都投影为 `quota=0`，并丢弃 `mode` 与 `total_tokens`。这证实旧版不能保留三模式购买语义。详细记录见 [`marketplace-rollback-probe-20261016.log`](../evidence/marketplace-rollback-probe-20261016.log)。当前回滚风险检测只能预警，不能让旧进程获得三模式兼容能力。逻辑回归仍不等同于完整的订单访问、relay、结算、退款恢复演练；整体回滚门禁未通过。
- 安全基线复核：2026-10-16 查验 OWASP 官方项目页，ASVS 5.0.0 仍是最新稳定版；本计划安全表列出的 `V2.2.1`、`V2.3.1`–`V2.3.4`、`V6.3.1`、`V6.3.8`、`V8.2.2`、`V8.3.1`、`V8.3.2`、`V14.2.2`、`V14.2.6`、`V14.3.2`、`V14.3.3`、`V16.2.5` 均与官方 5.0.0 requirement JSON 中的编号和描述一致。核验来源与范围见 [`marketplace-code-gates-20261016.log`](../evidence/marketplace-code-gates-20261016.log)；这只确认控制映射，不替代独立渗透测试，也不消除表中记录的 CSRF/会话边界未复核项。
- 再次核对浏览器门禁环境：当前进程和 `.env` 均没有 `GATEWAY_URL`、S/B 普通用户登录变量、`MARKETPLACE_E2E_UPSTREAM_API_KEY` 或 `G4_UPSTREAM_URL`；`node scripts/browser-acceptance/marketplace-browser-e2e.mjs --dry-run` 在启动 Chrome 前报告缺少前六项并退出。此前记录的端口 3000 仍是旧构建，不能替代当前版本。
- 再次核对回滚候选：`git log --all -G 'PackageMode|TotalTokens|RemainingTokens|TimeLimit|total_tokens|remaining_tokens' -- model/marketplace.go` 无结果，且本地无 tags；当前仓库 refs 没有可指定的旧版三模式兼容构建。已测 `HEAD` 明确丢失 tokens/time 订单语义，因此安全策略仍须指定并保留兼容服务版本，不能把该 HEAD 当回滚目标。

因此仍未通过的门禁包括 S6 双普通用户浏览器闭环、G4 真实 HTTPS 上游调用和完整三模式回滚演练。配置文件中的共享数据库/Redis已用于隔离验收；用户已明确沿用该配置。G3 已用本轮代码在隔离 schema 上启动双网关；端口 3000 仍是旧构建，不能用于 S6。浏览器验收还缺卖家/买家登录变量和 `MARKETPLACE_E2E_UPSTREAM_API_KEY`，G4 仍缺 `G4_UPSTREAM_URL`。补齐外部验收输入并完成旧版本兼容运行方案后，才能完成 A1–A7 与整体门禁复核。

回滚操作的“停止新购买”现由独立配置 `marketplace_setting.purchases_enabled` 实现。关闭它只拒绝新幂等键，仍允许取回已提交购买的幂等重试；全局 `enabled` 保持开启，因此存量订单的 relay 与退款路由仍可用。配置在当前网关立即生效；其他实例通过 `SyncOptions` 轮询共享 options，默认最多约 60 秒同步。执行排空前须等待所有实例同步。这个开关提供安全排空入口，不解决旧二进制丢失 tokens/time 字段的兼容问题，也不替代完整三模式回滚实跑。

### 审计基线

2026-10-15 审计中，现有 Go 全量测试、三库定向测试、前端类型检查和 169 项前端测试通过。额外使用 Go overlay 增补的以下 6 项回归均失败；公网 G4 的 6 项用例因未设置 `G4_UPSTREAM_URL` 全部跳过。三库定向通过不能替代新库与旧库升级矩阵。

| 编号 | 已确认问题 | 修复阶段 |
| --- | --- | --- |
| F1 | 时间套餐先算退款后推进秒数：已服务一半，仍退全额 1000 | S1 |
| F2 | 首次维护前到期，终结路径遗漏创建时刻：完整服务 1000 秒仍记录 0 秒并全退 | S1 |
| F3 | 暂停时刻早于上一观察点时，后续维护继续累计暂停期间的服务收入 | S1 |
| F4 | 关闭全局估算后，6000 token 余额放行 10001 token 用量，4001 无法扣收 | S3 |
| F5 | 订单级回收把旧预留 200 与新在途预留 300 一起退回，随后新请求不能结算 | S2 |
| F6 | Redis 续租报错只退出续租循环，未取消在途上游请求 | S4 |
| F7 | 购买页未发送幂等键，响应丢失后重试可能重复建单扣款 | S5 |
| F8 | 浏览器脚本依赖预先发布、购买的数据，没有完成浏览器交易闭环 | S6 |

本机临时证据为 `/tmp/marketplace-audit-regressions.log`、`/tmp/marketplace-audit-reservation.log`、`/tmp/marketplace-audit-g4.log`。overlay 位置由 `/tmp/marketplace-audit-path` 记录；这些临时文件不是长期验收依据，S0 必须把有效用例并入现有测试。

### S0 固化失败用例与资金基线

1. 以开始修复时的工作区重新复现 F1–F8。记录提交号、工作区差异、工具版本及脱敏命令，避免把旧测试结果当作当前结果。
2. 将 6 项 overlay 用例按职责并入已有文件：时间数学用 `model/marketplace_time_accrual_test.go`，退款与到期用 `service/marketplace_refund_test.go`，回收用 `service/marketplace_order_settlement_test.go`，续租用 `service/marketplace_order_limit_test.go`，真实 relay 预留边界用 `controller/marketplace_relay_e2e_test.go`。不另建重复夹具或同一缺陷的多层测试。
3. 在现有 `purchase-flow.test.tsx` 中增加“服务端已提交但响应丢失，再次确认沿用同一幂等键”的失败用例。浏览器验收先列明 A1–A7 的操作与断言，不能从预置的成功订单开始。
4. 在隔离副本中导出受影响订单、字据、卖家余额及账本。既有错误退款、漏确认收入和无法核实的旧预留只形成对账清单；不得用一次迁移猜测历史用量或自动追回用户余额。

**门禁 S0**：6 项缺陷稳定复现；F7/F8 有明确失败条件；原有通过结果与新增失败分开记录。本阶段只固化测试和证据。

### S1 统一时间推进与财务终结

涉及 `model/marketplace_time_accrual.go`、`model/marketplace.go`、`service/marketplace_expire_task.go`、`service/marketplace_refund.go`、`service/marketplace_settle.go`、`service/marketplace.go` 和 `service/marketplace_dispute.go`。

1. 保留纯计算的 `PlanMarketplaceTimeAccrual`。修正区间交集：停止点在观察区间之前且尚未恢复时，本轮增量必须为 0；恢复点在区间内或之前时，只计算确实恢复后的区间。重复观察和时间回拨不推进。
2. 增加一个有复用业务含义的事务内时间推进入口，供维护、退款、到期和状态迁移共用。完整传入创建、上次推进、停止、恢复、到期时刻及可信挂单状态；禁止终结路径写死 `ListingActive=true`。无可信时长或损坏快照必须中止财务写入并报警。
3. 在事务中重新读取并锁定当前订单后计算增量，不能用事务外读到的旧订单覆盖新秒数。统一相关入口的锁顺序为挂单后订单，再进入账本；订单锁使用 `lockForUpdate(tx)`，SQLite 另以旧观察点条件更新保证并发不重复推进。更新未命中时重读或放弃本次推进。
4. 暂停、封禁、投诉和恢复发生时，在同一状态事务内先按旧状态推进到状态变更时刻，再写新状态及观察点。每次变更都结清前一段，防止两轮维护之间多次暂停/恢复被一对时间戳覆盖。已有停止/恢复字段继续兼容读取；不为此单独引入事件表。
5. 普通退款和到期统一执行“推进秒数 → 按累计目标确认收入 → 重读订单 → 计算未确认可退金额 → 退款与剩余收入结清 → 终态与令牌失效”。所有步骤处于同一事务；失败整体回滚。争议裁定也先推进，再按原有裁定比例计算，不改变已约定的裁定语义。
6. 时间套餐仍按 `G=floor(P×min(S,D)/D)`、平台费累计目标和 `P−G` 可退上限结算。终态不得遗留无人归属的 pending；旧额度套餐维持原公式。

**门禁 S1**：F1–F3 转绿；另覆盖短于维护周期的套餐、首次维护前退款、连续两轮暂停维护、暂停后退款/到期、同一轮维护间多次暂停恢复、并发退款与维护、重复裁定与重启。每个终态核对支付、平台费、卖家收入与买家退款守恒。

### S2 按 usage 回收预留并保持结算幂等

涉及 `model/marketplace.go`、`service/marketplace_expire_task.go`、`service/funding_source.go`、`service/billing_session.go` 及请求生命周期入口。

1. 以 `MarketplaceTokenReservation` 为回收单位。订单 `ReservedAt` 只保留兼容/观测用途，不能再据此整笔清零 `ReservedTokens`。只有目标字据确实进入回收终态时，才同步扣减该字据的预留并调整余额。
2. 为每笔新字据持久化 `expires_at`，并对状态与到期扫描建立兼容索引。实际请求必须有覆盖重试、长流和收尾的有限总截止时间；沿用现有 6 小时悬挂阈值作为本轮总时长上限，更短的平台超时优先。回收期限必须晚于该请求截止时间及有界结算宽限。禁止靠注释假设“任何请求都不可能超过 6 小时”。
3. 回收、正常结算和失败归还采用相同锁顺序及 `status=reserved` 的条件迁移。按固定批次/游标逐笔处理；每笔字据及订单计数一起提交。已经 settled/released 的字据重复处理不得改变任何余额。
4. 区分可证明未调用上游、已取得可信用量和调用结果未知的崩溃断点。前者才可按未使用归还；可信用量正常结算；未知结果按原计划的缺失 usage 保守规则处理并审计，不能一律当作使用量 0。必要的“已开始上游”标记须在请求发出前持久化，避免崩溃后无从判定。
5. 迁移中的旧字据没有可信截止时间、旧聚合预留没有字据或账据不符时，停止自动回收并输出可关联告警，不把整个聚合余额退回。真实请求必须携带服务器生成的 usage ID；无 ID 的旧聚合 API 不得继续成为生产 relay 的回退路径。
6. 检查退款/争议与在途字据的交互：先停止新准入，再完成或恢复已有字据，最后按实际消费计算退款；不得把仍在服务中的预留当作全部未消费金额。收尾超过有界期限必须进入明确的恢复状态。

**门禁 S2**：F5 转绿；旧 200 的处理不得影响新 300，新请求仍能正常结算；覆盖回收与结算并发、进程各断点中断、重复回收、迟到回调、旧无字据数据及退款竞争。订单始终满足 `total_tokens=remaining_tokens+reserved_tokens+used_tokens`，未确认 usage 的处理结果可审计。

### S3 让预留上界与实际请求一致

涉及 `relay/request_billing.go`、`relay/helper/price_marketplace.go`、相关验证器、`service/token_counter.go` 和 `service/text_quota.go`。

1. tokens 订单强制取得完整请求元数据并执行计数，不受全局 `CountToken` 估算开关影响，也不能因关闭敏感词检查而漏掉 `n` 等字段。普通钱包、quota 和 time 的估算行为保持原契约。
2. 用同一个规范化请求决定输出上界和真正发往上游的字段。缺少输出 cap 时，沿用现有 4096 默认值，并实际写入相应协议的输出限制；不得只在账上预留 4096，却把不带限制的请求发给上游。不能可靠设置或保证该上界的模型/端点拒绝 tokens 准入。
3. 按经验证的完整输入上界、输出 cap 和 choices/请求倍率计算所需预留。协议用量口径不同则分别处理，不重复计算缓存/推理 token。无法可靠计量的多模态内容或工具扩展不能因共用文本 URL 而自动放行。
4. 使用 checked 整数/decimal 运算及现有统一上限；不能把“输入加多份输出”的总预留下调到单份输出的 `maxTokensLimit`。总需求越界或余额不足必须在调用上游前拒绝。保留异常超用审计和暂停新购买，但事后报警不能代替预留边界。
5. 核对 HTTP、SSE、Responses、Messages、Gemini 及各可售入口；没有可靠上界/结算规则的入口收回 tokens 资格，不在本轮扩展新端点。

**门禁 S3**：F4 转绿，6000 余额不能把 10000 输入请求发送上游。覆盖估算开关两态、缺省输出 cap 的上游实际入参、`n>1`、大输入、缓存输入、正常/缺失/异常 usage、断流和重试；余额不足时上游命中数为 0。

### S4 续租失败必须终止实际请求

涉及 `service/marketplace_order_limit.go`、`controller/relay.go` 和实际可售长连接入口。

1. Redis 错误、成员丢失、订单无效和无法确认权限都进入同一“租约丢失”处理：原子标记丢失、停止续租，并至多一次触发取消回调。`SetCancellation` 在丢失之后才注册时也必须立即取消，不能遗漏这段竞态。
2. 取消函数在锁外执行。验证取消确实传到上游 HTTP 请求、SSE 读取循环或可售 WebSocket 会话，且统一经过账单收尾；不能只断言回调执行了。
3. Redis 不可用时按原契约拒绝新的 time 请求，不因检测到单实例而放宽。quota/tokens 的准入不受此故障扩散。租约释放失败依赖 TTL 回收，但不能重新启动已丢失的请求。
4. 时间订单使用自身到期时刻作为请求截止约束，不能只等下一分钟续租才检查到期，也不能因未配置并发而漏掉截止。购买页说明截止策略；不取消正常完成后用于结果统计的上下文。

**门禁 S4**：F6 转绿；使用真实 Redis 与可控长流验证断网、超时、成员被删、先丢失后注册、到期、释放和重复取消。两个网关实例共享同一订单，旧流停止后才允许新请求占位；同时验证崩溃实例的槽位由 TTL 回收。

### S5 购买意图贯穿重试

涉及 `web/src/features/marketplace/types.ts`、`api.ts`、`components/purchase-dialog.tsx`、现有购买交互测试和 `controller/marketplace_buyer.go`。

1. `PurchaseOrderRequest` 接入服务端已有的 `idempotency_key`。第一次确认一个购买意图时生成 UUID；网络失败、响应丢失和结果未知时沿用该键。选择另一个套餐或明确发起下一笔购买才生成新键，不能每次点击都换键。
2. 在 `sessionStorage` 保存待确认意图的最小数据：用户、挂单、套餐和幂等键。刷新或重新打开购买框时恢复；核对成功订单后清理 pending，退出或切换用户时清理对应用户数据。不保存上游凭据、订单专用密钥或完整认证数据。结果未知时先恢复该意图，不能直接再扣一笔。
3. 服务端将同键重放绑定到原始 listing/package；不同选择复用同一键返回冲突。同键重放必须读取原订单快照，不能按挂单新价格再次扣款。保持无键旧客户端的现有行为，并明确它不具备幂等保护。
4. 并发重试即使遇到钱包不足或唯一约束错误，也需先检查首单是否已成功，成功则回放同一订单。购买事务内重验挂单可售状态和套餐版本，避免暂停/改价过程中按事务外旧快照新建订单。
5. 沿用现有购买 Dialog、错误处理和复制组件。新增提示读取 `i18n-translate` 技能并补齐七语言；不另造一套购买组件或认证流程。

**门禁 S5**：模拟“服务端已提交但浏览器未收到响应”后重试、双击、刷新、关闭重开和用户切换；同一意图始终只有一次钱包扣款、一个订单、一个 Token 和一份 pending。新意图可正常再次购买；同键不同套餐被拒绝。

### S6 重新取得完整验收证据

1. 重写 `scripts/browser-acceptance/marketplace-browser-e2e.mjs` 的业务步骤。从两个无商品、无订单的普通用户 S/B 开始。环境准备可以初始化账号、隔离钱包和上游，但不能预置本应由浏览器创建的渠道、令牌、挂单或订单。
2. S 经真实表单创建渠道、取得模型、创建 owned 令牌并复制，随后同一渠道创建 tokens/time 套餐并发布；发布前后及暂停/恢复后验证同一个 owned 令牌。custom 按正常审核流程处理，不改数据库 trust 字段绕过资格。
3. B 独立登录，操作公开商品、购买、订单和复制专用密钥 UI。外部 HTTP 客户端使用复制所得密钥分别调用 tokens/time，再核对 usage、钱包、订单及卖家账本；同时保留 quota 回归。浏览器中的裸 `fetch` 不计作完成页面操作。
4. 断言具体业务状态、订单 ID、余额变化、按钮/对话框和剪贴板结果；买卖双方使用隔离浏览器上下文。接入真实页面错误事件，不能读取一个从未初始化的 `window.__dshErrors` 并把 0 当作无错误。等待明确状态，不以正文长度或固定 sleep 判断成功。
5. 完成 A1–A7 的越权、伪造组、跨模型、HTTP 地址发布被拒、暂停/退款/终态失效与缓存重启检查。验证关键键盘/移动端交互和七语言单位；不得把单元测试、上游桩或管理员代操作记成普通用户浏览器闭环。
6. 生产式调用需要通过正常 DNS/证书/SSRF 校验的受控公网 HTTPS/443 上游。公网隧道转发本地桩只证明传输与集成；原计划要求的真实模型/凭据调用另行记录。条件不具备就保留 G4 未通过，不能以 PASS 汇总掩盖 SKIP。

**门禁 S6**：双普通用户完整页面操作和外部调用都有可关联的脱敏证据，tokens/time 各一轮，legacy quota 保持可用；所有 A1–A7、G0–G4 及横贯门禁逐项注明通过、失败或未运行。

### 阶段依赖与发布要求

按 `S0 → S1 → S2 → S3 → S4 → S5 → S6` 串行实施。S1–S3 共用订单与资金路径，避免同时修改。每阶段先运行新增的确定性回归，再运行受影响模块；只在修改或失败产生新疑点时扩大检查范围。

- **数据库**：S1/S2/S5 的事务行为必须在真实 SQLite、MySQL、PostgreSQL 验证；S2 新字段/索引必须跑新库和最新发布版本代表性旧库升级，分别启动两次，核对旧数据、唯一性、挂起字据和独立日志库。原脚本的 main 分支二进制不能自动等同于最新发布版本；记录基线版本与二进制摘要。脚本任一必需项 SKIP，门禁未过。不得访问在用远程主库试迁移。
- **Go**：修改文件 `gofmt`，定向测试后执行 `GOWORK=off go test -p 1 -count=1 ./...`、`GOWORK=off go vet ./...`、`GOWORK=off go build ./...`。三库测试 DSN 使用隔离库，按 `-p 1` 串行运行。涉及 `relaykit/` 或 `tokenkit/` 时分别执行 `GOWORK=off go build ./...`。
- **前端**：实施前遵守 `web/AGENTS.md` 与项目 shadcn-ui、React、i18n 技能；执行 `bun run typecheck`、涉及文件 lint、相关 Vitest、`bun run build`、`bun run i18n:sync` 并检查同步差异。
- **安全**：使用当时稳定版 OWASP ASVS 及 Authentication、Session Management、Authorization 指南核验所涉及路径。记录准确版本和适用条目；不得沿用上一轮未经核对的章节编号。保持本人密钥查看、二次验证、限流、审计和禁缓存规则，证据不得包含可用密钥。
- **部署**：先停止新购买并备份，兼容读取与迁移后才能启用新写入。新旧实例不能混用不兼容的预留回收逻辑；旧实例退出并处理/隔离旧在途字据后再启用新回收。旧数据不确定时保留人工对账，不能静默修正余额。
- **回滚**：在隔离环境实际恢复备份并切换目标二进制，验证存量三模式订单的访问和财务语义；只运行 rollback 检测器单测不算回滚演练。旧版不能安全处理新字段/状态时，停止新购买并保持兼容版本的在服/退款处理通道。
- **交付**：保留按阶段和门禁对应的命令、退出码、数据库精确版本、迁移基线、脱敏请求/响应、上游命中及日志/账本关联 ID。自动化报告在退出时清理临时进程/库，但长期证据不能随工作目录一起删除。任何财务回归失败或 G4 未取得，整体仍为未完成。

## 上一轮实施记录

以下第 0–3 节保留上一轮 D1–D15 的修复经过与历史运行记录。其“已完成”“已通过”只表示当时记录，不能替代本轮 S0–S6 验收。

## 0. 已确认缺口（修复目标）

| 编号 | 缺口 | 关键证据 |
| --- | --- | --- |
| D1 | 购买时钱包扣款在事务外，崩溃可永久扣款无订单 | `controller/marketplace_buyer.go` 钱包预扣与建单事务分离 |
| D2 | 新模式退款/争议裁定仍用 legacy quota 公式 | `service/marketplace_refund.go`、`service/marketplace_dispute.go` |
| D3 | time 到期直接释放全部剩余 pending，无最终秒数推进与未服务退款 | `service/marketplace_expire_task.go` |
| D4 | time 可服务秒数不按买卖双方状态时刻切段，首轮丢时，批量无翻页 | `model/marketplace_time_accrual.go`、`service/marketplace_expire_task.go` |
| D5 | tokens 无持久 usage ID，聚合预留可被重放吃掉；失败请求不经会话释放预留 | `model/marketplace.go`、`service/billing_session.go` |
| D6 | tokens 请求上界不可靠（无输出 cap、未乘 `n`、关闭计数时输入为 0），Anthropic 缓存输入漏计 | `relay/helper/price_marketplace.go`、`service/text_quota.go`、`relaykit/dto/billing_usage.go` |
| D7 | time RPM 按 1 秒窗口执行，实际放大 60 倍 | `service/marketplace_order_limit.go` |
| D8 | 续租不刷新 TTL、成员丢失误报成功、续租失败不终止长流 | `service/marketplace_order_limit.go`、`controller/relay.go` |
| D9 | 审核通过与争议恢复仍改写渠道 Group 且只更新单渠道缓存 | `service/marketplace.go`、`service/marketplace_dispute.go` |
| D10 | 端点资格是全局硬编码清单，无逐端点探测、无订单端点快照 | `service/marketplace.go`、`controller/marketplace_seller.go`、`model/marketplace.go` |
| D11 | 浏览器无法创建 owned 自用令牌 | `web/src/features/keys/types.ts` 等 |
| D12 | 商品编辑实际走创建接口（宿主未传 `currentRow`） | `web/src/features/marketplace/components/seller/seller-listings-body.tsx` |
| D13 | time 套餐前端允许零价，与服务端校验不一致 | `web/src/features/marketplace/lib/validation.ts` |
| D14 | 令牌页仍按钱包金额展示额度，未呈现三模式订单快照 | `web/src/features/keys/components/api-key-quota-cell.tsx` |
| D15 | 当前 schema 的三库矩阵、双普通用户浏览器闭环、HTTPS/443 外部调用对账、回滚演练证据缺失 | `scripts/marketplace-db-gate.sh`、`controller/marketplace_g4_acceptance_test.go` |

## 1. 修复阶段与门禁

### P1 购买资金原子性（D1） — 已完成

1. ~~新增购买尝试持久化记录~~ 采用更强的方案：**把钱包扣款移入建单事务**（`model.DeductUserQuotaInTx`）。进程在任意断点退出都只得到「整体提交」或「整体回滚」，不存在「已扣款但无订单」的中间状态，因此不需要补偿状态机或恢复任务。
2. 余额判定由扣款 UPDATE 的 `quota >= ?` 谓词在数据库内完成，返回影响行数；并发购买不会各自读到旧余额后一起放行。
3. 幂等键唯一约束保留；撞约束后事务回滚、回放首单。
4. 事务提交后把钱包增量同步进 Redis 缓存（`model.SyncWalletQuotaCacheDelta`），缓存只作读加速，失败不影响资金正确性。
5. 回归用例：`TestPurchaseConcurrentRequestsCannotOverspendTheWallet`（并发 4 次只成功 1 次、订单数 1、卖家 pending 400）、既有 `TestPurchaseFailureRestoresTheBuyerWallet`、`TestPurchaseMarketplaceOrderInsufficientQuotaLeavesNoTrace`。
 门禁 R1：并发购买、重复请求、事务失败、在每个断点注入进程中断后，`钱包 + 订单 + Token + 账本` 守恒；重跑恢复任务不改变结果。

### P2 三模式退款与争议裁定（D2） — 已完成

1. 新增 `model.MarketplaceRefundableCeiling`：统一以 `P − G` 计算可退上限，tokens 用 `floor(P×U/T)`、time 用 `floor(P×min(S,D)/D)`、quota 保留 legacy 公式；与订单 `RealizedGross` 取较大值，避免退款超过「尚未归属卖家」的金额。
2. 退款入口 `RefundMarketplaceOrder` 改用该上限；回滚损坏判定提取为 `model.IsMarketplaceRollbackDamagedOrder`，与启动检测器共用同一谓词，不再误伤有有效期的合法 time 订单。
3. 争议裁定的比例退款基于同一上限（`ResolveMarketplaceDispute`）。
4. time 订单退款前先把可服务秒数推进到实际上界，已服务时长不会被退成未服务部分。
5. 回归用例：`TestTokensOrderRefundUsesRealizedRevenue`、`TestTimeOrderRefundUsesServedSeconds`、既有 `TestRollbackDetectorAndRecoveryAgree` / `TestRollbackRecoveryDoesNotOverpayHealthyOrders`。

### P3 time 结算与到期（D3） — 已完成；D4 见 P3b

1. 到期路径改为按模式分支：`quota` 保持 legacy「释放剩余 pending」；`tokens`/`time` 先按累计目标确认到实际服务进度，再把 `P − G` 退回买家，剩余已确认收入按同一费率结清。
2. time 到期前先做最终可服务秒数推进（上界取 `min(now, expired_time)`）再结算。
3. 新增事务内原语 `SettleMarketplaceOrderUsageInTx` 与 `AccrueMarketplaceServedSecondsInTx`，避免到期事务中的嵌套事务自锁，保证「推进 + 确认 + 退款」一起回滚。
4. 回归用例：`TestExpiredTimeOrderRefundsUnservedTime`（买家 +500、卖家 available 450、重跑幂等）；既有 `TestMarketplaceOrderExpireClosesOrderAndReleasesIncome` 继续覆盖 legacy quota 语义。

### P3b time 可服务时长按状态时刻切段（D4） — 已完成

1. 订单新增 `accrual_stopped_at` / `accrual_resumed_at`：挂单暂停/封禁/争议时写停止时刻，重新上线时写恢复时刻；`DeactivateMarketplaceListingInTx` 与 `activateMarketplaceListingInTx` 分别在事务内维护。
2. `PlanMarketplaceTimeAccrual` 支持 `CreatedTime` 起点与暂停区间切分：区间切成 `[start, StoppedAt]`、`[ResumedAt, At]` 两段可服务区间，暂停段被排除；无恢复时刻时只计到停止点，绝不把不确定区间当作已服务。
3. 推进与暂停标记清零在同一事务内完成，崩溃不会导致暂停段被重复计入。
4. 回归用例：`TestAccrueDueMarketplaceTimeOrdersBillsFromOrderCreation`（首轮不再丢时）、`TestAccrueDueMarketplaceTimeOrdersSplitsAnIntervalAroundAPause`（跨暂停区间只计可服务段）。
5. 推进任务改为 id 游标分页：单次维护遍历全部到期订单，不再固定取前 N 个。固定取前 N 会让长期 active 的订单永久占满批次，后面的订单永远轮不到推进。回归用例：`TestAccrueDueMarketplaceTimeOrdersReachesOrdersBeyondOneBatch`（batch=1 时三个订单仍全部推进）。

### P4 tokens 计量、预留与幂等（D5、D6） — 已完成

1. 新增 `marketplace_token_reservations` 字据表与三个幂等原语：`ReserveMarketplaceOrderTokensForUsage`（三态结果）、`SettleMarketplaceOrderTokensForUsage`、`ReleaseMarketplaceOrderTokensForUsage`；`usage_id` 唯一索引是并发下的最终保证。资金源自 `relayInfo.RequestId` 取 usageId。
2. `BillingSession.needsRefundLocked` 增加 tokens 来源判断，失败请求的预留经会话正确归还。
3. 请求上界可靠化：输入取「已计数输入与预扣基线的较大者」，输出缺失时按 `marketplaceDefaultOutputBound` 预留，并按 `BillingRatios`（含 `n`）放大且饱和；倍率非法值一律按 1 处理。
4. 归一化口径修正：tokens 套餐输入改用完整输入（含 Anthropic 缓存读/写），并保证缓存段不重复计数。
5. 超出上界时无条件审计；新增 `SuspendMarketplaceUpstreamForOverrun`，按探针失败既有路径暂停该上游新购买，保留存量订单结算与退款通道。
6. 回归用例：`TestTokensReservationIsIdempotentPerUsageId`、`TestTokensReservationRejectsInsufficientBalanceBeforeUpstream`、`TestMarketplaceTokensModeCountsAnthropicCacheInput`、`TestMarketplaceTokensModeDoesNotDoubleCountCacheTokens`、`TestMarketplaceRequestMultiplierScalesTheReservation`。

### P5 time 限流与租约（D7、D8） — 已完成

1. RPM 窗口改为 60 秒：Redis 脚本 TTL 由 `ARGV[2]` 传入 `marketplaceOrderRateWindowSeconds*1000`，进程内回退显式传同一分钟窗口；修正固化「每秒」的用例与注释。
2. 新增 `marketplaceOrderRenewScript`：同脚本内 `ZSCORE` 判定成员存在、`ZADD` 续租、`PEXPIRE` 刷新键 TTL；`ZADD XX` 影响行数不再被误读为成功。
3. 新增 `OrderLease.SetCancellation` 与 `marketplaceOrderLease.notifyLost`；`controller/relay.go` 用可取消上下文承接租约丢失，长流被真正切断。
4. 回归用例：`TestLeaseRenewalKeepsTheSlotAndDetectsLoss`（miniredis 真实执行 Lua，覆盖 TTL 刷新、成员丢失、取消回调）。

### P6 发布/审核/争议恢复路由一致性（D9） — 已完成

1. `ApproveMarketplaceListing`、`ResolveMarketplaceDispute`、`OpenMarketplaceDispute` 全部改为提交后调用 `RefreshChannelRouting`，删除三处对内存 `channel.Group = mkt_<id>` 与渠道 Status 的改写。
2. 投诉只撤销市场路由：渠道配置组与 Status 保持不变，卖家自用令牌继续可用。
3. 回归用例：`TestListingStateTransitionsPreserveTheSellersConfiguredGroup`（投诉与裁定前后配置组、私人路由、市场路由均符合预期）。

### P7 端点资格与订单快照（D10） — 已完成

1. 新增稳定端点键（`chat_completions` / `responses` / `messages` / `gemini_generate_content` / `images` / …），由真实路径推导（`MarketplaceEndpointKeyForRequest`），无法识别的路径一律拒绝（fail-closed）。
2. 资格按渠道类型求值（`MarketplaceEndpointEligibilityForChannel` / `MarketplaceEndpointEligibilityForListing`），公开挂单展示与该渠道真实能力一致；tokens 模式只列可计量端点。
3. 订单新增 `endpoints_snapshot`，购买时冻结为「挂单声明端点 ∩ 该渠道在该套餐模式下可售端点」；relay 前按同一份快照校验（历史无快照订单按不限制处理，保持可用）。
4. 发布改为逐模型 × 逐端点探测，探测对象是**卖家声明的端点**（`MarketplaceListing.Endpoints`），而不是渠道类型的候选全集：候选全集会让只实现 chat 的渠道因 responses/images 探测失败而无法发布，也会把卖家从未打算出售的端点卖给买家。历史挂单未声明时按默认文本端点解释。无法探测验证的端点（当前 realtime）不可声明、也不进入可售清单，符合「纳入可售名单前补齐真实 relay 与账本测试」。回归用例：`TestListingEndpointsAreDeclaredNotInferred`。
5. 自定义上游收窄为文本端点白名单（`MarketplaceCustomChannelSupportsEndpoint`），不再 `RelayFormatOpenAI` 一律放行。
6. 回归用例：`TestMarketplaceOrderSnapshotsTheSellableEndpoints`、更新后的 `TestMarketplaceCustomChannelEndpointGate` / `TestMarketplaceTokensModeEndpointGate` / `TestMarketplacePublicListingExposesPackageModes`。

### P8 前端完整路径（D11–D14） — 已完成

1. **D11 owned 自用令牌 UI**：`ApiKeyFormData` 增加 `route_scope` / `owned_group`，令牌表单增加「路由来源」（平台渠道 / 我的渠道）与「我的分组」选择器，接 `/api/token/owned-groups`；表单校验要求 owned 时必须选择本人分组，payload 对 owned 清空平台 group / auto_groups / cross_group_retry。
2. **D12 商品编辑接线**：`SellerListingsBody` 向 `SellerListingMutateDrawer` 传递 `currentRow`；新增 `seller-listings-edit-wiring.test.tsx` 驱动真实宿主，已验证移除修复后该用例失败。
3. **D13 time 零价校验**：`validation.ts` 对 tokens/time 套餐要求 `price > 0`，与服务端 `NormalizeListingPackages` 一致；修正原先固化「零价保存成功」的用例，并新增「拒绝提交零价时间套餐」用例。
4. **D14 令牌页三模式快照**：`tokenResponse` 增加 `marketplace_order` 计量摘要（含模式、token 计数、可服务/剩余秒数、状态）；`ApiKeyQuotaCell` 在 tokens/time 模式下渲染对应单位而非钱包金额，并修正「无限额度」说明文案；新增 `marketplace-quota-cell.test.tsx`。
5. 端点键改为稳定标识后，前端增加 `ENDPOINT_LABEL` 映射，展示时经 `t()` 翻译，未知键回退为原键。
6. 七语言：新增 key 经 `scripts/add-missing-keys.mjs` 写入（未手改 JSON），随后 `bun run i18n:sync`，缺失 0。
7. 验证：`tsgo` 两项目通过；改动文件 oxlint 0 error / 0 warning（同时修正了本次引入的 hooks 顺序与嵌套三元问题）；keys + marketplace Vitest 157 项通过；`bun run build` 成功。
 门禁 R8：代码与自动化验证已满足；「仅用浏览器完成闭环」的实测记录依赖 P9 的浏览器环境，仍未取得。

### P9 验收证据（D15） — 部分完成

已取得的可复现证据：

1. **三库矩阵（新建 + 由改动前二进制生成的旧库升级 + 启动两次幂等）**：SQLite（本地文件）、MySQL 8.4.11（容器 `mkt-mysql`，`127.0.0.1:53306`）、PostgreSQL 16.15（容器 `mkt-pg`，`127.0.0.1:55432`）。
   - `scripts/marketplace-db-gate.sh` 结果：**40 passed / 0 failed / 0 skipped**。命令：
     ```
     TEST_MYSQL_DSN='root:mktpass@tcp(127.0.0.1:53306)/newapi_test?charset=utf8mb4&parseTime=True&loc=Local' \
     TEST_POSTGRES_DSN='postgres://mktuser:mktpass@127.0.0.1:55432/newapi_test?sslmode=disable' \
     MARKETPLACE_MAIN_BINARY=<改动前二进制> MARKETPLACE_MYSQL_CONTAINER=mkt-mysql \
       bash scripts/marketplace-db-gate.sh
     ```
   - 覆盖：新库启动两次无 `ALTER TABLE`；由改动前二进制建库后升级，历史数据保持不变——旧 quota 订单余额 `500/500/0/400/active`、账本 `pending/400`、专用密钥与订单关联；无 `mode` 的历史订单仍解析为 quota 模式；新增 3 个订单列与 `marketplace_token_reservations` 表被正确添加；MySQL/PostgreSQL 分别验证同一组断言；另验证单独日志库。
   - 脚本增强：表数量由 5 改为 6 并断言新账本表存在；升级样本补种历史订单/账本/专用密钥；新增 `MARKETPLACE_MAIN_BINARY` 以支持预编译基线二进制（宿主 embed `web/dist`，脚本不产出该构建物）。
   - `GOWORK=off go test ./model -count=1` 三个库全部通过，**DSN 相关子测试 0 skip**（`grep -c "    --- SKIP"` = 0），覆盖 `TestMarketplaceOrderSchemaUpgradePreservesLegacyOrders`、`TestMarketplaceLinkUniquenessSurvivesMigration`、`TestMarketplaceTokenReserve*`、`TestMarketplaceLogColumnOnSeparateLogDatabase` 等。
   - SQLite 启动两次验证新增 schema 与幂等：`marketplace_token_reservations` 表、`endpoints_snapshot` / `accrual_stopped_at` / `accrual_resumed_at` 列、`usage_id` 唯一索引均存在，第二次启动无破坏性变更。
   - `GOWORK=off go test -p 1 ./...`：**43 个包通过**，唯一失败为既有 `controller.TestDeleteRedemptionBatch`（见下）。注意并行执行时多个包会共用同一个 `TEST_*_DSN` 库并互相改写 schema，因此三库验证必须以 `-p 1` 串行执行，否则会出现与代码无关的假失败。
   - `GOWORK=off go vet ./...`、`go build ./...` 通过；`relaykit` / `tokenkit` 各自 `GOWORK=off go build ./...` 通过。
2. **前端**：`tsgo` 两个项目类型检查通过；改动文件 oxlint 0 error / 0 warning；keys + marketplace Vitest 165 项全绿；全量 2383 项中 2382 项通过（唯一失败为既有 `usage-logs/detail-preview.test.tsx` 在并行负载下的 `CSS_CHUNK_LOAD_FAILED` 超时，隔离运行 30 项全过，该文件本轮未改动）；`bun run build` 成功；`bun run i18n:sync` 完成且新增 key 在七语言中齐全。
3. **回归用例先失败后修复**：`TestPurchaseConcurrentRequestsCannotOverspendTheWallet`、`TestTokensOrderRefundUsesRealizedRevenue`、`TestTimeOrderRefundUsesServedSeconds`、`TestExpiredTimeOrderRefundsUnservedTime`、`TestTokensReservationIsIdempotentPerUsageId`、`TestMarketplaceTokensModeCountsAnthropicCacheInput`、`TestLeaseRenewalKeepsTheSlotAndDetectsLoss`、`TestListingStateTransitionsPreserveTheSellersConfiguredGroup`、`TestMarketplaceOrderSnapshotsTheSellableEndpoints`、`TestAccrueDueMarketplaceTimeOrdersBillsFromOrderCreation`、`seller-listings-edit-wiring`（已确认移除修复后失败、恢复后通过）。

以下是上一轮留存的历史验收记录；它们没有覆盖本轮发现的 F1–F8，R9 已判定不能作为本轮完成依据。当前验收状态以本节前的“2026-10-16 当前实施与验收状态”为准。

上一轮记录中当时尚未取得、因此**不能声称整体完成**的证据：

1. ~~旧库升级基线~~ **已取得**，见上（40 passed / 0 failed / 0 skipped，含历史订单/账本/专用密钥与无 `mode` 旧订单）。
2. ~~双普通用户 S/B 浏览器闭环 + 受控 HTTPS/443 上游~~ **已取得**（见上）。浏览器实录也已补齐：
   - 新增 `scripts/browser-acceptance/marketplace-browser-e2e.mjs`，用真实无头 Chrome（CDP）驱动真实网关二进制与真实公网 HTTPS 上游，结果 **11 passed / 0 failed**：卖家经真实登录表单登录、控制台渲染、卖家进入「我的渠道」、买家进入公开市场、买家在令牌页看到专用密钥、列表只显示掩码、完整密钥经受保护接口可取、令牌行按 token 单位展示（`100,000 / 100,000 Token (0%)`）、无未捕获页面错误。
   - 该脚本暴露并修掉两个真实 UI 缺陷：(a) 令牌额度列标题硬编码货币单位，使 tokens 套餐行被标成 `额度 ($)`，已改为中性标题并由单元格声明单位；(b) 浏览器验收最初误把「登录页」当作已登录页面通过，已改为断言真实控制台渲染。
   - 运行方式与前置条件（网关已完成 setup、已发布挂单、已由买家购买）写在脚本头部；因登录路由有暴力破解限流，需以放宽的 `CRITICAL_RATE_LIMIT` 启动网关。
2. **真实 HTTPS/443 外部调用 — 已取得**：以公网 HTTPS 反向代理（`*.lhr.life` 隧道指向本地上游桩，证书由该服务签发并通过生产 DNS/SSRF 校验）作为受控上游：
   - `G4_UPSTREAM_URL=<public https> GOWORK=off go test ./controller -run 'TestG4' -count=1`：**6 个 G4 验收用例全部 PASS**，覆盖时间套餐真实调用、custom 挂单发布可达、custom 购买+专用密钥真实 relay、自用令牌经公网上游 relay、真实公网 HTTPS 上游、以及订单边界（越界模型/端点被拒）。
   - `MARKETPLACE_E2E_UPSTREAM_URL=<public https> bash scripts/marketplace-e2e.sh`：**125 passed / 0 failed / 0 skipped**，发布、购买、tokens/time/quota 三模式 relay、用量扣减、卖家账本与提现、暂停/退款/争议、迁移幂等与开关关闭全部走真实 HTTP 链路。
   - 修复过程中这两套用例暴露了两个真实缺陷并已修正：(a) tokens 套餐的输出上界默认值曾误加到 legacy quota 模式，把小额旧订单预扣到不足而被拒（已按模式拆分，quota/time 保持原公式）；(b) G4 的 tokens 套餐固定量小于新的预留上界，导致请求在预留阶段被拒（已按上界调整夹具并注明原因）。
   - `scripts/marketplace-e2e.sh`（真实二进制 + 一次性 SQLite + 仅走 HTTP）：**22 passed / 0 failed / 2 skipped**。含自用与市场令牌鉴权、发布资格拒绝、暂停/退款/争议、迁移幂等与开关关闭后 404。
   - 该脚本在 loopback 上游下**明确 SKIP** 发布/购买相关小节（3–10b），因为「用户自有渠道拒绝私网地址」是设计与计划要求；脚本此前既警告会被拒绝又断言成功，属自相矛盾，已改为如实跳过，并新增 `SKIPPED` 计数。要跑通这些小节必须提供公网 HTTPS/443 上游（即上面第 2 项缺口）。
3. **回滚演练 — 已取得**：`TestRollbackRehearsalKeepsExistingPurchasesUsable` 覆盖完整操作序列：(a) 回滚前预检必须报出新模式数据（提示先停新购买）；(b) 旧版本已损坏的订单（已扣款但无任何授予量）经正常退款路径全额退还买家，且健康的在服订单不会被误判为损坏；(c) 健康订单在演练后保持完全一致（mode / 计数 / 状态 / 端点快照），token 守恒式仍成立。
4. **OWASP ASVS 记录 — 已补充**（本轮新增/修改的鉴权与凭据路径，服务端强制；仅说明本次核验的控制，不构成整体认证）：

   参考基线：[OWASP ASVS 5.0.0 requirements](https://github.com/OWASP/ASVS/blob/v5.0.0/5.0/docs_en/OWASP_Application_Security_Verification_Standard_5.0.0_en.flat.json)、[Authentication Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html)、[Session Management Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html)、[Authorization Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Authorization_Cheat_Sheet.html)。

   | 控制点 | 适用条目（ASVS 5.0.0） | 实现与验证 |
   | --- | --- | --- |
   | 自用令牌路由来源不可伪造 | `v5.0.0-V8.2.2`、`V8.3.1` | 私有组由服务端从认证用户 ID + 令牌保存的组名派生（`constant.OwnedGroup`），拒绝客户端提交 `owner_*`、`mkt_*`、他人渠道 ID。验证：`TestAddTokenRejectsForgedOwnedGroup`、`TestOwnedGroupIsNotAddressableByAnotherUser`、`TestOwnedTokenRoutesToOwnChannelOnly`（含伪造组名与伪造 pin 两条拒绝路径）。 |
   | 订单令牌不能越出订单边界 | `v5.0.0-V8.2.2`、`V8.3.1`、`V8.3.2` | 市场令牌以订单为唯一边界：`ChannelAllowedByRouteScope` 只放行该订单所属挂单的渠道，模型限制在购买时冻结；挂单状态变更立即影响准入。验证：`TestMarketplaceTokenAuthRejectsPausedListing`、`TestDedicatedKeyCannotCallModelOutsideTheSnapshot`、`TestMarketplaceTokenCannotCallManagementAPI`。 |
   | 令牌状态/用户状态不可被市场分支绕过 | `v5.0.0-V8.2.2`、`V8.3.2` | `TokenAuth` 的市场分支保留状态、过期、IP、模型限制检查，只跳过平台分组倍率。验证：`TestMarketplaceTokenAuthRejectsDisabledUser`、`TestMarketplaceTokenAuthRejectsDisabledToken`、`TestMarketplaceTokenAuthRejectsUnusableOrders`。 |
   | 凭据读取受保护且不落盘 | `v5.0.0-V14.2.2`、`V14.2.6`、`V14.3.2`、`V14.3.3` | 完整密钥仅经 `POST /api/token/:id/key` 按本人令牌 ID 读取，路由挂 `UserAuth` + `TokenOperationAudit` + `CriticalRateLimit` + `DisableCache`；购买响应只返回掩码；`TestMarketplaceReadPathsNeverDiscloseSecrets` 验证读取边界，密钥只存组件内存、不写浏览器持久化。 |
   | 枚举与暴力破解抵抗 | `v5.0.0-V6.3.1`、`V6.3.8` | 相关拒绝消息不泄露订单归属或存在性（`TestMarketplaceTokenAuthRejectsUnusableOrders` 断言响应不含 order/listing）；登录限流沿用平台既有实现。本轮未重新验证平台登录的全部枚举路径。 |
   | 购买意图与资金写入原子性 | `v5.0.0-V2.3.1`–`V2.3.4` | 幂等键绑定 listing/package，购买事务一次性提交扣款、订单、Token 与 pending；并发重试及回滚由购买回归和三库迁移/事务测试覆盖。 |
   | 审计不含机密 | `v5.0.0-V16.2.5` | 审计仅记录 order/listing id、状态与金额；日志与测试断言不包含密钥、上游凭据。 |
   | 发布地址校验不因测试放宽 | `v5.0.0-V2.2.1` | 自定义上游维持 HTTPS/443 + 公网 + DNS/重绑定/代理校验，未为本地 HTTP stub 放宽。验证：`TestValidateMarketplaceCustomBaseURLRejectsUnsafeTargets`、`TestMarketplaceCustomChannelClientBlocksRedirectToPrivateTarget`。 |

   未覆盖/未验证的项：本轮未做独立渗透测试与自动化 DAST；CSRF/会话边界沿用平台既有实现，未在本次变更中重新验证；上表为本次变更范围的控制验证，不代表整个项目通过 ASVS 认证。

上一轮局部运行备注（历史记录；本轮全量测试以当前权威状态为准）：

- `controller.TestDeleteRedemptionBatch`（各库子测试均失败，隔离运行与全量运行表现不同，属既有测试隔离问题）。
- `controller.TestResponsesStreamOutcomesPreserveAccounting`（既有失败）。
- 根包 `go test .` 需要 `web/dist/index.html`，需先构建前端。

本轮修复过程中还发现并修正了一个由本次改动引入的回归：在 `controller/relay.go` 中 `defer cancelRelayCtx()` 会让收尾阶段的 `perfmetrics.RecordRelayResult` 观察到 `context.Canceled`，把正常完成的请求误判为客户端取消，导致 `TestResponsesInterruptedStreamHealth` 与 `TestResponsesHTTPHealthCountsFinalResult` 失败。已改为仅在租约丢失时取消（不 defer），两项测试恢复通过。

门禁 R9：**复审未通过**。上一轮记录的三库矩阵（40 passed / 0 failed / 0 skipped）、公网调用（G4 六项、E2E 125 项）及浏览器 11 项结果保留为历史记录。2026-10-15 复审发现财务/预留/续租回归，且浏览器脚本没有完成原计划要求的用户操作，不能据此判定整体通过；以本轮 S0–S6 为修复与验收要求。

上一轮记录的其他问题（本轮 `go test ./...` 已通过，不能沿用这些旧失败结论）：
- `controller.TestDeleteRedemptionBatch`：各库子测试均失败，隔离运行与全量运行表现不同，属既有测试隔离问题。
- `controller.TestResponsesStreamOutcomesPreserveAccounting`：既有失败（另两项曾被我引入的回归影响，已修复，见上）。
- 前端 `usage-logs/detail-preview.test.tsx` 在并行满载下的 `CSS_CHUNK_LOAD_FAILED` 超时，隔离运行全过。
- 根包 `go test .` 需要先构建 `web/dist/index.html`。

上一轮“功能与资金链路已闭环”的结论被本轮审计推翻。既有通过结果不能覆盖 F1–F8，整体状态保持未完成。

## 2. 阶段顺序与依赖

```
P1 ─┬─> P2 ─> P3 ──┐
    └─> P4 ────────┼─> P6 ─> P7 ─> P8 ─> P9
        P5 ────────┘
```

P1、P4、P5 之间无共享文件，可并行；P2、P3 共用结算与退款路径，必须串行。

## 3. 每阶段的强制检查

- Go：`gofmt`、定向测试、`GOWORK=off go test ./...`、`GOWORK=off go vet ./...`、`GOWORK=off go build ./...`。
- 触及 `relaykit/` 或 `tokenkit/` 时分别在子模块运行 `GOWORK=off go build ./...`。
- 前端：`bun run typecheck`、涉及文件 lint、相关 Vitest、`bun run build`、`bun run i18n:sync`。
- 计费路径使用 `*Checked` 转换并接入 `attachQuotaSaturation` 审计；不使用裸 `int()` 转换。
- 数据库改动使用 `lockForUpdate(tx)`，SQLite 使用原子条件更新；三种数据库语法都验证。
- 日志、截图、测试与提交内容不得出现管理员密码、上游密钥、买家专用密钥。
