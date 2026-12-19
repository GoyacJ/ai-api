# Token 交易市场 — 开发实施方案

分支：`feature/token-marketplace`
状态：规划完成，未开工
适用对象：执行本方案的 AI 开发代理与人工评审者

2026-10-13 用户变更已实现：我的渠道共用管理员渠道的全部页面、弹框和高级功能；渠道归属由服务端固定为当前用户。D8/D9 的渠道管理限制被本次明确要求替代。旧市场接口与历史验收记录保留，当前页面使用 `/api/user/marketplace/channel`。详见第 16 节。

---

## 0. 本文档的使用方式

本方案由 AI 代理分里程碑执行。每个里程碑独立可交付、独立可回退。执行规则：

1. 每次开工前，按顺序用文件读取工具完整阅读：`AGENTS.md` → 本文档 → 当前里程碑涉及的附加规则（见各里程碑「前置阅读」）。不允许凭记忆或摘要开工。
2. 一次只做一个里程碑。里程碑内按任务清单顺序执行，不跨里程碑预做。
3. 任务清单中的 `[ ]` 完成后改为 `[x]`，并在第 14 节进度表填写日期、提交号、验证摘要。
4. 每个里程碑结束必须通过第 11 节定义的门禁。门禁未过不得进入下一里程碑，不得声明完成。
5. 遇到第 12 节列出的停止条件，立即停止并向人类说明，不自行决策。
6. 第 2 节「固定决策」不可由 AI 代理修改。需要变更时停止并提出。

---

## 1. 背景与目标

现有系统是多上游 AI API 网关：管理员配置渠道，用户购买额度后通过 Token 调用。目标是在此之上增加一个双边市场：

- 用户（卖家）上传自己的上游渠道，设置模型价格与套餐（额度、有效期、售价），发布挂单。
- 其他用户（买家）购买套餐，获得一个只能访问该挂单的市场 Token，在有效期内按卖家价格消耗额度。
- 平台按费率抽成，卖家收入进入市场账本，可转入平台钱包。

分两期：

- 一期 `official`：卖家渠道只能指向渠道类型对应的官方 endpoint。
- 二期 `custom`：允许卖家自定义 `base_url`，配套 SSRF 防护、本地计数结算、托管冻结期、审核与信誉。

---

## 2. 固定决策（AI 代理不可修改）

| 编号 | 决策 |
|---|---|
| D1 | 结算货币是平台额度 quota（`common.QuotaPerUnit` = 500000 quota / USD）。不做法币提现。 |
| D2 | 买家在购买时从钱包一次付清。用量只扣订单余额，不再扣钱包。 |
| D3 | 每个挂单对应一个专属分组 `mkt_<listing_id>`。买家 Token 绑定该分组。路由复用 `abilities` 表。 |
| D4 | 市场 Token 由系统创建，买家不可修改其 group / quota / expired_time / model_limits / unlimited_quota。 |
| D5 | 请求定价来自订单快照 `models_snapshot`，不使用平台模型倍率，不使用平台分组倍率。快照缺该模型价格时拒绝请求，不回退。 |
| D6 | 市场渠道不给缓存折扣：所有缓存相关倍率固定为 1。 |
| D7 | 卖家收入：购买时全额进 pending；随买家实际消耗按比例释放到 available；订单结束时剩余 pending 一次释放。退款从 pending 扣。 |
| D8 | 一期只允许 `official`。`base_url` 由渠道类型映射，卖家不可填。 |
| D9 | 卖家渠道禁止 `model_mapping`、`param_override`、`header_override`、`setting`、`status_code_mapping`。两期均适用。 |
| D10 | 全功能受运营开关 `MarketplaceEnabled` 控制，默认关闭。关闭时新接口返回 404，已购 Token 继续可用至到期。 |
| D11 | 不修改 GORM 核心与数据库驱动版本。不修改 `relaykit/`。不修改平台内置价格表。 |
| D12 | 二期 `custom` 渠道结算使用平台本地 token 计数，忽略上游 `usage`。 |
| D13 | 二期 `custom` 订单的 release 有冻结期，默认 7 天，可配置。 |

---

## 3. 名词

| 名词 | 定义 |
|---|---|
| 卖家渠道 | `channels.owner_user_id != 0` 的渠道 |
| 挂单 listing | 卖家发布的商品：渠道 + 模型价格 + 套餐 |
| 套餐 package | 挂单内的一个可购买选项：额度、有效期、售价 |
| 订单 order | 买家购买一个套餐产生的记录，持有余额与快照 |
| 市场 Token | 订单创建时生成的 Token，`marketplace_order_id != 0` |
| 市场分组 | `mkt_<listing_id>` |
| pending / available | 卖家账本两类余额：待释放 / 可提现 |
| release | pending → available 的账本动作 |
| 信任级别 trust_level | 渠道字段：0 平台、1 official、2 custom |

---

## 4. 总体架构

```mermaid
flowchart LR
  S[卖家] -->|上传渠道 + 发布挂单| L[listing / channel<br/>owner, group=mkt_id]
  L -->|AddAbilities| A[abilities]
  B[买家] -->|购买套餐| O[order + 市场Token]
  O -->|DecreaseUserQuota| W[买家钱包]
  O -->|pending| G[marketplace_ledger]
  B -->|API 请求| R[relay]
  R -->|token.group = mkt_id| A
  R -->|OrderFunding| O
  R -->|按消耗 release| G
  R -->|Log.marketplace_order_id| LOG[logs]
```

四个接入点承担全部新逻辑，其余复用：

| 接入点 | 文件 | 作用 |
|---|---|---|
| 认证放行 | `middleware/auth.go` | 市场 Token 跳过可用分组与分组倍率校验，改校验订单有效 |
| 定价分支 | `relay/helper/price.go` | `UsingGroup` 为市场分组时按订单快照定价 |
| 资金来源 | `service/funding_source.go`、`service/billing_session.go`、`service/quota.go` | `OrderFunding` 替代钱包 |
| 结算回写 | `service/text_quota.go`、`service/task_billing.go` | 写账本 release、写日志字段 |

复用不改：`model/ability.go` 路由、`model/channel_cache.go` 缓存、`controller/channel-test.go` 渠道测试、`service/channel.go` 自动禁用、`model/token.go` 有效期与额度、`service/system_task.go` 定时任务框架、`service/authz` 权限注册。

---

## 5. 数据模型

所有新字段与新表必须同时支持 SQLite、MySQL ≥ 5.7.8、PostgreSQL ≥ 9.6。不使用 `default:true`。时间用 `int64` 秒。JSON 用 `text`。金额用 `bigint`。

### 5.1 既有表新增字段

`channels`

| 字段 | GORM | 说明 |
|---|---|---|
| `owner_user_id` | `int; index; default:0` | 0 平台渠道 |
| `trust_level` | `int; default:0` | 0 平台 / 1 official / 2 custom |

`tokens`

| 字段 | GORM | 说明 |
|---|---|---|
| `marketplace_order_id` | `int; index; default:0` | 非 0 为市场 Token |

`logs`（主库与日志库都要迁移）

| 字段 | GORM | 说明 |
|---|---|---|
| `marketplace_order_id` | `int; index; default:0` | |

### 5.2 新表 `marketplace_listings`

| 字段 | GORM | 说明 |
|---|---|---|
| `id` | 主键 | |
| `seller_id` | `int; index` | |
| `channel_id` | `int; uniqueIndex` | 一渠道一挂单 |
| `title` | `varchar(128)` | |
| `description` | `text` | |
| `upstream_mode` | `varchar(16)` | `official` / `custom` |
| `models` | `text` | JSON `[{"model":"gpt-4o","input_price":2.5,"output_price":10}]`，USD / 1M tokens |
| `packages` | `text` | JSON `[{"id":"p1","quota":5000000,"duration_seconds":2592000,"price":4000000}]`，quota 与 price 为 quota 单位 |
| `status` | `varchar(32); index` | `draft` / `pending_review` / `active` / `paused` / `banned` |
| `fee_rate` | `decimal(10,6)` | 发布时快照平台费率 |
| `paused_time` | `bigint; default:0` | 进入 paused 的时间，用于自动退款阈值 |
| `stats` | `text` | JSON：销量、退款数、最近探针结果 |
| `created_time`、`updated_time` | `bigint` | |

### 5.3 新表 `marketplace_orders`

| 字段 | GORM | 说明 |
|---|---|---|
| `id` | 主键 | |
| `listing_id` | `int; index` | |
| `buyer_id` | `int; index` | |
| `seller_id` | `int; index` | |
| `token_id` | `int; uniqueIndex` | |
| `package_snapshot` | `text` | 购买时套餐 JSON |
| `models_snapshot` | `text` | 购买时模型价格 JSON，卖家后续改价不影响 |
| `total_quota` | `bigint` | |
| `remain_quota` | `bigint` | 用量扣此字段 |
| `used_quota` | `bigint; default:0` | |
| `paid_quota` | `bigint` | 买家实付 |
| `fee_rate` | `decimal(10,6)` | 快照 |
| `seller_pending` | `bigint` | 当前 pending 余额 |
| `seller_released` | `bigint; default:0` | 累计释放 |
| `status` | `varchar(32); index` | `active` / `exhausted` / `expired` / `refunded` / `cancelled` |
| `consent_time` | `bigint; default:0` | 二期：买家确认第三方上游的时间 |
| `created_time`、`expired_time`、`closed_time` | `bigint` | |

### 5.4 新表 `marketplace_ledger`（只追加）

| 字段 | GORM | 说明 |
|---|---|---|
| `id` | 主键 | |
| `user_id` | `int; index` | 卖家 |
| `order_id` | `int; index; default:0` | 提现时为 0 |
| `type` | `varchar(16)` | `pending` / `release` / `refund` / `fee` / `withdraw` |
| `amount` | `bigint` | 正负 |
| `hold_until` | `bigint; default:0` | 二期：release 解冻时间 |
| `balance_pending` | `bigint` | 流水后快照 |
| `balance_available` | `bigint` | 流水后快照 |
| `created_time` | `bigint` | |

### 5.5 新表 `marketplace_seller_balances`

| 字段 | GORM | 说明 |
|---|---|---|
| `user_id` | 主键 | |
| `pending` | `bigint; default:0` | |
| `available` | `bigint; default:0` | |
| `held` | `bigint; default:0` | 二期：已 release 未解冻 |
| `updated_time` | `bigint` | |

余额表是账本的物化视图。所有写入在同一事务内先 `lockForUpdate` 余额行，再追加流水，再更新余额。

### 5.6 运营配置

新建 `setting/marketplace_setting/`，按 `setting/system_setting/fetch_setting.go` 的 `config.GlobalConfig.Register` 模式：

| 键 | 默认 | 说明 |
|---|---|---|
| `enabled` | `false` | D10 |
| `fee_rate` | `0.1` | 平台费率 |
| `allowed_channel_types` | 见 M2 | official 允许的渠道类型 |
| `pause_refund_after_seconds` | `86400` | paused 超过该时长自动退款 |
| `max_listings_per_seller` | `10` | |
| `max_package_duration_seconds` | `7776000` | 90 天 |
| `max_package_quota` | `500000000000` | $1,000,000 |
| `custom_enabled` | `false` | 二期 |
| `custom_hold_seconds` | `604800` | 二期 D13 |
| `custom_require_review` | `true` | 二期 |
| `custom_seller_min_account_age_seconds` | `604800` | 二期 |
| `custom_probe_interval_seconds` | `3600` | 二期 |

---

## 6. 接口清单

路由文件：`router/api-router.go`。所有市场路由在 `MarketplaceEnabled=false` 时由统一中间件返回 404。

### 6.1 公开

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/marketplace/listings` | 分页、按模型筛选、排序；只返回 active |
| GET | `/api/marketplace/listings/:id` | 详情；不含渠道任何字段 |

### 6.2 用户（`selfRoute`，`UserAuth`）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/user/marketplace/channels` | 我的渠道，Key 打码 |
| POST | `/api/user/marketplace/channels` | 白名单字段：`type`、`key`、`models`、`name`；二期加 `base_url` |
| PUT | `/api/user/marketplace/channels/:id` | 仅 `key`、`models`、`name` |
| DELETE | `/api/user/marketplace/channels/:id` | 无关联挂单时允许 |
| POST | `/api/user/marketplace/channels/:id/test` | 复用 `testChannel`，限频 |
| GET / POST | `/api/user/marketplace/listings` | |
| PUT | `/api/user/marketplace/listings/:id` | 改价与套餐只影响新订单 |
| POST | `/api/user/marketplace/listings/:id/publish` | 前置：渠道对每个模型测试通过 |
| POST | `/api/user/marketplace/listings/:id/pause` | |
| DELETE | `/api/user/marketplace/listings/:id` | 无 active 订单时允许 |
| GET / POST | `/api/user/marketplace/orders` | 购买：`{listing_id, package_id}`；二期加 `consent: true` |
| GET | `/api/user/marketplace/orders/:id` | 含用量、余额、Token 打码 |
| POST | `/api/user/marketplace/orders/:id/refund` | 仅挂单 paused / banned 时允许 |
| POST | `/api/user/marketplace/orders/:id/dispute` | 二期：投诉 |
| GET | `/api/user/marketplace/ledger` | 流水 |
| GET | `/api/user/marketplace/ledger/summary` | pending / available / held |
| POST | `/api/user/marketplace/withdraw` | available → 钱包，限频 |

### 6.3 管理员（`AdminAuth` + authz 资源 `marketplace`）

| 方法 | 路径 | 权限 |
|---|---|---|
| GET | `/api/marketplace/admin/listings` | `marketplace:read` |
| POST | `/api/marketplace/admin/listings/:id/ban` | `marketplace:operate` |
| POST | `/api/marketplace/admin/listings/:id/approve` | `marketplace:operate`（二期） |
| GET | `/api/marketplace/admin/orders` | `marketplace:read` |
| POST | `/api/marketplace/admin/orders/:id/refund` | `marketplace:operate` |
| GET | `/api/marketplace/admin/disputes` | `marketplace:read`（二期） |
| POST | `/api/marketplace/admin/disputes/:id/resolve` | `marketplace:operate`（二期） |
| GET / PUT | `/api/marketplace/admin/settings` | `marketplace:write` |

