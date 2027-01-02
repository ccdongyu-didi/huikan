# 后端交易分组验收

2027-01-02 · [变更与任务](../../../openspec/changes/archive/2027-01-02-unify-trade-grouping-in-backend/tasks.md) · [交易口径](../../domain.md) · [读取与回退](../../architecture.md#同日分组复盘)

合成账本覆盖美东 2026-03-04 的四次平仓。C1 的两个 FIFO 批次分别贡献 +100、+80 美元，C2、C3、C4 分别为 +120、+60、−420 美元。确认 C1 至 C3 为 G1。测试分别使用可导入的成交周期与五批次样本，前者检验状态变更和行情，后者检验拆批、跨标的和导出。实际账户没有参与测试。

| 范围 | 交易 | 盈亏（美元） | 胜率 | 默认 CSV | 批次 CSV |
| --- | ---: | --- | ---: | ---: | ---: |
| 确认前 | 4 | +180、+120、+60、−420 | 75% | 4 行 | 5 行 |
| 确认后 | 2 | +360、−420 | 50% | 2 行 | 5 行 |
| 只命中 C1、C2 | 1 | +300，仅范围内 | 100% | 1 行 | 3 行 |
| 移出 C3，保留 G1 | 3 | +300、+60、−420 | 66.67% | 3 行 | 5 行 |
| 解散或关闭分组 | 4 | +180、+120、+60、−420 | 75% | 4 行 | 5 行 |

表中为样本的核对值。全量各阶段净额均为 −60 美元。下载测试实际解析确认后和限定后的四份文件，另在成交周期样本中对照确认前、解散后的明细。部分命中只提供对应成员，组评和写入目标留空。总览保持当前空间全部合格期权的统计。

## 场景核对

| 场景 | 检查结果与主要用例 |
| --- | --- |
| G01 | 同一平仓的 2 张和 3 张批次共用一个引用，张数 5。自动组只有一次平仓和一个交易键。`TestTransactionMetrics`、`TestAutomaticGroup`、`TestAutomaticGroupUpgrade` |
| G02 | 共享开仓的三次退出在确认前各自独立，重复读取与预览不创建组。`TestReviewReadOnly`、`TestReviewGroupFlow` |
| G03 | 一组加 C4 共两笔，C1 的两批归属相同。每个批次恰好出现一次。`TestProjection`、`TestTradeProjectionBrowser` |
| G04 | 以美东平仓日为边界。跨合约可手动确认，跨日、跨账户、来源冲突被拒绝。`TestReviewDateEvidence`、`TestReviewScopeAndDelete` |
| G05 | 移出后保留单笔，冲突暂停，核实后恢复，解散保留历史。补导换键要复核证据。`TestReviewGroupAdjustment`、`TestReviewGroupConflict`、`TestReviewRekeyDecisions` |
| G06 | 一次平仓和分两次平仓后合组的开仓均价均为 1.60，平仓均价 3.00，净额 +700。不同开仓日的持有天数为空。`TestSplitExitMetrics` |
| G07 | +201 与 −101 汇成 +100，另一个券商零值保持 0。再加入一笔不完整平仓后组净额未知，小计 +100。`TestTransactionMetrics`、`TestSplitExitMetrics` |
| G08 | 日志只翻到一组，日历两笔、一笔未评。整组搜成员、只看分组、跨页和返回位置均有浏览器回归。`TestReviewGroupsBrowser` |
| G09 | 人工组与原平仓分别保存评级、标签和笔记。自动组与原平仓共用复盘。迟到写入和同名重建受原身份保护。`TestTradeRating`、`TestJournalBrowser`、`TestReviewIdentityBrowser` |
| G10 | 导入和回撤只保留命中平仓。预览回滚、归属不明及费用缺口单独检查。`TestTradeView`、`TestIBKRBatchImport`、`TestTradeStatisticsAndDrawdown` |
| G11 | 对话的精确结果需本轮凭据，排序保持。局部交易在列表、卡片、切图和「这笔呢」中都不扩大。`TestAgentTradeReceipt`、`TestTradeProjectionBrowser` |
| G12 | 全景两笔，买 2 卖 7 张。聚焦 G1 卖 5 张，展开三次平仓。共享开仓按实际匹配数量分配。`TestChartProjection`、`TestReviewGroupsBrowser` |
| G13 | 跨标的切图沿用交易键。缺失日期明确提示，原链路仍按执行顺序核对。`TestAgentBrowser`、`TestChainBrowser`、`TestReviewGroupsBrowser` |
| G14 | 同一只读事务内加载行和有效组。拆组、重导时读取到完整版本。失效快照返回 409。`TestTradeViewConcurrent`、`TestMySQLTradeViewConcurrent`、`TestReviewIdentityBrowser` |
| G15 | 身份、模拟数据、错误空间头及游客页面隔离均受验证。`TestMemberIsolation`、`TestMemberBrowser`、`TestGuestAgentIsolation`、`TestGuestBrowser` |
| G16 | 原数组与旧快照仍可读。空账本返回空日历和零笔统计。未知版本提示刷新，禁止从批次恢复交易。`TestTradeView`、`TestTradeProjectionBrowser` |
| G17 | 净额 −60，胜率 50%，盈亏比约 0.86。离线复盘同样为两笔、50%、−60。`TestTradeStatisticsAndDrawdown`、`TestTradeReviewOffline` |
| G18 | 下载覆盖所有页。Go 用 CSV 解析器核对 27 列交易、20 列批次、排序、空合约字段、零、返佣、引号、换行、公式和备注隔离。`TestTradeProjectionBrowser` |
| G19 | 分类只加对应成员贡献。高点前开仓 +30、期间 −50 和 −20，全周期 −40、期间 −70。图表张数与链路序号独立。`TestOverviewBrowser`、`TestTradeStatisticsAndDrawdown`、`TestTradeChain` |

## 对话、统计和历史

- `workbench-agent` 与 `agent-tool-composition` 共用后端交易查询。亏损榜中 −30 排在 −200 与 +180 合成的 −20 之前。QQQ +100 与 SPY Short Put −50 合组后，全组盈利 +50，限定 SPY Short Put 后为 −50。本地、模型替身及离线适配都核对同一范围。模型通信使用替身，未向外部模型发送交易。
- `agent-chat-trade-cards` 按原问题、会话和空间签发一次保存凭据。查询、页面动作、保存与重开分别验证。跨用户、改问题、错序、过期、改成员、篡改金额和重复保存被拒绝。只改组评仍可打开。成员变化或删除后同名重建，即使净额相同也要求重查。
- `overview-account-performance` 的账户曲线独立于交易统计。按标的和方向统计时不把每个分类的笔数相加。不同开仓日不能推测唯一入场 VIX。

## 同次平仓自动建组

测试以同账户的两次开仓和两次平仓为例。第一次平仓匹配两批，第二次匹配一批。两笔先后贡献 +100 和 −150 美元，净额合计 −50 美元。

| 操作 | 预期 | 回归用例 |
| --- | --- | --- |
| 导入、重导、升级已有库 | 一自动组、一单笔，重复执行保持原编号、笔记、评级和归属版本 | `TestAutomaticGroup`、`TestMySQLAutomaticGroup`、`TestAutomaticGroupUpgrade` |
| 预览或中途写组失败 | 交易、成员、组、导入历史一起回滚 | `TestAutomaticGroupRollback`、`TestAutomaticGroup` |
| 日期冲突后只修正归档，随后确认同日建议 | 提交时恢复自动组，无需重启。确认建议后一个人工组直接含三批 | `TestAutomaticGroupSuggestion` |
| 人工合并、解散、关闭和重新启用分组 | 合并后仅一笔 −50 美元。解散后自动组及复盘恢复。关闭开关时按原平仓显示两笔 | `TestAutomaticGroup`、`TestTradeViewRestartAndRollback` |
| 已平仓、日志、整理分组、默认 CSV | 「只看分组」只筛出自动组，展开两批。写笔记并评级，合并后解散，刷新后保留原键及复盘 | `TestAutomaticGroupBrowser` |
| 自动组与独立平仓共用开仓 | 原开仓在选择器中出现一次，交易明细按匹配量分配，保留组键和原始链路 | `TestAutomaticGroupChartSharedOpening`、`TestChainBrowser` |

## 性能与回退

`TestMySQLReviewHighFrequency` 使用一个共享开仓、520 次平仓、一个确认组、一个 MySQL 连接。以下是本地一次读取及 JSON 编码的采样。SQL 数来自会话 `Com_select`，分配量是进程累计分配增量，包含编码，非驻留内存或峰值。响应字节为未压缩 JSON，耗时不含浏览器、网络和行情。

| 路径 | SELECT | 字节 | 分配字节 | 耗时 |
| --- | ---: | ---: | ---: | ---: |
| 原批次与组快照 | 4 | 405789 | 4378496 | 26.341 ms |
| 新交易视图 | 4 | 825858 | 11731504 | 27.239 ms |
| 单独图表 | 4 | 147714 | 7259432 | 27.272 ms |

新交易视图多传输平仓索引、指标和点位，体积约为旧版 2.04 倍。520 个批次仅在 `lots` 传输一次。图中共享开仓显示一次，平仓事件保留 520 个，未出现逐笔 SQL。整理分组的整日建议查询另需 19 次 SELECT。

`TestTradeViewRestartAndRollback` 关闭并重开临时库，按开启、关闭、开启切换，看到 2、4、2 笔。组号、组评、卡片在重新启用后恢复。逐批配对、净值、预算和持仓快照相同。`TestTradeHistoryCompatibility` 和 `TestAgentTradeReceipt` 用旧版 JSON 夹具和旧解码结构验证双向兼容。`TestMySQLReviewRollbackAudit` 在可销毁实例检查旧写入失配和回滚。未替换日常服务或部署旧版二进制。

## 验证环境

- 工作台浏览器用例使用临时 HTTP 服务和 Chrome，覆盖健康检查、新旧接口、不同用户及 320、390、1320 像素布局。Go 竞态检测覆盖交易投影、并发读写和卡片凭据。
- 默认测试使用临时 SQLite。另用一次性 MySQL 8.4 容器覆盖新旧库、迁移、单连接、重导、并发、访客、链路与回退，验证后移除容器。
- 本机 Git 忽略的 `data/repairs` 有一个目录同时包含 `main` 与 `ingestion` 包，原样运行 `go test ./...` 和 `go vet ./...` 会在包发现阶段报错。复测用临时 Go overlay 仅隐藏该目录下的本地修复脚本。仓库代码、依赖和原始脚本保持原位。

最终回归中，临时 overlay 下的 `go test ./...` 启用了浏览器，工作台包用时 176.682 秒，所有应用包通过。`go vet ./...` 使用相同排除范围并通过。`go build -mod=readonly`、改动文件的 `gofmt -l` 和 `git diff --check` 均通过。`openspec validate --all --strict` 共 23 项通过。临时数据库的补测与默认测试分开执行。
