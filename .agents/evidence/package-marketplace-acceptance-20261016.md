# 套餐市场与个人定价：实施验收索引

日期：2026-10-16。工作区保留既有未提交改动，不重置、不替用户提交。所有本轮账户、钱包、渠道和公网 HTTPS 上游均为隔离的合成验证资源；未使用真实付费供应商密钥。

## 已实现

- 管理员与普通用户按真实所有者隔离渠道、价格、套餐及凭证；个人渠道不配置平台分组，新自用令牌固定本人单渠道，旧分组授权不扩大。
- 个人完整定价、预览、转换、版本冲突、tombstone 防 ABA、SQLite 竞争回滚后 HTTP409；不写全局价格。编辑器按用户隔离并复用现有业务组件。
- 一渠道多套餐，统一 quota/tokens/time，平台订阅与个人套餐分离。真实端点探测、独立发布/停售/停服、受限平台审核治理含拒审。
- 报价签名与版本核对；钱包、权益、令牌、卖家账本原子提交；幂等购买/退款。V1 完整定价、provider/schema、映射目标、单位、倍率与端点冻结；运行时不回退全局价或其他资金来源。
- primary 权威鉴权；HTTP 与逐 Responses WebSocket 操作拒绝越权模型/端点；停服退款跨实例立即生效；三模式后台结算、过期、争议与历史兼容。
- 统一套餐市场、个人定价、套餐管理、已购权益、脱敏凭证、七语言、账号切换和移动键盘交互。旧格式新写返回410，历史读取/退款/账本保留。

## 核心证据

| 项目 | 实际结果与证据 |
| --- | --- |
| D1 | 用户确认开发期清理历史平台资源；本机相关表实际为0，无需删除，已备份；[盘点及备份校验](package-marketplace-db-d1-inventory-20261016T070229Z.log) |
| 三库迁移 | SQLite GORM3.50.4 / MySQL8.4.11 / PostgreSQL16.15；空库、官方rc44代表数据及本工作区legacy数据升级、两次启动、独立日志库通过；第二次ALTER=0。[完整迁移gate](package-marketplace-db-20261016T070000Z.log) |
| 个人价格与原子交易 | [最终controller/service真实三库](package-marketplace-db-controller-service-final-20261016T072344Z.log)，无跳过；[最终provider表达式/别名/财务矩阵](package-marketplace-db-service-ready3-20261016T074357Z.log) |
| 状态缓存及渠道兼容 | cold/stale缓存不能拒绝合法启用，保存成功后才更新缓存；[最终D5真实三库](package-marketplace-db-channel-cache-d5-20261016T073746Z.log) |
| 购买响应凭证 | owner+order绑定的masked metadata；不返回明文，外人引用失败关闭；[RED→GREEN真实三库](package-purchase-token-response-20261016T075219Z.log) |
| 四方案HTTP | quota固定价、quota表达式、tokens、time：实际HTTPS发布、购买、消费、改价不影响存量、停售继续服务、停服拒绝、退款/账本精确守恒。[两次明确记录的实际调用](package-marketplace-http-20261016T074652Z.log) |
| 两实例与Redis | 实际HTTPS200，每次扣17tokens且钱包/快照不变；A停服/退款后B立即403；恢复、关闭新购保留存量、同SHA重启均通过。[独立双网关证据](package-marketplace-multi-instance-20261016T073708Z.log) |
| HTTP/WS准入 | [真实Gin准入20组](package-runtime-authorization-20261016T070322Z.log)；[真实双端Responses WS逐create撤销](package-websocket-authorization-20261016T071115Z.log) |
| 实际浏览器 | Chrome桌面/390px移动/键盘/个人表达式保存/真实退出及切换账号/实际发布购买/风险确认/完成及权益页面masked凭证入口全部通过。[浏览器结果](package-marketplace-browser.json)，[购买确认](package-marketplace-ui-screenshots/purchase-consent.png)，[购买完成](package-marketplace-ui-screenshots/purchase-completed.png) |
| 构建与回归 | 最终完整 Go 根模块测试、go vet、go build、git diff --check通过；relaykit/tokenkit独立GOWORK=off构建通过。前端typecheck、生产build、17个feature测试、33个受影响文件lint通过。最终完整前端显式forks串行210文件/2418测试通过（343.41秒，exit0），没有修改源码、增加超时或排除用例。[检查记录](package-marketplace-final-checks-20261016.log) |

## 四方案金额守恒

单位为钱包quota，不混作美元/token/秒：

- 购买总额：2,500,000。
- 退款：2,133,785。
- 卖家收入释放：329,593。
- 平台费：36,622。
- `2,500,000 = 2,133,785 + 329,593 + 36,622`。
- 起始买家钱包1,000,000,000，结束999,633,785；不含后续单独UI测试订单。