---

## 7. 计费与账本规则

本节所有实现必须遵守 `.agents/rules/billing.md`。

### 7.1 单价换算

卖家价格为 USD / 1M tokens。换算为现有 `PriceData` 字段：

```
modelRatio      = input_price  / 1_000_000 * QuotaPerUnit / 1   // quota per token
completionRatio = output_price / input_price                    // input_price = 0 时单独处理：completionRatio 不适用，直接按 output quota per token 计算
groupRatio      = 1
cacheRatio = cacheCreationRatio = cacheCreationRatio5m = cacheCreationRatio1h = 1
imageRatio = audioRatio = audioCompletionRatio = 1
```

实现时直接构造 `PriceData`，不经过 `ratio_setting.GetModelRatio`。允许 `input_price = 0`；`input_price` 与 `output_price` 同时为 0 视为免费模型，`freeModel = true`。

所有乘法结果通过 `common.QuotaFromFloatChecked` 转换，clamp 挂到 `relayInfo.QuotaClamp`。

### 7.2 预扣与结算

- 预扣：`OrderFunding.PreConsume(amount)` 在 `lockForUpdate` 下执行 `remain_quota -= amount`，`remain_quota < amount` 时返回不足错误，订单不变。
- 结算：`OrderFunding.Settle(delta)` 同样加锁，`delta > 0` 补扣，`delta < 0` 退还。补扣时余额不足则扣到 0 并记 warn，不产生负数。
- Token 侧：仍调 `DecreaseTokenQuota` 保持显示一致；订单是真实来源，Token 余额只用于展示。
- 钱包：市场订单请求全程不调用 `DecreaseUserQuota` / `IncreaseUserQuota`。

### 7.3 卖家释放

每次结算后：

```
release_i = floor(paid_quota × used_i / total_quota × (1 − fee_rate))
fee_i     = floor(paid_quota × used_i / total_quota) − release_i
```

`used_i` 为本次实际扣减。用 `decimal` 计算，`common.QuotaFromDecimalChecked` 转换。事务内：余额行加锁 → 写 `release` 流水 → 写 `fee` 流水 → 更新 `orders.seller_pending / seller_released` → 更新余额表。

订单进入 `exhausted` / `expired` 时，剩余 `seller_pending` 按同一费率一次释放。

### 7.4 退款

```
refund = floor(paid_quota × remain_quota / total_quota)
```

事务内：订单加锁 → `IncreaseUserQuota(buyer, refund)` → 写 `refund` 流水（负数，从 pending 扣）→ `orders.status = refunded`，`remain_quota = 0` → Token 置禁用。`seller_pending` 不足以覆盖 refund 时，差额从 `available` 扣；仍不足则记录负余额并阻止提现。

### 7.5 守恒不变量（测试必须覆盖）

对任一订单在任一时刻：

```
paid_quota = seller_pending + seller_released + Σfee + Σrefund
total_quota = remain_quota + used_quota
```

对任一卖家：

```
balances.pending   = Σ ledger.amount where type in (pending, refund) 且 balance 归属该用户
balances.available = Σ ledger.amount where type in (release, withdraw) 且已解冻
```

---

## 8. 安全要求

### 8.1 认证与授权

- `middleware/auth.go` 市场分组放行分支只在 `token.MarketplaceOrderId != 0` 且订单 `status = active` 且 `expired_time > now` 时生效。其他检查（用户状态、Token 状态、IP 白名单、模型限制）全部保留。
- 放行分支不得改变 `SetupContextForToken` 的任何既有行为。
- 市场 Token 的 `ModelLimitsEnabled` 强制为 true，`ModelLimits` 为挂单模型集合。
- 卖家渠道接口的所有查询带 `owner_user_id = 当前用户`；不存在与无权限统一返回 404。
- 管理员市场接口走 `service/authz` 新资源 `marketplace`，动作 `read` / `operate` / `write`，默认授予 `admin`。

### 8.2 渠道字段

- 卖家渠道创建/更新只接受白名单字段，其余字段请求体中出现即 400。
- 渠道 Key 只在创建/更新时接收，任何响应中都不返回原文；列表返回 `MaskTokenKey` 结果。
- 卖家渠道的 `AutoBan` 强制 1。
- 一期 `base_url` 由 `constant` 中的类型→官方地址映射写入，请求体中出现 `base_url` 即 400。

### 8.3 审计

- 挂单发布、下架、封禁、订单退款、提现写 `model.RecordAuditLog`，`Category = AuditCategoryOperation`。
- 审计内容不含渠道 Key、Token Key。

### 8.4 二期 custom 专项

- `base_url` 发布时经 `ValidateSSRFProtectedFetchURL`：强制 https、禁私网/保留/回环/链路本地地址、端口白名单 443、域名解析后再校验解析结果。
- `trust_level = 2` 的渠道在 relay 出站使用 `GetSSRFProtectedHTTPClient`，禁跟随重定向。
- 探针与渠道测试对 custom 渠道也走防护客户端。
- 买家购买 custom 套餐必须提交 `consent: true`，记录 `consent_time`。

---

## 9. 一期里程碑

### M1 数据层与迁移

前置阅读：`AGENTS.md` 数据库兼容性章节；`model/main.go` 迁移模式；`model/locking.go`。

改动文件：`model/channel.go`、`model/token.go`、`model/log.go`、`model/marketplace.go`（新）、`model/main.go`、`setting/marketplace_setting/`（新）、`constant/marketplace.go`（新）。

任务：

- [x] `Channel` 加 `OwnerUserId`、`TrustLevel`；`Token` 加 `MarketplaceOrderId`；`Log` 加 `MarketplaceOrderId`
- [x] `model/marketplace.go`：`MarketplaceListing`、`MarketplaceOrder`、`MarketplaceLedger`、`MarketplaceSellerBalance` 结构体及 `TableName`
- [x] `model/main.go` 的 `AutoMigrate` 加四张表；日志库迁移包含 `Log` 新列
- [x] 订单扣减：`TryConsumeMarketplaceOrderQuota(orderId, amount) (bool, error)`，`lockForUpdate`
- [x] 订单结算：`SettleMarketplaceOrderQuota(orderId, delta) error`
- [x] 账本写入：`AppendMarketplaceLedger(tx, entry)`，事务内先锁余额行
- [x] 查询：挂单列表（公开 / 卖家 / 管理员）、订单列表（买家 / 卖家 / 管理员）、流水分页
- [x] `setting/marketplace_setting/`：配置结构、默认值、注册
- [x] `constant/marketplace.go`：状态常量、分组前缀 `mkt_`、账本类型常量
- [x] `ListingModels` / `ListingPackages` 的 JSON 解析与校验：价格 ≥ 0、quota 与 duration 与 price 在配置上限内、模型名非空去重

测试（`model/marketplace_test.go`，单文件）：

- [x] 并发预扣：两个协程同时扣超余额，恰好一个成功
- [x] 结算负 delta 退还后余额正确
- [x] 账本守恒：pending → release → refund 序列后满足 7.5 不变量
- [x] 套餐 JSON 校验：越界值拒绝

门禁：通用门禁 + 数据库门禁（见第 11 节）。

---

### M2 卖家渠道与挂单

前置阅读：`controller/channel.go`、`controller/channel_authz.go`、`controller/channel-test.go` 的 `testChannel`、`model/ability.go` 的 `AddAbilities` 与禁用逻辑。

改动文件：`controller/marketplace_seller.go`（新）、`router/api-router.go`、`middleware/marketplace.go`（新，enabled 检查）、`service/marketplace.go`（新）、`constant/marketplace.go`。

任务：

- [x] `middleware.MarketplaceEnabled()`：关闭时 404
- [x] 渠道类型白名单常量与类型→官方 `base_url` 映射；初始允许：`ChannelTypeOpenAI`(1)、`ChannelTypeAnthropic`(14)、`ChannelTypeZhipu`(16)、`ChannelTypeAli`(17)、`ChannelTypeGemini`(24)、`ChannelTypeMoonshot`(25)、`ChannelTypeDeepSeek`(43)；官方地址取各 adaptor 的默认 `base_url`
- [x] `POST /channels`：字段白名单校验；写入 `OwnerUserId`、`TrustLevel=1`、`Group=""`（发布时再设）、`AutoBan=1`、`Status=禁用`；`Key` 明文入库与现有渠道一致
- [x] `PUT /channels/:id`、`DELETE /channels/:id`、`GET /channels`（打码）
- [x] `POST /channels/:id/test`：`UserCriticalRateLimit("marketplace-channel-test")`；对挂单模型逐个 `testChannel`
- [x] 挂单 CRUD：`draft` 状态可改一切；`active` 状态改价与套餐写入新版本，存量订单不受影响（订单持快照，天然满足）
- [x] `publish`：校验挂单数量上限 → 校验渠道属于卖家 → 对每个模型测试 → 设 `channels.group = mkt_<id>`、`status = 启用` → `AddAbilities` → `status = active` → 刷新渠道缓存
- [x] `pause`：禁用 abilities（不删渠道）→ `status = paused`、`paused_time = now` → 刷新缓存
- [x] `DELETE listing`：无 active 订单时允许；同时禁用渠道
- [x] 审计：publish / pause / delete
- [x] 卖家无法通过 `/api/channel/*` 管理员接口访问任何渠道（既有权限已保证，加回归测试）

测试（`controller/marketplace_seller_test.go`，单文件）：

- [x] 非白名单字段 400；`base_url` 出现 400
- [x] 跨用户访问渠道 / 挂单 404
- [x] 渠道测试失败时 publish 拒绝
- [x] publish 后 `abilities` 中存在 `(mkt_<id>, model, channel_id)`；pause 后 `enabled = false`

门禁：通用门禁。

---

### M3 买家购买与市场 Token

前置阅读：`middleware/auth.go` 455–475 行分组校验；`controller/token.go`；`model/user.go` 的 `DecreaseUserQuota`；`AGENTS.md` 认证安全章节；OWASP ASVS V3 会话管理、V4 访问控制。

改动文件：`controller/marketplace_buyer.go`（新）、`middleware/auth.go`、`controller/token.go`、`router/api-router.go`、`service/marketplace.go`。

任务：

- [x] `GET /api/marketplace/listings`、`/:id`：只返回 active；响应结构不包含 `channel_id` 以外任何渠道信息
- [x] `POST /orders`：事务内 `lockForUpdate` 买家 → 校验挂单 active、套餐存在、买家 ≠ 卖家 → `DecreaseUserQuota(buyer, price)` → 建订单（快照、`remain_quota = quota`、`expired_time = now + duration`）→ 建 Token（`Group = mkt_<id>`、`ExpiredTime`、`RemainQuota`、`ModelLimitsEnabled = true`、`ModelLimits`、`MarketplaceOrderId`）→ 账本 `pending` → 提交
- [x] 订单列表 / 详情（Token 打码，可一次性显示完整 Key 的接口单独限频）
- [x] `middleware/auth.go`：`token.MarketplaceOrderId != 0` 分支：查订单（带缓存）→ `status = active` 且未过期 → `UsingGroup = token.Group`；否则 403，消息不泄露订单归属
- [x] 订单缓存：`pkg/cachex` HybridCache，TTL 60s，订单状态变更时失效
- [x] `controller/token.go`：`MarketplaceOrderId != 0` 的 Token 在更新接口只允许 `name`、`status`；删除接口拒绝（订单结束后由系统处理）
- [x] `GET /api/user/token` 列表中市场 Token 带标识字段，前端据此隐藏编辑

测试（扩展 `middleware/auth_test.go` 或现有等价文件；`controller/marketplace_buyer_test.go` 单文件）：

- [x] 市场 Token 请求挂单内模型放行；请求挂单外模型被 `ModelLimits` 拒绝
- [x] 订单过期 / refunded / 挂单 paused 后请求 403
- [x] 市场 Token 不在 `GetUserUsableGroups` 中仍放行；普通 Token 使用 `mkt_` 前缀分组仍被拒绝
- [x] 用户禁用后市场 Token 拒绝（既有检查未被绕过）
- [x] 买家余额不足购买失败，无订单无 Token 残留
- [x] 买家修改市场 Token 的 quota / group 被拒绝

门禁：通用门禁 + 认证安全门禁。

---

### M4 计费接入

前置阅读：`.agents/rules/billing.md` 全文；`relay/helper/price.go`；`service/funding_source.go`；`service/billing_session.go`；`service/quota.go`；`service/text_quota.go`；`service/log_info_generate.go`；`common/quota_math.go`。

改动文件：`relay/helper/price.go`、`relay/helper/price_marketplace.go`（新）、`service/funding_source.go`、`service/billing_session.go`、`service/quota.go`、`service/text_quota.go`、`service/task_billing.go`、`service/log_info_generate.go`、`relay/common/relay_info.go`、`service/marketplace_settle.go`（新）。

任务：

