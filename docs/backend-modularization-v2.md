# 第二轮后端模块化改造方案

2026-12-26 · 第 0～3、5～7 批已完成，第 4 批暂缓 · [表级所有权地图](table-ownership.md) · [第一轮清单](architecture-roadmap.md) 参见[模块化单体验收与技术债评估](architecture-acceptance.md)。

**第 1 批已完成评级与标签迁移。** [tradeapp](../internal/tradeapp/commands.go) 协调跨域事务，[Review](../internal/review/store.go) 独占两张活跃表的写入。

**第 2 批已完成行情迁移。** [Market](../internal/market/) 负责行情存取、请求、回退、来源与缓存。两处工作台写入例外已删除。

**第 3 批已完成账户、持仓与风险读取边界收拢。** [Query](../internal/query/) 在当前空间组装只读数据，[riskapp](../internal/riskapp/valuation.go) 协调估值与行情。

**第 4 批 Strategy/PMCC 暂缓，第 5 批 Agent 与模型适配已完成。** [Agent](../internal/agent/) 负责会话、记忆、范围、卡片与工具执行。工作台按空间注入本地能力和可选的 [DeepSeek 适配器](../internal/deepseek/)。PMCC 的代码、开关和写入例外保持原状。

**第 6 批已完成身份与空间迁移。** [Identity](../internal/identity/) 管理身份库 4 张表。[Workspace](../internal/workspace/) 从会话绑定选择成员库并协调示例初始化。移除 18 处写入例外，剩余 PMCC 4 处、旧复盘 4 处、研究原型 2 处。38 张表均有归属登记。SQLite 与独立 MySQL 8.4 均验证了注册及示例初始化失败回滚、重试与重复打开，成员浏览器回归通过。

**第 7 批已完成基础设施与装配迁移。** [app](../internal/app/) 负责进程配置与生命周期，[mysqlstore](../internal/mysqlstore/) 执行分库建表，[migration](../internal/migration/) 负责离线复制。workbench 纳入依赖检查。Ingestion 的路由与上报策略位于 [HTTP 适配层](../internal/workbench/ingestion_http.go)，事务和任务状态由 Ingestion 管理，恢复和后续请求复用同一管理员实例。

在独立 MySQL 8.4 上验证了旧库启动保护、最后一个成员库出现未知旧表时的跨库回滚、直接重试、非空目标拒绝和成员会话恢复。合成样本覆盖 4 个库、109 行。38 张表均有登记，31 张表直接由责任领域写入，仍有 10 处已登记写入例外，详情见[所有权地图](table-ownership.md)。

## 1. 起点与完成条件

基线为 `97490b6` 加当前工作区已有改动，单独检出该提交不能还原本次盘点。第 0 批盘点时 `internal/` 下非测试 Go 源码共 105 个文件、17,358 行，其中 workbench 有 48 个文件、10,355 行。统计包含空行、注释与保留代码。判断迁移完成以调用关系、数据归属和回归证据为准。

| 第 0 批起点与代码入口 | 第二轮完成条件 |
| --- | --- |
| [依赖检查](../internal/architecture/dependencies_test.go) 限制独立包，跳过 workbench | 装配层可依赖模块入口。新增业务实现不能借同包自由访问工作台状态，架构测试包含违规反例 |
| [交易处理](../internal/workbench/server.go) 同时做 HTTP、引用解析及评级与标签写入 | handler 只处理协议、授权上下文和错误映射。业务写入位于责任方，跨域提交由用例控制 |
| [行情持久化](../internal/workbench/pmcc_scenario.go) 与 [日线导入](../internal/workbench/leaps.go) 分散在策略文件 | 关闭任一策略，行情存取、风险估值和 Agent 的 VIX 查询仍按原口径工作 |
| 原 [Agent 入口](../internal/workbench/agent.go) 持有对话 SQL，[工具执行](../internal/agent/tools.go) 曾与工作台耦合 | Agent 拥有其五张表，业务证据由授权范围内的只读能力提供。模型可用替身测试 |
| [Query](../internal/query/) 已统一平仓、持仓和风险概览，仍存在跨表读取 | 只读联查有明确消费者、输入范围和一致性要求。写路径不经 Query，跨领域读不扩大权限 |
| 身份库与业务库分离，示例初始化仍有跨域直接写入 | 选库只依据会话。所有业务表有唯一写入责任方，离线迁移、初始化等例外逐项登记并验证 |

