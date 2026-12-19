# 套餐市场与个人定价实施审计

日期：2026-10-16。对象：当前工作区，对照 [.agents/plans/package-marketplace-implementation.md](/Users/goya/Repo/Git/ai-api/.agents/plans/package-marketplace-implementation.md)。

结论：新业务主路径已实现，但不能认定为按计划完整完成。确认 5 项代码缺陷，其中 3 项 P1；另有 1 项计划功能遗漏。旧数据兼容、购买确认和售前价格说明尚未通过验收。计划中的全部勾选及 P0—P9“完成”记录不能作为最终验收结论。

本次未修改业务代码、现有测试或原计划。新增审计报告、复现源码文本及日志。复现通过临时 Go overlay / Vite 插件注入，原文件保持不变。MySQL/PostgreSQL 使用新建的隔离数据库，没有修改业务数据库。

## 已确认的问题

### F1 · P1 · 迁移后的旧包时订单在套餐停服后继续计费

位置：[service/package_fulfillment.go:58](/Users/goya/Repo/Git/ai-api/service/package_fulfillment.go:58)、[service/package_fulfillment.go:155](/Users/goya/Repo/Git/ai-api/service/package_fulfillment.go:155)。

迁移会给旧订单补 `subscription_plan_id` 和 `channel_id`，保留 `snapshot_version=0`。TokenAuth 因订单已有套餐 ID，使用 `PackageOrderCurrentlyServing` 检查新套餐履约状态；但后台的 `LockPackageOrderFulfillment` 仍按 v0 分支读取旧 listing 状态。套餐停服时，时间边界更新又通过 `snapshot_version > 0` 排除了这些旧订单。

结果：对迁移后的旧订单执行新套餐“停服”，调用被拒绝；只要旧 listing 仍 active，后台就继续把停服区间计入可服务秒数并确认卖家收入。买家退款资格和自动退款也存在同类状态分歧：新套餐暂停不会改变旧 listing，自动退款查询又排除了 v0 订单。

独立复现构造了迁移后结构的旧包时订单：总时长 1000 秒，实付 1000 quota；第 100 秒停服，第 200 秒推进结算。运行时已拒绝服务，预期 `served_seconds=100`、`realized_gross=100`，实际两者均为 **200**。SQLite 3.50.4、MySQL 8.4.11、PostgreSQL 16.15 结果一致。

对应计划：第七节“订单与退款”、D2、R8、T7/T8/T11，以及最终清单的三模式收入、历史订单连续可用和暂停处理。

修复要求：让迁移订单的调用授权、停服边界、时间收入和退款读取一致的可信履约状态。继续使用旧计费快照不等于继续使用互相矛盾的服务状态。兼容方案还应验证原已暂停资源恢复，以及同一旧 listing 被拆成多个套餐时的独立停服。

### F2 · P1 · 旧挂单定价迁移后没有进入新报价路径

位置：[service/package_marketplace.go:176](/Users/goya/Repo/Git/ai-api/service/package_marketplace.go:176)、[model/package_plan_migration.go:313](/Users/goya/Repo/Git/ai-api/model/package_plan_migration.go:313)。

迁移保存了 `LegacyPricing` 和 `LegacyPriceQuota`，并把原 active listing 的套餐标为 published。但 `freezePackagePricing` 始终查询个人定价；额度模式缺个人定价即报错，不读取迁移定价。全仓检索这两个字段，未发现购买端对其进行读取。

独立复现实际执行 `MigrateLegacyPackagePlansWithReport`：原挂单模型价格有效，迁移无 issue，生成 published 套餐；卖家尚未创建个人定价时，报价立即失败，返回 `Configure personal pricing for every package model`。三个数据库均复现。若卖家已有同名个人配置，当前代码会采用个人配置，仍无法保证迁移套餐在显式修改前维持旧规则。

另外，[service/package_marketplace.go:238](/Users/goya/Repo/Git/ai-api/service/package_marketplace.go:238) 从展示金额重新换算实付 quota，没有使用保留的 `LegacyPriceQuota`。默认换算单位下不一定产生差额，但不满足旧内部售价精确保留的契约；本次没有把这一静态风险另算为已复现的金额差错。

