# 前端模块与功能下线

## 页面如何接入

[工作台](../internal/workbench/web/app.js) 负责导航、历史链接和跨页跳转。[服务端](../internal/workbench/web.go) 按身份、空间与功能开关渲染可用导航。历史状态中的页面名不在导航中时回到复盘总览。API 仍由会话授权、成员白名单及 handler 校验。

PMCC 是首个按访问周期挂载的页面。入口在 [index.html](../internal/workbench/web/index.html)，页面内容在 [pmcc.html](../internal/workbench/web/pmcc.html)。管理员启用后才会得到模板、[独立样式](../internal/workbench/web/pmcc.css)和策略脚本。未进入页面时模板中的表单和图表不占用活动 DOM。

1. [charts.js](../internal/workbench/web/charts.js) 提供月份刻度、日期标签和折线。总览、买卖点、风险与信号使用同一套日期规则。跨年标签优先于普通月份，窄屏空间不足时先压缩年份标签，再跳过重叠项。
2. [page.js](../internal/workbench/web/page.js) 提供 `createPage(template, mount)`。首次 `open()` 克隆模板，传入 `signal`、`on` 和 `observe`。重复打开不会重复绑定。挂载函数返回刷新函数，供 `load()` 使用。
3. [pmcc.js](../internal/workbench/web/pmcc.js) 持有策略选择与保存状态，调用 [pmcc-scenario.js](../internal/workbench/web/pmcc-scenario.js) 处理情景。离页时 `close()` 取消档案、残值和试算请求，解绑事件、断开观察器并移除页面及弹窗。已提交的保存继续执行，返回时等待写入结束再取数，避免旧响应覆盖新页面。
4. 新页面应同步核对 Go embed、资源访问权限、脚本顺序、[发布脚本](../package-server.sh) 和 [.dockerignore](../.dockerignore)。模块内使用注入的请求函数，沿用会话空间校验。样式复用全局变量与基础组件。

## Agent 页面与授权

所有空间按顺序加载 Markdown、[agent.js](../internal/workbench/web/agent.js) 和 app.js。登录页面的工作台沿用 session.js 注入空间标识。游客加载 `/guest/assets/` 下的资源，打开面板时才向 `/guest/api/agent` 请求临时令牌。令牌和模型授权只在页面内存中保留，刷新或打开新页不继承。离页时尽力通知服务端清理，恢复缓存页面时重新加载。游客统计不采集 Agent 输入、回复、令牌和记忆。

回归 TestAgentBrowser、TestGuestBrowser、TestMemberBrowser，覆盖桌面、窄屏、拒绝外发、切换工作空间、交易卡片及临时记忆。

## 游客使用情况

- 只有游客模板在 app.js 之前引入 [guest-usage.js](../internal/workbench/web/guest-usage.js)。首次可见和实际切页在 app.js 上报。交易链路成功打开、模拟调仓有效变动在各自模块确认。浏览器临时保存访问编号、序号和有限的待发队列。隐藏页面暂停时长累计，跨日不补发旧批次，网络失败不影响工作台。
- [管理页](../internal/workbench/web/auth.html)完成管理员检查后加载 charts.js、usage.js 和 usage.css。访客详情使用模态抽屉，返回时保留筛选状态。统计和管理资产通过 web.go 嵌入，发布脚本已覆盖。下线时先关闭采集和面板，保留已到期数据清理路径，回归 TestGuestUsageBrowser、TestGuestUsageAccess 和 TestGuestIsolation。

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