第一次HTTP日志中已退款DTO的`used_quota=100000`并非实际计费量；实际每次15000、三次45000，可信预退款断言和相应退款/收入计算已在原证据明确说明。后续脚本改为输出预退款计数。

## 真实验证发现并修复的问题

1. capability API把端点显示名当协议键，阻止真实UI草稿保存；改用canonical键。
2. tokens表单发送无意义的有效期；仅保留token模式实际字段。
3. 个人渠道探测错误依赖管理员模型价；独立协议验证，个人诊断日志quota0，平台原价格门槛不变，SSRF/所有权/模型边界不放宽。
4. SQLite并发价格修改的BUSY/LOCKED已完整回滚却返回一般错误；仅真实SQLite typed冲突映射409。
5. 新渠道冷缓存及过期缓存让合法启用直接返回false；状态以primary为准，持久化成功后发布缓存。
6. OpenAI渠道类型与Sora共用导致普通文本模型错误冻结无关task provider；仅纳入声明当前模型或最终映射目标的实际executor，不放宽schema或`u()`校验。
7. 新购返回DTO漏传owned token，成功弹窗没有复制入口；补owner+order绑定的token读取，只返回掩码及名称。
8. 平台套餐创建注入channel字段、tag批量部分提交、统一权益读取格式及凭证归属等边界均有对应回归。

## 明确边界

- 公开HTTPS合成mock不等于真实付费供应商验收；钱包及邮箱是显式fixture，不等于真实充值/邮箱验证。
- 未真实验证最低数据库版本或ClickHouse；无驱动升级或新增版本专属特性。
- 新销售只开放真实可probe并可结算的端点；audio/tasks/moderations/completions/realtime不冒充支持。历史路径保留。
- WS测试使用已鉴权runner，不冒充完整TokenAuth浏览器WebSocket端到端。双网关没有实测并发在途撤销；预留/后台退款状态机有独立测试。
- 只实际验证同snapshot-capable构建重启，rc44不兼容回退在启动前拒绝；没有更旧兼容二进制，不声称异版本回退成功。
- 专用token key-read API已有owner/session检查，但没有单独服务端token step-up scope；验证使用立即密码重新认证，不虚构更强服务端保证，不宣称全应用ASVS合规。
- 全仓前端lint仍有既有无关错误；只声明本次受影响范围lint通过。完整前端早期210文件/2415测试通过；最终增加拒审后默认执行方式出现full-run-only用量日志本地化20秒超时，独立该用例82ms/整文件30例334ms通过。最终 `bun run test --pool=forks --maxWorkers=1 --no-file-parallelism` 全部210文件/2418测试通过，该文件30例315ms；未放宽超时或排除用例，不把未经证实的执行环境根因当结论。

## 运行收尾

浏览器账户的两张UI测试订单已完成实际HTTP停售/停服/退款。同UI订单6由浏览器购买后，追加显式HTTP调用一次，冻结表达式按本地prompt9/completion3计费8，调用不扣钱包；两UI订单共购买1,000,000，退款999,992，卖家7+费用1，退款重放无重复。最终真实HTTP确认钱包999,633,777、订单5/6已退款、套餐9/10已停售且停服；已禁用令牌返回401安全拒绝。[UI购买关联同订单消费及收尾](package-marketplace-ui-http-followup-20261016T080545Z.log)。追加脚本对可选日志字段及过严403预期的失败、登录限流后隔离同二进制受控重启均透明记录，没有再次成功消费或放宽生产策略。

已停止本轮父进程拥有的隔离网关、Cloudflare临时隧道及合成上游；32180/32181端口关闭已验证。不停止或删除既有共享数据库容器，不删除真实业务数据或历史兼容表。

## 审计修复计划本轮复验

套餐市场审计问题修复计划的代码实现与本地自动验收已完成。2026-10-16 最终前端全量为 210 个文件、2419 个测试通过；根模块全量 Go 测试、go vet、根模块与 relaykit 构建、前端类型检查和生产构建均通过。改动的 88 个 TS/TSX 文件通过 lint 和格式检查。SQLite 3.50.4、MySQL 8.4.11、PostgreSQL 16.15 的修复计划 gate 已通过；[完整执行记录](package-marketplace-remediation-execution-20261016.md)和[数据库 gate 日志](package-marketplace-db-20261016T134431Z.log)。

该计划仍未达到全部外部验收条件：没有生产订单/账本/服务事件数据可用于真实历史资金对账，没有真实付费供应方验证及完整 TokenAuth WebSocket 浏览器链路，没有双网关在途撤销实测，也没有支持 F1/v2 的独立 B1 artifact 来完成 B1→B2→B1。以上项目明确保持待验收，不用合成数据或 `v1.0.0-rc.44` 升级测试替代。
