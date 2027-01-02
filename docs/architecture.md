# 回看架构与变更影响

本文描述当前运行结构。设计新功能或评审模块边界时，参照[目标架构](target-architecture.md)。

已拆出的包与数据责任见[业务领域与代码归属](module-boundaries.md)。分阶段改造、验收和回退见[架构改造清单](architecture-roadmap.md)。

第二轮后端改造见[表级所有权地图](table-ownership.md)和[模块化实施方案](backend-modularization-v2.md)。 参见[模块化单体验收与技术债评估](architecture-acceptance.md)。

以当前工作树的入口、调用关系和测试为依据。部署拓扑见 [README 架构图](../README.md#架构)，计算口径见 [领域说明](domain.md)。下文文件名默认相对 [internal/workbench/](../internal/workbench/)。

## 已确认的运行结构

单个 Go 进程同时提供页面、JSON API 和后台同步。模块 `huikan` 的 [go.mod](../go.mod) 声明 Go 1.23.0，[Dockerfile](../Dockerfile) 用 Go 1.27 构建、Alpine 运行。[compose.yaml](../compose.yaml) 使用 MySQL 8.4，[compose.dev.yaml](../compose.dev.yaml) 用于开发，[compose.public.yaml](../compose.public.yaml) 和 [Caddyfile](../Caddyfile) 提供可选公网入口。

| 边界 | 职责及依赖 |
| --- | --- |
| [main.go](../main.go) | 默认调用 [app.Run](../internal/app/run.go) 读取配置、检查身份库、打开管理员库并管理 HTTP 监听与连接回收，唯一子命令 `migrate-sqlite` 进入离线迁移。 |
| [server.go](../internal/workbench/server.go) | [NewHandler](../internal/workbench/handler.go) 接收两个已打开的库和成员开库函数，组装认证、任务恢复与路由。`service` 持有一个空间的 `*sql.DB`，通过 `sync.Once` 为该空间创建一个 [ingestion.Service](../internal/ingestion/service.go)。 |
| [web.go](../internal/workbench/web.go)、[web/](../internal/workbench/web/) | `go:embed` 固化 HTML、CSS、原生 JS 和本地 markdown-it。`text/template` 为认证页、系统管理页与工作台嵌入同一份页头和基础样式，工作台按身份输出。`auth.go` 分发认证页、受保护的 `/admin` 和会话脚本。改静态资源需重编译。 |
| [internal/strategy/leaps/](../internal/strategy/leaps/) | SPY/VIX 指标、信号、回测和单张期权测算。与持仓、同步和预算共用 [calendar](../internal/calendar/)。 |
| [internal/optionpricing/](../internal/optionpricing/) | `Option` 支持 Call/Put 价格和隐含波动率。压力测试与 PMCC 情景直接引用。两个计算包均无对工作台的反向依赖。 |
| [research_agent/](../research_agent/) | 独立 Python/DuckDB 研究原型。网页版研究工作台已移除，命令行原型和历史文件保留。 |

### 日志与工作台导航

浏览器由 [app.js](../internal/workbench/web/app.js) 管理可用页面与历史链接。空路径进入日志，`#overview` 保留总览。[工作台模板](../internal/workbench/web/index.html) 为各空间输出相同的七个主导航入口，另按权限输出操作与账户菜单。[rewind.css](../internal/workbench/web/rewind.css) 按可用宽度调整间距，手机上将导航排到工具栏下方。详细依赖与回归见[前端清单](frontend-lifecycle.md)。

- [日志与日历](../internal/workbench/web/journal.js) 按服务端交易键定位明细。对 `/api/trades/{id}` 的 PATCH 通过 `X-Trade-Target` 绑定读取时的交易，正文可只发 `note`。手工笔记由 ledger 更新，券商整笔笔记由 review 写入工作空间的 `closing_notes`。读取页面时以可空的 `reviewNote` 区分从未填写和主动清空，原始 `note` 仍随批次返回。换键后无法证明归属的旧备注留作只读核对，从交易列表、搜索与导出中隔离。建表由工作空间 MySQL DDL 完成。旧 SQLite 没有该表时，迁移后沿用批次备注。
- [日线回放](../internal/workbench/web/replay.js) 通过现有行情读取入口的 `sessions=1` 核实交易日，离开日志后中止请求。游客与会员示例回放使用模拟行情。平仓盈亏仍由交易记录计算。
- 交易信号使用报告中的合格窗口与逐日行情。预算与压力测试共享目标张数，二者使用各自的估值点。

### 同日分组复盘

- 绑定真实空间时，在归档索引就绪后通过 [UngroupedExits](../internal/query/review.go) 发现尚无归属的多批次平仓。[TradeApp](../internal/tradeapp/automatic.go) 核对账户、日期和完整批次，调用 [Review](../internal/review/automatic.go) 在空间锁内建组。导入或回填按事务最终结果处理，预览回滚。读取页面不补写分组。旧库、迁移后的新库和新导入使用相同规则。
- 自动组与人工组共用 `review_groups` 和 `review_group_members`。成员是整笔引用，完整组的 `lotIds` 列出原始批次。自动组状态 `auto`、`auto_kept` 对外统一为 `active`，后者暂停跨平仓建议。自动组编号绑定空间、券商平仓键、账户和日期。人工合并或只剩一批时，原自动组转为 `covered`，不占成员位置。解除人工归属且仍符合条件时恢复组名和当前原平仓复盘。删除整笔或改变范围会清理失效的自动组，避免旧组名串入同名新记录。

- 工作台读取 `GET /api/trades` 时，可带 `X-Review-Groups: 1` 和当前空间标识。仅启用分组的本人可写空间能读取未过滤的完整快照。服务在同一可重复读事务中读取批次、有效组和成员引用，检查成员日期。响应的 `trades` 保留原始行，`groups` 不含建议、暂停组、历史或归档证据。不带该请求头时仍返回原数组。
- [交易视图](../internal/workbench/trade_view.go) 通过 `GET /api/trade-view` 返回同一事务的 `transactions`、`closings`、`lots`、`summary`、`overview` 和 `calendar`。`transactions[0].closingRefs` 引用完整平仓，再由 `lotIds` 找原批次。交易日为美东 YYYY-MM-DD，金额为美元，胜率是小数。TradeApp 负责范围与统计，Ledger 负责金额。
- 当前会话须携带唯一 `X-Workspace`。后续查询携带 `X-Trade-Snapshot`，图表用 `?part=chart&symbol=SPY`，回撤用 `?part=drawdown&account=A&from=2026-03-01&to=2026-03-04`。本人可写空间可同源 POST 只读条件 `{"mode":"subset","closingRefs":[]}`，空集合返回零笔。参数无效 400，未授权 401/403，快照或成员失效 409，超限 413，未就绪 503。新客户端不回退到原始接口聚合。
- [分组接口](../internal/workbench/review_groups.go) 只允许管理员原库和成员本人的个人库。会话选库，空间头用于检查旧页面。[当日查询](../internal/tradeapp/day.go) 使用一个只读、可重复读事务，取当日关系与整笔引用，再按券商平仓标识跨日取齐批次。应用账户范围前先核对完整性。缺行权价的旧交易也能保留在原组。页面筛选只影响定位。
- [证据装配](../internal/workbench/review_facts.go) 通过归档反查索引核对当前配置下的券商交易日，按账户、合约、方向复用持仓链和日终快照。Ledger 按完整周期重放，再选当日可建议成员。无法核实时返回原因，未清仓返回核实截止日。GET 没有下载、行情请求或修复写入。分组接口超时为 12 秒，超时或资料未就绪返回 503。
- `membershipVersion` 绑定当前库、范围和归属事实，`reviewVersion` 只随对应组变化。确认建议还校验 `suggestionId` 对应的成员和周期证据。等价重导不会使预览失效。自动组和原平仓同步笔记、评级、标签及组评版本。人工组与成员的复盘分别保存。详见[接口示例](../README.md#分组复盘接口)。
- [交易与成员写入](../internal/tradeapp/commands.go) 和[导入回调](../internal/tradeapp/reconcile.go) 在业务事务开始后先锁当前库的固定行，在同一个 `tx` 读取前像、写入、核对最终结果。只有证据充分且唯一、范围一致、目标空闲时才允许沿用决定。日期修正解除旧归属，冲突时暂停原组，剩余不足两笔时解散并保存只读历史。批次失败或预览回滚也撤销归属、索引和版本变化。
- 既有库按列序检查 `trades_review_date`、`trades_review_closing` 两个查询索引。仅当创建这两个索引遇到 MySQL 1142 权限错误时，记录警告并继续启动。下次打开再查。索引定义冲突、必需表或归档引用补建失败仍阻止发布该空间。旧 SQLite 迁移先复制到空表，运行期绑定服务才创建固定行并按归档主键每 256 行补建索引。同一事务记录进度，覆盖校验通过后才发布服务。管理员在恢复任务前完成，授权调度仅通过 `ExistingWorkspace` 打开已存在的个人库，与登录共用初始化和缓存。故障后重开原库续做。[回退核对](reviews/add-trade-review-groups/acceptance.md) 说明如何单独关闭分组入口。

### 页面与 Agent 的只读入口

外层认证、成员白名单和 HTTP 方法校验在工作台完成。`service.queries()` 用当前空间的数据库构造 [query.Service](../internal/query/service.go)。账户和币种只用于库内筛选。显式指定不可用的风险账户或账户币种组合时，页面返回 403，Agent 返回查询错误。省略账户时沿用各页面的默认选择。

| 入口 | 共用读取路径 | 展示约束 |
| --- | --- | --- |
| `GET /api/trade-view`、本地及授权模型查询、离线复盘、历史卡片 | Workbench 在当前空间用 [readBook](../internal/workbench/trade_view.go) 读取，提交只读事务后交给 TradeApp 按条件选择交易 | 只复用当前快照。日历与总览使用全量，导入、回撤和 Agent 使用命中成员。旧 `GET /api/trades` 保留原始批次与兼容快照 |
| `GET /api/positions`、当前持仓 | [Positions](../internal/query/positions.go) 按目标日取账户快照 | Agent 显示账户级前 12 个合约，页面单独附加同步配置状态 |
| `GET /api/risk`、风险概览 | [Risk](../internal/query/risk.go) 在同一事务读取账户、快照日期和资金调整序列 | 两端共用金额回撤与缺口。压力测试、调仓和预算操作仍在页面 |

[本地快照问答](../internal/agent/snapshot.go) 不生成交易卡片或页面操作。后续模型请求构造历史时排除这类问答。验收见 [TestWorkspaceQueries](../internal/workbench/query_test.go)、TestMySQLWorkspaceQueries、TestTradeModelResults 和 TestMemberIsolation。

### Agent 的授权、历史与证据

- [HTTP 入口](../internal/workbench/agent.go) 从认证上下文取用户，绑定当前空间数据库，丢弃 ask 请求中客户端提供的范围。管理员、普通成员和游客均需授权才能调用模型。成员授权请求还必须携带与当前会话一致的空间标识。示例和游客只能查询模拟账户。
- [游客 Agent](../internal/workbench/guest_agent.go) 仅接受同源 JSON POST 和 `X-Workspace: guest`。打开面板时生成独立的随机页面令牌，后续放入 `X-Guest-Agent`。每页请求串行，最多同时保留 256 页，模型并发上限为每进程 4 个游客问题。离页通知或闲置 30 分钟后失效。查询固定选择模拟库，[临时存储](../internal/agent/guest.go) 在进程内保存近期消息和偏好，不读取或写入共享库的会话表，不与游客统计共用标识。
- 登录用户的[存储](../internal/agent/store.go) 在同一事务内创建或核对会话、追加消息、保存卡片、更新追问范围。历史和范围按用户与会话读取。[打开旧卡片](../internal/agent/cards.go) 时按原消息与序号定位，重新核对交易事实。
- 授权模型路径最多读取最近三轮，再排除持仓与风险快照问答。每次提问最多五轮模型调用，临时引用只在本次工具链有效。[Agent 读取适配](../internal/workbench/agent_trades.go) 由工作台注入，入场日 VIX 取本地记录。模型适配器不执行工具。
- [动作凭据](../internal/workbench/agent_evidence.go) 由服务端生成，进程内最多保留 512 份、10 分钟，绑定空间、会话、问题及有序查询结果。本人可写空间用 `POST /api/trade-view` 和 `{"mode":"exact","proof":"本轮凭据"}` 验证动作，保存时由服务端重新核对，凭据只能保存一次。游客仍按页面保留查询。页面切换或读取失败时不执行跳转。
- 新消息和范围借用现有 JSON 列的 `Version=2`、`Transactions` 和 `Selection`。重开卡片和追问依赖持久化范围与组成摘要，重启后仍可核对。无版本记录仅在原平仓可证实时打开。回退须同时更换服务与内嵌页面并刷新，旧程序只读新消息文字。关闭 `HUIKAN_REVIEW_GROUPS` 后按原平仓统计，组评和底账保留，重新启用后可恢复。
- [边界回归](../internal/workbench/agent_boundary_test.go) 在 SQLite 和临时 MySQL 中模拟范围写入失败，核对整笔回滚、用户隔离、历史裁剪和模型调用次数。

### 预算与压力测试

- [预算读取](../internal/query/budget.go) 在同一读事务内读取最新美元净值、底线和预警输入。POST 只检查账户资格，再由 Risk 写入底线。GET 未设置底线时跳过估值，底线为零仍执行估值。
- 每个候选日单独开启只读事务。[Positions](../internal/positions/store.go) 校验快照账户和日期，Query 按实际日截断归档成交，[Account](../internal/account/store.go) 读取同日美元净值。事务结束后再取行情。所有候选日共用一次请求的 10 秒网络时限，本地读取沿用请求上下文。
- 压力测试保留原目标日与回退原因。预算保留最新净值及目标日诊断，另列最近完整情景。验收见 [SQLite 与 MySQL 单连接测试](../internal/workbench/valuation_query_test.go)。

### 行情请求与排障

| 入口 | 日期、字段与读取顺序 | 写权限 |
| --- | --- | --- |
| Chart | 显示范围内已收盘的完整 OHLC。自定义范围向前预取 10 个自然日，公开行情只额外保留首日前一个交易日，不为预取触发补缺。SPX、XSP 限对应 Cboe 指数，游客和示例日志用模拟值 | 不写库 |
| LookupClose | 预算、压力和 PMCC 自动报价限持仓日。SPY 本空间旧记录优先，再读本空间存价。最新 SPY 才可核实 Yahoo 下一交易日昨收 | 仅真实空间，按日期顺序在一个短事务内保存新鲜有效行。手填、过期和示例不写 |
| History / Research | 从 2000-01-03 起独立检查 SPY 未复权收盘和 VIX。信号按模式读取共享快照，参考截止 2025-12-31。其余模式允许内置值补空 | 仅同步任务通过独立连接池写系统库 signal_daily。研究设置、内置值和过期缓存不入库 |

三者按业务时点与原请求发起时点中较早的美东收盘日裁剪。图表与估值的美股、ETF 缺日按 Nasdaq、Yahoo Finance、Cboe 依次核对。Yahoo 未复权收盘可单独用于估值和信号。Nasdaq 主源保留资产类别切换及窄窗为空后的扩窗。Cboe 股票、指数和 VIX 历史文件按相同采集截止日合并在途下载，各调用方独立裁剪。个人价格和研究参数不进入公开客户端。

[History](../internal/market/history.go) 随服务启动，先读已保存的公共日线，再按纽约交易日历定时同步。无缺口时等到下一次收盘。有缺口、过期回用或读写失败时，从 1 分钟开始退避，最长 15 分钟。收盘与重试取较早时间。个人空间和管理员查询可合并到同一轮同步，示例空间只读已发布快照，游客始终使用内置数据。

[Research](../internal/market/snapshot.go) 并行核对两个序列。SPY 从最近的缺失区间开始，优先取 Yahoo 未复权收盘。小区间依次用 Nasdaq、Cboe 补缺，超过 350 个缺日时先试 Cboe 再分批核对 Nasdaq。VIX 有缺口时取 Cboe 全量文件，仅合并缺日。[写入](../internal/market/history_store.go)在一个事务内分批保存公开值、来源和原采集时间。系统库与个人空间的旧行情互不回填。

公开缓存按来源、标的、请求范围、资产类别、粒度及采集截止日隔离。Nasdaq 与指数保留 30 分钟，Yahoo 和 VIX 保留 10 分钟，Cboe 股票保留 5 分钟。缺口通常 30 秒后可重试。429 按 Retry-After 等待，未指定时等 60 秒。Yahoo 昨收与日线共享限流。在途登记上限 128，最后一个调用方退出时取消上游。各等待者分别受父请求和来源时限约束。

图表和回放使用 `coverage.retryAt`，表示可再次尝试任一允许来源的最早时间。HTTP 502 同时透传顶层 `retryAt`。单个来源受限时，`gaps[].retryAt` 可晚于整次请求的重试时间，服务端仍会跳过冷却中的来源。

以下为合成日志节选，按用途和日期定位。日志不记账户、标的组合、凭据、原始响应或请求地址。

```text
market use=chart feed="Nasdaq" range=2026-03-17..2026-03-19 status=no_data via=network elapsed_ms=2
market use=chart feed="Yahoo Finance" range=2026-03-17..2026-03-19 status=rate_limited via=cooldown elapsed_ms=0
market use=chart range=2026-03-17..2026-03-19 status=partial gaps=1 stale=true
market use=valuation date=2026-03-19 status=read_failed
market use=valuation date=2026-03-19 persistence=failed
```

`via=shared` 是在途合并，`via=cache` 是复用已完成请求。先查逐源结果，再看缺口数和 `stale`。读取异常停止历史回退，保存失败保留计算结果并允许后续重试。旧表没有采集时间，不能据此追溯当时是否已收盘。

### 自动同步与恢复边界

[启动](../internal/app/run.go)先检查[独立恢复状态](../internal/app/schedule_restore.go)。恢复未完成或文件损坏时中止启动。[单实例调度器](../internal/workbench/schedule.go)在启动时和此后每分钟检查到期索引，短重试可提前唤醒。最多四个空间并行，每个空间串行，领取五分钟后可重新发现。退出时取消任务、等待工作协程再关闭成员库。备份恢复及回退见 [README](../README.md#从备份恢复或回退)。

1. [Identity](../internal/identity/schedule.go)按用户状态、角色和当前稳定目录检查生效编号与版本。系统库只存到期索引。业务库先提交候选计划，索引按预期版本生效，两处匹配才可执行。禁用与撤销索引同事务。断开连接在业务库撤销计划，在途响应即使迟到也须丢弃。
2. [Workspace](../internal/workspace/store.go)只打开到期授权对应的既有个人库，复用页面的初始化锁、服务缓存及失败清理。管理员使用原库。后台无需会话，无权切到其他库或重放成员手动任务。
3. [Ingestion](../internal/ingestion/schedule_runner.go)依次处理最新目标和历史缺口。每次外发和提交前复核授权。分项互斥覆盖手动、XML 确认、回填和自动批次，网络等待释放数据库事务和撤销锁。先记尝试与预算，再以同一业务事务写入业务行、范围回执、待补进度和结果。持仓校验快照和结算账户并集，只有快照能证明覆盖。自动历史与手动最近任务分开。

### 数据接入与恢复

[数据接入路由](../internal/workbench/ingestion_http.go) 在会话授权和空间选择后，保留各报表的跟踪类型、成功记录策略与方法限制，把请求交给 [ingestion](../internal/ingestion/) 的 `http_*.go`。个人空间保留原有上传限制。报表锁和后台任务状态归同一空间的服务实例持有。[httpx](../internal/httpx/) 只提供 JSON 响应、HTTP 客户端和代理支持。

- [成交回填](../internal/ingestion/trade_backfill.go) 与[净值回填](../internal/ingestion/nav_backfill.go) 按批次保存进度。管理员启动时调用 `Recover`，先收尾中断的直接运行，再恢复净值回填、成交回填和刷新。
- [净值](../internal/ingestion/nav.go)、[资金流](../internal/ingestion/cash_flow.go)、[持仓](../internal/ingestion/positions.go) 与[结算](../internal/ingestion/settlements.go) 负责各自的券商报表适配。查询数据可用性时从[来源状态](../internal/ingestion/source_status.go) 和[覆盖证据](../internal/ingestion/evidence.go) 入手。

### 启动与存储

1. `Run` 检查 MySQL 配置和 `APP_ORIGIN`。[mysqlstore](../internal/mysqlstore/mysql.go) 校验前缀、后缀及完整库名长度，按库维持单连接池，仅系统库启用 ClientFoundRows。Store.prepare 创建缺少的库、执行嵌入的 DDL。默认前缀为 `huikan_`，可通过 `MYSQL_PREFIX` 修改。
2. [mysql_system.sql](../internal/mysqlstore/mysql_system.sql) 定义系统库的用户、邀请、会话和工作空间。[Identity](../internal/identity/store.go) 在注册事务内建用户和空间、认领邀请、签发会话。改密和禁用与撤销会话一起提交。空身份库初始化前检查遗留库；已有用户时要求恰有一个启用的名为 `dongyu` 的管理员。首次改密前限制访问。
3. 管理员使用后缀 `trades` 的库。成员按系统库随机目录标识延迟打开 `w_<folder>_personal` 或 `w_<folder>_demo`，由 [Workspace](../internal/workspace/store.go) 根据 Identity 返回的会话绑定按库缓存服务。三者共用 [mysql_trades.sql](../internal/mysqlstore/mysql_trades.sql)，[示例初始化](../internal/workspace/demo.go) 由 Workspace 写入版本标记，交给 Ledger、Account 和 Positions 在同一事务写入样例。失败时关闭连接且不缓存服务，重试时重新初始化。
4. 管理员服务在身份登录前绑定原库并收尾中断的按日期请求。仅按当前有效连接恢复范围兼容的净值回填、成交回填和增量任务，连接不可用或来源不明的任务暂停。启动本身有写入和联网可能。启动时不枚举个人库。页面或到期调度首次打开个人空间时以服务端的随机目录绑定该库的 Flex 连接，在同一事务内收尾中断的按日期请求、增量进度和运行历史。已完成、失败和跳过项保留，运行和待执行项暂停，由成员选项重试。收尾失败回滚，关闭新连接并返回 503，下次打开重试。
5. [migrate.go](../internal/migration/migrate.go) 只读打开已停用的 SQLite 源，枚举工作空间，先建 MySQL 结构再事务复制数据，拒绝非空目标。DDL 有隐式提交，数据回滚不能撤销建库建表。复制阶段在系统库连接上使用一个跨库事务，根据嵌入 DDL 的外键顺序写入，逐表核对行数。遇到未识别旧表则回滚数据。

### 请求与权限

浏览器 → `authServer.ServeHTTP` → 会话与当前空间 → 管理员 mux 或 `serveMember` → 业务 handler。认证与管理员管理接口由外层处理。成员的净值、资金上传也有专门分支。仅搜索 `handleAPI` 会遗漏这些入口。

- [auth.go](../internal/workbench/auth.go) 校验 Host，非 GET/HEAD 校验 Origin。公开的 GET `/api/health` 在此前检查身份库连通性，无法证明业务库、同步或行情正常。
- [游客统计](../internal/workbench/usage.go)只在 Host、Origin 验证后接受精确的匿名 POST `/telemetry/guest`，不读取登录 Cookie。游客业务 GET 白名单不变。`/api/admin/usage/` 由现有管理员身份检查保护。[统计包](../internal/guestanalytics/)使用独立的系统库连接池（上限 2），同一短事务写入单次事件及首次确定的浏览器派生编号或未知。事件按序去重并保留 90 天，关联按访问日保留 30 天，到期读取时排除，启动及每小时分批清理。先还原单次访问再筛选，按完整游客编号统计次数、使用天数后分页。单次聚合查询最多处理 50 万条事件，超限明确提示缩短范围。
- [游客入口](../internal/workbench/member.go) 在来源检查后、解析 Cookie 前处理 `/guest`。游客页面不加载会话脚本，[app.js](../internal/workbench/web/app.js) 向 `/guest/api/` 发起不带登录凭证的请求。服务端逐项许可 GET 路径和单独的 Agent POST，固定使用 `OpenGuest` 选择的 `guest` 库。复用业务库表结构，按最近完成的交易日事务更新模拟账本、净值、资金覆盖、持仓及风险底线。买卖点使用本地生成的日线，交易信号只读内置历史行情。开库或更新失败时返回 503，保留原子回滚和下次重试。
- [web/session.js](../internal/workbench/web/session.js) 为相对路径字符串形式的 API 请求附加页面空间。所有 Flex 写请求和切换空间必须携带匹配的 `X-Workspace`。不匹配时返回 409 并要求刷新。始终按会话选库。保存、迁移和删除还要提交读取时的 `X-Flex-Revision`，缺少版本返回 400，过期或同步中返回 409，不自动重放。
- `GET/PUT /api/ibkr/schedule` 只允许当前管理员原库或本人个人库，沿用会话、来源、页面空间和方法校验，拒绝示例、游客、强制改密、查询参数和指定他人。PUT 只接收布尔 `enabled`，要求 `X-Workspace` 和 `X-Schedule-Revision`，开启或更新还要求 `X-Flex-Revision`。确认版本绑定空间、恢复标识、授权和已验证范围。缺版本 400，无权限 403，过期 409，存储不可用 503。无对外执行接口。净值、资金 XML 遇同项忙返回 409，页面须提示稍后主动重交。
- [member.go](../internal/workbench/member.go) 默认拒绝未列入 `memberAllowed` 的业务入口。管理员和个人空间可通过 `/api/ibkr/flex-config` 读取本人连接状态、保存或断开，按日期同步四项报表、更新增量、看覆盖和来源、按本库运行编号重试。同步和回填保留导入标记。仅管理员可 POST `/api/ibkr/flex-config/migrate` 或使用两种历史回填。示例和游客不能读写连接或同步。管理后台不提供成员连接访问。密钥故障禁用在线取数和覆盖配置，保留历史查阅和原有 XML 上传。
- `HUIKAN_PMCC=1` 控制策略页及策略查询。持仓快照导入、同步和读取另有路由。关闭策略页仍需保留这些依赖。

[前端模块与功能下线](frontend-lifecycle.md) 记录 PMCC 模板、样式、页面挂载和请求取消的边界，以及关闭时必须保留的共享能力。

## 核心数据流与验证入口

| 业务 | 数据经过的边界 | 可定位的测试 |
| --- | --- | --- |
| 同日分组 | `/api/review-groups` → [tradeapp](../internal/tradeapp/) → Query、Ledger、Ingestion 提供完整平仓及周期证据，Review 保存决定与组评 | TestReviewGroupFlow、TestReviewGroupsBrowser、TestMySQLReviewConcurrency、TestMySQLReviewUpgrade |
| 手工交易与复盘 | `/api/trades` → [tradeapp](../internal/tradeapp/commands.go) 核对写入目标并协调事务，[ledger](../internal/ledger/) 校验并写入 trades，[review](../internal/review/store.go) 保存或清理平仓笔记、评级与标签 → `listTrades` → 页面合并展示 | TestTradeRating、TestReviewWrites、TestJournalBrowser |
| 自动同步 | [装配及撤销](../internal/workbench/schedule.go) → [系统库授权](../internal/identity/schedule.go) → [计划与回执](../internal/ingestion/schedule.go) → [分项执行](../internal/ingestion/schedule_runner.go) | [授权与补偿](../internal/workbench/schedule_test.go)、[日历](../internal/ingestion/schedule_test.go)、[恢复演练](../internal/app/schedule_restore_test.go) |
| Flex 连接 | [管理员与成员服务工厂](../internal/workbench/handler.go) → [按库绑定和版本控制](../internal/ingestion/flex_config.go) → [独立密钥和空间认证](../internal/ingestion/flex_crypto.go) → 单次任务快照。管理员仅在库内没有记录时可使用旧设置，删除后保留断开记录 | `flex_access_test.go`、`flex_config_test.go`、`flex_retry_test.go` |
| IBKR 成交 | [Flex 下载](../internal/ingestion/flex.go) 或 XML 上传 → [解析去重](../internal/ingestion/trades.go) → [ledger.MatchFIFO](../internal/ledger/matching.go) → `writeIBKRImport` 调用 [ledger.WriteMatches](../internal/ledger/import.go) → 平仓、账户关联与导入历史；增量路径在 `applyIncrementalTrades` 一并保存执行明细及覆盖 | `ibkr_test.go`、`ibkr_refresh_test.go` |
| 同步控制 | [refresh.go](../internal/ingestion/refresh.go) 分阶段执行，[runs.go](../internal/ingestion/runs.go) 读写运行记录，[evidence.go](../internal/ingestion/evidence.go) 对照请求、回执和已保存证据，供缺口与重试展示 | `TestIBKRCoverageSeparatesScopeAndEvidence` |
| 账户与持仓 | 净值和资金报表 → [account](../internal/account/store.go) 按账户币种存取并调整 → 风险与回撤；持仓报表 → [报表适配](../internal/ingestion/positions.go) → [positions](../internal/positions/) 存取 pmcc_position_days 并补合约事实 → 只读列表 | `positions_test.go`、`risk_budget_test.go` |
| 估值 | [riskapp](../internal/riskapp/valuation.go) 通过 [query.Snapshot](../internal/query/snapshot.go) 获取持仓、合约资料与净值 → [market.Store.LookupClose](../internal/market/store.go) 读取同日行情及来源 → [risk](../internal/risk/) 调用定价包生成网格和固定情景 → 浏览器模拟调仓 | `stress_test.go`、`sizing.test.cjs`、`budget.test.cjs` |
| 买卖点链路 | [只读入口](../internal/workbench/trade_chain.go) 校验会话空间、批次与开平侧。[Query](../internal/query/chain.go) 在同一只读事务取账本、评级、标签、日终快照和注入的[归档读取](../internal/ingestion/chain.go)。提交后 [Ledger](../internal/ledger/chain_replay.go) 重放。返回目标日、实际截止日、证据与缺口，区分 closed、open、partial、missing_open。行情另取，不触发导入 | TestTradeChain、TestMySQLTradeChain、TestChainOpenPosition、TestMemberIsolation |
| 行情 | [逐日选源](../internal/market/resolve.go) → [公开采集与缓存](../internal/market/client.go) → 逐日来源、缺口和过期状态。估值保存本空间收盘，Agent 的 ReadVIX 仅读本空间旧记录 | TestMarketCrossEntry、TestCloseAcquisitionAndRestart、TestSharedRequestCancellation |
| 信号 | [History](../internal/market/history.go) 自动补齐系统库 → `leaps.go` 按模式读取快照 → 日历与指标 → 信号、样本和窗口表现 → `web/leaps.js` 和 `web/signal-paths.js` | [同步测试](../internal/workbench/signal_history_test.go)、TestLEAPSPublicHistory、TestMySQLSignalHistory、TestStudyBrowser |
| Agent | [登录入口](../internal/workbench/agent.go) 或[游客入口](../internal/workbench/guest_agent.go) → [agent.Service.Ask](../internal/agent/actions.go) 解析日期、方向、标的和意图 → 本地或已授权模型计划 → 工具查询与执行校验 → 回复、消息卡片及可选页面动作 | `shared_agent_test.go`、`agent_intent_test.go`、`agent_cards_test.go`、`agent_execution_test.go` |

[全局 Agent 的工具循环](../internal/agent/tools.go) 通过 [Model.Round](../internal/agent/service.go) 调用模型。旧复盘助手与 Eino 依赖已移除。全局 Agent 使用 [DeepSeek 流式协议](../internal/deepseek/stream.go)。可选 QuantSkills 由 `trade_review.go` 启动本地 Python，将已筛选平仓通过 stdin 交给嵌入的 `trade_review.py`。标准容器没有安装该 Python 环境。

## 构建与检查范围

已核实的命令见 [AGENTS.md](../AGENTS.md#验证与交付)。[dev.py](../dev.py) 监视根目录 Go 文件、模块文件和 internal 下的源码与嵌入资源，重建临时二进制后重启。发布还需对照 [package-server.sh](../package-server.sh) 的显式文件清单。

- `go test ./...` 是仓库约定的常规入口。部分测试经 `serveAPI` 直接调用业务路由，身份隔离另看 `auth_test.go`、`member_test.go`。注册和示例初始化回滚见 [TestWorkspaceRollback 与 TestMySQLWorkspaceRollback](../internal/workbench/workspace_boundary_test.go)。
- [sqlite_test.go](../internal/workbench/sqlite_test.go) 注册 fixture 驱动，转换部分 MySQL SQL 并使用临时数据库。真实集成测试见 [启动保护](../internal/app/run_test.go) 和 [mysql_test.go](../internal/workbench/mysql_test.go)，要求 `HUIKAN_TEST_MYSQL=1`、`MYSQL_ADDR` 和 `MYSQL_PASSWORD`，会创建随机前缀的库。
- Agent、成员、持仓的浏览器用例由 `HUIKAN_AGENT_TEST_NODE` 控制。独立的 JS 测试与浏览器用例应分开报告。OpenSpec 严格校验只验证规格结构。

## 技术债与建议检查

以下是当前风险及建议的自动化检查，尚未作为统一门禁执行。

| 优先级 | 现有证据与风险 | 建议检查 |
| --- | --- | --- |
| 高 | 入口分散在认证、成员和业务路由。直调 handler 测试可能漏掉越权或空间串用。 | 从 HTTP 最外层跑角色 × 方法 × 空间表驱动测试，覆盖缺头、旧头、同名账户、禁用用户及外部调用次数。 |
| 高 | MySQL 建表脚本只处理新表，SQLite 夹具又会改写 SQL。旧库缺列、冲突更新或受影响行数差异可能漏测。 | CI 用可销毁 MySQL 8.4 检查新建、上一版升级、旧库迁移、重复导入和失败回滚，比较表结构与业务结果。 |
| 高 | 交易列表、Agent、图表共用分组，但日期与范围条件不同。 | 共用匿名样例对比列表、Agent 与统计的笔数及净额，覆盖返佣、零值、拆批、跨年、提前收市和滞后日。 |
| 中 | `service` 使用进程内锁和运行标记，数据库保存恢复进度。进程内互斥无法协调多个副本。每库单连接也可能使嵌套查询等待。 | 加入中断恢复、重复触发、超时和并发导入测试。计划多副本部署前验证同一任务的唯一执行。 |
| 中 | 工作台同包混合 HTTP、SQL 与计算；`web/app.js` 同时处理多个页面。可选 PMCC 仍与工作台同包。 | 检查计算包不反向引用工作台，扫描 embed 与发布清单，验证关闭功能的路由和资产可达性。 |
| 中 | 开发技能及 OpenSpec 配置仍指向 SQLite，容易误导新任务。 | 文档检查核对运行库、相对链接、CLI 路径和架构图，发现冲突时标注来源并人工复核。 |