保留单 Go Module、单服务进程、同源前端、MySQL 分空间和现有部署方式。第二轮不要求新建数据库、重命名历史表、引入消息队列或恢复旧复盘助手。永久下线遵循[独立流程](frontend-lifecycle.md)。

## 2. 目标依赖与事务

下图是建议的调用方向。每条业务路径按需装配，图中的用例可以是已有模块中的函数。

```mermaid
flowchart TD
    App["app · 进程装配"] --> HTTP["workbench · HTTP 适配"]
    App --> Storage["mysqlstore · 连接与建表"]
    App -->|离线命令| Migration["migration"] --> Storage
    HTTP --> Identity["Identity · 解析会话"]
    Identity --> Space["Workspace · 绑定本次访问的数据库"]
    Space --> Commands["交易、报表、预算等用例"]
    Space --> Query["Query · 页面与工具只读查询"]
    Space --> Agent["Agent · 本地执行与授权模型"]
    Agent --> Query
    Agent --> Model["model · 消息与工具调用"]
    Space --> Adapter["deepseek · 按权限注入"]
    Adapter --> Model
    Commands --> Ledger["Ledger"]
    Commands --> Review["Review"]
    Commands --> Ingestion["Ingestion"]
    Ingestion --> Ledger
    Ingestion --> Positions["Positions"]
    Ingestion --> Account["Account"]
    Query --> Ledger
    Query --> Positions
    Query --> Account
    Query --> Risk["Risk"]
    Commands --> Risk
    Commands --> Strategy["Strategy"]
    Strategy --> Market["Market"]
    Commands --> Valuation["riskapp · 预算与压力测试"]
    Valuation --> Query
    Valuation --> Risk
    Valuation -->|注入同日行情| Market
```

- **选库**。Identity 确认访问主体及空间，Workspace 打开对应库。请求只能携带库内筛选条件。空间切换后拒绝旧页面请求，不允许模块根据客户端传值自行连接业务库。
- **写入**。表的责任方维护写 SQL、校验和版本兼容。调用方传入明确参数。只有确实跨模块的写入才需要共享事务，事务内统一传递同一个 `*sql.Tx`。连接池上限为 1 时，事务内再向原池申请连接会阻塞。
- **读取**。单域读取优先使用所属包函数。只读报表可在 Query 直接联表，保留字段及关联键契约。需要同一快照的多步读取使用同一个读事务。行情下载、模型调用和长时间计算放在数据库事务外。
- **依赖**。纯函数直接调用。仅在外部服务、需要替换的读取能力或可能出现循环依赖的位置，由调用方定义小接口。Risk 和 Strategy 的行情依赖放在用例层，纯估值函数只接收确定的输入。
- **防止循环**。Ingestion 已依赖 Positions。持仓补合约所需的成交读取可由装配层注入，或由专用查询传入合约事实。不要让 Positions 再导入 Ingestion。Ledger 删除返回引用清理条件，由用例调用 Review，两个领域无需互相导入。

### 需要显式保留的联查

| 读取用途 | 当前入口 | 决策与验证 |
| --- | --- | --- |
| 交易列表、评级与标签、账户筛选 | [query/closings.go](../internal/query/closings.go) | 保留 Query 联查。按 is_closing 和 ref_id 区分引用，账户映射缺失时不混入指定账户 |
| 风险概览中的未报送账户 | [query/risk.go](../internal/query/risk.go) | 保留只读投影，列明策略腿与归档成交关联。移除策略表前先替换或明确撤销提示 |
| 持仓账户列表与合约补全 | [query/positions.go](../internal/query/positions.go)、[positions/executions.go](../internal/positions/executions.go) | 账户候选由只读查询提供，合约合并规则留在 Positions。保留同账户、同合约和实际快照日上限 |
| 估值日净值与预算账户 | [query/snapshot.go](../internal/query/snapshot.go)、[query/budget.go](../internal/query/budget.go) | Account 在持仓读事务中按账户、币种和实际日读取净值。Query 按账户及日期关联预算候选。实际日、原目标日、币种及缺口须可复核 |