对应计划：第十一节迁移步骤 5、7；R8、T11、P1/P8。

修复要求：明确迁移套餐的有效定价来源和退出迁移定价的显式动作；未编辑时，报价与新订单快照使用原套餐规则及精确售价。补“迁移后立即报价/成交”用例，不能只断言字段保存成功。

### F3 · P1 · 购买确认显示旧套餐，却提交新报价

位置：[web/src/features/package-marketplace/components/plan-purchase.tsx:165](/Users/goya/Repo/Git/ai-api/web/src/features/package-marketplace/components/plan-purchase.tsx:165)、[web/src/features/package-marketplace/types.ts:63](/Users/goya/Repo/Git/ai-api/web/src/features/package-marketplace/types.ts:63)。

弹窗获取最新报价，购买也提交该报价签名；但 `PlanSummary` 一直显示列表传入的 `props.plan`。409 和过期处理只刷新 quote，没有更新用于确认的套餐内容。前端 quote schema 还丢弃服务端返回的 models/endpoints，其他权益、倍率和期限根本不在报价 DTO 中。

触发：买家已打开列表，卖家修改售价、额度、模型或倍率，买家再打开购买弹窗，或者报价冲突后刷新。确认内容与实际签约内容可能不一致。

独立组件复现：列表售价为 **2 美元**，最新 quote 售价 **9 美元**、实扣 4,500,000 quota。报价已加载，页面仍显示 `Price: $2`。原 3 个购买测试通过，新审计用例失败。钱包扣款行使用新 quote，但套餐售价和权益摘要仍来自旧对象，不能据此认定买家已确认完整的新交易条款。

对应计划：第七节“价格变化后重新确认”、第十节“冲突重新确认”，T6/T12。

修复要求：报价提供可展示的完整有效交易摘要，购买弹窗只按该摘要展示和确认；刷新后必须同步售价、权益、模型、端点、期限、倍率及价格规则版本。

### F4 · P2 · 买家看不到实际模型计费价格

位置：[service/package_marketplace.go:30](/Users/goya/Repo/Git/ai-api/service/package_marketplace.go:30)、[controller/package_plan.go:438](/Users/goya/Repo/Git/ai-api/controller/package_plan.go:438)。

市场 DTO 和报价 DTO 都没有模型价格摘要。界面仅展示套餐售价、额度、模型名称、端点和一个倍率，没有输入/输出、缓存、阶梯或表达式的有效收费说明。完整定价只进入服务端签名和订单内部快照，买家购买前无法读取。

因此卖家个人价格改变后，报价签名会改变，但买家无法看到变更的使用价格；只知道“买到多少额度”，不知道调用这些模型会消耗多少额度。此问题独立于 F3：即使正确显示最新套餐售价，仍然缺少模型使用单价。

对应计划：第七节“有效价格摘要”、第十节“最终生效价格说明”和“倍率与生效费用”。

修复要求：定义不含渠道凭据和私有上游配置的公开计费摘要，沿用现有价格展示组件，展示套餐倍率后的有效价格、计量单位、阶梯/条件及价格版本，并与成交快照对应。

### F5 · P2 · 市场分页先读取全部套餐，并逐条查渠道

位置：[controller/package_plan.go:506](/Users/goya/Repo/Git/ai-api/controller/package_plan.go:506)、[controller/package_plan.go:474](/Users/goya/Repo/Git/ai-api/controller/package_plan.go:474)。

列表没有在数据库使用 `LIMIT/OFFSET`，先读取全部 published + active 套餐；随后每条调用 `publicPackagePlanFrom` 单独查询渠道信任级别，最后才按模型过滤并在内存切页。即使客户端只请求一页，请求成本仍随全市场套餐数增长；N 条候选套餐对应一次列表查询加 N 次渠道查询。

这不是负载测试推测，而是当前查询执行路径的静态事实。本次未测量生产延迟或容量上限。

修复要求：先完成数据库端筛选、计数和分页，再批量读取当页渠道信息。模型筛选需保持 SQLite/MySQL/PostgreSQL 兼容。统一权益和订单接口也采用全量读取后内存分页，应一并复核增长上限。

