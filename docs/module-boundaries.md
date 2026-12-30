# 回看业务领域与代码归属

单个 Go 服务、一个 Go Module、同源前端和 MySQL 工作空间分库保持不变。下表的「领域责任」用于决定新需求归属。「已迁入的代码」列出当前独立包中的能力。表名、路由和文件前缀不决定领域归属。

第二轮后端改造见[表级所有权地图](table-ownership.md)和[模块化实施方案](backend-modularization-v2.md)。

## 基础设施与启动

- [app](../internal/app/) 读取环境和本地配置，选择服务或迁移命令，校验身份库后再打开管理员库。工作台只接收数据库和成员连接工厂。
- [mysqlstore](../internal/mysqlstore/) 管理驱动、连接池、库名与 DDL 执行顺序。各领域按[表级地图](table-ownership.md)负责字段、索引和升级兼容性。
- [migration](../internal/migration/) 只读打开旧 SQLite，复用 Workspace 库名规则和 mysqlstore 的建表顺序。离线命令不会启动 HTTP、生成初始管理员或恢复后台任务。

## 业务地图

路径相对 [internal](../internal/)。每行最后一列的文件均在 [workbench](../internal/workbench/) 内。

| 领域与入口 | 领域责任与数据所有权 | 已迁入的代码 | 留在工作台的调用与存储 |
| --- | --- | --- | --- |
| [Identity](../internal/identity/) | 用户、邀请、会话、空间授权 | 管理员初始化、凭据、注册、改密、禁用与会话撤销、空间切换 | auth.go 保留请求来源、限流、Cookie、权限与响应映射 |
| [GuestAnalytics](../internal/guestanalytics/) | 单次游客访问事件、时序、汇总和到期清理 | 仅操作系统库 guest_events，不依赖登录会话和交易库 | usage.go 负责匿名事件接收、限流和管理员查询参数，auth.go 区分访问权限 |
| [Workspace](../internal/workspace/) | 成员库绑定、游客库、服务生命周期、demo_seed | 校验成员随机标识，按库缓存服务，在事务内初始化示例。仅游客库随交易日更新，调用 Risk 设置模拟底线 | member.go 分别维护游客和成员白名单，连接工厂由 app 注入 |
| [交易账本](../internal/ledger/) | 成交、配对批次、平仓事实、已实现盈亏 | 交易校验与写入、FIFO、冲突处理、批次聚合、平仓引用与盈亏 | server.go 处理交易写入 |
| [交易复盘](../internal/review/) | 券商整笔笔记、评级与标签 | 笔记和评级校验、标签去重、按引用保存与清理 | server.go 负责 HTTP 解码和错误映射，tradeapp 协调写入 |
| [持仓](../internal/positions/) | 日终快照与合约事实，包括 pmcc_position_days | 按账户及报表日存取快照、合约事实合并、冲突与日终估值 | positions.go 处理 HTTP |
| [账户表现](../internal/account/) | 分账户和币种的净值、资金流、调整后权益 | 账户币种列表、事务内单日净值、资金流存取、币种校验、资金调整序列 | ibkr_drawdown.go 关联回撤与交易 |
| [风险](../internal/risk/) | 预算配置、回撤预警、压力情景、模拟调仓 | 预算底线写入、回撤预警、持仓组合、压力曲线、热力图、固定情景与日期回退 | risk.go、stress.go、risk_budget.go 处理 HTTP 与依赖装配，web/sizing.js 模拟调仓 |
| [数据接入](../internal/ingestion/) | 外部报表、任务、回执、覆盖证据及重试 | Flex 下载、XML 解析、导入事务、覆盖核对、回填、重试与恢复 | ingestion_http.go 绑定导入与同步路由，handler.go 只在管理员启动时调用恢复 |
| [交易策略](../internal/strategy/leaps/) | 策略参数、信号、回测、腿配对与残值 | LEAPS 指标、信号、样本和期权测算 | leaps.go 加载行情，pmcc*.go 仍承载 PMCC 策略 |
| [智能助手](../internal/agent/) | 会话、工具计划、证据、卡片与页面动作 | 会话持久化、偏好、意图解析、工具执行、引用与卡片核验、模型授权 | agent.go 绑定用户与空间，guest_agent.go 隔离各页面，trade_review.go 提供本地 Python 适配 |
| [市场行情](../internal/market/) | 行情事实、指标、来源及时效 | 收盘价和 SPY/VIX 日线存取、CSV 解析、行情请求、缓存与 VIX 历史 | spy.go 适配 HTTP，market.go 装配客户端，leaps.go 组合内嵌数据与策略输入 |

