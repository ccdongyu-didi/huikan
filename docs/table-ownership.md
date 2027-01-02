# 回看数据库表级领域所有权地图

2026-12-26 · 第二轮后端改造第 7 批（第 4 批暂缓） · 对应 [实施路线](backend-modularization-v2.md)

本地图覆盖 **52 个 MySQL 表定义**。系统库 8 张，工作空间业务库 44 张。每个业务库复用同一份结构，按表定义计数，不累加用户和示例空间的物理副本。依据为当前工作树的 [身份库 DDL](../internal/mysqlstore/mysql_system.sql)、[业务库 DDL](../internal/mysqlstore/mysql_trades.sql) 和 Go 源码。未连接运行库核实线上存量结构。

**当前写入**记录直接执行 SQL 的代码位置，包含新增、修改、删除和冲突更新。**目标责任方**是自动化写入检查使用的责任登记，负责表结构演进、业务约束、写入 API 和兼容测试。调用方仍可发起用例和协调事务。表中读取仅列关键消费者，离线代码与注册路由分开标注。路径省略 `internal/` 和 `.go`，`wb` 代表 [workbench](../internal/workbench/)。

### 写入现状速览

按表计数，每张表只计一次。下表排除离线迁移和测试夹具，包含示例初始化。

| 当前状态 | 表数 | 范围 |
| --- | ---: | --- |
| 已由目标领域直接写入 | 44 | Identity 5、GuestAnalytics 2、Workspace 1、Agent 5、Market 2、Review 7、Ingestion 14、Ledger 3、Account 3、Positions 1、Risk 1 |
| 活跃或按开关启用的写入仍在 workbench | 2 | Strategy/PMCC 2 |
| 仅保留旧数据或迁移路径 | 6 | leaps_daily、review_preferences、review_rules、review_sessions、leaps_rebound_records、leaps_rebound_vetoes |

第 1 批将评级与标签的 6 处 SQL 调用从 workbench 收拢至 Review 的 4 处。常规归属表从 14 增至 16，工作台直接写入的活跃表从 16 降至 14。第 2 批将两张行情表的读写迁入 [Market](../internal/market/store.go)，归属表增至 18，工作台直接写入的活跃表降至 12。第 3 批只调整读取与估值编排，写入数量不变。第 4 批暂缓。第 5 批迁入 Agent 的 5 张表，移除 7 处写入例外及 1 处动态查询登记。第 6 批移除 18 处写入例外和管理列表的动态查询登记，示例初始化涉及的 3 张业务表也全部归属。第 7 批迁移 DDL 和离线拷贝的执行位置，表结构、写入责任与例外数量保持不变。

## 一、库与授权范围

| 库名后缀 | 结构 | 选库依据 |
| --- | --- | --- |
| `system` | 系统库 | 登录、会话、邀请与空间选择，另含独立公共行情表 |
| `trades` | 业务库 | 管理员工作台 |
| `w_<folder>_personal` | 业务库 | 已登录成员的个人空间 |
| `w_<folder>_demo` | 业务库 | 已登录成员的示例空间 |
| `guest` | 业务库 | 游客查询固定使用的共享只读模拟库 |

[mysql.go](../internal/mysqlstore/mysql.go) 在后缀前添加 `MYSQL_PREFIX` 和下划线，默认前缀为 `huikan`。[Identity](../internal/identity/store.go) 从会话解析身份与空间，[Workspace](../internal/workspace/store.go) 验证目录标识后打开业务库。跨空间相同交易 ID 或账户名互不相干。客户端账户与币种只在选定库内筛选，过期的空间请求头用于拒绝旧请求。

## 二、系统库

| 表 | 主键 | 目标责任方 | 当前写入 | 主要读取与不变量 |
| --- | --- | --- | --- | --- |
| `users` | id | Identity | identity/store、identity/admin | 登录与管理。禁用、强制改密须同时撤销相应会话 |
| `invites` | id | Identity | identity/admin、identity/store | 注册与管理。邀请码摘要唯一，认领与建用户同事务 |
| `sessions` | digest | Identity | identity/store、identity/admin | 会话认证。引用 users，登出、过期与撤销后失效 |
| `ibkr_schedule_index` | space_key | Identity | identity/schedule | 稳定空间、身份、授权编号、确认版本和下次检查秒数。禁止存放报表和凭据 |
| `workspaces` | owner | Identity | identity/store | 认证与选库。owner 引用 users，folder 唯一，demo 决定当前空间 |
| `guest_events` | visit_key,seq | GuestAnalytics | guestanalytics/store | 单日访问内按序号去重。无用户或交易关联，仅管理端查询，过期分批清理 |
| `guest_visit_visitors` | visit_key | GuestAnalytics | guestanalytics/store | 每次访问首次写入时固定浏览器派生编号或未知，与事件同事务。按访问日保留 30 个北京时间自然日，不关联账号或交易 |
| `signal_daily` | symbol,session | Market | market/history_store | 所有登录空间共享的已确认 SPY 与 VIX 收盘、来源与采集时间。独立连接池，只存公开值，不从旧库复制 |