### G1 · 功能遗漏 · 个人定价缺少“显式复制平台价格”入口

位置：[web/src/features/model-pricing/user-model-pricing-page.tsx:157](/Users/goya/Repo/Git/ai-api/web/src/features/model-pricing/user-model-pricing-page.tsx:157)。

计划第十节将“显式复制平台价格”列入个人定价页面。当前仅有个人定价的读取、预览、转换、保存和删除；缺价时初始化为零价表达式。未发现复制平台完整配置到个人草稿的操作或相应接口调用。共享编辑器中的“转换”和文案提到的表格批量复制不提供该能力。

应补齐这一计划项；如果不再需要，应明确调整计划范围，不能把缺失功能记录为已交付。本项与个人价格隔离本身是否正确分开判断。

## 需求及阶段核对

“已实现”指本次阅读及现有回归支持该主路径，不代表对所有入口进行了形式化证明。

| 需求 | 审计结果 | 依据或限制 |
| --- | --- | --- |
| R1 个人渠道去分组 | 主路径已实现 | 个人渠道归一化、UI 范围及新 owned token 单渠道绑定；旧分组兼容保留 |
| R2 用户独立模型定价 | 主路径已实现，页面计划项有遗漏 | owner/provider 隔离、CAS、个人 preview/convert、同源编辑器；G1 未实现 |
| R3 统一套餐市场 | 主路径已实现 | 新 plans CRUD/市场/购买；旧 listing 新写返回 410，保留历史读写中的必要状态操作 |
| R4 套餐绑定本人渠道 | 主路径已实现 | 模型/端点子集、渠道归属、订单固定渠道及请求 pin |
| R5 独立套餐倍率 | 新订单路径已实现 | quota 使用冻结倍率；tokens/time 规范化为 1 |
| R6 管理员仅管理本人资源 | 本次检查未发现归属阻断项 | 渠道管理归属限制、平台订阅经营权限、个人套餐接口；市场治理另设有限权限 |
| R7 全部用户可购公开套餐 | 主路径已实现，售前信息不完整 | 未依赖平台 group 购入；F3/F4 影响购买确认 |
| R8 历史权益与交易连续 | 未通过 | F1/F2 已在三库复现 |

| 阶段 | 本次判断 |
| --- | --- |
| P0 | 有规则、开发数据盘点和备份记录；本次不重复执行清理，也不以文档中的授权陈述执行删除 |
| P1 | 字段、索引、兼容读取和幂等迁移有实现与三库证据；F2 表明迁移后的售卖行为未完成 |
| P2 | 本次检查通过；未发现新的资源归属或个人分组阻断项 |
| P3 | 独立价格及编辑器适配已实现；G1 缺失 |
| P4 | 新套餐 CRUD、发布探测及销售/履约分离有实现；迁移套餐生命周期受 F1 影响 |
| P5 | 原子购买、幂等、冻结与资金事务已有真实三库回归；F3/F4 尚未满足售前确认条件 |
| P6 | 新快照请求与后台主路径已实现；F1 表明历史履约、收入和退款仍不一致 |
| P7 | 页面及组件主路径已实现；F3/F4/G1 未完成，列表实现另有 F5 |
| P8 | 新建/升级/重复启动有既有证据；本次兼容复现失败，不能通过最终验收；异版本回退等证据边界见下文 |
| P9 | 旧格式新售卖写入关闭，兼容读、退款、账本保留；历史兼容正确性仍需修复 F1/F2 |

T7/T8/T11 被三库复现直接否定；T6/T12 的买家重新确认没有覆盖 F3/F4。现有测试通过不能替代这些验收条件。T10 的并发在途跨实例撤销仍缺实际场景证据。

## 本次独立验证

