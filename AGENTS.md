# 复盘工作台（回看）

Go 同源服务，管理美股期权平仓、IBKR 账户数据、风险情景与工作台 Agent。
从仓库根目录执行命令。先看 `git status --short`，保留已有改动及未跟踪文件。

## 按任务加载上下文

1. 修改应用时先读 [huikan-development](.agents/skills/huikan-development/SKILL.md)。
   该技能及 [OpenSpec 配置](openspec/config.yaml) 中的 SQLite 描述已过时。
   当前运行库是 MySQL，SQLite 只用于旧库迁移和测试夹具。
2. 查入口、调用链、存储和部署，按需读 [架构](docs/architecture.md)。
   改金额、日期、账户、配对或 Agent 查询，先读 [领域口径](docs/domain.md) 对应小节。
3. 查 [正式规格](openspec/specs/) 中相关场景，再对照实现与同目录测试。
   [变更提案](openspec/changes/) 可能只实现了一部分。归档、原型和提案不能单独证明上线。
   若规格与实现不符，说明差异和影响，区分修复与产品决策。
4. 启动、Flex Query 字段、部署及可选组件按需查 [README](README.md)。
   不要为理解代码加载真实账本、账户报表、密钥或整个归档。
5. 用户要求为 OpenSpec 变更设计技术方案、评审架构或复审时，使用 [tech-review](.agents/skills/tech-review/SKILL.md)。
   复用 `docs/reviews/` 下对应的评审稿与 LikeC4 模型。分别记录技术建议、用户决定与实施授权。

## 从改动点找代码

先按[业务领域与代码归属](docs/module-boundaries.md)定位已拆出的包。下表路径相对 [internal/workbench/](internal/workbench/)。同包文件按职责划分。

| 任务 | 先读 | 再核对 |
| --- | --- | --- |
| 页面生命周期与下线 | [依赖清单](docs/frontend-lifecycle.md)、`web.go`、`web/page.js` | `web/pmcc.js`、`web/charts.js`、`pmcc.browser.cjs` |
| 路由、身份与空间 | `auth.go`、`member.go` | [身份](internal/identity/)、[空间](internal/workspace/)、`server.go`、`web/session.js` |
| 启动、库结构、旧库导入 | [启动](internal/app/run.go)、[连接与 DDL](internal/mysqlstore/) | [离线迁移](internal/migration/migrate.go)、`sqlite_test.go`、`mysql_test.go` |
| 平仓、评级与标签 | `server.go`、`web/app.js` | [账本](internal/ledger/)、[平仓查询](internal/query/closings.go)、`main_test.go` |
| 成交导入、回填 | [成交](internal/ingestion/trades.go)、[Flex](internal/ingestion/flex.go) | [回填](internal/ingestion/trade_backfill.go)、[刷新](internal/ingestion/refresh.go) |
| 数据覆盖与重试 | [覆盖证据](internal/ingestion/evidence.go)、[运行记录](internal/ingestion/runs.go) | [来源状态](internal/ingestion/source_status.go)、`ibkr_refresh_test.go` |
| 账户、资金与回撤 | [账户存取](internal/account/store.go)、[净值](internal/ingestion/nav.go)、[资金流](internal/ingestion/cash_flow.go) | `ibkr_drawdown.go`、`risk.go` |
| 持仓与策略 | [持仓](internal/positions/)、`positions.go`、[持仓报表](internal/ingestion/positions.go)、`pmcc_positions.go` | `pmcc_holdings.go`、`web/positions.js` |
| 预算、压力与调仓 | [风险](internal/risk/)、`risk_budget.go`、`stress.go` | `stress_heatmap.go`、`web/budget.js`、`web/risk.js`、`web/sizing.js` |
| 行情与交易信号 | `market.go`、`spy.go`、`leaps.go` | [交易日历](internal/calendar/)、[回测](internal/strategy/leaps/)、`web/leaps.js` |
| 对话与工具 | `agent.go`、[会话](internal/agent/store.go)、[意图](internal/agent/intent.go) | [计划](internal/agent/actions.go)、[工具](internal/agent/tools.go)、[执行](internal/agent/execution.go)、[模型适配](internal/deepseek/) |
| 交易卡片与复盘 | [卡片](internal/agent/cards.go)、[结果](internal/agent/results.go) | `web/agent.js`、`trade_review.go`、`trade_review.py` |