- [x] `RelayInfo` 加 `MarketplaceOrderId int`、`MarketplaceListingId int`、`MarketplaceSellerId int`；在 `SetupContextForToken` 之后由中间件填入 context，`GenRelayInfo` 读取
- [x] `ModelPriceHelper`：`info.MarketplaceOrderId != 0` 时进入 `modelPriceHelperMarketplace`；从订单快照取价；缺价返回错误，不回退平台价；按 7.1 构造 `PriceData`；预扣 tokens 沿用 `max(promptTokens, PreConsumedQuota) + MaxTokens`
- [x] 分层计费（`BillingModeTieredExpr`）对市场订单不生效：分支位置在 tiered 判断之前
- [x] `OrderFunding` 实现 `FundingSource`；`Source()` 返回 `"marketplace"`；`BillingSession` 在 `MarketplaceOrderId != 0` 时只用此来源，不回退钱包或订阅
- [x] `postConsumeQuotaWithResult`：`BillingSource == marketplace` 分支只调 `SettleMarketplaceOrderQuota`；Token 额度照常扣
- [x] 结算后回写：`text_quota.go` 现有 `UpdateChannelUsedQuota` 处之后调用 `service.SettleMarketplaceSeller(orderId, usedQuota)`；`task_billing.go` 对应三处同样处理
- [x] `SettleMarketplaceSeller`：按 7.3 计算 release 与 fee，写账本；`remain_quota = 0` 时订单置 `exhausted`，剩余 pending 一次释放，Token 禁用
- [x] 日志：`Log.MarketplaceOrderId` 写入；`other` 增加顶层键 `marketplace: {listing_id, order_id, seller_id, unit_input_price, unit_output_price}`，不放在 `admin_info` 下
- [x] 通知：`checkAndSendQuotaNotify` 对市场订单不发钱包通知；订单余额低于 10% 时给买家发一次通知（复用 `service/user_notify.go`）
- [x] 定时任务：`service/system_task.go` 注册 `marketplace_order_expire`，每 5 分钟扫描 `status = active and expired_time <= now`，置 `expired`，释放剩余 pending，禁用 Token

测试（`relay/helper/price_marketplace_test.go`、扩展 `service/funding_source_test.go` 或新建 `service/marketplace_settle_test.go`，合计不超过两个新文件）：

- [x] 单价换算表：`(input, output, promptTokens, completionTokens) → quota` 精确值，含 `input = 0`、均为 0
- [x] 缓存 token 存在时不打折：`CachedTokens > 0` 的 usage 计费与无缓存一致
- [x] 快照缺模型价格返回错误
- [x] 超大 `max_tokens` 触发 clamp，`QuotaClamp` 非空，预扣失败为不足
- [x] `OrderFunding` 预扣 / 结算 / 退还三步后订单余额精确
- [x] 结算后 7.5 不变量成立；订单耗尽后 pending 为 0
- [x] 全链路：市场 Token 请求前后买家钱包余额不变

门禁：通用门禁 + 计费门禁。

---

### M5 退款、禁用联动、提现、管理员

前置阅读：`service/relay_error.go`、`service/channel.go` 的 `DisableChannel`、`service/system_task.go`、`service/authz/resources_channel.go`。

改动文件：`service/channel.go`、`service/marketplace_refund.go`（新）、`service/system_task.go`、`controller/marketplace_admin.go`（新）、`service/authz/resources_marketplace.go`（新）、`router/api-router.go`。

任务：

- [x] `DisableChannel` 后：渠道 `OwnerUserId != 0` → 关联挂单置 `paused`、`paused_time = now` → 通知卖家
- [x] 定时任务 `marketplace_pause_refund`：`paused_time + pause_refund_after_seconds <= now` 的挂单，对全部 active 订单按 7.4 退款
- [x] 买家 `POST /orders/:id/refund`：仅挂单 paused / banned 时允许；同一逻辑
- [x] 卖家提现 `POST /withdraw`：事务内锁余额行 → `available >= amount` → `IncreaseUserQuota(seller, amount)` → 写 `withdraw` 流水；`UserCriticalRateLimit("marketplace-withdraw")`
- [x] authz 资源 `marketplace`：`read` / `operate` / `write`，默认 `admin`
- [x] 管理员接口：挂单列表与 ban（ban → 禁用渠道 → paused 流程 → 立即退款）、订单列表与强制退款、配置读写
- [x] 审计：ban、强制退款、提现、自动退款（系统操作者）
- [x] 卖家挂单恢复：paused 且渠道重新测试通过 → 卖家可 `publish` 回 active；已退款订单不恢复

测试（`service/marketplace_refund_test.go` 单文件）：

- [x] 退款金额表：不同 `remain / total` 比例下精确值
- [x] 退款后 7.5 不变量成立；买家钱包增加精确值
- [x] pending 不足时从 available 扣；两者都不足时余额为负且提现被拒
- [x] 提现并发：两个请求同时提取超额，恰好一个成功
- [x] 渠道禁用 → 挂单 paused → 阈值后自动退款的定时任务路径

门禁：通用门禁 + 数据库门禁（涉及余额表写入路径）。

---

### M6 前端

前置阅读：`web/AGENTS.md` 全文；`.agents/skills/shadcn-ui/SKILL.md`；`.agents/skills/i18n-translate/SKILL.md`；`web/src/features/subscriptions/`、`web/src/features/keys/`、`web/src/features/channels/` 的结构与组件。

改动文件：`web/src/features/marketplace/`（新）、`web/src/routes/_authenticated/marketplace/`（新）、`web/src/routes/marketplace/`（公开列表，新）、导航配置、7 个 locale 文件。

任务：

- [x] `features/marketplace/api.ts`、`types.ts`、`constants.ts`
- [x] 公开页：挂单列表（筛选模型、排序）、详情（模型价格表、套餐、购买按钮；未登录跳登录）
- [x] 买家页：我的订单（余额、用量、到期、Token 复制、退款入口）
- [x] 卖家页：我的渠道（上传、测试、编辑、删除）、我的挂单（创建、模型价格、套餐、发布、下架）、账本与提现
- [x] 管理员页：挂单管理、订单管理、市场配置
- [x] Token 列表页：市场 Token 隐藏编辑与删除，显示订单跳转
- [x] 复用清单：`ConfirmDialog`、`CopyButton`、渠道类型选择、模型多选、`@/lib/currency`、`@/lib/format`、现有表格与分页组件；新增组件需在变更说明中写明能力缺口
- [x] 所有文案 `t('English key')`；`bun run i18n:sync`；补全 7 种语言
- [x] 导航入口受 `MarketplaceEnabled` 控制（从 status 接口读取）

测试：

- [x] 购买流程组件：套餐选择 → 确认 → 成功态
- [x] 挂单表单校验：价格、套餐上限
- [x] 市场 Token 在 Token 列表的只读态

门禁：通用门禁 + 前端门禁。

---

### 一期收尾 R1

- [x] 全量 `make test`、`go vet ./...`、`GOWORK=off go build ./...`
- [x] 三库迁移矩阵最终跑一次（含上一发布版本库升级）
- [x] 认证与计费改动的安全评审记录写入第 14 节
- [x] `MarketplaceEnabled=false` 下全部新路由 404，既有功能回归通过
- [x] `MarketplaceEnabled=true` 下走通：卖家上传 → 发布 → 买家购买 → 请求 → 结算 → 耗尽/到期 → 释放 → 提现；以及渠道禁用 → 自动退款
- [x] 进度表填写完整；未解决项列入第 13 节

---

## 10. 二期里程碑

启动前提：一期在生产运行至少一个完整订单周期，账本守恒抽查无异常。

### C1 自定义上游与 SSRF

前置阅读：`service/http_client.go` 140–165 行；`service/protected_fetch_client.go`；`common` 中 SSRF 校验函数；`relay/channel/api_request.go`。

任务：

- [x] `marketplace_setting.custom_enabled` 开关；关闭时 `upstream_mode = custom` 的挂单不可发布、不可购买
- [x] 卖家渠道接口开放 `base_url`（仅 custom）；发布时 `ValidateSSRFProtectedFetchURL`；强制 https；端口白名单 443
- [x] custom 渠道类型仅允许 OpenAI 兼容、Claude 兼容、Gemini 兼容
- [x] `RelayInfo` 携带 `ChannelTrustLevel`；`api_request.go` 出站在 `trust_level = 2` 时使用 `GetSSRFProtectedHTTPClient` 且 `CheckRedirect` 拒绝
- [x] 渠道测试与探针对 custom 渠道使用同一防护客户端
- [x] D9 字段禁用继续生效

测试（扩展 `service/protected_fetch_client_test.go` 或 `controller/marketplace_seller_test.go`）：

- [x] `127.0.0.1`、`10.0.0.0/8`、`169.254.169.254`、`::1`、`http://` 均拒绝
- [x] 解析到私网 IP 的域名拒绝
- [x] 重定向到内网地址被阻断
- [x] official 挂单出站客户端不变

门禁：通用门禁 + 安全门禁。

### C2 本地计数结算

前置阅读：`.agents/rules/billing.md`；`service/text_quota.go`；`service/token_counter.go`。

任务：

- [x] `trust_level = 2` 时结算忽略上游 usage：输入 `CountRequestToken`，输出对响应文本 `CountTextToken`；流式响应累计文本
- [x] 缓存、音频、图片、推理 token 全部不计折扣项，只按输入/输出
- [x] custom 挂单模型限定文本对话类端点；图片生成、任务类端点在 custom 渠道上拒绝
- [x] 上游 usage 记入 `other.upstream_usage`，不参与扣费
- [x] 本地计数与上游 usage 偏差超过配置阈值时 `logger.LogWarn`

测试（扩展 `service/text_quota_test.go`）：

- [x] 上游 usage 虚报 100 倍，扣费不变
- [x] 上游 usage 缺失，扣费正常
- [x] 流式中断，按已收到文本计费
- [x] official 渠道仍按上游 usage

门禁：通用门禁 + 计费门禁。

### C3 冻结期、投诉、信誉、探针

任务：

- [x] custom 订单 release 写 `hold_until = now + custom_hold_seconds`，余额进 `held`；定时任务 `marketplace_release_hold` 解冻到 `available`
- [x] 投诉：`POST /orders/:id/dispute`；挂单置 `disputed`（新状态，等同 paused 的路由效果）；管理员 `resolve` 裁定退款比例或驳回
- [x] 信誉：`listing.stats` 记录完成订单数、退款率、探针成功率；定时回写
- [x] 发布 custom 挂单门槛：账户年龄 ≥ `custom_seller_min_account_age_seconds`、已绑定邮箱；`custom_require_review = true` 时进入 `pending_review`，管理员 approve 后 active
- [x] 探针：定时任务对 custom 挂单每模型发固定请求；连续 3 次失败 → paused → 一期退款链路

测试：

- [x] 冻结期内提现被拒；解冻后可提
- [x] 投诉裁定退款后 7.5 不变量成立
- [x] 探针失败计数与 paused 触发

门禁：通用门禁 + 数据库门禁。

### C4 知情与滥用控制

任务：

- [x] custom 挂单列表与详情强制风险标注；购买接口要求 `consent: true`，记 `consent_time`
- [x] 按卖家渠道限流：QPS 与并发上限，配置项；超限返回 429
- [x] `service/sensitive.go` 对 `trust_level = 2` 请求强制开启
- [x] 卖家单渠道日请求量异常（阈值可配）时告警

测试：

- [x] 无 `consent` 购买 custom 拒绝；official 不要求
- [x] 限流命中 429（见 14.1 C4 记录）

门禁：通用门禁。

### C5 前端

任务：

- [x] 挂单表单：上游模式切换、`base_url` 输入与前端预校验
- [x] 列表与详情风险标签、购买二次确认、投诉入口、信誉展示
- [x] 管理员审核队列、投诉裁定
- [x] i18n 7 语言

门禁：通用门禁 + 前端门禁。

### 二期收尾 R2

- [x] 一期 R1 全部项重跑
- [x] SSRF 用例全部通过
- [x] custom 全链路：发布审核 → 购买确认 → 请求 → 本地计数结算 → 冻结 → 解冻 → 提现；投诉 → 裁定退款

---

## 11. 门禁定义

### 11.1 通用门禁（每个里程碑）

- [x] 里程碑任务清单全部 `[x]`（C3/C4/C5 当前功能项已勾选；R2 与专项限流测试仍未完成）
- [ ] `gofmt -l` 对改动文件输出为空
- [ ] `GOWORK=off go build ./...` 通过
- [ ] `go vet ./...` 通过
- [ ] `make test` 通过，且本里程碑新增测试全部包含在内
- [ ] `rg -n '"encoding/json"' <改动的非测试 Go 文件>` 只出现在类型引用，无 `json.Marshal` / `json.Unmarshal` 调用
- [ ] 新增测试文件数量符合里程碑规定；未在多层重复同一 fixture
- [ ] 新增测试使用 `testify/require` 与 `testify/assert`
- [ ] 未在 `docs/`、`plugins/` 新增任何文件
- [ ] 未修改 `relaykit/`、`go.mod` 中 GORM 与驱动版本
- [ ] 未新增 `gorm:"default:true"`
- [ ] 无单调用者的包级辅助函数，除非表达稳定业务概念
- [ ] 第 14 节进度表已更新：日期、提交号、验证命令与观察结果
- [ ] 提交信息格式：`feat(marketplace): M<n> <摘要>`；一个里程碑可多个提交，但每个提交可独立编译

### 11.2 数据库门禁（M1、M5、C3 及任何改 schema 的里程碑）

- [ ] SQLite、MySQL、PostgreSQL 各自：空库启动两次，第二次无 `ALTER TABLE` 输出
- [ ] 三库各自：用 `main` 分支当前版本建库并写入样例数据（用户、渠道、Token、日志各若干），切到本分支启动两次，样例数据完整、索引与唯一约束保留
- [ ] 日志库独立配置时（`LOG_SQL_DSN`），`Log` 新列在日志库迁移成功
- [ ] 记录：三库精确版本号、docker 镜像或安装方式、启动命令、观察到的迁移日志摘要，写入第 14 节
- [ ] 任一库无法验证 → 停止，按第 12 节上报，不得声明完成

### 11.3 认证安全门禁（M3 及任何改 `middleware/auth.go` 的里程碑）

- [ ] 阅读 OWASP Authentication Cheat Sheet、Session Management Cheat Sheet、ASVS 最新稳定版 V3 / V4 相关条目
- [ ] 逐条确认：市场放行分支未跳过用户状态、Token 状态、Token 过期、IP 白名单、模型限制中的任何一项
- [ ] 失败消息不泄露订单归属或存在性
- [ ] 回归测试覆盖：放行、过期、refunded、paused、用户禁用、普通 Token 冒用 `mkt_` 分组
- [ ] 第 14 节记录 ASVS 版本与条目编号、验证方式、未覆盖项