## 三、业务库

### Ledger 与 Review

| 表 | 主键 | 目标责任方 | 当前写入 | 主要读取与不变量 |
| --- | --- | --- | --- | --- |
| `trades` | id | Ledger | ledger/store、ledger/import | Query、回撤、PMCC。记录平仓批次，按平仓日统计，净费用扣返佣，券商零值有效 |
| `ibkr_closings` | id | Ledger | ledger/import | 配对指纹。重导幂等，补齐开仓可升级，保留旧指纹兼容 |
| `ibkr_close_accounts` | close_id | Ledger | ledger/import、ledger/store | Query 与回撤的平仓账户映射。账户筛选排除无归属手工记录 |
| `closing_notes` | ref_id | Review | review/store | query/closings。按券商平仓 ID 保存整笔笔记，保留原始批次备注。手工记录仍使用 trades.note |
| `trade_ratings` | is_closing, ref_id | Review | review/store | query/closings。评级绑定整笔平仓或手工交易 |
| `trade_tags` | is_closing, ref_id | Review | review/store | query/closings。标签与评级共用引用，删除最后一个批次才清理 |
| `review_groups` | id | Review | review/groups | 自动组、人工组、组评和版本、暂停状态、解散后只读历史。账户为空表示手工范围 |
| `review_group_members` | is_closing, ref_id | Review | review/groups | 按整笔唯一归属，自动组绑定一次多批次平仓，空 group_id 表示明确保持单笔 |
| `review_group_pending` | id | Review | review/groups | 改日说明、换键和证据冲突。保留原单笔内容，隔离失效标记 |
| `review_group_state` | scope_key | Review | review/state | 运行期固定锁、行身份、日期版本和归档补建进度。建表时不写数据 |
| `review_preferences` | id=1 | Review | 未发现常规写入 | 旧复盘偏好，保留历史，不自动转入 Agent 记忆 |
| `review_rules` | id | Review | 未发现常规写入 | 旧规则按 seq 排序，保留作用域、类型与启用状态 |
| `review_sessions` | id | Review | 未发现常规写入 | 旧会话文本与修订号，迁移兼容保留 |

### Ingestion、Account 与 Positions

| 表 | 主键 | 目标责任方 | 当前写入 | 主要读取与不变量 |
| --- | --- | --- | --- | --- |
| `ibkr_sync_receipts` | kind | Ingestion | ingestion/schedule_receipts | 每项当前查询的写入范围和逐账户覆盖证据，独立于运行列表 |
| `ibkr_sync_plans` | grant_id | Ingestion | ingestion/schedule | 授权范围、启用基准和撤销状态，仅与有效索引匹配才可执行 |
| `ibkr_sync_work` | grant_id, kind | Ingestion | ingestion/schedule | 每项进度及按原目标日去重的缺口、预算和下次处理时间 |
| `ibkr_flex_config` | id=1 | Ingestion | ingestion/flex_config | 空间绑定密文、编辑版本与验证状态。断开保留版本，禁止恢复旧凭据 |
| `ibkr_sync_status` | id=1 | Ingestion | ingestion/trades | Flex、来源状态及覆盖证据。同步状态与实际数据分开判断 |
| `ibkr_import_history` | id | Ingestion | ingestion/trades | 成交导入历史。与成交结果共用导入事务 |
| `ibkr_nav_backfill` | id=1 | Ingestion | ingestion/nav_backfill | 净值回填检查点。保留配置标识和旧任务格式 |
| `ibkr_trade_backfill` | id=1 | Ingestion | ingestion/trade_backfill | 成交归档进度、已核对区间与恢复 |
| `ibkr_trade_execution_refs` | config_key, account, close_key | Ingestion | ingestion/review_index | 按平仓键找原始执行。随归档替换，缺少索引不等于没有报表 |
| `ibkr_trade_executions` | config_key, account, trade_id | Ingestion | ingestion/trade_backfill | 持仓补合约、PMCC、回撤、风险账户。替换归档区间保持配置及账户隔离 |
| `ibkr_refresh` | id=1 | Ingestion | ingestion/refresh | 分阶段刷新与重启恢复，保留原目标和进度 |
| `ibkr_import_activity` | id | Ingestion | ingestion/import_activity | 各类接入活动与结果，区别于成交导入历史 |
| `ibkr_sync_attempts` | run_id, attempt | Ingestion | ingestion/runs | 运行记录和按项重试。同一任务各次尝试可追溯 |
| `pmcc_settlements` | id | Ingestion | ingestion/positions | wb/pmcc_positions 读取券商结算证据。去重保存，策略负责解释行权、指派和到期 |
| `ibkr_daily_nav` | account, currency, report_date | Account | account/store | 同步覆盖、持仓账户列表、风险和净值查询。币种与报表日不可省略 |
| `ibkr_cash_flow_periods` | account, currency, first_day, last_day | Account | account/store | 资金调整与同步缺口。已核对的零流水区间仍有意义 |
| `ibkr_cash_flow_days` | account, currency, report_date | Account | account/store | 逐日入金及出金。与区间证据一起核对 |
| `pmcc_position_days` | account, report_date | Positions | positions/store | 持仓、PMCC、风险、覆盖。保留真实报表日，区分空仓与缺快照 |

