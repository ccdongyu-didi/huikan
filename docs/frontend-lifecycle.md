# 前端模块与功能下线

## Flex 连接与同步

[flex.js](../internal/workbench/web/flex.js) 在管理员工作台与个人空间先于 app.js 加载。连接表单使用注入的 API 请求函数，保留当前读取的版本。提交或离开表单清空输入，切换身份或空间时清除版本并停止任务轮询。无凭据持久化。app.js 管理同步入口、历史和进度显示，按服务端返回的当次配置集合计算完成数。修改时同时核对 session.js 的空间校验、模板条件、资源路由和 TestFlexBrowser。

自动同步开关位于「数据同步 → 管理连接」。只有管理员原库及个人空间挂载。复盘总览和同步概览复用同一状态，最新进度与历史缺口分开，日期补齐沿用原表单。运行记录区分定时、重试、补偿和手动。读取以请求序号防止旧响应覆盖，确认写入绑定计划版本及连接版本，冲突提示刷新，上传冲突保留手动重交入口。切换空间或离开页面停止轮询并丢弃旧响应，后台授权由服务端独立维护。资源继续由 web.go 嵌入，package-server.sh 收集现有 HTML、CSS、JS 文件。

## 页面如何接入

[登录与注册](../internal/workbench/web/auth.html)和工作台共用 [shell.html](../internal/workbench/web/shell.html) 中的标志、站点图标以及 [shell.css](../internal/workbench/web/shell.css) 中的颜色、字体、页头、按钮与断点。[web.go](../internal/workbench/web.go) 在模板中内联公共样式及认证页专用的 [auth.css](../internal/workbench/web/auth.css)，无需开放工作台资源。登录前的示例仅切换内置示意图，点击「游客体验」才进入游客空间。首次改密与后台隐藏示例和游客入口。回归 TestAuthBrowser、TestMemberBrowser 和 TestGuestBrowser。

[工作台](../internal/workbench/web/app.js) 负责导航、历史链接和跨页跳转。[服务端](../internal/workbench/web.go) 按身份、空间与功能开关渲染可用导航。历史状态中的页面名不在导航中时回到复盘总览。API 仍由会话授权、成员白名单及 handler 校验。

默认入口为 `journal`。主导航按「日志、日历、买卖点」「总览、交易与持仓」「交易信号、风险」分组，每个页面只有一个 `data-view`。登录后的菜单按权限保留记录交易、数据同步、系统管理、退出登录和可选 PMCC。游客没有该菜单，仍可通过当前空间提示返回登录。

工作台的 [rewind.css](../internal/workbench/web/rewind.css) 按页头可用宽度调整组间距，避免与展开的 Agent 侧栏重叠。宽度不超过 610px 时七个入口同排在第二行，`--nav-height` 同步控制滚动定位和交易表头的吸附位置。短标签保留完整的无障碍名称。回归见 [TestWorkspaceNavigation](../internal/workbench/web_test.go)、[TestJournalBrowser](../internal/workbench/journal.browser.cjs) 和 [TestAuthBrowser](../internal/workbench/auth.browser.cjs)。

- [日志与日历](../internal/workbench/web/journal.js) 复用同一批平仓、评级和标签。每个平仓按完整引用和写入标识串行写笔记，离开输入框或日志时提交，退出或切换空间前等待写入。失败保留内存草稿和重试入口。会话结束清空当前页内容和草稿。
- [回放](../internal/workbench/web/replay.js) 在切笔、离开或会话结束时销毁定时器、观察器和在途行情请求。[日期刻度](../internal/workbench/web/charts.js) 共用首月、跨年与季度优先级，日志、总览与信号允许关键标签分两行。
- [信号路径](../internal/workbench/web/signal-paths.js) 接收 [leaps.js](../internal/workbench/web/leaps.js) 的报告和选择，不另发行情请求。信号页先读可用快照，按服务端的同步状态与下次刷新时间更新。离开页面或切换空间时取消请求和定时器，服务端自动同步独立运行。
- [预算](../internal/workbench/web/budget.js) 的减半开关复用 [模拟](../internal/workbench/web/sizing.js) 与热力图中的方案。刷新快照或切换账户会清空方案。
- 入口顺序为共享图表、独立页面脚本、app.js。新资源和 [rewind.css](../internal/workbench/web/rewind.css) 在 web.go 注册。回归见 [TestJournalBrowser 和 TestStudyBrowser](../internal/workbench/journal_browser_test.go)、TestMemberBrowser、TestGuestBrowser、TestGuestUsageBrowser。