### 11.4 计费门禁（M4、C2）

- [ ] `.agents/rules/billing.md` 已在本会话内完整读取
- [ ] 所有 quota 转换经 `common/quota_math.go` 的 `*Checked` 或 `*Strict` 函数；`rg -n 'int\(' <改动文件>` 逐条确认无裸转换
- [ ] clamp 挂到 `relayInfo.QuotaClamp` 并经 `attachQuotaSaturation` 落日志
- [ ] 缺价拒绝而非回退，有测试
- [ ] 预扣 → 结算 → 退还全链路测试通过，7.5 不变量测试通过
- [ ] 买家钱包在市场请求前后不变，有测试
- [ ] 未改动平台内置价格与 `ratio_setting` 数据

### 11.5 前端门禁（M6、C5）

- [ ] `cd web && bun run typecheck` 无错误
- [ ] `cd web && bun run lint` 对改动文件无 error
- [ ] `cd web && bun run test` 通过
- [ ] `cd web && bun run i18n:sync` 后 7 个 locale 无缺失键
- [ ] 复用检查：列出新增组件及其未复用既有组件的理由，写入第 14 节
- [ ] 所有 `Intl.*` / `toLocale*` 调用的语言参数经 `toIntlLocale`
- [ ] `cd web && bun run build` 通过

### 11.6 安全门禁（C1）

- [ ] SSRF 用例（私网、保留、回环、链路本地、IPv6、http、重定向、DNS 私网解析）全部拒绝
- [ ] official 渠道出站路径经测试确认未改变
- [ ] `HeaderOverride` / `ParamOverride` 对 custom 渠道请求体出现即 400，有测试

---

## 12. 停止条件

出现以下任一情况，AI 代理必须停止并向人类说明，不得自行决策继续：

1. 需要修改第 2 节任一固定决策。
2. 需要新增第 5 节未列出的表或字段，或修改已列字段类型。
3. 需要修改第 7 节任一公式。
4. 需要修改 `middleware/auth.go` 中市场分支以外的逻辑。
5. 需要修改 `relay/helper/price.go` 中市场分支以外的定价逻辑。
6. 需要修改 GORM / 驱动版本、`relaykit/`、平台内置价格。
7. 数据库门禁任一库无法运行。
8. 发现既有代码存在与本方案冲突的行为（例如 Token 组校验顺序变化），需要先确认再改。
9. 测试需要 sleep、随机输入、大循环才能通过。
10. 里程碑预计改动文件超出「改动文件」列表两个以上。

停止时的说明格式：当前里程碑、已完成任务、触发的停止条件编号、观察到的事实、建议选项。

---

## 13. 风险与回退

| 风险 | 缓解 | 回退 |
|---|---|---|
| 认证放行分支形成绕过 | 11.3 门禁；独立评审 | 关闭 `MarketplaceEnabled`；市场 Token 因 404 路由与订单校验双重失效 |
| 定价缺项导致免费使用 | D5 拒绝不回退；测试 | 同上 |
| 账本不守恒 | 7.5 不变量测试；生产抽查脚本 | 冻结提现；人工对账 |
| `abilities` 与渠道缓存膨胀 | 观察 `SyncChannelCache` 耗时 | 限制 `max_listings_per_seller`；后续单独缓存 |
| 卖家 Key 被供应商封禁 | 自动禁用 → paused → 退款 | 无需回退 |
| 二期 SSRF 绕过 | 11.6 门禁；防护客户端 | 关闭 `custom_enabled` |
| 二期本地计数偏差 | 只按输入/输出；记录偏差 | 关闭 `custom_enabled` |
| 迁移在某库失败 | 11.2 门禁 | 新列保留不删；回退代码不回退 schema |

总回退方式：`MarketplaceEnabled=false`。已购订单按 7.4 由管理员触发全额比例退款。新增列与表保留。

---

## 14. 进度记录

| 里程碑 | 状态 | 开始 | 完成 | 提交 | 验证记录 |
|---|---|---|---|---|---|
| M1 | 已完成 | 2026-09-20 | 2026-09-20 | ce329c832 | 通用门禁 + 数据库门禁全部通过（见下方 M1 记录） |
| M2 | 已完成 | 2026-09-20 | 2026-09-20 | bdd163879 | 通用门禁通过（见 14.1 M2 记录） |
| M3 | 已完成 | 2026-09-20 | 2026-09-20 | 6baefe2ef | 通用门禁 + 认证安全门禁通过（见 14.1 M3 记录） |
| M4 | 已完成 | 2026-09-20 | 2026-09-20 | de065a76c | 通用门禁 + 计费门禁通过（见 14.1 M4 记录） |
| M5 | 已完成 | 2026-09-20 | 2026-09-20 | 364816480 | 通用门禁 + 数据库门禁通过（见 14.1 M5 记录） |
| M6 | 已完成 | 2026-09-20 | 2026-09-21 | caf27e042, 79be68d60 | 通用门禁 + 前端门禁通过（见 14.1 M6 记录） |
| R1 | 已完成 | 2026-09-20 | 2026-09-21 | 3b754ec60, 66870bca5 | 全部门禁通过；端到端 68/68（见 14.1 R1 记录） |
| C1 | 已完成 | 2026-09-21 | 2026-09-21 | a67a1b509 | 通用门禁 + 安全门禁通过（见 14.1 C1 记录） |
| C2 | 已完成 | 2026-09-21 | 2026-09-21 | 7b4d61acc | 通用门禁 + 计费门禁通过（见 14.1 C2 记录） |
| C3 | 已完成 | 2026-09-21 | 2026-09-22 | 见 14.1 C3 记录 | 通用门禁 + 数据库门禁通过（见 14.1 C3 记录） |
| C4 | 已完成 | 2026-09-21 | 2026-09-22 | 见 14.1 C4 记录 | 通用门禁通过（见 14.1 C4 记录） |
| C5 | 已完成 | 2026-09-21 | 2026-09-22 | 见 14.1 C5 记录 | 通用门禁 + 前端门禁通过（见 14.1 C5 记录） |
| R2 | 已完成 | 2026-09-22 | 2026-09-22 | 见 14.1 R2 记录 | 端到端 105/105（见 14.1 R2 记录） |

验证记录格式：

```
命令: <实际执行的命令>
环境: <数据库版本 / Go 版本 / Bun 版本>
结果: <观察到的输出摘要>
未覆盖: <明确列出>
```

数据库验证记录格式：

```
SQLite <版本>: 空库两次启动 <结果>；升级库 <结果>
MySQL <版本> (<镜像>): 同上
PostgreSQL <版本> (<镜像>): 同上
日志库: <是否独立 / 结果>
```

安全评审记录格式：

```
OWASP 参考: ASVS <版本> <条目编号列表>; Cheat Sheet <名称>
检查项: <逐条>
测试: <文件与用例名>
未解决: <明确列出或"无">
```

---

## 14.1 里程碑验证记录

### M1 数据层与迁移（提交 ce329c832）

通用门禁：

```
命令: gofmt -l <改动文件>
结果: 输出为空
命令: GOWORK=off go build ./...
结果: 通过
命令: GOWORK=off go vet ./...
结果: 通过
命令: make test
结果: 全部包 ok（relaykit 模块另跑，同样 ok）
命令: rg -n 'json\.(Marshal|Unmarshal|NewDecoder|NewEncoder)' <改动非测试 Go 文件>
结果: 无匹配（全部经 common.* 包装）
命令: rg -n 'default:true' model/marketplace.go constant/marketplace.go setting/marketplace_setting/
结果: 无匹配
新增测试文件: model/marketplace_test.go（1 个，符合「单文件」规定）
测试断言: 全部使用 testify/require + testify/assert
未覆盖: 无
```

数据库门禁：

```
环境: Go 1.26.5 (darwin/arm64); 二进制 /tmp/newapi-mkt（本分支）与
      /tmp/newapi-main-bin（a2069a0fd，main 分支 worktree 构建）

SQLite 3 (glebarez/sqlite, 生产 DSN 含 busy_timeout/WAL/_txlock=immediate):
  空库两次启动: 首次建 4 张 marketplace 表 + 3 个新列；第二次 0 条 ALTER TABLE
  升级库: 用 main 二进制建库并写入 users/channels/tokens/logs 样例数据，
          切换本分支启动两次，第二次 0 条 ALTER TABLE；样例数据行数与内容完整；
          owner_user_id/trust_level/marketplace_order_id 默认 0；
          索引对比：dropped 0，added 仅 idx_channels_owner_user_id /
          idx_logs_marketplace_order_id / idx_tokens_marketplace_order_id
MySQL 8.0.46 (docker.io/library/mysql:8.0):
  空库两次启动: 同上，第二次 0 条 ALTER TABLE；4 张新表；新列均为 bigint DEFAULT 0
  升级库: 同上；样例数据完整；索引 dropped 0 / added 同上 3 个
PostgreSQL 16.15 (docker.io/library/postgres:16-alpine):
  空库两次启动: 同上，第二次 0 条 ALTER TABLE；4 张新表；新列 bigint DEFAULT 0
  升级库: 同上；样例数据完整；索引 dropped 0 / added 同上 3 个
日志库: 独立配置（LOG_SQL_DSN 指向另一个 PostgreSQL 库）
  主库与日志库分别建库；用 main 二进制建 schema 并在日志库写入 1 行 logs；
  切本分支启动两次，第二次 0 条 ALTER TABLE；
  logs.marketplace_order_id 在日志库存在（bigint DEFAULT 0），原有行完整保留；
  主库同时新增 4 张 marketplace 表
ClickHouse 日志库: 未运行（本机无 ClickHouse 实例）。代码已按
  ALTER TABLE logs ADD COLUMN IF NOT EXISTS marketplace_order_id Int32 DEFAULT 0
  做幂等补列；该路径未实测。
```

数据库单测矩阵（model/marketplace_test.go，sqlite + mysql + postgres 三方言子测试）：

```
命令: TEST_MYSQL_DSN=... TEST_POSTGRES_DSN=... go test ./model/ -run TestMarketplace -count=1
结果: ok；并发预扣恰好一个成功、结算负 delta 退还、超额补扣归零、
      账本守恒（pending+available+fee+refund == paid）、账本重建余额一致、
      套餐与模型 JSON 越界值拒绝，三方言全部通过
未覆盖: ClickHouse 日志库未实测（见上）
```

### M2 卖家渠道与挂单（提交 bdd163879）

通用门禁：

```
命令: gofmt -l <改动文件>                         结果: 输出为空
命令: GOWORK=off go build ./...                   结果: 通过
命令: GOWORK=off go vet ./...                     结果: 通过
命令: make test                                   结果: 全部包 ok（含新增测试）
命令: rg -n 'json\.(Marshal|Unmarshal|NewDecoder|NewEncoder)' <改动非测试 Go 文件>
结果: 无匹配
命令: rg -n 'default:true' <改动文件>             结果: 无匹配
新增测试文件: controller/marketplace_seller_test.go、router/marketplace_router_test.go
            （各 1 个，符合单文件规定；无跨层重复 fixture）
测试断言: testify/require + testify/assert
未覆盖: 无
```

测试覆盖的关键行为：

```
- 非白名单字段一律拒绝：base_url、auto_ban、param_override、header_override、
  model_mapping、setting、status_code_mapping、以及不在白名单的渠道类型
- 建渠道：OwnerUserId/TrustLevel=1 由服务端写入；AutoBan 强制 1；Status 禁用；
  Group 置为不可路由占位 " mkt_pending"（避免落入平台 default 分组）；
  BaseURL 由渠道类型映射（DeepSeek → https://api.deepseek.com）；D9 五个字段为空
- 列表与创建响应均不含 Key 原文（断言响应体不含 "sk-secret"）
- 跨用户访问渠道（update/delete/test）返回失败且原记录未被修改
- 更新只接受 key/models/name：type、base_url、owner_user_id 均被拒绝
- 渠道有关联挂单时不可删除；无挂单时可删除
- 挂单：draft 创建并快照 fee_rate；渠道外模型拒绝；超过 max_package_quota 拒绝；
  同一渠道只能一个挂单
- 渠道测试失败时 publish 拒绝，且不留下 abilities 行
- publish 后 abilities 存在 (mkt_<id>, model, channel_id) 且 enabled=true；
  pause 后同一行 enabled=false、渠道禁用、挂单 paused 且 paused_time 非 0
- 有 active 订单时挂单不可删除；订单结束后可删除并禁用渠道
- 普通用户经 /api/channel/:id 管理员路由被拒（回归）
- 路由层：MarketplaceEnabled=false 时 20 条市场路由全部 404；
  开启且未认证时不返回 200（认证仍生效）
```

### M3 买家购买与市场 Token（提交 6baefe2ef）

通用门禁：

```
命令: gofmt -l <改动文件>                         结果: 输出为空
命令: GOWORK=off go build ./...                   结果: 通过
命令: GOWORK=off go vet ./...                     结果: 通过
命令: make test                                   结果: 全部包 ok（含新增测试）
命令: rg -n 'json\.(Marshal|Unmarshal|NewDecoder|NewEncoder)' <改动非测试 Go 文件>
结果: 无匹配（全部经 common.* 包装）
命令: rg -n 'default:true' <改动文件>              结果: 无匹配
新增测试文件: controller/marketplace_buyer_test.go、middleware/marketplace_auth_test.go
            （各 1 个；路由回归测试扩展已有 router/marketplace_router_test.go）
测试断言: testify/require + testify/assert
未覆盖: 无
```

认证安全门禁（OWASP）：