## 3. 分批实施与验收

每批独立提交并保留可回退构建。下列测试名是现有回归入口，新增验证项需随对应实现补齐。当前已完成基线检查和第 1 批。

| 批次 | 变更范围及产物 | 验收证据与回退触发条件 |
| --- | --- | --- |
| 0 · 基线 | 已完成 38 表地图、DDL 完整性、写入归属和历史例外检查 | 复制一条违规写入能导致测试失败。缺表、重复归属、新增无说明例外均阻断合并 |
| 1 · Review | 已迁入评级、标签的保存与清理。保留交易删除用例和 Query 联查。旧偏好、规则及会话独立保留 | TestTradeRating、TestClosingAggregation、TestAgentTurnCards。[TestReviewWrites 和 TestMySQLReviewWrites](../internal/workbench/review_write_test.go) 覆盖同名引用隔离、删除首批与末批、修改与删除故障回滚。引用或用户标记改变即回退 |
| 2 · Market | 已迁入 market_closes 存取、leaps_daily 导入和查询、行情请求与缓存。策略保留信号和估值规则 | TestStressFallbackUsesPersistedSession、TestLEAPSImportAndResearchAPI、TestReadVIXKeepsHistoricalClosingDates。[TestSPYCloseSourcePriority 与 TestMySQLMarketStore](../internal/workbench/spy_test.go) 覆盖来源替换、分列导入和示例禁写。日期错配、来源丢失即回退 |
| 3 · Account、Positions、Risk | 已将预算与压力测试取数编排移至 riskapp，回退规则仍由 Risk 决定。保留页面与 Agent 共用查询 | TestBudgetLatestCompleteSession、TestBudgetFixedShocks、TestSnapshotZeroAndMissing、TestWorkspaceQueries、[TestValuationQueries 与 TestMySQLValuationQueries](../internal/workbench/valuation_query_test.go)。缺数被当作空仓、目标被覆盖或金额变化即回退 |
| 4 · Strategy（暂缓） | 拆出 strategy/pmcc 的档案、腿归属、滚仓、残值、情景。依赖第 2、3 批。共享快照与结算存取留在原责任方 | TestPMCCOffline、TestPMCCPositionImportUpdatesExistingStrategy、TestPMCCBrowser。开关关闭后持仓导入、风险或 Agent 查询受影响即回退 |
| 5 · Agent 与模型适配 | 已迁会话、记忆、范围、卡片、意图与工具执行。模型通信独立，保留授权判定、历史裁剪和证据验证 | TestAgentIsolation、TestTradeModelResults、TestAgentOptionModel、TestAgentTurnCards、[TestAgentBoundaries 和 TestMySQLAgentBoundaries](../internal/workbench/agent_boundary_test.go)。普通成员或未授权请求外部调用次数必须为零。引用漂移或数据越界立即停止发布 |
| 6 · Identity 与 Workspace | 已迁入注册、会话、邀请及撤销事务。工作台保留 HTTP 安全检查，空间组件持有选库和 seedDemo 编排，业务写入通过领域接口 | TestInviteOnlyAuth、TestMemberIsolation、TestMemberBrowser、[TestWorkspaceRollback 与 TestMySQLWorkspaceRollback](../internal/workbench/workspace_boundary_test.go)。跨用户同 ID 串读、过期页面仍能写入即停止发布 |
| 7 · 基础设施与装配 | 已收拢 MySQL 连接、建库及离线迁移，区分领域 DDL 责任与执行顺序。收紧 workbench 依赖。核对 Ingestion 的 HTTP 适配、任务恢复与事务边界 | TestMySQLStartup、TestHandlerRecovery、TestMySQLMigration、TestMySQLIngestion、TestMySQLWorkspaceQueries、TestReportLockScope、TestInterruptedRuns。旧库校验、恢复或幂等失败即回退 |

第 5 批通过 Query 和 Market 读取业务证据，不依赖第 4 批的策略迁移。第 6 批涉及所有入口，单独发布并保留原授权用例。

## 4. 第一批实施单 · Review

