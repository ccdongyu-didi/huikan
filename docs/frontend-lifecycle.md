# 前端模块与功能下线

## 页面如何接入

[登录与注册](../internal/workbench/web/auth.html)和工作台共用 [shell.html](../internal/workbench/web/shell.html) 中的标志、站点图标以及 [shell.css](../internal/workbench/web/shell.css) 中的颜色、字体、页头、按钮与断点。[web.go](../internal/workbench/web.go) 在模板中内联公共样式及认证页专用的 [auth.css](../internal/workbench/web/auth.css)，无需开放工作台资源。登录前的示例仅切换内置示意图，点击「游客体验」才进入游客空间。首次改密与后台隐藏示例和游客入口。回归 TestAuthBrowser、TestMemberBrowser 和 TestGuestBrowser。

[工作台](../internal/workbench/web/app.js) 负责导航、历史链接和跨页跳转。[服务端](../internal/workbench/web.go) 按身份、空间与功能开关渲染可用导航。历史状态中的页面名不在导航中时回到复盘总览。API 仍由会话授权、成员白名单及 handler 校验。

默认入口为 `journal`。主导航按「日志、日历、买卖点」「总览、交易与持仓」「交易信号、风险」分组，每个页面只有一个 `data-view`。登录后的菜单按权限保留记录交易、数据同步、系统管理、退出登录和可选 PMCC。游客没有该菜单，仍可通过当前空间提示返回登录。

工作台的 [rewind.css](../internal/workbench/web/rewind.css) 按页头可用宽度调整组间距，避免与展开的 Agent 侧栏重叠。宽度不超过 610px 时七个入口同排在第二行，`--nav-height` 同步控制滚动定位和交易表头的吸附位置。短标签保留完整的无障碍名称。回归见 [TestWorkspaceNavigation](../internal/workbench/web_test.go)、[TestJournalBrowser](../internal/workbench/journal.browser.cjs) 和 [TestAuthBrowser](../internal/workbench/auth.browser.cjs)。

- [日志与日历](../internal/workbench/web/journal.js) 复用同一批平仓、评级和标签。每个平仓按引用串行写笔记，离开输入框或日志时提交，退出或切换空间前等待写入。失败保留内存草稿和重试入口。会话结束清空当前页内容和草稿。
- [回放](../internal/workbench/web/replay.js) 在切笔、离开或会话结束时销毁定时器、观察器和在途行情请求。[日期刻度](../internal/workbench/web/charts.js) 共用首月、跨年与季度优先级，日志、总览与信号允许关键标签分两行。
- [信号路径](../internal/workbench/web/signal-paths.js) 接收 [leaps.js](../internal/workbench/web/leaps.js) 的报告和选择，不另发行情请求。[预算](../internal/workbench/web/budget.js) 的减半开关复用 [模拟](../internal/workbench/web/sizing.js) 与热力图中的方案。刷新快照或切换账户会清空方案。
- 入口顺序为共享图表、独立页面脚本、app.js。新资源和 [rewind.css](../internal/workbench/web/rewind.css) 在 web.go 注册。回归见 [TestJournalBrowser 和 TestStudyBrowser](../internal/workbench/journal_browser_test.go)、TestMemberBrowser、TestGuestBrowser、TestGuestUsageBrowser。

PMCC 是首个按访问周期挂载的页面。入口在 [index.html](../internal/workbench/web/index.html)，页面内容在 [pmcc.html](../internal/workbench/web/pmcc.html)。管理员启用后才会得到模板、[独立样式](../internal/workbench/web/pmcc.css)和策略脚本。未进入页面时模板中的表单和图表不占用活动 DOM。

1. [charts.js](../internal/workbench/web/charts.js) 提供月份刻度、日期标签和折线。总览、买卖点、风险与信号使用同一套日期规则。跨年标签优先于普通月份，窄屏空间不足时先压缩年份标签，再跳过重叠项。
2. [page.js](../internal/workbench/web/page.js) 提供 `createPage(template, mount)`。首次 `open()` 克隆模板，传入 `signal`、`on` 和 `observe`。重复打开不会重复绑定。挂载函数返回刷新函数，供 `load()` 使用。
3. [pmcc.js](../internal/workbench/web/pmcc.js) 持有策略选择与保存状态，调用 [pmcc-scenario.js](../internal/workbench/web/pmcc-scenario.js) 处理情景。离页时 `close()` 取消档案、残值和试算请求，解绑事件、断开观察器并移除页面及弹窗。已提交的保存继续执行，返回时等待写入结束再取数，避免旧响应覆盖新页面。
4. 新页面应同步核对 Go embed、资源访问权限、脚本顺序、[发布脚本](../package-server.sh) 和 [.dockerignore](../.dockerignore)。模块内使用注入的请求函数，沿用会话空间校验。样式复用全局变量与基础组件。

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
- [usage.js](../internal/workbench/web/usage.js) 在 charts.js 之后加载。手机端切换每日访问、功能覆盖和体验路径，单次访问在模态抽屉中打开。关闭详情保留筛选条件和页码。[usage.css](../internal/workbench/web/usage.css) 同时提供邀请码和用户管理样式。管理资源由 web.go 嵌入并校验身份，发布脚本已覆盖。下线游客统计时保留其他管理入口及到期数据清理路径。回归 TestAdminBrowser、TestGuestUsageBrowser、TestGuestUsageAccess 和 TestGuestIsolation。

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