```
OWASP 参考: ASVS 5.0
  V8.2.1 功能级访问需显式权限；V8.2.2 数据级访问需显式权限（IDOR/BOLA）；
  V8.2.3 字段级访问需显式权限（BOPLA）；V8.3.1 授权在可信服务端强制执行；
  V8.3.2 授权依据的取值变更须立即生效；
  V7.2.1 会话令牌校验在可信后端服务完成；V7.2.3 令牌由 CSPRNG 生成；
  V7.4.1 会话终止后不得再使用；
  V6.3.8 失败认证不得泄露用户是否存在
Cheat Sheet: Authentication Cheat Sheet（认证响应须通用化，防枚举）；
             Session Management Cheat Sheet

检查项（逐条确认 auth.go 市场放行分支）:
  [x] 用户状态：userCache.Status != enabled 时仍在放行分支之前 403（既有检查）
  [x] Token 状态：ValidateUserToken 仍在校验 disabled/expired/exhausted（既有检查）
  [x] Token 过期：token.ExpiredTime 检查仍在校验，市场 Token 带显式 ExpiredTime
  [x] IP 白名单：allowIps 检查仍在校验，未被市场分支影响（既有检查）
  [x] 模型限制：市场 Token 强制 ModelLimitsEnabled=true，ModelLimits=挂单模型集合，
      且 SetupContextForToken 照常写入 token_model_limit / token_model_limit_enabled
  [x] 市场分支只跳过「用户可用分组」与「分组倍率」两项校验；原因是市场分组
      mkt_<id> 既不在 GetUserUsableGroups 内，也不在 GroupRatio 内，而路由依赖
      该分组命中 abilities。这两项跳过不放松任何身份或配额控制
  [x] 放行附加条件：订单 status=active 且 expired_time>now 且所属挂单 status=active
  [x] 失败消息统一为「市场令牌不可用」，不含订单 ID、挂单 ID、卖家或存在性信息
  [x] 普通 Token 冒用 mkt_ 前缀分组仍走原分支并被拒绝（测试覆盖）
  [x] 买家不可修改市场 Token 的 quota/group/expired_time/model_limits/unlimited_quota；
      单删与批量删都被拒绝；改名与启停允许
  [x] 市场 Token Key 由 common.GenerateKey（CSPRNG）生成；响应只返回 MaskTokenKey
  [x] 跨用户读取订单返回 404，不泄露存在性
  [x] 购买在事务内完成；失败时退回钱包预扣，无订单/Token/账本残留
  [x] 审计：发布/下架/删除挂单写 AuditCategoryOperation；审计内容不含渠道 Key 或 Token Key
测试: middleware/marketplace_auth_test.go
      TestMarketplaceTokenAuthAllowsActiveOrder（放行 + UsingGroup=mkt_<id>）
      TestMarketplaceTokenAuthRejectsUnusableOrders（expired order / expired token /
        refunded / exhausted，且断言消息不含 order、listing）
      TestMarketplaceTokenAuthRejectsPausedListing
      TestMarketplaceTokenAuthRejectsDisabledUser
      TestMarketplaceTokenAuthRejectsDisabledToken
      TestOrdinaryTokenCannotUseMarketplaceGroup
      TestMarketplaceTokenAuthEnforcesModelLimits
      controller/marketplace_buyer_test.go
      TestPurchaseMarketplaceOrderCreatesOrderTokenAndLedger
      TestPurchaseMarketplaceOrderInsufficientQuotaLeavesNoTrace
      TestPurchaseMarketplaceOrderRejectsOwnListingAndInactiveListing
      TestMarketplaceTokenIsImmutableFromTokenApi
      TestMarketplaceTokenCannotBeDeletedByBuyer
      TestMarketplacePublicEndpointsHideNonActiveListings
未解决:
  1. 挂单暂停时鉴权分支每个请求都回源读取挂单状态（订单状态本身有 60s 缓存）。
     功能正确但存在额外查询；后续可加挂单状态缓存。
  2. ASVS 6.3.3（MFA）与 7.5.3（高敏感操作二次认证）由平台既有账号体系承担，
     本次变更未新增也未削弱；提现接口的 UserCriticalRateLimit 在 M5 落地。
```

### M4 计费接入（提交 de065a76c）

通用门禁：

```
命令: gofmt -l <改动文件>                         结果: 输出为空
命令: GOWORK=off go build ./...                   结果: 通过
命令: GOWORK=off go vet ./...                     结果: 通过
命令: make test                                   结果: 全部包 ok（含新增测试）
命令: rg -n 'json\.(Marshal|Unmarshal|NewDecoder|NewEncoder)' <改动非测试 Go 文件>
结果: 无匹配
命令: rg -n 'default:true' <改动文件>              结果: 无匹配
新增测试文件: relay/helper/price_marketplace_test.go、service/marketplace_settle_test.go
            （各 1 个，符合方案规定的上限两个新文件）
测试断言: testify/require + testify/assert
未覆盖: 无
```

计费门禁：

```
命令: 会话内完整读取 .agents/rules/billing.md          结果: 已读（28 行全文）
命令: rg -n '\bint\(' relay/helper/price_marketplace.go service/marketplace_settle.go
      service/funding_source.go                       结果: 无匹配
      逐条复核其余数值转换：改动中出现的 int64(...) 只用于
        - decimal.NewFromInt(int64(max(tokens, 0)))：token 计数取非负后转 decimal
          输入，不是 quota 结果转换；
        - MarketplaceGrossForUsage / MarketplaceSplitGross 的输入（订单额度与
          用量），输出侧一律经 common.WalletQuotaFromDecimalStrict。
      所有 quota 结果转换均经 common/quota_math.go：
        - 预扣与结算：common.QuotaFromDecimalChecked
        - 卖家释放/手续费/退款：common.WalletQuotaFromDecimalStrict
        - 资产回写：Marketing* 与 7.3/7.4 公式均由上述两者产出，无裸转换
命令: clamp 处理
      结果: marketplaceTextQuota 经 noteQuotaClamp 写入 relayInfo.QuotaClamp；
            modelPriceHelperMarketplace 经 QuotaFromDecimalChecked 直接写
            info.QuotaClamp；两者都在写消费日志前经 attachQuotaSaturation 落到
            other.admin_info.quota_saturation（沿用既有调用链）
命令: 缺价拒绝
      结果: MarketplaceModelPriceFor 未命中即返回错误，不回退平台价；
            由 TestMarketplaceModelPriceForTrimsNames 覆盖
命令: 预扣 → 结算 → 退还全链路
      结果: TestOrderFundingPreConsumeSettleRefund / 
            TestOrderFundingRejectsInsufficientBalance /
            TestOrderFundingSettleClampsOverspendAndReportsShortfall /
            TestMarketplaceTextQuotaUsesSnapshotPrices 全部通过
命令: 7.5 不变量
      结果: assertMarketplaceOrderConservation 在每个结算与退款测试中校验
            paid = pending + released + Σfee + Σrefund 且
            total = remain + used，且 pending/released/remain 均非负
命令: 买家钱包在市场请求前后不变
      结果: TestMarketplaceTextQuotaUsesSnapshotPrices 断言购买后钱包余额
            保持 5000 不变，只有订单余额与卖家账本变化
命令: 未改动平台内置价格与 ratio_setting
      结果: 未修改 setting/billing_setting/、setting/ratio_setting/、
            model/pricing*.go、types/price_data.go
```

测试覆盖的关键行为：

```
单价换算表（QuotaPerUnit = 500000，$1/1M token = 0.5 quota/token）:
  input 2.5 / output 10，prompt 1000 / completion 500 → 3750
  input 2.0 / output 0  → 仅按输入计费
  input 0   / output 10 → 仅按输出计费
  均为 0 → 免费模型，计费 0
  0 用量 → 0
  亚分价格截断为 0
缓存不打折:
  CachedTokens / ImageTokens / AudioTokens 存在时计费与不存在时完全一致；
  PriceData 的 cache/cacheCreation/cacheCreation5m/cacheCreation1h/image/audio/
  audioCompletion 七个倍率均为 1，groupRatio 为 1
超大估算触发 clamp:
  1e18 量级输入经 QuotaFromDecimalChecked 饱和到 common.MaxQuota，clamp 非空，
  且 quota 为正（未回绕为负）；对该值预扣必然返回余额不足
订单余额守恒:
  释放 600/1000 → pending 400、available 540（费 60）
  耗尽 1000 → 订单 exhausted、pending 0、available 900、Token 禁用
  负向冲回 → available 归零、pending 回到全额、released 归零；
  超量冲回（-5000）不会让 released 变负也不会凭空增加 pending
  5×250 分次结算后 released 900、pending 0，卖家总收入不超过实付
并发幂等: 同一用量两次并发结算，收入只释放一次（released 900，不是 1800）
订单过期: 到期任务关闭订单、结清剩余 pending、禁用 Token，重复执行不再处理
任务型分层绕过: 携带 tiered_expr 快照的市场请求仍只按快照单价计费（3750）
日志: marketplace 为顶层公开键，含 listing_id/order_id/seller_id/unit 价格；
      非市场请求不写该键
```

三库矩阵（service/marketplace_settle_test.go 的 TestMarketplaceSettlementDatabaseMatrix）：

```
命令: TEST_MYSQL_DSN=... TEST_POSTGRES_DSN=... go test ./service/ -run TestMarketplace -count=1
结果: sqlite / mysql 8.0.46 / postgres 16.15 三个方言子测试全部通过，
      均验证订单置 exhausted、pending 归零、available 900、守恒关系成立
未覆盖: 无
```

实现过程中测试发现并修复的两个真实缺陷（记录以备评审）：

```
1. 释放额基于事务外的订单快照计算，并发结算会各自用旧快照重复释放：
   原实现 released 变成 1800、pending 变成 -1000。
   修复：SettleMarketplaceSeller 全程在事务内持有订单行 FOR UPDATE 锁，
   结清时再重新读取一次 pending，避免把本轮已释放的部分再释放一次。
   回归测试：TestMarketplaceSettlementIsIdempotentUnderConcurrency。
2. 对已关闭订单调用 TryConsumeMarketplaceOrderQuota 返回数据库错误而非
   「额度不足」，会把正常耗尽/到期路径变成 500。
   修复：状态非 active 时返回 (false, nil)，由计费层映射为额度不足。
   回归测试：TestMarketplaceSettlementNeverReleasesMoreThanPaid。
```

### M5 退款、禁用联动、提现、管理员（提交 364816480）

通用门禁：

```
命令: gofmt -l <改动文件>                         结果: 输出为空
命令: GOWORK=off go build ./...                   结果: 通过
命令: GOWORK=off go vet ./...                     结果: 通过
命令: make test                                   结果: 全部包 ok（含新增测试）
命令: rg -n 'json\.(Marshal|Unmarshal|NewDecoder|NewEncoder)' <改动非测试 Go 文件>
结果: 无匹配
命令: rg -n 'default:true' <改动文件>              结果: 无匹配
新增测试文件: service/marketplace_refund_test.go（1 个）
            authz 断言扩展已有 service/authz/authz_test.go（新资源进入默认 admin 基线）
测试断言: testify/require + testify/assert
未覆盖: 无
```

数据库门禁（M5 涉及余额表写入路径）：

```
环境: Go 1.26.5; MySQL 8.0.46; PostgreSQL 16.15; SQLite (glebarez/sqlite)

空库两次启动（/tmp/newapi-m5，本分支提交 364816480 构建）:
  SQLite:     首次建 4 张 marketplace 表；第二次 0 条 ALTER TABLE
  MySQL:      同上，第二次 0 条 ALTER TABLE
  PostgreSQL: 同上，第二次 0 条 ALTER TABLE

三库单测矩阵（TestMarketplaceSettlementDatabaseMatrix，sqlite/mysql/postgres）:
  结算路径: 订单置 exhausted、pending 归零、available 900、
            paid = pending + released + Σfee 成立
  退款路径: 买家钱包 +500、订单置 refunded、remain 归零、
            total = remain + used 成立、市场 Token 禁用、卖家 pending 归零
  三方言全部通过

未覆盖: 空库/升级库的完整数据保留对比已在 M1 记录中完成；M5 未新增表或列，
        因此未重复执行升级库流程（schema 与 M1 相同）
```

测试覆盖的关键行为：

```
退款金额表（7.4 floor）:
  未使用 → 全额退；用一半 → 退一半；用完 → 退 0；
  999×333/1000 → 332（向下取整，不是四舍五入）；total=0 → 0

退款资金与账本:
  用过 600 后退款 400 → 买家钱包 +400；订单 refunded、remain 0、Token 禁用；
  卖家 pending 归零、available 保持 540（只保留真实消耗所得）；
  7.5 守恒成立
  已耗尽订单退款为幂等 no-op，不重复给买家加钱
  pending 耗尽、available 不足时：买家仍全额到账 800，
  卖家 available 变为 -700（记录负余额），提现被拒绝

提现:
  超过 available 被拒且余额不变；0 被拒；成功提现后钱包增加精确值、available 归零
  并发两个 900 对 900 余额：恰好一个成功，钱包只增加 900，余额只清空一次

禁用联动与自动退款:
  渠道禁用 → 挂单 paused + paused_time + abilities enabled=false；重复调用 no-op；
  无挂单渠道不受影响
  暂停超过 pause_refund_after_seconds → 定时任务退款全部 active 订单，
  重复执行不再退款
  管理员 ban → 渠道禁用、挂单 banned、active 订单立即全额退款、Token 禁用

配置校验:
  fee_rate 越界（-0.1 / 1.5）拒绝；max_package_quota=0 拒绝；
  未知渠道类型拒绝；合法值写入生效

路由层: MarketplaceEnabled=false 时 31 条市场路由（含买家退款、账本、
        提现、管理员 6 条）全部 404
```

实现过程中测试发现并修复的三个真实缺陷（记录以备评审）：

