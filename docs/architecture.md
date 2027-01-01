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

- [日志与日历](../internal/workbench/web/journal.js) 按平仓引用合并批次。对 `/api/trades/{id}` 的 PATCH 可只发 `note`。手工笔记由 ledger 更新，券商整笔笔记由 review 写入工作空间的 `closing_notes`。读取页面时以可空的 `reviewNote` 区分从未填写和主动清空，原始 `note` 仍随批次返回。建表由工作空间 MySQL DDL 完成。旧 SQLite 没有该表时，迁移后沿用批次备注。
- [日线回放](../internal/workbench/web/replay.js) 通过现有行情读取入口的 `sessions=1` 核实交易日，离开日志后中止请求。游客与会员示例回放使用模拟行情。平仓盈亏仍由交易记录计算。
- 交易信号使用报告中的合格窗口与逐日行情。预算与压力测试共享目标张数，二者使用各自的估值点。

### 页面与 Agent 的只读入口

外层认证、成员白名单和 HTTP 方法校验在工作台完成。`service.queries()` 用当前空间的数据库构造 [query.Service](../internal/query/service.go)。账户和币种只用于库内筛选。显式指定不可用的风险账户或账户币种组合时，页面返回 403，Agent 返回查询错误。省略账户时沿用各页面的默认选择。

| 入口 | 共用读取路径 | 展示约束 |
| --- | --- | --- |
| `GET /api/trades`、本地及授权模型平仓工具、历史卡片 | [readClosings](../internal/query/closings.go) 按 from、to、asset、side、optionType、account 筛选，由 ledger 计算净额和引用 | 页面保留原始批次及评级、标签和笔记，无筛选时保留待补历史行。Agent 只取完整期权批次，再按引用合并、排名和复核 |
| `GET /api/positions`、当前持仓 | [Positions](../internal/query/positions.go) 按目标日取账户快照 | Agent 显示账户级前 12 个合约，页面单独附加同步配置状态 |
| `GET /api/risk`、风险概览 | [Risk](../internal/query/risk.go) 在同一事务读取账户、快照日期和资金调整序列 | 两端共用金额回撤与缺口。压力测试、调仓和预算操作仍在页面 |

[本地快照问答](../internal/agent/snapshot.go) 不生成交易卡片或页面操作。后续模型请求构造历史时排除这类问答。验收见 [TestWorkspaceQueries](../internal/workbench/query_test.go)、TestMySQLWorkspaceQueries、TestTradeModelResults 和 TestMemberIsolation。

### Agent 的授权、历史与证据

- [HTTP 入口](../internal/workbench/agent.go) 从认证上下文取用户，绑定当前空间数据库，丢弃 ask 请求中客户端提供的范围。管理员、普通成员和游客均需授权才能调用模型。成员授权请求还必须携带与当前会话一致的空间标识。示例和游客只能查询模拟账户。
- [游客 Agent](../internal/workbench/guest_agent.go) 仅接受同源 JSON POST 和 `X-Workspace: guest`。打开面板时生成独立的随机页面令牌，后续放入 `X-Guest-Agent`。每页请求串行，最多同时保留 256 页，模型并发上限为每进程 4 个游客问题。离页通知或闲置 30 分钟后失效。查询固定选择模拟库，[临时存储](../internal/agent/guest.go) 在进程内保存近期消息和偏好，不读取或写入共享库的会话表，不与游客统计共用标识。
- 登录用户的[存储](../internal/agent/store.go) 在同一事务内创建或核对会话、追加消息、保存卡片、更新追问范围。历史和范围按用户与会话读取。[打开旧卡片](../internal/agent/cards.go) 时按原消息与序号定位，重新核对交易事实。
- 授权模型路径最多读取最近三轮，再排除持仓与风险快照问答。每次提问最多五轮模型调用，临时引用只在本次工具链有效。平仓来自 Query，入场日 VIX 取本地记录。模型适配器不执行工具。
- [边界回归](../internal/workbench/agent_boundary_test.go) 在 SQLite 和临时 MySQL 中模拟范围写入失败，核对整笔回滚、用户隔离、历史裁剪和模型调用次数。

### 预算与压力测试

- [预算读取](../internal/query/budget.go) 在同一读事务内读取最新美元净值、底线和预警输入。POST 只检查账户资格，再由 Risk 写入底线。GET 未设置底线时跳过估值，底线为零仍执行估值。
- 每个候选日单独开启只读事务。[Positions](../internal/positions/store.go) 校验快照账户和日期，Query 按实际日截断归档成交，[Account](../internal/account/store.go) 读取同日美元净值。事务结束后再取行情。所有候选日共用一次请求的 10 秒网络时限，本地读取沿用请求上下文。
- 压力测试保留原目标日与回退原因。预算保留最新净值及目标日诊断，另列最近完整情景。验收见 [SQLite 与 MySQL 单连接测试](../internal/workbench/valuation_query_test.go)。

### 数据接入与恢复