| 检查 | 命令与结果 |
| --- | --- |
| 受影响后端回归 | `env -u TEST_MYSQL_DSN -u TEST_POSTGRES_DSN -u TEST_MYSQL_LOG_DSN -u TEST_POSTGRES_LOG_DSN GOWORK=off go test -p 1 -count=1 ./controller ./model ./service ./middleware ./router ./relay/helper ./relay ./relay/channel/openai`：8 个包通过。未配置外部 DSN 的测试不视为三库证据 |
| 前端类型 | web 下 `bun run typecheck`：通过 |
| 相关前端回归 | web 下 `bun run test --pool=forks --maxWorkers=1 --no-file-parallelism src/features/package-marketplace src/features/model-pricing src/features/channels/__tests__ src/features/keys/components/__tests__/owned-routing.test.tsx`：9 文件、91 用例通过 |
| 真实三库现有交易矩阵 | 新隔离 DSN 下 `GOWORK=off go test -p 1 -count=1 ./service -run '^TestPackageMarketplaceDatabaseMatrix$' -v`：SQLite/MySQL/PostgreSQL 均通过，无跳过 |
| F1/F2 独立回归 | 临时 overlay 执行 `go test -overlay <overlay.json> -p 1 -count=1 ./service -run '^TestAudit' -v`；分别设置 `AUDIT_DATABASE=sqlite/mysql/postgres`。两个用例在三个数据库均失败，符合已报告缺陷，未修改实现让其通过 |
| F3 独立回归 | 临时 Vite 插件向现有 purchase 测试追加一个断言，再执行该文件。原 3 例通过，新 1 例失败，期望显示 9，实际 `Price: $2` |

准确数据库版本：SQLite **3.50.4**；MySQL **8.4.11**；PostgreSQL **16.15**。隔离 MySQL/PostgreSQL 库：`package_audit_20261016t082843z_8497`，保留供核查。

复现及原始结果：

- [三库复现与现有交易矩阵日志](/Users/goya/Repo/Git/ai-api/.agents/evidence/package-marketplace-audit-db-20261016T082843Z.log)
- [Go 审计复现源码文本](/Users/goya/Repo/Git/ai-api/.agents/evidence/package-marketplace-audit-reproductions.go.txt)：复用现有测试 fixture，临时追加到 `service/package_marketplace_test.go` 后以 overlay 执行
- [购买确认复现日志](/Users/goya/Repo/Git/ai-api/.agents/evidence/package-marketplace-audit-purchase-20261016.log)
- [购买确认追加用例文本](/Users/goya/Repo/Git/ai-api/.agents/evidence/package-marketplace-audit-purchase-reproduction.tsx.txt)

## 既有验收证据与剩余边界

已核对[实施验收索引](/Users/goya/Repo/Git/ai-api/.agents/evidence/package-marketplace-acceptance-20261016.md)及其三库启动迁移、交易、HTTP、双网关、浏览器和构建记录。三库新建、rc44 升级、legacy 数据及重复启动日志有实际结果，不能说“没有做三库测试”；但这些记录没有验证 F1/F2。完整根模块测试、vet/build、独立子模块构建、前端生产构建及 210 文件 2418 用例属于既有实施证据，本次未全部重跑。

以下仍是验收边界，不能用“P8 完成”消除：

1. 上游链路使用公开 HTTPS 合成 mock，未验证真实付费供应方。实际供应方的使用量语义和端点兼容仍需独立验收。
2. 只验证同一支持新快照的构建重启，并拒绝不兼容 rc44。重启不能证明切换到另一个兼容版本的回退；没有提供该类二进制及实测证据。
3. WebSocket 为已鉴权 runner，未完成完整 TokenAuth WebSocket 端到端；双网关没有实测并发在途撤销。
4. 三库使用上述实际版本；未验证最低支持版本和 ClickHouse。未引入版本专属特性时，不单凭这一点判定缺陷，也不扩大已验证范围。
5. 全仓前端 lint 仍有既有错误；token key-read 没有独立服务端 step-up scope。沿用实施记录的边界，不宣称全应用 ASVS 合规。涉及本次资源隔离的审查参照 [ASVS 5.0.0 V8](https://raw.githubusercontent.com/OWASP/ASVS/v5.0.0/5.0/en/0x17-V8-Authorization.md) 的对象、字段与跨租户授权要求，测试通过不等同于满足整套认证与会话要求。

应先修复 F1—F3，再补齐 F4/G1，并处理 F5。之后按真实旧数据迁移 → 新市场报价/成交 → 停售/停服/恢复 → 调用/结算/退款重新验收，补充相应回归，再更新计划完成状态。