PMCC 是首个按访问周期挂载的页面。入口在 [index.html](../internal/workbench/web/index.html)，页面内容在 [pmcc.html](../internal/workbench/web/pmcc.html)。管理员启用后才会得到模板、[独立样式](../internal/workbench/web/pmcc.css)和策略脚本。未进入页面时模板中的表单和图表不占用活动 DOM。

1. [charts.js](../internal/workbench/web/charts.js) 提供月份刻度、日期标签和折线。总览、买卖点、风险与信号使用同一套日期规则。跨年标签优先于普通月份，窄屏空间不足时先压缩年份标签，再跳过重叠项。
2. [page.js](../internal/workbench/web/page.js) 提供 `createPage(template, mount)`。首次 `open()` 克隆模板，传入 `signal`、`on` 和 `observe`。重复打开不会重复绑定。挂载函数返回刷新函数，供 `load()` 使用。
3. [pmcc.js](../internal/workbench/web/pmcc.js) 持有策略选择与保存状态，调用 [pmcc-scenario.js](../internal/workbench/web/pmcc-scenario.js) 处理情景。离页时 `close()` 取消档案、残值和试算请求，解绑事件、断开观察器并移除页面及弹窗。已提交的保存继续执行，返回时等待写入结束再取数，避免旧响应覆盖新页面。
4. 新页面应同步核对 Go embed、资源访问权限、脚本顺序、[发布脚本](../package-server.sh) 和 [.dockerignore](../.dockerignore)。模块内使用注入的请求函数，沿用会话空间校验。样式复用全局变量与基础组件。

## 分组交易的展示与调整

- 管理员原库、个人库且分组开启时，模板加载 [review-groups.css](../internal/workbench/web/review-groups.css) 和 [review-groups.js](../internal/workbench/web/review-groups.js)。脚本顺序为 overview.js、[trade-units.js](../internal/workbench/web/trade-units.js)、review-groups.js、journal.js，最后由 app.js 绑定导航和 API。web.go 同步控制嵌入资源和入口。发布脚本收录所有工作台 JS 和 CSS。
- `#groups?date=2026-03-04` 打开「整理分组」。日志、日历、已平仓都可进入。仅在页面内记住原列表、查询、分页、滚动位置和勾选的整笔引用。进入时按原行标识复核选择，按完整美东平仓日读取。逐笔回放或买卖点保留返回当前组的入口。切页、换日时放弃过期的读取结果。
- 组评草稿按空间和组隔离，依次保存。预览调整前等待相关草稿保存成功并采用返回版本。失败可重试，冲突时先重新读取和比较原稿。离开页面或结束会话清空内存，不将草稿放进本地存储。默认隐藏盈亏时，金额、颜色和辅助说明均不透露结果。
- 逐笔编辑、评级、标签、笔记和删除均携带开始操作时读取的 `tradeTarget`。旧记录换键后拒绝迟到请求，用户可以核对原草稿。浏览器旧账本导入只允许新建。有效组在日志、日历、买卖点和已平仓默认合并。组名、组评与成员明细分开保存。回撤归因、总览、默认导出与 Agent 查询均使用后端交易口径。
- [app.js](../internal/workbench/web/app.js) 用 `readTradeBook` 加载 `/api/trade-view`，按交易键、平仓引用和批次 ID 建索引。所有角色使用此路径。关闭分组后仍按完整平仓显示。trade-units.js 只管理写入目标、组评和日版本。journal.js 读取后端日月合计，trade-chain.js 读取原平仓及成交关系。切换工作空间时清除索引、范围查询、卡片定位、草稿和待执行动作。
- 导入、回撤、对话和方向筛选单独保存范围结果。读取失败保留错误提示，禁止用全量数据替代。写入成功后重新读取完整快照，忽略过期响应。买卖点并行读取行情与后端按日分配的点位。交易 CSV 与批次 CSV 共用当前筛选，默认导出保留交易顺序和局部标识。
- 交易页首次读取、导入和回填后都读取同一份交易与有效组快照。按美东日期整理时核对成员和批次标识，更新当日分组。日志与已平仓直接修改组评前，按日获取当前归属版本，核对组评版本、成员集合和原批次，按组排队提交。组员移出或版本变化时拒绝把旧草稿写到新对象。
- 回退时设置 `HUIKAN_REVIEW_GROUPS=0` 并重启。保留表、逐笔写入校验和导入联动。回归覆盖 TestJournalBrowser 的两种配置、TestReviewGroupsBrowser、TestReviewIdentityBrowser、TestReviewDateBrowser 及 TestReviewGroupRollback。