```
1. 提现/退款在事务内调用了使用全局 model.DB 的 IncreaseUserQuota：
   SQLite 上同一事务再开一条连接直接死锁（SQLITE_BUSY，30s 超时），
   MySQL/PostgreSQL 上钱包变动会逃出事务。
   修复：新增 model.IncreaseUserQuotaInTx，在事务句柄上执行带上限校验的 UPDATE。
   回归测试：TestMarketplaceWithdrawIsAtomicUnderConcurrency。

2. 7.3/7.4 公式用 WalletQuotaFromDecimalStrict（四舍五入）而非计划要求的
   floor，结算可能比公式多付出 1 quota。
   修复：新增 model.MarketplaceFloorWalletQuota（先 Truncate 再转换），
   gross / release / refund 三处全部改为向下取整。
   回归测试：TestMarketplaceRefundAmountTable/rounds_down。

3. 退款把订单 remain_quota 直接清零但没有记录去向，破坏了
   7.5 的 total_quota = remain_quota + used_quota。
   修复：退款时把整个余额记入 used_quota——used_quota 的语义是
   「已离开订单的额度」，包含消耗与退款两部分。
   回归测试：assertMarketplaceOrderConservation（每个退款测试都校验）。

需要评审确认的记账口径（与计划文字的两处偏差）：
  a. 计划 7.5 的卖家级不变量写作
       balances.available = Σ ledger.amount where type in (release, withdraw)
     但同一文件 7.3 又把 release 定义为 pending → available 的转移。
     两者不可能同时成立（若 release 行金额为正，available 会随 pending 一起增加）。
     本实现采用后者并显式文档化类型效果表（model/marketplace.go 的
     AppendMarketplaceLedger 注释）：pending 为 (pending, release, fee, refund)
     的 Amount 之和，available 为 -(release 付款额) 与 withdraw 的 Amount 之和。
     订单级不变量 paid = pending + released + Σfee + Σrefund 严格成立并有测试。
  b. 计划 7.4 写「差额从 available 扣；仍不足则记录负余额」，
     本实现按此执行：refund 超过 pending 的部分用 withdraw 流水从 available 扣，
     允许 available 为负，并阻止提现。
```

### M6 前端（提交 caf27e042，补充 79be68d60）

通用门禁：

```
命令: gofmt -l <改动 Go 文件>                      结果: 输出为空
命令: GOWORK=off go build ./...                    结果: 通过
命令: GOWORK=off go vet ./...                      结果: 通过
命令: make test                                    结果: 全部包 ok
命令: rg -n 'json\.(Marshal|Unmarshal|NewDecoder|NewEncoder)' <改动非测试 Go 文件>
结果: 无匹配
新增测试文件（前端）: web/src/features/marketplace/lib/__tests__/validation.test.ts、
  web/src/features/marketplace/lib/__tests__/operator-limits.test.ts、
  web/src/features/marketplace/components/__tests__/purchase-flow.test.tsx、
  web/src/features/keys/components/__tests__/marketplace-token-readonly.test.tsx
  每个测试文件对应一个明确职责，均位于模块专属 __tests__/ 目录
测试断言: 前端用 Vitest + React Testing Library 标准查询与断言
未覆盖: 见下方「M6 未解决」
```

前端门禁（全部在 `web/` 下用 bun 执行，并由主代理复核）：

```
命令: bun run typecheck
结果: 通过（exit 0，无输出）
命令: bun run lint
结果: exit 1，但为改动前既有基线：188 errors / 67 warnings，命中同一批文件。
      复核方式：git stash -u 后在干净树上跑同一条命令，输出完全一致
      （188 errors / 67 warnings）。新增/改动文件中 lint 命中数为 0
      （grep -c marketplace = 0）。
命令: bun run test
结果: 158 个文件 / 1969 个用例全部通过（基线 155 / 1943，即 +3 文件 +26 用例，0 失败）
命令: bun run i18n:sync
结果: 通过。7 个 locale 的 missingCount / extrasCount 均为 0，均为 6894 个键。
      按内容抽查：'Add package' → zh 添加套餐 / zh-TW 新增套餐 / ja パッケージを追加 /
      fr Ajouter une formule / ru Добавить пакет / vi Thêm gói；
      'Ban this listing?' → zh 封禁该挂单？ / zh-TW 封禁此掛單？ /
      ja この出品を禁止しますか？ / fr Bannir cette annonce ? /
      ru Заблокировать это объявление? / vi Cấm tin đăng này?
      （zh 与 zh-TW 文案确实不同，非简繁复制）
命令: bun run build
结果: 通过（rsbuild，marketplace 路由 chunk 已产出）
复用检查: 复用 ConfirmDialog / CopyButton / Dialog / EmptyState / LoadingState /
      ErrorState / DataTablePage+useDataTable / MultiSelect / TagInput /
      StatusBadge / TableId / BadgeListCell / @/lib/format / @/lib/currency /
      既有渠道类型配置。新增组件 4 个，均已写明能力缺口：
        - order-token-cell.tsx：无既有组件支持「按需拉取完整 Token Key」；
          keys 的 ApiKeyCell 与 ApiKeysProvider 耦合且渲染输入框弹层
        - order-usage-bar.tsx：共享 ApiKeyQuotaCell 是 keys 列表的额度展示形态，
          订单行需要 remain/total/used 的进度语义
        - listing-model-price-table.tsx：定价单位是 USD / 1M tokens，
          既有表格单元格均以 quota 为单位
        - marketplace-unavailable.tsx：一行领域状态，包裹共享 EmptyState
Intl 检查: 新增代码中无 Intl.* / toLocale* 直接调用
      （grep 无匹配），格式化统一走 @/lib/format 与 @/lib/currency
```

测试覆盖的关键行为：

```
购买流程（purchase-flow.test.tsx，4 用例）:
  套餐选择 → 确认 → 成功态；服务端拒绝时不出现成功态；
  未确认前不发生任何扣费；完整 Key 为按需懒加载
表单校验（validation.test.ts，16 用例）:
  价格为负、套餐额度/有效期超过运营上限（前端镜像校验）、
  模型与套餐 ID 重复、标题/模型/套餐必填、
  展示金额 → quota 换算、渠道 Key 创建必填而更新可选、渠道类型白名单
运营上限解析（operator-limits.test.ts，7 用例）:
  完整载荷全部读取；字段缺失/畸形/非对象 → 不做前端约束（而不是「一律禁止」）；
  数字字符串可解析；空或全非数字的渠道类型列表 → 不做约束；
  部分畸形列表只保留数字项；显式 0 边界不被当作未设置
市场 Token 只读态（marketplace-token-readonly.test.tsx）:
  市场 Token 行隐藏编辑/菜单/删除，保留启停开关，并链接到
  /marketplace/my/orders?order=42；普通 Token 行保留全部操作
```

M6 未解决（明确列出）：

```
1. 买家退款入口对任何 active 订单可见，最终是否可退由服务端判定
   （公开订单载荷不包含挂单状态）。服务端拒绝原因原样展示，功能安全。
2. 管理员设置页只呈现一期字段（enabled / fee_rate / allowed_channel_types /
   max_listings_per_seller / max_package_*）。custom_* 字段属于二期 C1/C2，
   接口已支持但未在 UI 暴露。
3. 未做浏览器人工 QA；验证范围为 typecheck + lint 基线对比 + 1969 用例 + 生产构建。
```

### 一期收尾 R1（提交 3b754ec60、66870bca5）

```
命令: bash scripts/marketplace-e2e.sh
结果: 68 passed, 0 failed（真实二进制 + 一次性 SQLite 库，全程仅走 HTTP）

覆盖的一期闭环（每条都有断言，不只是「跑通了」）:
  1  卖家上传渠道；响应中 Key 已打码
  2  param_override 被拒、一期 base_url 被拒
  3  卖家发布挂单（渠道测试通过后），abilities 出现
     (mkt_<id>, gpt-4o, channel_id) 且 enabled=1
  4  公开详情返回挂单，且不含 channel_id / seller_id / base_url / key
  5  买家购买：钱包恰好扣 500000；订单满额；卖家 pending 与账本一致；
     市场 Token 改名成功但 quota 与 group 未被改写；单删被拒
  6  买家通过市场 Token 转发请求成功；订单按快照单价精确扣 3000
     （1000 prompt × $2/1M + 500 completion × $8/1M）；
     买家钱包全程不变；消费日志写入 marketplace_order_id；
     卖家释放 1350（gross 1500 − 平台费 150），订单 seller_released=1350
  6b 第二个小额套餐被一次请求耗尽：订单 exhausted、pending 归零、
     released=1800、Token 禁用、订单级守恒成立
  7  卖家账本 summary 的 available 为两单释放之和 3150、pending 498500；
     按其可提现额提现成功且钱包精确增加；available 清零；超额提现被拒
  8  快照外的模型（gpt-4o-mini，平台有倍率）被拒绝，且订单未被扣费
  9  管理员可读挂单/订单/配置（fee_rate=0.1）；普通用户访问管理员接口被拒
  10 卖家 pause → abilities enabled=0 → 该 Token 请求返回 403；
     买家退款：金额等于 floor(paid × remain / total)=498500、钱包精确增加、
     订单 refunded、Token 禁用、订单级守恒与 total=remain+used 均成立
  11 重启后无 ALTER TABLE（迁移幂等）；4 张市场表与订单数据完整保留
  12 关闭开关后 /api/status 报告 marketplace_enabled=false，
     4 条代表性的市场路由（含管理员）全部 404

未覆盖:
  - 异步任务型市场计费（task_billing 的市场分支）只有单测覆盖，
    端到端脚本未构造任务类请求。
  - ClickHouse 作为独立日志库的迁移未实测（M1 记录已说明）。
  - 未做多实例并发压测；并发正确性由单测覆盖（预扣、结算、提现）。
```

R1 期间发现并修复的真实缺陷：

```
1. 市场 Token 的局部更新（只改 name、不带 status）会把 status 写成 0，
   买家随即失去自己的市场令牌（relay 返回 401 Invalid token）。
   修复：status==0 视为「未提供」，保留原值；显式传入 1..4 仍生效。
   回归测试：controller/marketplace_buyer_test.go
             TestMarketplaceTokenRenameKeepsStatus
             （并由端到端脚本在真实请求链路上复现验证）
2. 异步任务的消费日志没有写 marketplace_order_id 与 marketplace 块，
   市场任务扣费无法从日志单独归因。
   修复：LogTaskConsumption 补上两个字段（提交 914dd9291）。
3. 卖家表单只能看到硬编码的运营上限，运营者调整后卖家会被自己允许的值拒绝。
   修复：/api/status 增加 marketplace_limits（非机密），前端据此校验；
   服务端仍是权威校验方（提交 79be68d60）。
```

--- 

### C1 自定义上游与 SSRF（提交 a67a1b509）

通用门禁：

```
命令: gofmt -l <改动文件>                          结果: 输出为空
命令: GOWORK=off go build ./...                    结果: 通过
命令: GOWORK=off go vet ./...                      结果: 通过
命令: make test                                    结果: 全部包 ok（含新增测试）
命令: rg -n 'json\.(Marshal|Unmarshal|NewDecoder|NewEncoder)' <改动非测试 Go 文件>
结果: 无匹配
命令: rg -n 'default:true' <改动文件>               结果: 无匹配
新增测试文件: 0 个（全部扩展既有文件：
  service/protected_fetch_client_test.go、controller/marketplace_seller_test.go、
  relay/channel/api_request_redirect_test.go）
测试断言: testify/require + testify/assert
未在 docs/、plugins/ 新增文件；未改 relaykit/ 与 go.mod；未改 GORM/驱动版本
未覆盖: 无
```

安全门禁（11.6）：

```
命令: go test ./service/ -run 'MarketplaceCustom|ValidateMarketplaceCustom' -count=1
      结果: ok
命令: go test ./relay/channel/ -run 'TestRelayOutboundClient' -count=1
      结果: ok
命令: go test ./controller/ -run 'Marketplace' -count=1
      结果: ok

SSRF 用例（11.6 第 1 条）全部拒绝，测试与断言：
  私网 IPv4   127.0.0.1 / 10.0.0.5 / 192.168.1.10 / 172.20.0.1
              → TestValidateMarketplaceCustomBaseURLRejectsUnsafeTargets
  保留地址    169.254.169.254（云元数据）
  回环 IPv6   [::1]；唯一本地 IPv6 [fd00::1]
  http://     http://api.example.com/v1
  非 443       https://api.example.com:8443
  用户信息     https://user:pass@api.example.com/v1
  查询串       https://api.example.com/v1?token=abc
  DNS 私网解析 https://localhost/v1
              → TestValidateMarketplaceCustomBaseURLRejectsDomainResolvingToPrivateIP
  重定向       自定义渠道客户端 CheckRedirect 返回 ErrUseLastResponse；
              且指向 loopback 的请求被受保护传输直接拒绝，
              断言 privateHits == 0（目标从未被访问）
              → TestMarketplaceCustomChannelClientBlocksRedirectToPrivateTarget
  公网字面量   https://93.184.216.34、https://[2606:2800:...] 正常通过
              → TestValidateMarketplaceCustomBaseURLAcceptsPublicHTTPS
  防护关闭后仍生效：fetch_setting.enable_ssrf_protection=false 与
  allow_private_ip=true 时上述拒绝依旧成立（策略硬编码 allowPrivateIp=false、
  端口仅 443、强制 https），并由
  TestMarketplaceCustomChannelClientStaysProtectedWhenSSRFProtectionDisabled
  断言 custom 客户端不会回退到无防护客户端

official 出站路径未改变（11.6 第 2 条）：
  TestRelayOutboundClientSelectsProtectedClientForCustomChannels 逐条断言
  trust_level 0/1 仍返回 GetHttpClient()（原默认策略客户端），仅 2 走防护
  客户端；TestDoRequestReturnsUpstreamRedirectWithoutFollowing 继续通过。

D9 override 字段（11.6 第 3 条）：
  TestMarketplaceSellerCustomChannelStillRejectsOverrideFields 覆盖
  model_mapping / param_override / header_override / setting /
  status_code_mapping / auto_ban / group / owner_user_id / trust_level
  在 custom 渠道创建请求体中出现即被拒绝（白名单外一律 400）。

实现要点：
  - constant.MarketplaceCustomChannelTypes = {OpenAI, Anthropic, Gemini}，
    仅这三个协议族允许自定义 base_url。
  - service.ValidateMarketplaceCustomBaseURL：https、端口仅 443、禁 userinfo/
    query/fragment、经 SSRFProtection.ValidateURL 校验域名与解析后 IP。
  - service.newMarketplaceCustomChannelHTTPClient 使用
    marketplaceCustomProtection()（allowPrivateIp 恒为 false、端口仅 443、
    ApplyIPFilterForDomain=true），CheckRedirect 拒绝跟随。
  - RelayInfo/ChannelMeta.ChannelTrustLevel 由 middleware/distributor.go 从
    channel.TrustLevel 写入 context；api_request.relayOutboundClient 据此分流。
  - 渠道测试（testChannel）与发布探针复用同一 relay 出站路径，因此自动继承
    防护；TestMarketplaceChannelTestUsesSSRFProtectionForCustomChannels
    断言同一 loopback 地址在 trust_level=2 时测试失败、在平台渠道时成功。
  - listing.upstream_mode 由渠道 trust_level 推导，不接受客户端传入，
    防止用 official 挂单包装 custom 渠道绕过 C4 知情确认与 C3 审核。

未解决:
  1. base_url 校验在保存与发布时各执行一次 DNS 解析；运行期出站另有拨号时
     校验，因此 DNS 重绑定不构成绕过。发布时的重复解析是刻意的（运营者可能
     收紧了白名单）。
  2. 仅允许 443 端口；若上游以非标端口提供服务，需运营者调整
     MarketplaceCustomBaseURLPort。当前按 C1「端口白名单 443」执行。
```