[数据接入路由](../internal/workbench/ingestion_http.go) 在会话授权和空间选择后，保留各报表的跟踪类型、成功记录策略与方法限制，把请求交给 [ingestion](../internal/ingestion/) 的 `http_*.go`。个人空间保留原有上传限制。报表锁和后台任务状态归同一空间的服务实例持有。[httpx](../internal/httpx/) 只提供 JSON 响应、HTTP 客户端和代理支持。

- [成交回填](../internal/ingestion/trade_backfill.go) 与[净值回填](../internal/ingestion/nav_backfill.go) 按批次保存进度。管理员启动时调用 `Recover`，先收尾中断的直接运行，再恢复净值回填、成交回填和刷新。
- [净值](../internal/ingestion/nav.go)、[资金流](../internal/ingestion/cash_flow.go)、[持仓](../internal/ingestion/positions.go) 与[结算](../internal/ingestion/settlements.go) 负责各自的券商报表适配。查询数据可用性时从[来源状态](../internal/ingestion/source_status.go) 和[覆盖证据](../internal/ingestion/evidence.go) 入手。

### 启动与存储

1. `Run` 检查 MySQL 配置和 `APP_ORIGIN`。[mysqlstore](../internal/mysqlstore/mysql.go) 校验前缀、后缀及完整库名长度，按库维持单连接池，仅系统库启用 ClientFoundRows。Store.prepare 创建缺少的库、执行嵌入的 DDL。默认前缀为 `huikan_`，可通过 `MYSQL_PREFIX` 修改。
2. [mysql_system.sql](../internal/mysqlstore/mysql_system.sql) 定义系统库的用户、邀请、会话和工作空间。[Identity](../internal/identity/store.go) 在注册事务内建用户和空间、认领邀请、签发会话。改密和禁用与撤销会话一起提交。空身份库初始化前检查遗留库；已有用户时要求恰有一个启用的名为 `dongyu` 的管理员。首次改密前限制访问。
3. 管理员使用后缀 `trades` 的库。成员按系统库随机目录标识延迟打开 `w_<folder>_personal` 或 `w_<folder>_demo`，由 [Workspace](../internal/workspace/store.go) 根据 Identity 返回的会话绑定按库缓存服务。三者共用 [mysql_trades.sql](../internal/mysqlstore/mysql_trades.sql)，[示例初始化](../internal/workspace/demo.go) 由 Workspace 写入版本标记，交给 Ledger、Account 和 Positions 在同一事务写入样例。失败时关闭连接且不缓存服务，重试时重新初始化。
4. 管理员服务收尾中断的 IBKR 直接运行记录，恢复净值回填、成交回填和刷新，再监听 HTTP。启动本身有写入和联网可能。
5. [migrate.go](../internal/migration/migrate.go) 只读打开已停用的 SQLite 源，枚举工作空间，先建 MySQL 结构再事务复制数据，拒绝非空目标。DDL 有隐式提交，数据回滚不能撤销建库建表。复制阶段在系统库连接上使用一个跨库事务，根据嵌入 DDL 的外键顺序写入，逐表核对行数。遇到未识别旧表则回滚数据。

### 请求与权限

浏览器 → `authServer.ServeHTTP` → 会话与当前空间 → 管理员 mux 或 `serveMember` → 业务 handler。认证与管理员管理接口由外层处理。成员的净值、资金上传也有专门分支。仅搜索 `handleAPI` 会遗漏这些入口。

- [auth.go](../internal/workbench/auth.go) 校验 Host，非 GET/HEAD 校验 Origin。公开的 GET `/api/health` 在此前检查身份库连通性，无法证明业务库、同步或行情正常。
- [游客统计](../internal/workbench/usage.go)只在 Host、Origin 验证后接受精确的匿名 POST `/telemetry/guest`，不读取登录 Cookie。游客业务 GET 白名单不变。`/api/admin/usage/` 由现有管理员身份检查保护。[统计包](../internal/guestanalytics/)使用独立的系统库连接池（上限 2），短事务批量写一张表，按序去重，定时分批清理。单次聚合查询最多处理 50 万条事件，超限明确提示缩短范围。
- [游客入口](../internal/workbench/member.go) 在来源检查后、解析 Cookie 前处理 `/guest`。游客页面不加载会话脚本，[app.js](../internal/workbench/web/app.js) 向 `/guest/api/` 发起不带登录凭证的请求。服务端逐项许可 GET 路径和单独的 Agent POST，固定使用 `OpenGuest` 选择的 `guest` 库。复用业务库表结构，按最近完成的交易日事务更新模拟账本、净值、资金覆盖、持仓及风险底线。买卖点使用本地生成的日线，交易信号只读内置历史行情。开库或更新失败时返回 503，保留原子回滚和下次重试。
- [web/session.js](../internal/workbench/web/session.js) 为相对路径字符串形式的 API 请求附加页面空间。`X-Workspace` 非空且过期时服务返回 409；切换空间必须匹配当前值。普通请求缺头时仍按会话选库。
- [member.go](../internal/workbench/member.go) 默认拒绝未列入 `memberAllowed` 的业务入口。允许个人上传 XML 与允许使用服务器 Flex 凭据是两项独立权限。页面隐藏不能代替服务端检查。
- `HUIKAN_PMCC=1` 控制策略页及策略查询。持仓快照导入、同步和读取另有路由。关闭策略页仍需保留这些依赖。

