# 同日分组复盘验收记录

2027-01-01 至 2027-01-02，依据[交易分组规格](../../../openspec/changes/archive/2027-01-02-add-trade-review-groups/specs/trade-review-groups/spec.md)。交易、登录身份、券商响应、行情缺口和模型响应均为合成输入。临时 SQLite 用于夹具和旧库来源。MySQL 8.4 使用单独的可销毁容器和独立库前缀。HTTP 测试服务仅监听本地随机端口，未重启正在使用的工作台。

后续[全站交易归属验收](../unify-trade-grouping-in-backend/acceptance.md)覆盖同次平仓自动建组、统计、下钻、Agent 和导出。以下记录保留各阶段的验收结果，当前行为见[分组复盘](../../../openspec/specs/trade-review-groups/spec.md)与[统一交易归属](../../../openspec/specs/grouped-trades/spec.md)。

## 2027-01-02 追加验收 · 四个页面按组计一笔

用户在查看本地效果后明确，确认分组会改变日志、日历、买卖点和已平仓的默认交易单位。原提案和下文首版记录中的日历逐笔计数规则已由这项决定取代。数据归属、建议条件、按日核对和原始账本继续沿用首版规则。

| 场景 | 预期结果 | 验证 |
| --- | --- | --- |
| 三次退出合成「上午减仓」，另一次单独退出 | 日志翻页一次，揭示组盈亏 +360 美元。日历从四笔、三笔未评变为两笔、一笔未评，净额始终 −60 美元 | TestReviewGroupsBrowser |
| 日志同时修改笔记和评级 | 日历可搜组名，点击返回整组。已平仓只看分组时显示一行，展开显示三次平仓。成员原评级不变 | TestReviewGroupsBrowser |
| 旧窗口尝试保存组评 | 核对版本后提示变化并保留本地草稿，无覆盖请求。已平仓修改组标签和评级，返回日志可见，未改成员记录 | TestReviewGroupsBrowser |
| 买卖点含一组和另一笔同标的日内交易 | 选择框显示两项，聚焦组后卖出五张，整组占一项，可展开核对三次成交。恢复全部交易仍为两笔，买入两张，卖出七张 | TestReviewGroupsBrowser |
| 跨标的手工组有一笔缺合约资料 | 仍算一笔，显示已知小计 +100 美元并提示缺数。切换可绘制标的不改变组和金额，不展示跨合约平均价格 | TestReviewGroupsBrowser |
| 调整、解散、暂停或切换空间 | 交易快照只含当前空间的有效组，解散或暂停后不返回历史组。默认交易 API 和导出保留原行 | TestReviewGroupFlow、TestMySQLReviewGroupFlow、TestReviewGroupConflict、TestReviewGroupAccess、TestReviewGroupsBrowser |

## 首版交易和页面

同一批交易可对照[桌面端的合并建议](views/suggestion.png)和[手机端已保存的组评与逐笔贡献](views/group-mobile.png)。桌面截图宽 1320 像素，手机截图宽 390 像素。运行 `TestReviewGroupsBrowser` 时将 `HUIKAN_REVIEW_SCREENSHOTS` 指向空的临时目录即可在合成账本上重拍。

- 账户 A 的 SPY 期权在 3 月 3 日以 2 美元买入 5 张，4 日分三次以 2.9、2.6、2.6 美元卖出 2、2、1 张。14 点重开 2 张，买入价 3.1 美元，卖出价 1 美元。乘数 100，费用为零。实际确认的组为前 3 笔，净额 +360 美元。最后一笔 −420 美元单列。
- TestReviewGroupsBrowser 访问健康接口，分别从日志、日历和已平仓进入。核对未揭示结果、键盘操作、筛选外成员、分页和返回位置、缺行情及 320、390、1320 像素视口。浏览器实际下载 CSV，在组评保存、拆组、等价重导后与初始文件逐字比较，同时对比交易 API、总览统计、日历和账户回撤引用。四笔合计 −60 美元，逐笔未评数为 3。SQLite 和可销毁 MySQL 两种账本均通过。
- TestReviewUnchangedAdjustment 验证仅调整成员顺序和重复确认保持单笔时，归属版本不变。TestReviewAPIExamples 从 README 取两段 JSON 经成员会话提交并验证回执，重复旧请求返回 409。TestTradeModelResults 对比成组前后本地助手的平仓引用和顺序，并检查每次模型替身请求均无组评标记。TestTradeRating、TestAgentTurnCards 核对逐笔复盘和原消息卡片。
- 高频样本为同合约同日 520 笔退出。TestMySQLReviewHighFrequency 在两次本机读取中均执行 19 次 SELECT，分别用时 66 和 88 毫秒。索引读写对照见[设计记录](../../../openspec/changes/archive/2027-01-02-add-trade-review-groups/design.md)。该测量不能推算线上时延。