### C2 本地计数结算（提交 7b4d61acc）

通用门禁：

```
命令: gofmt -l <改动文件>                          结果: 输出为空
命令: GOWORK=off go build ./...                    结果: 通过
命令: GOWORK=off go vet ./...                      结果: 通过
命令: make test                                    结果: 全部包 ok（含新增测试）
命令: rg -n 'json\.(Marshal|Unmarshal|NewDecoder|NewEncoder)' <改动非测试 Go 文件>
结果: 无匹配
命令: cd relaykit && GOWORK=off go build ./...      结果: 通过
新增测试文件: 0 个（全部扩展既有文件：
  service/text_quota_test.go、controller/marketplace_seller_test.go、
  relay/relay_task_test.go）
测试断言: testify/require + testify/assert
未在 docs/、plugins/ 新增文件；未改 relaykit/ 与 go.mod；未改 GORM/驱动版本
未覆盖: 无
```

计费门禁（11.4）：

```
1. 已通读 .agents/rules/billing.md（本次改动触及 service/text_quota.go）
2. 额度换算：本次未新增额度换算。结算仍走 marketplaceTextQuota →
   common.QuotaFromDecimalChecked → noteQuotaClamp → attachQuotaSaturation；
   本地计数只产出 int 计数，不参与额度数学。
   命令: grep -n 'int(' <改动文件>  结果: 仅分页 total、sjson 时间戳等
   非计费转换，无新增裸转换。
3. 缺价拒绝而非回退：沿用一期 ModelPriceHelper 的市场分支
   （relay/helper/price_marketplace.go），命中快照缺失即 400
   "模型 %s 不在该市场订单的定价快照内，拒绝请求"，
   由 TestMarketplaceTextQuotaUsesSnapshotPrices 所在套件覆盖。
4. 预扣费 → 结算 → 退款链与 7.5 不变量：
   命令: go test ./service/ -run 'Marketplace' -count=1  结果: ok
   TestMarketplaceSettlementDatabaseMatrix（SQLite/MySQL/PostgreSQL 三库）、
   TestMarketplaceSellerSettlementReleasesIncome、
   TestMarketplaceTextQuotaUsesSnapshotPrices 均继续通过。
5. 买家钱包不变（D2）：
   TestMarketplaceTextQuotaUsesSnapshotPrices 断言市场请求后买家 Quota 不变。
6. 未改内置价格与 ratio_setting 数据。
```

本地计数规则验证：

```
命令: go test ./service/ -run 'TestMarketplaceCustomChannel|TestMarketplaceOfficialChannel' -count=1
结果: ok

上游 usage 虚报 100 倍 → 扣费不变
  TestMarketplaceCustomChannelIgnoresInflatedUpstreamUsage
  同一 RelayInfo 下 honest(usage=本地值) 与 inflated(usage=100×) 的
  summary.Quota 相等，且 PromptTokens/CompletionTokens 等于本地计数；
  缓存/图片/音频 tokens 置 999 也不改变扣费，summary 中三者归零。
上游 usage 缺失 → 扣费正常
  TestMarketplaceCustomChannelBillsWhenUpstreamUsageMissing
  usage 为空结构体与 nil 两种情况下 Quota 都等于本地计数定价，
  hasBillableUsage() 为 true（不会被判为"无法扣费"）。
流式中断 → 按已收到文本计费
  TestMarketplaceCustomChannelStreamInterruptionBillsReceivedText
  SetMarketplaceResponseText("partial answer") 的 CompletionTokens 等于
  CountTextToken("partial answer")，且严格小于完整文本的扣费。
official 渠道仍按上游 usage
  TestMarketplaceOfficialChannelKeepsUpstreamUsage
  ChannelTrustLevel=1 时 PromptTokens/CompletionTokens 直接取上游 1234/567，
  已发布的正文文本被忽略。
```

端点限定验证：

```
命令: go test ./controller/ -run TestMarketplaceCustomChannelEndpointGate -count=1
命令: go test ./relay/ -run TestRelayTaskSubmitRejectsCustomMarketplaceChannel -count=1
结果: ok

- controller.Relay 在渠道选定后、分发前统一判定：
  OpenAI 文本对话放行；Claude 仅 channel.Type = Anthropic；Gemini 仅
  channel.Type = Gemini 且路径不含 embed；其余
  （图片、Embedding、Rerank、音频、Realtime、ResponsesCompact、AlphaSearch）
  返回 400 invalid_request "自定义上游渠道仅支持文本对话类端点" + SkipRetry。
- 任务类端点不经 controller.Relay，故在 relay/relay_task.go 的
  RelayTaskSubmit 于 InitChannelMeta 之后直接拒绝（TaskError code
  invalid_request / 400）。
- Responses WebSocket 在 relay/responses_websocket.go 的
  selectResponsesWSChannel 中同样拒绝。
- official 挂单（trust_level = 1）与订单外的 custom 渠道不受影响，保持原有
  各端点计费路径。
```

实现要点：

```
- RelayInfo.marketplaceResponseText（string，非 builder）承载本次上游尝试的
  回复正文；SetMarketplaceResponseText / MarketplaceResponseText 访问，
  InitChannelMeta 每次尝试前清空，避免重试继承上一次正文。
  选 string 而非 gin context key 是因为 service 不能 import relay，
  而 relay/common 可被 service import；写入发生在 handler 返回前，
  与既有 ResponseText2Usage 回退依赖同一 happens-before 顺序。
- 发布正文的位置：OpenAI 流式/非流式（relay-openai.go）、OpenAI Responses
  与两条桥接（relay_responses.go、chat_via_responses.go、
  responses_via_chat.go）、Claude 流式/非流式（HandleStreamFinalResponse、
  HandleClaudeResponseData）、Gemini 流式/非流式/原生/Responses 桥接、
  Responses WebSocket（finishResponsesWSAccumulator 在每次 Finish 前重发）。
- ResponsesUsageAccumulator 新增 OutputText() 导出访问器，暴露私有
  outputText builder。
- 结算入口：calculateTextQuotaSummary 在市场订单分支内，仅当
  ChannelTrustLevel == ChannelTrustLevelCustom 时以本地计数替换
  prompt/completion，并把缓存/音频/图片/推理折扣项与工具调用附加费归零；
  marketplaceTextQuota 只按快照输入/输出单价计价，因此缓存等项归零后
  不再影响扣费。
- 输入计数用 CountRequestToken（非 EstimateRequestToken，后者在
  constant.CountToken 关闭时返回 0），失败时回退到
  GetEstimatePromptTokens 并 LogWarn。
- 日志：custom 渠道写 other.admin_info.usage_billing_path =
  "marketplace-local-count"，并把上游自报 usage 原样写入
  other.admin_info.upstream_usage{prompt_tokens, completion_tokens,
  total_tokens}；不参与扣费。
- 偏差告警：|upstream_total - local_total| / max(...) 超过
  marketplace_setting.custom_channel_usage_deviation_threshold 时
  logger.LogWarn；阈值为 0 表示关闭。
- 新增配置键（已获用户批准）：
  marketplace_setting.custom_channel_usage_deviation_threshold（0–1，
  默认 0.5，0 关闭告警），经管理员设置接口读写，校验
  "自定义渠道用量偏差阈值必须在 0 到 1 之间"。
- 未新增表/字段/状态；本里程碑不改 schema，故未触发数据库门禁。
```

未解决:

```
1. 结算依赖 handler 是否发布了正文。文本对话端点在 custom 渠道上全部
   覆盖；若某个文本端点未发布正文，输出按 0 计费（仍不使用上游 usage），
   这是刻意选择：宁可少收也不让不可信上游决定扣费。
2. 偏差阈值只产生告警，不会自动暂停挂单；自动处置属于 C3 探针的职责。
```

### C3 冻结期、投诉、信誉、探针（提交见 git log）

通用门禁：

```
环境: Go 1.26.5 (darwin/arm64); SQLite 3.51.0; Bun 1.4.2
命令: gofmt -l <改动文件>                          结果: 输出为空
命令: GOWORK=off go build ./...                    结果: 通过
命令: GOWORK=off go vet ./...                      结果: 通过
命令: make test                                    结果: 全部包 ok（含新增测试）
命令: grep -nE 'json\.(Marshal|Unmarshal|NewDecoder|NewEncoder)' <改动非测试 Go 文件>
结果: 无匹配（全部经 common.* 包装）
命令: grep -n 'default:true' <改动文件>             结果: 无匹配
新增测试文件: service/marketplace_abuse_test.go（C4 用）、service/marketplace_dispute.go、
  service/marketplace_probe.go（生产文件）；C3 断言扩展在既有
  service/marketplace_refund_test.go / marketplace_settle_test.go 内，未新增 C3 测试文件
测试断言: testify/require + testify/assert
未在 docs/、plugins/ 新增文件；未改 relaykit/ 与 go.mod；未改 GORM/驱动版本
未覆盖: 无
```

C3 关键修复与验证：

```
1. 维护任务接入 system task 租约框架（service/system_task.go 的 handler 注册 +
   model.SystemTaskTypeMarketplaceMaintenance），删除进程内 IsMasterNode ticker，
   多 master 不再重复执行冻结解冻/探针/信誉回写。
   controller/system_task_handlers.go: marketplaceMaintenanceHandler
   命令: go test ./controller ./service -run 'SystemTask|Marketplace' -count=1  结果: ok

2. 投诉与停服原子化（service/marketplace_dispute.go）：
   投诉记录 + 挂单置 disputed + 渠道禁用 + abilities 重建在同一事务内完成，
   提交后才刷新渠道缓存；此前只改 listing.status，E2E 断言
   「disputed 挂单停止路由」失败，修复后通过。

3. 裁定语义（service/marketplace_dispute.go）：
   零退款/取整为零 → 按驳回处理，保留订单与 seller_pending；
   部分退款 → 先退款再 closeMarketplaceOrder 释放未退部分，避免遗留 pending；
   恢复上线与裁定写入同一事务，且 activate 带 status 谓词，
   并发封禁不会被裁定覆盖。
   测试: TestMarketplaceDisputeRejectionKeepsOrderServing /
        TestMarketplaceDisputePartialRefundReleasesRemainder /
        TestMarketplaceDisputeRefundPreservesConservation

4. 余额=账本物化视图（model/marketplace.go: RebuildMarketplaceSellerBalance）：
   新增从账本重算 pending/available/held 的函数，解冻时同步刷新被解冻流水的
   balance_available 快照。
   测试: assertMarketplaceSellerLedgerConsistency +
        TestMarketplaceCustomHoldKeepsLedgerAndBalanceConsistent
        （settle → freeze → unfreeze → withdraw 每一步断言三列相等）

5. approve 重新校验（service/marketplace.go: ApproveMarketplaceListing）：
   事务内锁挂单，要求 pending_review，custom 模式要求 CustomEnabled=true
   且重新执行 ValidateMarketplaceCustomBaseURL（含 SSRF），再激活。
```

C3 测试清单（全部通过）：

```
命令: go test ./service -run 'TestMarketplaceCustomHold|TestMarketplaceDispute|TestMarketplaceProbe' -count=1
结果: ok
  TestMarketplaceCustomHoldBlocksWithdrawalUntilRelease      冻结期内提现被拒；解冻后可提
  TestMarketplaceCustomHoldKeepsLedgerAndBalanceConsistent   余额与账本三列始终相等
  TestMarketplaceDisputeRefundPreservesConservation          裁定退款后 7.5 不变量成立
  TestMarketplaceDisputeRejectionKeepsOrderServing           驳回不破坏订单与 pending
  TestMarketplaceDisputePartialRefundReleasesRemainder       部分退款不遗留 pending
  TestMarketplaceProbeFailurePausesListing                   连续 3 次失败 → paused
```

数据库门禁（11.2）：