[前端模块与功能下线](frontend-lifecycle.md) 记录 PMCC 模板、样式、页面挂载和请求取消的边界，以及关闭时必须保留的共享能力。

## 核心数据流与验证入口

| 业务 | 数据经过的边界 | 可定位的测试 |
| --- | --- | --- |
| 手工交易与复盘 | `/api/trades` → [ledger](../internal/ledger/) 校验并写入 trades，[tradeapp](../internal/tradeapp/commands.go) 协调 PATCH 和删除事务，[review](../internal/review/store.go) 保存或清理平仓笔记、评级与标签 → `listTrades` → 页面合并展示 | TestTradeRating、TestReviewWrites、TestJournalBrowser |
| IBKR 成交 | [Flex 下载](../internal/ingestion/flex.go) 或 XML 上传 → [解析去重](../internal/ingestion/trades.go) → [ledger.MatchFIFO](../internal/ledger/matching.go) → `writeIBKRImport` 调用 [ledger.WriteMatches](../internal/ledger/import.go) → 平仓、账户关联与导入历史；增量路径在 `applyIncrementalTrades` 一并保存执行明细及覆盖 | `ibkr_test.go`、`ibkr_refresh_test.go` |
| 同步控制 | [refresh.go](../internal/ingestion/refresh.go) 分阶段执行，[runs.go](../internal/ingestion/runs.go) 读写运行记录，[evidence.go](../internal/ingestion/evidence.go) 对照请求、回执和已保存证据，供缺口与重试展示 | `TestIBKRCoverageSeparatesScopeAndEvidence` |
| 账户与持仓 | 净值和资金报表 → [account](../internal/account/store.go) 按账户币种存取并调整 → 风险与回撤；持仓报表 → [报表适配](../internal/ingestion/positions.go) → [positions](../internal/positions/) 存取 pmcc_position_days 并补合约事实 → 只读列表 | `positions_test.go`、`risk_budget_test.go` |
| 估值 | [riskapp](../internal/riskapp/valuation.go) 通过 [query.Snapshot](../internal/query/snapshot.go) 获取持仓、合约资料与净值 → [market.Store.SessionClose](../internal/market/store.go) 读取同日行情及来源 → [risk](../internal/risk/) 调用定价包生成网格和固定情景 → 浏览器模拟调仓 | `stress_test.go`、`sizing.test.cjs`、`budget.test.cjs` |
| 买卖点链路 | [只读入口](../internal/workbench/trade_chain.go) 校验会话空间、批次与开平侧。[Query](../internal/query/chain.go) 在同一只读事务取账本、评级、标签、日终快照和注入的[归档读取](../internal/ingestion/chain.go)。提交后 [Ledger](../internal/ledger/chain_replay.go) 重放。返回目标日、实际截止日、证据与缺口，区分 closed、open、partial、missing_open。行情另取，不触发导入 | TestTradeChain、TestMySQLTradeChain、TestChainOpenPosition、TestMemberIsolation |
| 行情 | [Market](../internal/market/quotes.go) 按标的和区间缓存日 K，指数使用 Cboe，美股与 ETF 使用 Nasdaq 和 Yahoo 回退。买卖点在两者均无可用日 K 时再请求 Cboe，单独缓存，不用于估值。估值持久化只写当前非示例空间。Agent 通过 ReadVIX 只读本地导入值 | [spy_test.go](../internal/workbench/spy_test.go) |
| 信号 | `leaps.go` 整合 [Market 本地日线](../internal/market/store.go)、内嵌 `spy_vix_daily.csv` 和[公共行情快照](../internal/market/snapshot.go) → 日历与指标 → 信号、样本和窗口表现 → `web/leaps.js` 和 `web/signal-paths.js` | [leaps_test.go](../internal/strategy/leaps/leaps_test.go)、TestStudyBrowser |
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
| 高 | 交易列表与 Agent 分别展示批次和整笔平仓；不同页面的日期来源也不同。 | 共用匿名样例对比列表、Agent 与统计的笔数及净额，覆盖返佣、零值、拆批、跨年、提前收市和滞后日。 |
| 中 | `service` 使用进程内锁和运行标记，数据库保存恢复进度。进程内互斥无法协调多个副本。每库单连接也可能使嵌套查询等待。 | 加入中断恢复、重复触发、超时和并发导入测试。计划多副本部署前验证同一任务的唯一执行。 |
| 中 | 工作台同包混合 HTTP、SQL 与计算；`web/app.js` 同时处理多个页面。可选 PMCC 仍与工作台同包。 | 检查计算包不反向引用工作台，扫描 embed 与发布清单，验证关闭功能的路由和资产可达性。 |
| 中 | 开发技能及 OpenSpec 配置仍指向 SQLite，容易误导新任务。 | 文档检查核对运行库、相对链接、CLI 路径和架构图，发现冲突时标注来源并人工复核。 |