## 修改前核对边界

- 新 API 同时检查外层 `authServer`、成员白名单 `memberAllowed` 和具体 handler 的方法限制。
  使用会话选择的 `service.db`。客户端提供的账户名和 `X-Workspace` 都不能授予空间权限。
- 所有角色使用 DeepSeek 前须授权。游客 Agent 只读模拟账本，对话和记忆按页面隔离。示例空间禁止改交易和导入报表。
  区分管理员、个人和示例空间，测试跨用户同 ID、切换后的旧页面和未授权请求。
- 增加表或字段时分别核对新库、既有 MySQL 库、旧 SQLite 迁移与测试夹具。
  `CREATE TABLE IF NOT EXISTS` 不会给已有表补列。事务内使用同一 `tx`，避免占用唯一连接再向池申请。
- 修改平仓统计时对照 `calcPnl` 和 `QueryClosingLots`，核对批次合并、返佣、券商已实现值为零。
  保留按平仓日统计的口径。持仓浮盈、账户净值、平仓盈亏分开处理。
- 导入保留批次事务、幂等、配对校验与预览回滚。区分上传冲突和自动同步冲突。
  变更去重键或指纹前验证旧报表重导，以及缺开仓明细后补齐的情况。
- 风险结果标出账户、目标日、实际数据日和覆盖缺口。缺数、空仓、金额为零分别表达。
  PMCC 默认关闭，持仓导入与风险仍依赖其快照逻辑。
- Agent 本地和模型路径都要复核查询约束与引用。卡片绑定原消息，页面操作与返回结果分开。
  先核对授权和数据范围再调用外部模型。测试用替身，避免发送真实交易。
- 页面复用 `web/app.css` 的变量、组件和断点。新增资源核对 `web.go` 的 embed、路由、
  `web/index.html` 加载顺序以及 [发布脚本](package-server.sh) 打包范围。
- 日期图复用 `chartMonthTicks`、`chartDateLabels`，按开发技能验证季度、跨年、窄屏和范围切换。

## 验证与交付

### 根据风险选择回归用例

| 受影响的边界 | 首选回归用例 |
| --- | --- |
| 成员权限与空间切换 | `TestMemberIsolation` |
| 平仓复盘与历史卡片 | `TestTradeRating`、`TestAgentTurnCards` |
| 配对与覆盖 | `TestIBKRBatchImport`、`TestIBKRCoverageSeparatesScopeAndEvidence` |
| 日期回退与预算 | `TestBudgetLatestCompleteSession`、`TestBudgetWarning`、`TestBudgetFixedShocks` |

### 命令与环境

- 改运行代码后按开发技能执行 `go test ./...`。默认测试会创建临时 SQLite。
  先检查测试环境变量，真实 MySQL 测试仅在明确指定的可销毁实例中启用。
- 若任务禁止写任何数据库，采用下列无库验证，明确说明未覆盖完整工作台测试。

```sh
go build -mod=readonly -o "$(mktemp -d)/huikan" .
go vet ./...
gofmt -l main.go internal
go test ./internal/calendar ./internal/architecture ./internal/strategy/leaps ./internal/optionpricing
go test ./... -run '^TestBudget(Warning|FixedShocks)$' -count=1 -v
```

- `gofmt -l` 只列文件，检查本次改动即可。Go 测试通过不代表浏览器或真实 MySQL 已验证。
- 页面或 API 验证前检查监听地址、目标库和现有开发进程。已有开发脚本时让它重启。
  启动会建库建表、恢复同步。仅在允许这些副作用时启动并核对健康接口及目标功能。
- OpenSpec 使用 PATH 中的 `openspec`。本机未全局安装时先执行
  `export PATH="$PATH:$PWD/data/devtools/openspec"`，本机 CLI 为 `./data/devtools/openspec/openspec`。
  修改规格后运行 `openspec validate --all --strict`。
- 开发完成后更新 README 架构图；边界或业务口径改变时同步对应文档和验收场景。
  交付时分开列出已验证结果、未运行项及原因。