[模型消息](../internal/model/) 定义对话和工具调用的数据结构。[DeepSeek](../internal/deepseek/) 负责 HTTP、流式解析、工具参数分片。Agent 定义单轮调用接口，通过工作台注入实现。模型适配器无法访问工作台数据库，工具调用与页面动作由 Agent 校验。

[交易日历](../internal/calendar/) 提供日期区间、交易日与纽约收市规则。[期权定价](../internal/optionpricing/) 提供价格和隐含波动率。两者只依赖标准库。独立研究原型保留在 [research_agent](../research_agent/)，不注册生产路由。

## 页面与 Agent 共用的查询

[query](../internal/query/) 是只读应用层。工作台将会话已经选定的数据库传给 `query.New`，查询只依赖 ledger、positions、account、risk 和 calendar，不读取请求头、切换数据库、调用模型或触发同步。交易写入、笔记、评级、标签和风险预算设置仍由各自写入路径负责。

## 依赖与写入规则

- app 负责进程装配，workbench 负责 HTTP 装配。只有 app 可以直接导入 workbench。优先在拥有规则的包内实现计算，调用方传入明确的数据。避免把服务、HTTP 请求或数据库连接传入纯计算。
- 登录会话决定空间和业务库，券商账户仅在该库内筛选。管理员、个人和示例权限分别校验。页面和 Agent 使用同一授权范围，工具结果与页面动作分开。游客 Agent 只查固定模拟库，使用独立的页面临时记忆。所有角色使用外部模型前都需要授权。
- 每类数据由所属领域维护。交易、持仓和预算的写入分别归 ledger、positions 和 risk。ingestion 维护导入历史并协调各领域写入，[tradeapp](../internal/tradeapp/) 协调交易删除与复盘更新，Review 独占券商整笔笔记、评级和标签写入。手工笔记由 Ledger 写入。导入用例以同一个事务写执行、配对、账户关联和覆盖，保留预览回滚与两种冲突处理。
- 允许专用只读查询跨表。例如预算通过账户和报表日关联净值与持仓，再检查行情完整性。结果分别保留目标日、实际日及缺口。禁止把缺数填成空仓或零金额。
- Market 只依赖 calendar 和 httpx。公开行情缓存按客户端共享，工作空间的收盘价、CSV 和 VIX 只从当前库读取。Agent 核对入场日时仅用本地 VIX，研究导出沿用调用方的只读事务。
- 策略读取通用事实。关闭 PMCC 时仍须能导入和查询持仓、计算风险。保留旧表名与持仓 API。
- 跨包的新依赖需要在架构测试中明确允许。旧包内的调用仍需代码审查，包检查无法证明 SQL 所有权或授权正确性。

ingestion 通过 ledger 配对并写入平仓，通过 positions 保存快照与合约，通过 account 保存净值与资金流。日历和 HTTP 工具分别由 calendar 和 httpx 提供。持仓导入不依赖策略开关。

[riskapp](../internal/riskapp/valuation.go) 是估值用例层。它从 Query 获取持仓、预算与候选日期，调用 Risk 决定回退与估值，通过工作台注入的函数读取同日行情。行情可能写入收盘价，因此始终在 Query 的只读事务结束后请求。示例空间的 SPY 继续使用模拟价格。

运行 `go test ./internal/architecture` 检查业务包依赖、表归属与 SQL 写入例外。完整回归使用 `go test ./...`。

## 从需求定位改动

| 需求 | 先改哪里 | 回归重点 |
| --- | --- | --- |
| 调整交易所休市规则 | calendar | 跨年、提前收市、策略样本及预算目标日 |
| 新增券商字段 | 接入适配器，再由事实所属领域决定模型 | 历史快照、重导、配对、预览回滚 |
| 修改预算预警 | risk | 资金进出、缺日、阈值与实际数据日 |
| 添加策略 | strategy 下独立包 | 禁用后通用业务仍可用 |
| 新增 Agent 查询 | 所属领域提供查询，再接入 agent | 同范围页面结果、引用、权限和历史卡片 |

进一步迁移按[改造清单](architecture-roadmap.md)逐项验收。其余跨域查询、模型执行和存储仍以[运行结构](architecture.md)及[业务口径](domain.md)为准。变更领域边界时同步更新此表。