### Market、Strategy 与 Risk

| 表 | 主键 | 目标责任方 | 当前写入 | 主要读取与不变量 |
| --- | --- | --- | --- | --- |
| `market_closes` | symbol, session | Market | market/store | 本空间真实估值独占写入，只保存采集时已收盘的新鲜批次。按 Nasdaq、Yahoo Finance、Cboe、已核实的 SPY 昨收保护同日金额和来源。表无采集时刻，旧行不补造 |
| `leaps_daily` | date | Market | 仅保留旧数据 | 估值和 Agent 仍可读本空间旧收盘价与 VIX，交易信号不再读写此表 |
| `pmcc_strategies` | id | Strategy/PMCC | wb/pmcc | 策略档案、滚仓和情景。档案与腿归属同事务 |
| `pmcc_strategy_legs` | open_id | Strategy/PMCC | wb/pmcc | 策略归属及 query/risk 未报送账户提示。一次开仓只有一个归属 |
| `leaps_rebound_records` | lot_id | Strategy/LEAPS | 未发现常规写入 | 旧记录与修订号，保留兼容 |
| `leaps_rebound_vetoes` | batch_key | Strategy/LEAPS | 未发现常规写入 | 旧批次否决原因，保留兼容 |
| `risk_budgets` | account, currency | Risk | risk/store | 预算底线按美分保存，仅 USD。设置为零与清除设置分开 |

### Agent 与示例空间

| 表 | 主键 | 目标责任方 | 当前写入 | 主要读取与不变量 |
| --- | --- | --- | --- | --- |
| `agent_threads` | id | Agent | agent/store | 对话目录和归属。查询先校验 owner |
| `agent_turns` | id | Agent | agent/store | 历史问答。thread 引用 agent_threads |
| `agent_memories` | id | Agent | agent/store | 偏好和长期记忆，增删改均受 owner 限制 |
| `agent_scopes` | thread | Agent | agent/store | 追问范围，绑定会话，重新核对当前权限 |
| `agent_turn_cards` | turn | Agent | agent/store | agent/cards。证据绑定原消息，随原消息级联删除 |
| `demo_seed` | version | Workspace | workspace/demo | 成员示例使用版本 1，游客使用最近完成交易日的 UTC 零点时间戳。标记与整批样例同事务 |

## 四、跨域事务与例外

| 用例 | 谁控制事务 | 谁执行目标写入 | 失败行为 |
| --- | --- | --- | --- |
| 注册、邀请认领 | Identity | Identity 创建用户、空间、会话并认领邀请 | 任一步失败整笔撤销，不消耗邀请码 |
| 修改复盘 | [tradeapp.PatchReview](../internal/tradeapp/commands.go) | Ledger 解析引用并更新手工笔记，Review 按引用更新券商笔记、评级与标签 | 任一字段失败整笔撤销 |
| 删除交易 | [tradeapp.Delete](../internal/tradeapp/commands.go) | Ledger 返回是否最后一批，Review 按引用清理笔记、评级和标签 | 清理失败也回滚交易删除 |
| 成交上传和增量导入 | Ingestion 的对应批次 | Ledger 维护平仓、指纹和归属，Ingestion 维护归档与导入证据 | 预览回滚。上传冲突拒绝，自动同步保留旧配对并记录冲突 |
| 持仓报表 | Ingestion | Positions 存快照，Ingestion 存结算证据 | 快照和结算一起提交或撤销 |
| 对话追加 | Agent | Agent 保存会话、消息、可选卡片和范围 | 写入失败不留下孤立卡片或提前更新范围 |
| 示例初始化 | Workspace | Workspace 写版本，调用 Ledger、Account、Positions 的事务内写入方法。仅在游客库清理上期模拟记录并调用 Risk 写入模拟底线 | 任一步失败连同标记回滚，重进可重试 |