## 验收场景

| 编号 | 合成输入与核对结果 | 回归入口 |
| --- | --- | --- |
| T26 | 3 月 4 日凌晨的已实现记录补齐开仓，交易日更正为 3 日。预览和失败回滚保留原组，成功后解除归属。只剩一笔则组评进入历史，剩两笔保留。 | TestIBKRBatchImport、TestReviewGroupsBrowser |
| T27 | 同一旧行转为券商平仓或多对一换键。无法核实的旧决定留作核对，已有目标不被覆盖，重复导入不重复提示。 | TestReviewRekey、TestReviewRekeyDecisions、TestReviewIdentityBrowser |
| T28 | 同轮三次退出中撤去一笔明确交易日。建议只含其余两笔，旧预览失效。恢复等价归档时结果稳定。 | TestReviewGroupFlow、TestReviewDateEvidence |
| T29 | 对调同秒反向成交的编号和多空方向。可能改变归零边界的平仓无自动建议。 | TestChainCycles、TestChainEvidence |
| T30 | 用户从筛选结果查看完整组，含缺行权价、可算零值和已知盈利。显示整组未知、已知小计和缺数笔数。 | TestClosingAggregation、TestReviewPatchAndProjection、TestReviewGroupsBrowser |
| T31 | 延迟或拒绝保存笔记，同时发起拆组、切组或空间切换。成功后取最新版本，失败保留本页原稿，迟到响应不覆盖新选择。 | TestReviewGroupsBrowser |
| T32 | 两个 MySQL 连接控制先后次序。首个写入额外持锁 80 毫秒，7 次竞争中后一个写入在 127 至 245 毫秒后返回。同步先改动时旧请求返回 409，人工先提交时保留合法归属与组评。写入失败后交易、归属和回执共同回滚，固定行解锁。 | TestMySQLReviewConcurrency |
| T33 | 洛杉矶、上海、纽约的日界不同，跨年和跨纽约午夜提交。默认值和上限取美东日期，编辑保留原值。 | TestManualNewYorkDate、TestReviewDateBrowser、TestReviewExecutionDates |
| T34 | 删除重建同名行、换键后重试旧草稿、批次备注被隔离。过期写入被拒绝，旧内容只在核对和历史中展示，新备注可独立填写。 | TestReviewTarget、TestReviewMaskedBatchEdit、TestReviewIdentityBrowser |
| T35 | 中午顺序不明，13 点后可证实归零，14 点重新开仓。仅建议合并 14 点 30 分、15 点的两笔。证据不足时无建议。 | TestChainCycles、TestChainEvidence |
| T36 | 归档日期与账本冲突，原组暂停。可核对后移出，或在证据恢复后确认原组。旧预览被拒绝。 | TestReviewGroupConflict、TestReviewGroupsBrowser、TestTradeBackfillCrossYearAndDeduplication |
| T37 | 已授权个人库由离线调度先打开，再登录并发复用。缺库和升级失败无备用创建，授权失效不下载。 | TestMySQLScheduledSync、TestScheduleUnavailableWorkspace、TestMySQLReviewUpgrade |
| T38 | 合成旧 SQLite 复制到空 MySQL，注入未知表验证整体回滚。成功复制后在 256 条索引处中断，首次个人访问续建到 261 条。两次管理员启动与成员访问均只有一条固定行。原平仓与复盘相同，原调度授权未复制，下载次数为零。 | TestMySQLMigration、TestReviewUpgrade |

## 回退和重新启用

1. 优先设置进程环境变量 `HUIKAN_REVIEW_GROUPS=0` 并重启当前版本。本机在启动终端设置，Compose 通过 `data/huikan.env` 传给新容器。重新启用时移除该变量并按原方式重启。TestJournalBrowser 在开关两种取值下通过逐笔回放、笔记、评级和标签操作。关闭后页面省略分组资源，相关资源和分组 API 均返回 404。TestReviewGroupRollback 在关闭期间删除组员，重新启用后验证组评留在历史。
2. 若要运行缺少写入保护的旧版本，先停止写入和同步，备份原库与归档并记录切换点。恢复新版本前停旧服务，逐个在隔离副本核对期间的交易、归档和单笔标记变更。保留原始副本，避免在有数据的库上重跑离线复制。
3. 在每个待查业务库执行[只读检查](check-rollback.sql)。预期四个异常计数均为 0，锁行和就绪行各 1。该查询能找到丢失或改日的成员、账户不一致、孤立单笔标记、失效候选、缺失或错误的索引。它不能识别所有同名重建。还要与备份及期间写入记录比对原行、整笔键、账户、日期、配对、备注和标记，含主动清空。
4. 如有异常，在切换前的可信备份副本上通过受保护的导入和编辑路径重放已核实变更，逐项比对交易数、金额、索引与待核对记录。无法确认连续性时保留原记录供只读核对，暂停启用该库的分组功能，不能凭同名引用自动恢复。若只是首次补建中断，重新启动当前版本从已提交游标续做。
5. 曾经运行无保护旧版的库在停写期间还需更换 `review_group_state` 中 `scope_key='lock'` 的空间随机值，用新的独立随机值使旧页面的交易和归属标识失效。再次核对后重启并重新读取工作台。常规功能开关回退无需这一操作。
6. TestMySQLReviewRollbackAudit 在一次可回滚事务中模拟旧版删除、换键、改日和损坏两条索引。检查得到 3 条成员、1 个孤立标记、2 条索引异常。还原后异常归零，换空间随机值后旧逐笔和组评请求均返回 409。此项模拟旧版本的直接写入，未运行旧版二进制。

