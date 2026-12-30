# 回看领域口径

本文按当前实现和回归用例整理。模块职责见[业务地图](module-boundaries.md)，入口与存储见[架构](architecture.md)。以下字段分别描述不同业务事实，不能跨口径相加。

| 事实 | 归属 | 日期与计量 |
| --- | --- | --- |
| 一次执行 | 券商接入与账本 | 成交时间、成交数量 |
| 配对批次 | Ledger | 按平仓日归属，数量为本批匹配张数 |
| 一次平仓 | Ledger | 同一次平仓的多个批次合并为一笔 |
| 持仓 | Positions | 实际报表日的有符号张数、日终价值、浮盈 |
| 账户表现 | Account | 分账户和币种的净值及资金调整序列 |
| 情景变化 | Risk | 明确目标日、估值数据日与情景期限 |

## 用户、空间与账户

服务端会话选择工作空间与业务库。请求中的账户仅用于库内筛选。来自旧页面的空间标识不能授权切换数据库。示例空间禁止写交易或导入。普通成员可在个人和示例空间使用本地 Agent 及授权后的 DeepSeek。参见[身份规格](../openspec/specs/invite-only-auth/spec.md)和 [TestMemberIsolation](../internal/workbench/member_test.go)。

游客通过 `/guest` 访问独立的只读模拟账户 DEMO。模拟平仓、净值和持仓按最近完成的美股交易日更新，预算底线固定为 50,000 美元。买卖点使用模拟日线，最近完成交易日的 SPY 收盘价与压力测试同为 640 美元。交易信号展示内置历史行情。成员自己的示例空间仍保留首次生成的样本和个人设置。如果旧样本仍使用统一提示，交易列表会按平仓编号显示示例复盘笔记。原始备注、已有笔记和主动清空的笔记均保留。参见 [TestGuestIsolation 和 TestLegacyDemoNotes](../internal/workbench/guest_test.go)。

## 平仓与盈亏

- [ledger.Validate](../internal/ledger/trade.go) 使用调用方传入的服务本地日期检查平仓日。开仓日可缺，有值时不得晚于平仓日。到期日不得早于平仓日。多空方向表示开仓方向，Call/Put 表示合约类型。
- [QueryClosingLots](../internal/query/closings.go) 按平仓日期闭区间筛选。指定账户要求存在平仓到账户的映射，未映射的手工记录不计入该账户。查询上限和胜负计数以批次为单位。
- [Lot.CalculatePnL](../internal/ledger/closing.go) 对多头使用平仓价减开仓价，空头相反。价差乘张数与乘数后扣净费用。返佣减少费用。券商已实现值有值时直接采用，明确的零也有效。页面优先使用服务端的 `netPnL` 和 `closingKey`，旧格式数据仍由 [calcPnl](../internal/workbench/web/app.js) 计算。
- [GroupClosings](../internal/ledger/closing.go) 按券商平仓标识分组，手工记录单独按交易 ID 分组。汇总数量和盈亏，按数量加权计算价格、持有天数和开仓 DTE。缺失开仓依据时相应指标留空。评级、标签与引用跟随整笔平仓。
- [复盘写入](../internal/review/store.go) 按 `(is_closing, ref_id)` 区分同名手工交易与券商平仓。省略字段保留原值，空字符串清除评级，空数组清除标签。删除部分批次保留标记，删除最后一批时同事务清理，失败则整笔回滚。
- 手工交易的复盘笔记写入 `trades.note`。券商平仓以 `ibkr_close_id` 关联 `closing_notes.ref_id`。新笔记最多 300 个 Unicode 字符，空串表示主动清空，未填写时日志从原始批次备注中排除导入提示。最后一个批次删除后才清除整笔笔记。批次金额、配对与原始备注不随整笔笔记变化。
- 验收看 TestJournalBrowser、TestReviewWrites、TestMySQLReviewWrites、TestClosingAggregation、TestTradeRating、TestAgentTurnCards。平仓统计与账户净值、未平仓浮盈分开。

## IBKR 导入与修正

[MatchFIFO](../internal/ledger/matching.go) 在账户、合约和方向范围内按成交时间、成交 ID 顺序配对。部分平仓允许拆批。反手数量无法确定时记录待处理项。缺开仓或券商结算时采用整笔已实现值，避免重复计入局部配对。

[数据接入](../internal/ingestion/) 编排批次事务，账本的 [WriteMatches](../internal/ledger/import.go) 与导入历史、账户关联共用调用方事务。重导保留旧指纹格式，后补开仓信息可升级原记录。手工上传遇到配对冲突时回滚，自动同步保留旧配对并记录冲突。预览回滚。已请求、已收到回执、已有有效数据分别判断，零成交不等于没有报表。

重试保留原任务目标，只重新请求选中的未完成项。回填中间区间缺失时，相关平仓先保留券商已实现值。补齐开仓明细后升级配对并保留复盘笔记。回撤查询要求同一账户的单个归档覆盖区间包含整个查询期，运行中或暂停的成交回填不作为完整覆盖证明。

验收看 TestMatchingIsolationAndFingerprint、TestIBKRBatchImport、TestIBKRCoverageSeparatesScopeAndEvidence。

## 持仓、账户表现与风险

### 日终持仓

[positions](../internal/positions/) 在目标日及之前按账户取最近快照。报表提供仓位，历史成交仅补合约资料。相同账户、合约与不晚于报表日的成交才参与补全。标的、类型、到期日、行权价和乘数冲突需要提示。DTE 按实际报表日计算。