- [SeedDemo](../internal/workspace/demo.go) 仅直接写版本标记。平仓账户映射、净值与资金覆盖区间由所属领域执行严格插入，遇到冲突整批回滚。示例初始化权限不授予普通请求。
- [旧库迁移](../internal/migration/migrate.go) 根据 DDL 顺序动态拼接目标表，属于离线运维写入。它检查目标表为空并核对行数。新增或重排 DDL 需验证外键顺序、旧表字段和既有 MySQL 的升级路径。数据库建表与业务事务分别验证。
- [旧复盘入口](../internal/workbench/agent_test.go) 已关闭。旧规则处理代码已移除。五张旧复盘与策略表和 `leaps_daily` 仍在 DDL 中，保留历史数据。独立研究原型、SQLite 测试夹具、视图外的文件缓存不计入本清单。

## 五、维护和复核

每次增加或修改表时同步更新对应行，核对所属库、主键、写入方、跨域消费者和迁移策略。新增例外应写明调用路径、允许的操作、保留理由和撤销条件。只读 Query 不拥有表。跨表查询应列出选库前提、日期与账户口径，禁止以跨域读取为由增加写权限。

### 自动化检查

在根目录执行 `go test ./internal/architecture -count=1`。本页的分库标题与逐表登记行由 [TestTableOwnership](../internal/architecture/tables_test.go) 读取。新增表时在对应库登记唯一表名、主键与责任方，复合主键保持 DDL 顺序。检查同时核对外键引用表先于子表创建，离线复制的表序列与 DDL 完全一致。更改此文档中的责任方会改变架构检查，需与代码一起审查。

[TestSQLWriteOwnership](../internal/architecture/writes_test.go) 扫描根目录及 internal 的非测试 Go 文件。直接写入只能位于责任包。现存写入例外按文件、函数、操作、表各放行一次，重复使用和失效条目都会失败。当前仅剩 PMCC 的 4 处例外。Market、Agent、Identity 与示例初始化的写入例外均已移除。

检查覆盖 Exec、Prepare、Query、QueryRow 及其 Context 形式，处理字面量、同文件命名常量及其拼接。仅放行可识别的单表写入或 SELECT，未支持的 SQL、直接 DDL 和新增动态表达式会报错。现有动态调用按位置与表达式单列，包含读查询、建库建表、离线迁移和公共行情批量写入的参数占位符。静态检查不执行 SQL，也不能推断已登记动态表达式的最终取值、间接函数调用或数据库触发器的效果。改动这些路径时须逐项复核。

[TestSQLReadBoundaries](../internal/architecture/reads_test.go) 用本表核对 Identity、Workspace、Account、Positions、Risk、Agent 包的直接读取。app、mysqlstore 及工作台 auth.go、member.go、handler.go、ingestion_http.go 不直接读取已登记表，模型协议、DeepSeek 适配器和 Agent HTTP 入口不得直接读取业务表。riskapp 与持仓、风险概览、预算、压力测试、回撤交易的 HTTP 入口通过领域或 Query 获取数据。检查识别 Go 字符串和可解析拼接中 FROM、JOIN 后的已登记表名。动态表达式、复杂 SQL 和间接调用仍需人工复核。Query 的跨表投影见[联查清单](backend-modularization-v2.md)。

### 无 Go 环境时的表名检查

从仓库根目录执行以下只读检查。它验证两份 DDL 和本页表名、分库及重复项。主键、动态 SQL 和路由可达性仍须人工复核。

```sh
python3 - <<'PY'
from pathlib import Path
import re

doc = Path("docs/table-ownership.md").read_text()
for db, start, end in [("system", "## 二、", "## 三、"), ("trades", "## 三、", "## 四、")]:
    ddl = Path(f"internal/mysqlstore/mysql_{db}.sql").read_text()
    tables = re.findall(r"CREATE TABLE IF NOT EXISTS (\w+)", ddl)
    section = doc.split(start, 1)[1].split(end, 1)[0]
    rows = re.findall(r"^\| `(\w+)` \|", section, re.M)
    assert len(tables) == len(set(tables)) and sorted(tables) == sorted(rows), (db, tables, rows)
    print(db, len(rows))
PY
```
