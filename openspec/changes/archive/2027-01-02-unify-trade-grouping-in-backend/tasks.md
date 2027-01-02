# Tasks

## 1. 统一交易归属与金额

- [x] 1.1 在 Ledger 和 TradeApp 建立 G01–G08 的共用夹具，包含五批、四次平仓、两笔交易。用手算期望值断言三种粒度的引用与净额，新增同订单不同成交、同一开仓分次退出和手工同名 ID 反例。
- [x] 1.2 用 `Lot.Key`、`AppendReviewLot` 核对全部存续批次，按有效成员关系分配唯一交易键。通过 G01–G05 及乱序、重复读取、保持单笔、暂停恢复、跨账户和跨美东日期测试，检查读取没有写组或改动配对。
- [x] 1.3 提取自然单笔与确认组共用的纯计算函数。对照 `ClosingLot`、`ReviewNet`、`ReviewAmounts` 及原 `calcPnl` 验证 G06–G07、零值、净返佣、分批加权、跨合约、部分未知及全未知。
- [x] 1.4 实现先核对成员、再按限定范围取交集、最后按交易汇总。用 G10、G11、G19 验证局部命中只有一个组键、没有外部成员或组评，多条件命中同一成员，空集合与未知引用严格区分。
- [x] 1.5 将当日整理和预览接入同一金额计算，保留证据、归属及组评版本。扩展 `TestReviewGroupFlow`、`TestReviewPatchAndProjection`、`TestReviewGroupConflict` 对比完整成员与列表输出。在 `docs/domain.md` 记录三种单位、计价与美东日期，用 G08 逐项核对数字。

## 2. 只读查询、事务与空间

- [x] 2.1 复用 `groupedTradeSnapshot` 的事务边界，在同一个只读事务内批量读取页面行、账户、有效组及必要版本，使用现有备注屏蔽。用单连接、并发拆组和重导测试验证 G14，确认无行级重复查询、无嵌套取连接或混合版本。
- [x] 2.2 在 Workbench 实现 `GET /api/trade-view`、只读 POST 的范围选择与版本检查，输出交易、平仓和批次索引。用 HTTP 契约测试验证 G01、G03、G10、G14、G16、长列表、超限、异常状态及旧数组和旧快照兼容，拒绝未证明的精确排名。
- [x] 2.3 接入 `authServer`、`memberAllowed`、`serveGuest`、路由和 handler，限制方法、来源和空间头。扩展 `TestMemberIsolation`、`TestReviewGroupAccess` 验证 G15，包括同 ID 跨用户、切换后的旧页、游客与示例只读、功能关闭及重新启用。
- [x] 2.4 在 `docs/architecture.md` 和 README 架构图说明查询方向、事务边界、字段单位、版本、错误与旧接口用途。用合成请求核对示例响应，运行 `go test ./internal/architecture` 确认包依赖未越界。

## 3. 统计、回撤与导入结果

- [x] 3.1 在服务端生成总览、日月汇总、未评数、缺数与已知小计。用总览规格样本验证原五行 80%、四笔 75%、合组两笔 50%、盈亏比 0.86、合计 −60 美元，覆盖无交易、零、仅盈、仅亏、未知和旧记录。
- [x] 3.2 让 `DrawdownTrades` 共用交易事务，完成回撤交易列表、按类归因和区间贡献。接口测试断言全周期 −40、区间 −70、只计一笔，验证账户不明、其他账户、覆盖缺口、缺开仓日、分类下钻及返回路径。
- [x] 3.3 在总览、导入结果和回撤详情切换到新结果，移除 `renderStats`、`groupDrawdownPNL`、`drawdownClosedPNL` 的独立计算。扩展 `TestOverviewBrowser`、`TestIBKRBatchImport` 和回撤接口测试，检查 G17、G19、账户图范围切换、导入预览回滚及 PMCC 配对金额不变。
- [x] 3.4 在 `docs/domain.md` 和总览说明中明确按当前分组重算历史比率、未知分母、净手续费、分类贡献与账户表现边界。按 G07、G17 及回撤样本逐项复算文档结果。

## 4. 日志、日历、已平仓与导出

- [x] 4.1 改造 `readTradeBook`、`trade-units.js` 和列表索引，使用后端交易键、成员及批次导航。用 G08、G10、G11、G16 验证显示、整组搜索、只看分组、结构化筛选、分页、局部提示及读取失败，禁止局部结果覆盖全量列表。
- [x] 4.2 让 `journal.js`、`review-groups.js` 使用服务端的费用、日月合计和未评数。扩展 `TestJournalBrowser`、`TestReviewGroupsBrowser` 验证组内统一复盘、隐藏盈亏、评级、原成员展开、筛选和返回位置。
- [x] 4.3 改为写入后重读快照，保留草稿、焦点、排队和原写入目标。用 G09、G14 及 `TestTradeRating`、`TestReviewIdentityBrowser` 验证保存后立刻拆组、旧页重试、删除重建、补导换键、写成功读失败及迟到响应。
- [x] 4.4 切换默认 CSV 并保留明确的批次明细下载。扩展 `TestReviewGroupsBrowser` 实际解析两种文件，核对 G18 的 2/1 与 5/3 行、列、顺序、合约空值、零、负数、引号、换行、公式文本和隔离备注。旧文件一致性断言移到明细导出。
- [x] 4.5 更新 README 的入口与下载示例、`docs/frontend-lifecycle.md` 的脚本依赖和清理路径。检查 `web.go`、`index.html`、`package-server.sh`，用嵌入式页面验证资源、分组定位和 320、390、1320 像素布局。

## 5. 买卖点与原始链路