**范围**仅覆盖 [patchTradeReview 与 deleteTrade](../internal/workbench/server.go) 中的活跃复盘写入，以及 [ledger.Delete](../internal/ledger/store.go) 返回的清理条件。保留现有请求格式、响应码、评级取值、标签去重行为和表结构。

1. 在 Review 定义显式引用类型，包含整笔平仓标识或手工交易 ID。引用从当前库的交易记录解析，不能直接采信客户端传入的平仓标识。
2. 新增 Review 事务内写入和清理函数。保留未提交字段、显式清空和非法输入之间的区别。沿用现有标签规则，禁止把评级和标签写入拆成两次独立提交。
3. 将交易删除流程从 HTTP handler 抽为用例。事务内先调用 Ledger 删除，仍有其他批次时结束，最后一批才调用 Review 清理。任一错误向外返回，由同一事务统一回滚。
4. 在临时库构造手工交易与同笔平仓的两个批次，验证同名引用隔离、删除首批保留标记、删除末批清理标记。注入清理失败，重新读库确认交易及两类标记均保持原状。
5. 核对页面与 Agent 返回的交易、金额、引用和旧卡片，删除迁移完成的旧 SQL 及其架构例外。回退时恢复原构建，无需数据反迁移。

**完成定义**

两个活跃复盘表的业务写 SQL 只存在于 Review。Query 保持只读，Ledger 无需导入 Review，工作台不再拼接复盘表写 SQL。旧助手依然不可访问。

## 5. 如何防止边界退化

[架构检查](../internal/architecture/) 已接入 go test。当前例外及静态分析边界见[所有权地图](table-ownership.md)。

- [x] 校验两份 MySQL DDL 的表名、库类型、主键与登记清单。直接读取所有权地图作为登记源，避免维护两套独立名单。
- [x] 用 Go AST 解析常量字符串与 SQL 拼接，覆盖 Exec、Prepare、Query 及事务变体。识别 INSERT、UPDATE、DELETE、REPLACE、DDL。动态表名和无法解析的写入单独报告，人工核对，不能凭关键词扫描宣称完全覆盖。
- [x] 现存跨域写入例外按文件、函数、表、操作和退出批次登记。离线迁移单独审查。禁止以整个 workbench 包作为 SQL 豁免范围。
- [x] [读取边界检查](../internal/architecture/reads_test.go) 覆盖 Account、Positions、Risk、riskapp 及对应工作台入口。跨域联查留在 Query。
- [x] 仅 app 可以直接导入工作台。为 Query 写操作、纯计算依赖网络及业务包借共享包反向依赖添加反例。HTTP 装配与纯领域规则分别检查。
- [ ] 每批记录常规跨域写入位置数、剩余例外、未登记表数和实际回归结果。目标为未登记表 0、未解释写入 0、静默越权 0。文件数与行数只用于发现职责集中。

## 6. 验证与回退

实施前记录候选构建、可回退构建、DDL 版本与功能开关。以同一组合成数据分别运行基线和候选，比较平仓引用与净额、快照日期、风险覆盖、任务状态及权限结果。不要将真实交易、密钥或模型请求内容附在变更记录中。

| 验证层次 | 执行方式 |
| --- | --- |
| 每批运行代码 | 先检查测试环境变量，执行 `go test ./internal/architecture -count=1`、`go test ./... -count=1`、`go vet ./...` 和 `gofmt -l main.go internal` |
| SQL 或事务 | 在显式指定的可销毁 MySQL 8.4 实例运行 `go test ./internal/app ./internal/workbench -run '^TestMySQL' -count=1 -v`，核对测试确实执行。SQLite 夹具另跑，不能代替 MySQL |
| 并发、权限、模型 | 相关包运行 `go test -race`，使用模型替身核对请求次数及范围，浏览器测试另行启用。覆盖管理员、成员、示例和切换后的旧页面 |
| 构建与规格 | 解压发布包后独立构建，核对嵌入资源。修改正式规格后执行 `openspec validate --all --strict`。健康接口与目标功能分别检查 |

纯代码批次优先回退构建。涉及同步时先确认运行记录和检查点，避免恢复后重复执行。涉及结构变化时先验证旧版本可读取新结构，采用兼容扩展、迁移校验、切换读取、最后清理的顺序。删表、删列、清理历史与业务语义变更另立变更，验证备份恢复后再实施。