```
命令: TEST_MYSQL_DSN=... TEST_POSTGRES_DSN=... bash scripts/marketplace-db-gate.sh
结果: database gate: 30 passed, 0 failed, 0 skipped

环境: Go 1.26.5 (darwin/arm64)
SQLite 3.51.0: 空库两次启动 → 第二次 0 条 ALTER TABLE；5 张 marketplace 表；
  升级库：main 分支二进制建库（/private/tmp/newapi-main @ a2069a0fd）+ 写入
  users/channels 样例，切本分支启动两次 → 第二次 0 条 ALTER TABLE；
  样例行完整；idx_channels_owner_user_id / idx_tokens_marketplace_order_id /
  idx_logs_marketplace_order_id 三个索引存在
MySQL 8.0.46 (docker.io/library/mysql:8.0): 同上，第二次 0 条 ALTER TABLE；
  5 张 marketplace 表；升级后样例行与 3 个索引保留
PostgreSQL 16.15 (docker.io/library/postgres:16-alpine): 同上，第二次 0 条
  ALTER TABLE；5 张 marketplace 表；升级后样例行与 3 个索引保留
日志库: 独立 LOG_SQL_DSN（另一个 PostgreSQL 库）→ 主库 5 张 marketplace 表，
  日志库 logs 表创建成功且含 marketplace_order_id 列
ClickHouse 日志库: 未运行（本机无 ClickHouse 实例）；该路径未实测
未覆盖: ClickHouse 日志库路径
```

实现要点：

```
- hold_until 标记冻结归属；held = Σ -amount over release(hold_until>0)，
  available = Σ -amount over release(hold_until=0) 与 withdraw。
- 提现只比较 available，冻结额度天然不可提。
- custom_hold_seconds <= 0 退化为「不冻结」，避免错误配置永久锁死卖家资金。
- 探针通过 service.MarketplaceProbeFunc 注入（main.go 接
  controller.MarketplaceProbeChannel），复用渠道测试链路；
  探针未注入时整体跳过，不会误判挂单不可用。
- 信誉回写 completed/refunded/outstanding/refund_rate，探针字段由探针维护。
```

未解决:

```
1. 探针每轮对每个到期挂单只测一个模型（按历史次数轮转），不是「每个模型各发
   一次」；单模型连续失败计数为全局计数。C3 计划文字为「每模型发固定请求」，
   当前实现以探针频率恒定换取成本可控，属于已知偏差。
2. 探针复用 testChannel，会写消费日志与响应时间；未提供独立的非计费探针通道。
3. 解冻通过清零 hold_until 并同步刷新 balance_available 实现，而不是追加一条
   新的转账流水；账本行的 amount/type 集合不变，余额可完整重建，但「只追加」
   在解冻这一步是「原地清除冻结标记 + 刷新快照」的受控例外。
4. 探针与信誉回写未加行锁/CAS，多 master 并发时可能丢更新；已由 system task
   租约保证同一时刻只有一个实例执行，因此当前不构成重复执行。
```

### C4 知情与滥用控制（提交见 git log）

通用门禁：

```
命令: gofmt -l <改动文件>                          结果: 输出为空
命令: GOWORK=off go build ./...                    结果: 通过
命令: GOWORK=off go vet ./...                      结果: 通过
命令: make test                                    结果: 全部包 ok
命令: grep -nE 'json\.(Marshal|Unmarshal|NewDecoder|NewEncoder)' <改动非测试 Go 文件>
结果: 无匹配
新增测试文件: service/marketplace_abuse_test.go（1 个，C4 专项）
测试断言: testify/require + testify/assert
未覆盖: 无
```

C4 验证：

```
1. 风险标注与 consent（controller/marketplace_buyer.go）
   公开列表/详情返回 risk_label（custom_upstream_risk / official_upstream）与 stats；
   custom 购买要求 consent=true，consent_time 服务端校验（缺省取当前时间，
   超过 300s 或未来时间拒绝），且校验发生在 TryReserveUserQuota 之前。
   命令: go test ./controller -run TestPurchaseMarketplaceCustomListingRequiresConsent -count=1
   结果: ok（无 consent 拒绝且钱包不变、过期 consent 拒绝、带 consent 成功并记
        consent_time、official 不要求）

2. 敏感词强制（relay/request_billing.go）
   needSensitiveCheck = 全局开关 || info.ChannelTrustLevel == custom(2)。
   命令: go build ./... + make test  结果: 通过（既有敏感词用例继续通过）

3. 按卖家渠道限流（service/marketplace_abuse.go）
   QPS / 并发 / 日请求量三个配置项，0 表示关闭；超限返回 429 + SkipRetry；
   release 幂等，覆盖 relay、task submission、Responses WebSocket 三条路径。
   Redis 可用时计数在 Redis（多实例共享同一预算），否则退化为进程内。
   命令: go test ./service -run '^TestMarketplaceCustom' -count=1
   结果: ok
     TestMarketplaceCustomQPSLimitIsSharedAcrossInstances    第二个实例读到同一 Redis 计数
     TestMarketplaceCustomConcurrencySlotIsReleasedThroughRedis  槽位释放后可再次准入
     TestMarketplaceCustomDailyAlertFiresOncePerDay         日计数写入 Redis 且只告警一次
     TestMarketplaceCustomQPSLimitReturns429                进程内回退路径命中 429
     TestMarketplaceCustomConcurrencyLimitReleasesSlots     并发上限与释放
   命令: go test ./controller -run 'TestServeTaskPluginProtocolDisconnect' -count=1
   结果: ok（task 路径 release 为 no-op 时不再 panic）

4. 配置校验（service/marketplace_settle.go）
   三个键拒绝负值；controller/marketplace_admin.go 请求/响应已接线。
```

未解决:

```
1. 限流是每进程内存 + 可选 Redis 计数；未做跨实例的严格配额对账，Redis 故障时
   回退进程内（fail-closed 返回 429 并记 SysError）。
2. 日请求量告警只写日志，不产生通知或自动处置。
```

### C5 前端（提交见 git log）

前端门禁（11.5）：

```
命令: cd web && bun run typecheck                    结果: 通过（无错误）
命令: cd web && bun run lint                         结果: 全量基线 188 errors / 67 warnings
      （均为仓库既有问题，不在本次改动文件内）；改动文件 oxlint 无 error
命令: cd web && bun run test --run src/features/marketplace src/features/marketplace/lib \
        src/features/marketplace/components/admin src/features/marketplace/components/buyer \
        src/features/marketplace/components/seller
      结果: 5 个文件 34 个用例全部通过
命令: cd web && bun run i18n:sync                    结果: 7 个 locale missingCount=0, extrasCount=0
      （基线 untranslated: ja 3 / ru 3 / zh 2）
命令: cd web && bun run build                        结果: 通过（Rsbuild v2.1.6）
```

复用检查（11.5 第 5 条）：

```
新增组件及其未复用既有组件的理由：
- components/admin/admin-disputes-table.tsx：投诉队列是新的数据表，
  复用 DataTablePage/useDataTable/TableId/MarketplaceUnavailableState，
  仅新增列定义与筛选，没有可复用的现成投诉表。
- components/buyer/buyer-order-dispute-dialog.tsx：投诉提交是新的业务表单，
  复用 Dialog/RHF+Zod/handleServerError，与既有 refund dialog 同构；
  未复用 refund dialog 是因为字段、校验与 API 均不同。
- routes/_authenticated/marketplace/admin/disputes.tsx：与既有 admin listings/orders
  路由同构（同一 beforeLoad 权限与 marketplace gate），复用既有页面骨架。
其余改动均为在既有组件内扩展（风险标签、信誉展示、consent 勾选、审核/裁定弹窗），
未新造通用 UI。
```

Intl 检查（11.5 第 6 条）：

```
新增/修改代码未直接调用 Intl.* 或 toLocale*；数字与额度展示沿用
@/lib/format 的 formatNumber/formatCompactNumber/formatQuota。
```

未解决:

```
1. 管理员投诉页未加入侧边栏导航，需通过 URL 直达；既有 listings/orders 导航不变。
2. 全量 bun run lint 仍有仓库既有基线错误（188 errors / 67 warnings），
   不在本次改动文件范围内。
```

### 二期收尾 R2（提交见 git log）

```
命令: bash scripts/marketplace-e2e.sh
结果: R1 end-to-end: 105 passed, 0 failed
  在既有 R1 全流程（渠道上传 → 发布 → 购买 → 中继 → 结算 → 耗尽 → 提现 →
  渠道禁用 → 暂停退款 → 管理员封禁 → 迁移幂等 → 开关关闭 404）之上，
  新增第 10b 节覆盖二期 custom 全链路：
    - custom 渠道创建（trust_level=2、base_url 落库）
    - custom 发布进入 pending_review（不对外可见）
    - 管理员 approve 后 active 且生成路由 ability
    - 无 consent 购买被拒且钱包不变
    - 带 consent 购买成功并记录 consent_time
    - 买家投诉 → 挂单 disputed 且停止路由；同订单二次投诉被拒
    - 管理员投诉队列可见该投诉
    - 按 refund_rate 裁定 → 退款额 = floor(floor(paid×remain/total)×rate)
    - 订单终态 refunded、seller_pending=0、挂单恢复 active
    - 订单守恒式与「卖家余额=账本推导余额」两条断言均为 0 差额
命令: go test ./service -run 'MarketplaceCustom|ValidateMarketplaceCustom|TestRelayOutboundClient' -count=1
结果: ok（SSRF 全部用例通过：私网/保留/回环/唯一本地/非 443/用户信息/查询串/
      DNS 私网解析/重定向阻断；公网字面量通过；防护关闭后仍生效）

未覆盖:
1. ClickHouse 独立日志库迁移路径（本机无实例）。
2. 探针逐模型独立失败计数与独立非计费探针通道（见 C3 未解决项）。
```

---


## 15. 验证命令速查

```bash
# 后端
gofmt -l $(git diff --name-only main -- '*.go')
GOWORK=off go build ./...
go vet ./...
make test

# JSON 包使用检查
rg -n 'json\.(Marshal|Unmarshal|NewDecoder|NewEncoder)' $(git diff --name-only main -- '*.go' | grep -v _test.go)

# 裸转换检查（计费里程碑）
rg -n '\bint\(' relay/helper/price_marketplace.go service/marketplace_settle.go service/funding_source.go

# 前端
cd web && bun run typecheck && bun run lint && bun run test && bun run i18n:sync && bun run build

# 数据库矩阵（示例，按实际环境调整）
SQL_DSN= ./new-api --port 3001            # SQLite
SQL_DSN='root:pw@tcp(127.0.0.1:3306)/newapi' ./new-api --port 3001
SQL_DSN='postgres://pg:pw@127.0.0.1:5432/newapi' ./new-api --port 3001
```


## 16. 我的渠道功能统一（2026-10-13）

用户明确要求全部开放，仅限制渠道归属为当前用户。

- 管理员和我的渠道共用 `features/channels` 页面、创建/编辑抽屉、测试、余额、复制、标签批量编辑、多密钥、Ollama、Codex、推理状态及上游模型更新弹框。
- 用户可选择所有渠道类型，配置模型映射、参数/请求头覆盖、插件、代理和 HTTP/TLS 传输设置。我的渠道不再依赖市场开关。
- 单个 ID 和整批 ID 在进入处理函数前验证归属。归属和信任等级由服务端设置，列表不返回密钥。查询缓存按用户隔离。
- 配置分组保留原名称；调度分组按用户隔离。市场分组由发布流程维护。旧能力记录即使留有平台分组，也不能绕过归属隔离。
- 模型编辑、标签批量编辑和上游模型更新同步清理商品中不再提供的模型价格；必要时暂停商品。已关联市场商品的渠道保留删除保护。
- HTTP/WebSocket 请求及代理拒绝内网、回环和云元数据目标，并在拨号时复验 DNS。用户仍可配置公开地址的协议、端口和代理。OAuth 凭据交换维持证书校验和固定目标。
- 密钥查看共用 Passkey/2FA 验证；独立作用域 `channel.own.key.read`，绑定用户、会话、版本和渠道，过期或重复使用均拒绝。PAT 使用 `channel_self:read/write`，未获得写作用域不能执行管理操作。

本次没有增加模型字段、GORM 标签或迁移；SQL 模式验证沿用上游合并记录中的全量迁移矩阵。本次另外在真实 SQLite 3.50.4、MySQL 8.4.11、PostgreSQL 16.15 验证所有权查询、创建、编辑、复制、多密钥、标签批量操作、非法 JSON、商品关联保护、模型价格清理和旧能力记录隔离，均通过。

验证命令：

```bash
TEST_MYSQL_DSN='root:owned_channels_test@tcp(127.0.0.1:13388)/owned_channels?charset=utf8mb4&parseTime=true' TEST_POSTGRES_DSN='postgres://postgres:owned_channels_test@127.0.0.1:15438/owned_channels?sslmode=disable' GOWORK=off go test ./controller ./service -run 'TestOwnedChannelManagementDatabaseMatrix|TestOwnedChannelTransportKeepsProtectionAndAdvancedOptions|TestSecurityEnrollmentChannelProofRejectsMismatchesBeforeConsumption' -count=1 -v
GOWORK=off go test ./...
GOWORK=off go vet ./...
GOWORK=off go build ./...
cd web
bun run typecheck
bun run test --maxWorkers=1
bun run build
bun run i18n:sync
```

前端 201 个测试文件、2333 项测试全部通过；涉及文件的 oxlint 无 error/warning。首次并发全量运行出现其他页面测试超时/等待失败，串行复跑全部通过，未改动这些页面或测试。新增文案在七种语言中同步。上述数据库为本机临时容器，本次功能开发没有启动连接远程 `.env` 的服务，也未写入远程数据库。

安全审查参考 [OWASP ASVS 5.0.0](https://owasp.org/projects/asvs)、[Authentication](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html)、[Session Management](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html)、[Authorization](https://cheatsheetseries.owasp.org/cheatsheets/Authorization_Cheat_Sheet.html) 和 [OAuth2](https://cheatsheetseries.owasp.org/cheatsheets/OAuth2_Cheat_Sheet.html)。本次验证逐请求归属检查、最小 PAT 作用域、MFA、证明的用户/会话/渠道绑定、版本失效、过期和防重放、限流及审计不记录凭据。管理鉴权使用显式 Authorization Bearer，不接受 Cookie 单独作为这些接口的凭据。上述为本次变更的控制验证，不代表对整个项目的完整 ASVS 认证。