市值按日终价乘有符号张数与乘数核对。优先使用券商浮盈，依据充分时才估算。缺报价、零报价、有效空仓和缺快照分别处理。保留旧表 pmcc_position_days 与持仓导入、同步接口。PMCC 关闭时共享持仓能力继续工作。参见[持仓规格](../openspec/specs/open-option-positions/spec.md)和 [PMCC 规格](../openspec/specs/pmcc-workbench/spec.md)。

### 金额回撤

风险页与 Agent 使用 [CurrentDrawdown](../internal/risk/coverage.go)，计算最近已核对区间内的累计盈亏峰值减当前累计盈亏。基准变化时重置峰值。缺少调整序列时显示待核对，回到峰值时显示零。金额回撤和预算的单位净值百分比预警分别计算。

### 资金调整与预算

[account.AdjustNAV](../internal/account/nav.go) 合并相邻或重叠资金覆盖段，从新到旧选择至少含两个净值点的一段。基准日之后的累计净入金加基准净值得到本金。累计盈亏为当前净值减本金。

[risk.BudgetDrawdown](../internal/risk/budget.go) 要求同基准、连续、正值并截至目标日。单位净值逐期乘以（当日净值减当日净入金）除以前日净值。相对峰值回撤达到 20% 触发独立预警。预算底线按美分保存，零美元与清除设置含义不同。

「对比仓位减半」使用同账户、目标日和匹配的完整 SPY 估值快照。各合约绝对张数除以二再向下取整，保留原方向和乘数，按原有模拟方式计算现金与重估损益。不可将组合损益直接除以二。历史回退与覆盖不全时不提供这个快捷操作。

### 压力估值与回退

- [calendar.CompletedSession](../internal/calendar/session.go) 按纽约时区、交易日和提前收市决定目标日。持仓、行情和用于估值的净值按实际数据日对齐。
- [估值快照](../internal/query/snapshot.go) 仅使用选定账户、实际快照日的美元净值。非美元估值不附美元净值。同日净值为零与缺报表分开表示。压力测试沿用旧报表的兼容行为，已记录日期且持仓集合为 `null` 时视为空仓。持仓列表要求显式集合，空对象表示空仓。
- [EvaluateStress](../internal/risk/evaluate.go) 保持首次选定的标的。允许展示部分可估值合约及未覆盖原因。当前快照没有所选仓位时不以历史仓位替代。回退保留原目标日和原因。
- [压力曲线](../internal/risk/stress.go) 以日终报价校准隐含波动率。[热力图](../internal/risk/heatmap.go) 分别计算线性和即时价格路径。到期后保留到期时的结算价值。
- [SelectBudget](../internal/risk/shocks.go) 保留目标日诊断，另选最近完整交易日。固定情景为 SPY 下跌 10%，分别测算当日、30 日和 90 日。历史结果不得替换当前净值。模拟调仓在浏览器中完成。
- 验收看 TestBudgetLatestCompleteSession、TestBudgetFixedShocks、TestHeatSettlement、TestStressFallbackKeepsTargetAndSymbol 和[风险规格](../openspec/specs/risk-workbench/spec.md)。

## Agent 查询与证据

三类用户共用服务器的模型额度，每次页面刷新或切换工作空间后重新确认外发。游客只查模拟交易，对话、交易卡片和临时记忆按页面隔离。普通用户按登录身份及当前工作空间隔离。额度共享不改变查询、写入或管理权限。参见 [TestSharedAgentAuthorization 和 TestGuestAgentIsolation](../internal/workbench/shared_agent_test.go)。

[Agent](../internal/agent/actions.go) 先确定空间、账户、时间、方向和合约类型，再执行查询。追问由服务端按用户和会话恢复范围。模型只接收最近三轮中允许外发的历史，持仓与风险快照问答留在本地。页面动作与查询结果分开，历史卡片引用原消息。授权模型路径和本地路径均需核对筛选范围、结果数量及引用。参见[工具规格](../openspec/specs/agent-tool-composition/spec.md)和[交易卡片规格](../openspec/specs/agent-chat-trade-cards/spec.md)。

## 保留的产品选择

本轮沿用录入本地日期与估值交易日的区别、手工交易未绑定券商账户时的筛选行为、示例空间预算和记忆的生命周期，以及历史成交冲突处理。调整这些行为需要单独确认用户预期并增加对应验收场景。

## 买卖点交易链路

- 聚合标记只计已匹配数量。同一次成交拆成多个批次只显示一次。按开、平执行分别追溯关联，手工记录独立。旧记录缺少账户映射时，只汇总同一非空券商平仓键、合约、方向、平仓日及平仓价格均一致的存续批次，不沿共享开仓跨到其他平仓。缺少开仓日期或有效开仓价时，单独的开仓标识不能作为开仓证据。仅有配对时不能据此断言仓位已归零。
- 在同一账户、合约编号及方向内，以连续归档和有效日终快照核实从零开始至首次归零的周期。允许从后置快照反推，再正向核对所有相关执行、快照和存续批次。清仓后同日再开属于下一轮。持仓中标出共同核实的实际截止日，周期天数用自然日差。冲突时仅显示存续关联及可核实小计，不恢复已删除平仓。
- 以 28、21 美元开 3、2 张，剩余均价先为 28、25.20。按 FIFO 平掉前 2 张后剩余均价为 (28 + 2 × 21) ÷ 3，即 23.33，清仓后留空。以 30、35 美元平 2、3 张，乘数 100，净费用 60，累计已实现为 3,840 美元。贡献按实际批次扣净费用，券商整笔值含零优先且不拆分。持仓浮盈与每日权利金不计入。