- [x] 5.1 生成图表查询的实际开平事件、买卖张数、权利金、交易明细及可选目标。用 G12–G13 的接口样本核对共享开仓按匹配份额分配、同日重开、窗口外平仓、跨标的、局部聚焦和缺行情。
- [x] 5.2 改造 `spyTradeDays`、`spyMarkerGroups`、`selectSPYDay` 与单笔聚焦，删除浏览器对交易归属、张数和金额的重算。用 `TestReviewGroupsBrowser` 验证 G12 当日两项、买 2 卖 7，聚焦后卖 5，切标的与方向后不串号。
- [x] 5.3 改造 `trade-chain.js` 核对引用和服务端金额，受限查询不得自动展开范围外成交。用 `TestTradeChain`、`TestChainBrowser` 验证原批次链路、开平序号、键盘、缺失行情与过期快照。保留季度、跨年、窄屏和范围切换的日期标记。
- [x] 5.4 在买卖点帮助和领域文档区分交易、张数、未扣费权利金及链路步骤。用 G12 的普通视图、聚焦组和原平仓逐项核对显示和可访问名称。

## 6. Agent 查询、排名与离线复盘

- [x] 6.1 通过 `agent.Options` 注入当前空间的只读交易查询，接入登录与 `GuestConversation.Assistant` 两条构造路径。运行 `TestAgentBoundaries`、`TestGuestAgentIsolation` 和包依赖测试，验证无权限、缺依赖、模拟数据及关闭分组时的行为。
- [x] 6.2 迁移选中交易、范围查询、理念核对、标的汇总、极值、最近与 Top N。扩展 `TestAgentComposition`、`TestTradeRankingLotsAndScope`、`TestAgentOptionFilters`，验证 G11、G17、G19、日期含首尾、多入场日、局部组和先合组后筛盈亏。核对 −30 在合计 −20 的组之前，成员 −200 不单独上榜。
- [x] 6.3 统一模型工具与本地的结果集合和受限引用，更新 `TestTradeModelResults` 的历史断言。用模型替身及 `TestSharedAgentAuthorization` 核对结果、顺序、追问、1–12 边界、无授权零请求，以及复盘内容、内部键和账户号未由工具外发。
- [x] 6.4 更新 `agent/review.go`、`trade_review.go` 与 `trade_review.py`，按交易提供已知样本和独立的分类贡献。用替身检查两笔、50%、−60 美元及混合维度、持平、未知与无样本。可选依赖就绪时运行 `TestTradeReviewOffline` 验证实际输出。
- [x] 6.5 在 Agent 使用说明和 `docs/domain.md` 写明条件作用范围、最终交易排名、分类计数、模型字段与离线样本。用 SPY Short Put 局部 −50、全组 +50 的问答对照列表、模型替身与离线输出。

## 7. 对话卡片、历史与页面联动

- [x] 7.1 升级 `ChartItem`、`ValidCards`、`savedAgentCards` 与范围保存格式，增加本轮动作和保存凭据验证，保留游客页面隔离。用 `TestAgentTurnCards` 及游客测试拒绝伪造、过期、跨用户、跨消息、篡改成员及错序结果，核对数据库无需改表。
- [x] 7.2 将 `previousMatches`、`OpenCard` 和精确结果读取接入同一查询。验证原消息顺序、仅改笔记、同净额换成员、删除重建、卡片失效、旧单笔进入组与无法验证的历史引用。用新旧 JSON 夹具验证双向读取和回退时不误跳。
- [x] 7.3 修改 `web/agent.js`、`agentContext`、`agentLocate`、`agentApply`，每笔一张卡，按原范围联动列表与多标的图表。用 `TestAgentBrowser`、`TestGuestBrowser` 验证只问排名不跳转、主动展示、指向上一轮、缺行情、筛选已变与动作失败时的反馈。
- [x] 7.4 更新 README 和架构文档的结果确认、旧消息与回退说明。按「查询 → 定位 → 保存 → 重开」验证文档步骤与实际消息、目标和失败提示一致。

## 8. 全站验收与回退

- [x] 8.1 对照 G01–G19 和四份修改规格，用同一合成账本贯穿确认、移出、拆分、暂停、补导、重启与关闭开关。检查所有调用点已移除 `groupClosedTrades`、`project` 等前端业务聚合，Agent 新查询不再独立调用 `GroupClosings`，对照表中逐项记录笔数、金额、排名、CSV 和卡片结果。
- [x] 8.2 先核对测试环境，运行 `go test ./...`、`go vet ./...` 和 `openspec validate --all --strict`。在明确可销毁的 MySQL 测试实例补测快照隔离、单连接、并发、既有库及旧 SQLite 迁移，记录跳过项及原因。不得对日常账本写测试数据。
- [x] 8.3 核实监听、目标测试库与开发进程后，在隔离环境验证 `/api/health`、新旧接口和实际浏览器流程。对 520 次平仓和共享开仓样本记录 SQL 次数、响应大小、内存与延迟，核对无逐笔查询、截断和重复传输批次。
- [x] 8.4 在隔离副本演练同版本切换与回退。确认新旧消息可阅读、旧客户端不误认组、重新启用后原组评和交易身份可恢复，底账、配对、账户净值、风险和持仓事实保持一致。

## 9. 同次平仓自动建组

- [x] 9.1 在业务库初始化、导入与回填、删除及人工调整中维护同次平仓自动组，保证完整平仓、唯一归属与事务回滚。
- [x] 9.2 统一分组读取、计价、复盘及操作入口，覆盖日志、已平仓、日历、买卖点、Agent、导出与受限视图。
- [x] 9.3 验证历史升级、重导、合并拆出、版本和回退，更新文档与验收，完成回归和公网发布核验。