## 复盘总览

- `/#overview` 在所有工作台空间加载 [overview.js](../internal/workbench/web/overview.js)，位于 charts.js 之后、app.js 之前。web.go 嵌入并提供脚本，游客沿用 `/guest/assets/` 前缀。发布脚本和 .dockerignore 已覆盖 `internal/workbench/web/*.js`。
- app.js 以会话身份读取净值及指定账户、币种的资金调整结果。切换账户时清除旧选日、下钻与回撤详情，用请求序号丢弃过期结果及错误。同步后重新读取。会话结束使在途请求失效。补齐入口仅在管理员原空间与个人空间启用。
- overview.js 先按报表日对齐金额、计算历史回撤和区间参照，再为两张图选择同一批日期。切图、缩放、选日与周月下钻使用内存数据。主图和回撤图共用日期刻度和选日，资金不可比时保留净值。交易统计继续由 app.js 按当前空间的已平仓期权单独计算。
- 修改或下线前核对风险工作台跳转、回撤详情、平仓筛选及返回、同步页的账户范围。运行 `node --test internal/workbench/overview.test.cjs` 和 `TestEmbeddedPageAndAssets`。设置 `HUIKAN_AGENT_TEST_NODE`、`NODE_PATH` 后运行 `TestOverviewBrowser`、`TestGuestBrowser`、`TestMemberBrowser` 和 `TestFlexBrowser`。

## Agent 页面与授权

所有空间按顺序加载 Markdown、[agent.js](../internal/workbench/web/agent.js) 和 app.js。登录页面的工作台沿用 session.js 注入空间标识。游客加载 `/guest/assets/` 下的资源，打开面板时才向 `/guest/api/agent` 请求临时令牌。令牌和模型授权只在页面内存中保留，刷新或打开新页不继承。离页时尽力通知服务端清理，恢复缓存页面时重新加载。游客统计不采集 Agent 输入、回复、令牌和记忆。

回归 TestAgentBrowser、TestGuestBrowser、TestMemberBrowser，覆盖桌面、窄屏、拒绝外发、切换工作空间、交易卡片及临时记忆。

## 游客使用情况

- 只有游客模板在 app.js 之前引入 [guest-usage.js](../internal/workbench/web/guest-usage.js)。首次可见和实际切页在 app.js 上报。交易链路成功打开、模拟调仓有效变动在各自模块确认。浏览器临时保存访问编号、序号和有限的待发队列。隐藏页面暂停时长累计，跨日不补发旧批次，网络失败不影响工作台。
- [管理页](../internal/workbench/web/admin.html)由 auth.go 完成管理员和首次改密检查后单独返回。复用 shell.html、shell.css 和 session.js。[admin.js](../internal/workbench/web/admin.js) 管理三个栏目、邀请码及普通账号列表。用户名搜索和状态筛选只使用当前列表，完整邀请码在生成弹窗关闭后清空。
- 访问状态在标签页的 `sessionStorage` 中保存。本站 `localStorage` 仅为游客分析另存随机值及生成日，固定 30 个北京时间自然日有效。新访问检查有效期，过期换号。存储受限时仅发送单次事件。游客页说明用途，统计不关联账号和 Agent。
- [usage.js](../internal/workbench/web/usage.js) 在 charts.js 之后加载。手机端切换每日访问、功能覆盖和体验路径。点游客编号按完整派生键筛选，点访问编号打开单次详情抽屉。关闭详情保留筛选条件和页码，移除游客筛选恢复原列表。[usage.css](../internal/workbench/web/usage.css) 同时提供邀请码和用户管理样式。管理资源由 web.go 嵌入并校验身份，发布脚本已覆盖。下线游客统计时保留其他管理入口及到期数据清理路径。回归 TestAdminBrowser、TestGuestUsageBrowser、TestGuestUsageAccess 和 TestGuestIsolation。

## 买卖点链路

[trade-chain.js](../internal/workbench/web/trade-chain.js) 由 Go 嵌入并在 app.js 前加载，沿用 session.js 的空间头与请求处理。发布脚本的 `internal/workbench/web/*.js` 覆盖此资源。图表仍由 app.js 渲染。链路仅持有一次选择的证据、事件编号和日期分段，与 Agent 原消息的引用分开。