## 验证结果

使用 Go 1.27.4。按顶层测试函数计数，子测试单独核对跳过与失败。不同轮次会重复执行同一用例。

| 环境 | 命令或检查 | 结果 |
| --- | --- | --- |
| 常规 | `go test . ./internal/... -count=1` | 268 项通过，44 项按环境跳过。浏览器和 MySQL 另行启用。 |
| 联合回归 | 先核对专用 MySQL 8.4.13 容器的标识及本地端口，再启用 `HUIKAN_TEST_MYSQL=1`、`HUIKAN_AGENT_TEST_NODE` 和 Playwright，运行 `go test . ./internal/... -count=1` | 312 项全部通过，子测试也无跳过。含 32 项以 `TestMySQL` 开头的用例和 17 项以 `Browser` 结尾的用例，两者含 1 项重叠。日期图的浏览器子测试也通过。 |
| 竞态检测 | `go test -race` 覆盖工作台相关用例以及 Ledger、Review、Query、Ingestion、Tradeapp 各包 | 工作台 36 项、领域包 22 项通过。Review 和 Tradeapp 的事务由工作台集成用例覆盖。 |
| 浏览器复测 | Chrome、Playwright、临时 SQLite 与独立 MySQL | 两个库分别跑通分组主流程。调整窄屏日期后，复测分组、时区、交易身份、功能开关及两个 MySQL 查询用例，6 项通过。 |
| 构建与静态检查 | `go build -mod=readonly`、`go vet . ./internal/...`、`gofmt -l main.go internal`、改动脚本的 `node --check`、`git diff --check` | 均通过，格式检查无输出。 |
| OpenSpec | `openspec validate add-trade-review-groups --strict` 和 `openspec validate --all --strict` | 本变更验证通过，全部 22 项通过。 |
| 独立源码副本 | `go test ./... -count=1`、`go vet ./...`、构建及 `sh package-server.sh` | 267 项通过，45 项跳过。除常规的 44 项外，副本未带入可选的 QuantSkills，`TestTradeReviewOffline` 已在原工作区通过。发布包包含分组脚本、样式、业务代码和建表文件，未带入账本、数据目录或 Go 测试。 |

**原工作区的全目录检查有一处环境限制。** `go test ./...` 和 `go vet ./...` 在扫描已有的 `data/repairs/position-baseline-20261227-175214.h8Glw4` 时，发现 `anchors.go` 属于 main 包、`bridge.go` 属于 ingestion 包，均以失败退出。保留该目录原样。独立副本从当前工作区复制应用源码和所需文档，排除本地数据目录。

未连接日常账本、真实 IBKR 或真实模型。未升级或重启现有服务。旧版写入风险使用隔离事务模拟，实际切换的是当前版本的功能开关。

## 本机升级补测

2027-01-02 在上述验收完成后重启本机服务，发现已有 Compose 账号缺少修改旧表的权限。原来的 `ALTER TABLE` 在启动时返回 MySQL 1142，导致服务无法启动。修复后改用 `CREATE INDEX`，旧库对两个非必需的平仓查询索引缺少权限时记录告警，继续检查复盘必需表、归档引用和固定锁行。未给应用账号新增权限。

- 本机进程使用原地址和 MySQL 库启动，健康接口返回 200。只检查了服务、表结构及就绪状态，未向日常账本写入测试交易。
- 单独的 MySQL 8.4.13 临时容器执行 `TestMySQLReviewIndexPermissions`。在旧表移除两个辅助索引，并移除一张必需表。按默认 Compose 权限重新打开后，服务能补建必需表、保存两笔成组的决定，再次打开仍可读取该组。仅在临时实例授予测试账号 `INDEX` 后，两条索引补建成功，组员不变。同名索引列序不符仍拒绝启用。
- 本轮单独执行权限、索引升级、成员隔离、分组浏览器、并发、组流程、高频查询和旧库升级共 8 项，全部通过。新增的权限测试未计入上表前一轮的 312 项。