- 普通 K 线选日，聚合点按执行选择。链路操作和观察日独立。图内选点只刷新图下摘要、辅助线和时间线高亮，不自动滚页。主动点时间线仍可定位图表。短屏摘要随文档滚动，切段加载保留图高，缺行情时保留操作及空读数。已平仓或卡片入口先保留单笔，显式展开才取链路。选中不同操作时复用同一日期坐标，行情缺口只影响图上的标记。
- 离页、换标的或换卡片时取消链路请求，递增行情请求序号并清空旧视图。主动退出才恢复原日期、滚动和筛选。原卡片按会话、消息及排名复核，失效后提示重新查询。会话或空间变化由 session.js 处理。
- 下线时一起移除脚本注册、页面控件、链路样式、app.js 连接、卡片复核回调和只读路由。保留逐日明细、单笔定位、行情和账本读取。回归 TestChainBrowser、TestAgentBrowser 和 TestMemberIsolation。

## 下线清单

| 分类 | PMCC | 处理方式 |
| --- | --- | --- |
| 独占 | 策略页面与编辑器、专属样式和脚本、策略档案、残值、情景、Agent 目录 | 默认关闭。仅管理员启用后显示。关闭时策略脚本、样式和三个策略 API 返回 404 |
| 共享 | 日终快照、合约补全、账户查询、风险估值、定价、日期图、报表上传控件 | 不随策略关闭。持仓列表与风险工作台继续读取快照 |
| 兼容 | `#pmcc`、`/api/pmcc/positions/import`、`/api/pmcc/positions/sync`、`pmcc_position_days` | 旧链接回总览。保留接口名称、原权限及表结构 |
| 待确认 | 旧策略腿与滚仓、历史结算证据、未报送账户提示 | 删除前核对查询和数据留存需求。风险概览仍读取策略腿标识 |

独立复盘助手和市场温度页面的接口与专属代码已移除。保留交易评级、标签、全局 Agent 和 LEAPS 的 SPY/VIX 行情。旧偏好、规则与会话保留迁移兼容。回归见 [TestReviewAssistantOffline 和 TestMarketTemperatureOffline](../internal/workbench/agent_test.go)。

交易研究页面及任务处理代码已移除。旧配置不启用生产路由，`#research` 回总览。保留离线历史、独立原型及交易信号的 `/api/leaps/research`。回归见 [TestResearchOffline](../internal/workbench/offline_test.go)。

## 发布、观察与回退

- 关闭阶段保留实现与数据。PMCC 通过移除 `HUIKAN_PMCC` 后重启关闭，恢复时设置 `HUIKAN_PMCC=1` 再重启。旧页面需刷新。仅在目标构建包含策略实现时使用此恢复方式。
- 正式移除前记录构建标识、开关、环境、观察起止日和负责人。至少观察完整业务周期，核对策略接口流量、旧链接、JS 异常、后台同步与重试、持仓快照及风险覆盖。记录异常及处理结论，不记录账户明细或密钥。
- 如出现越权、共享入口不可用、重复保存或估值差异，停止发布并回退至上一个已验证构建及配置。重新检查健康接口、成员空间切换、持仓和风险。确认永久下线后再删除独占实现，表结构和历史数据清理由单独变更处理。

## 本轮验证

基线为提交 `97490b6` 加工作区已有改动。候选为本轮拆分后的工作树。改动前 Agent、成员、持仓浏览器用例通过。改动后增加 [TestPMCCBrowser](../internal/workbench/pmcc_browser_test.go) 和 [资源权限检查](../internal/workbench/web_test.go)。桌面 1440 和窄屏 390 覆盖策略持仓、情景、历史、编辑弹窗、离页取消、重复进入及跨年日期标签。关闭路径由 TestPMCCOffline、TestAgentBrowser 和 TestPositionsBrowser 覆盖。

运行 `go test ./...`、`go vet ./...`。设置 `HUIKAN_AGENT_TEST_NODE` 和 `NODE_PATH` 指向安装 Playwright 的 Node 环境后，运行 `go test ./internal/workbench -run '^Test(Agent|Member|Positions|PMCC)Browser$' -count=1`。浏览器使用临时测试服务、合成数据和行情夹具。发布包解压后分别执行 Go 与 Docker 构建。

本轮仅在本地验证，未发布候选版本，未完成线上业务周期观察，未决定永久移除 PMCC。
