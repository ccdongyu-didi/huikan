# 回看 · 美股期权复盘系统

回看是一套本地美股期权复盘工作台，支持从 IBKR 批量导入成交、查看已平仓表现，通过全局 Agent 查询交易和查看证据。Go 服务同时提供页面与 HTTP API，交易和偏好存放在MySQL。

## 游客体验

在登录页或注册页点击「游客体验」，也可以直接打开 [本机游客工作台](http://127.0.0.1:8080/guest)。无需账号或邀请码。进入「交易与持仓」查看模拟持仓，点击一笔平仓的「买卖点」查看模拟日线和交易链路。风险工作台可以试算调仓，示例净值底线为 50,000 美元。交易信号使用内置的 SPY 和 VIX 历史行情。

游客共享只读模拟数据。每个美股交易日收盘后，首次查询会更新 12 笔平仓、24 日净值和一份持仓快照。点击游客提示旁的「登录工作台」可使用自己的账号。游客体验不会创建账号、占用邀请码或改变当前登录空间。

打开工作台 Agent，先问「亏损前三笔」，再问「分析亏损前三笔的共同点」。前者直接查模拟交易，后者在你确认后使用 DeepSeek。游客对话、卡片和临时记忆只在本页有效。刷新、服务重启或 Agent 闲置 30 分钟后无法恢复。请勿输入真实账户或个人信息。

## 管理员查看游客分析

管理员在 `/admin` 的「游客分析」中选择今天、近 7 天或近 30 天，按来源、设备、体验深度及功能筛选。桌面端可对照每日访问和功能覆盖，切到「体验路径」查看复盘与风险管理的各个步骤。手机端在同一区域切换这三种视图。点击最近访问中的一行可查看页面进入、关键操作和发生时间，关闭后保留筛选条件和页码。

统计仅覆盖上线后收到的游客事件，已登录成员工作台不采集。管理员本人进入游客页也计入一次匿名体验。

一次访问只在当前标签页短期延续。刷新沿用编号，闲置 30 分钟或跨北京时间零点后再次操作会生成新编号。不关联登录账号，不用长期 Cookie 或浏览器指纹。仅统计页面可见且最近 60 秒有交互的时长。事件保留 90 个自然日。断网、突然关闭页面和拦截请求可能导致遗漏。点击登录只表示意愿，次数不能用作人数或成功注册数。

系统库首次启动本版本时自动增建 `guest_events`。统计连接池仅使用系统库，独立于认证连接池。服务按小时分批删除过期记录，明细按序号去重，列表和汇总在查询时计算。前次评审与两种方案的取舍见[架构图](docs/reviews/guest-analytics/README.md)。

## 普通用户快速上手

1. 从管理员处取得一次性邀请码，在同一站点打开 `/register`。填写用户名、密码和邀请码，注册后自动进入示例空间。已注册的普通用户直接登录。
2. 在「总览」看模拟净值和盈亏，进入「交易与持仓」切换「当前持仓」与「已平仓」。打开 Agent 输入「亏损前三笔」，查看对应卡片，或打开「日历」查看平仓分布。示例按首次访问时最近已完成的美股交易日生成，包含 12 笔平仓、24 个日终净值和一份持仓快照。日志中的示例交易和回放日线为模拟数据，独立的「买卖点」仍可查询市场日 K。
3. 点击「进入个人空间」。从「交易与持仓 → 记录交易」手工填写平仓，或从右上角菜单进入「数据同步」上传个人 IBKR Flex XML。成交先预览再确认。净值、资金流水、持仓与结算选文件后直接导入。同一日期的快照会更新。手工记录只参与交易统计，账户表现和风险分析需对应的净值、资金流水或持仓报表。
4. 新用户的个人空间初始为空。点「查看示例」可随时返回练习，重新登录会沿用上次选择。两套数据分开保存，切换不会复制、合并或清空记录。

| 能力 | 游客 | 普通用户 | 管理员 |
| --- | --- | --- | --- |
| 复盘、持仓、日历、风险、买卖点、交易信号 | 只读体验 | 当前空间 | 管理员自己的数据 |
| 手工记账和 XML 导入 | 不开放 | 个人空间 | 管理员工作台 |
| Agent 本地查询和 DeepSeek 分析 | 模拟账户，外发前确认 | 当前空间，外发前确认 | 管理员空间，外发前确认 |
| 对话、卡片和记忆 | 本页临时保存 | 个人和示例空间分开保存 | 管理员空间保存 |
| 券商自动同步、后台回填、邀请码和用户管理 | 不开放 | 不开放 | 可用 |

示例空间禁止修改示例交易和上传真实报表。风险设置、Agent 会话及记忆也按空间分开。管理员可以管理账号状态，管理页不提供查看其他用户账本的功能。

## 功能概览

工作台默认打开「日志」。顶栏依次为「日志」「日历」「买卖点」「总览」「交易与持仓」「交易信号」「风险」。手机上七个入口排在第二行，窄屏下「交易信号」简写为「信号」，最窄时「交易与持仓」简写为「交易」。原有直达链接（如 `/#overview`）继续可用。

点右上角放大镜跨月查找交易，点对话图标打开 Agent。登录后，右上角菜单按权限提供记录交易、数据同步、系统管理和退出登录。管理员启用 PMCC 后也从这里进入。

| 页面 | 功能 |
| --- | --- |
| 交易日志 | 一次回看一笔平仓。先写复盘笔记、选执行评级和标签，点「回放」重看标的日收盘，点「看结果」再显示净盈亏和可用的后续行情。点「未评」只看待评级交易。 |
| 复盘日历 | 选择月份和日期，按标的、笔记、标签和评级查找平仓，点击记录返回日志。「显示盈亏」可查看当日和当月净盈亏。 |
| 复盘总览 | 先看所选账户的区间盈亏、期末累计盈亏和回撤。切换到「本金与净值」核对出入金。下方单列当前空间的已平仓期权统计和可用的同步状态。 |
| 交易与持仓 | 在「当前持仓」和「已平仓」之间切换，支持手动记录和编辑、分页、排序及开仓批次展开。 |
| 数据同步 | 按账户查看 IBKR 成交、账户净值、资金流水和日终持仓覆盖。一键更新、补历史、上传 XML 和查看每次重试。 |
| 已平仓 | 点击合约旁的「日志」写复盘，点击「买卖点」查看单笔开平仓标记。按执行纪律自评 A（按计划）、B（有偏差）、C（需改进），选「未评」清除。多批次共用平仓评级，支持排序和 CSV 导出。点「打标签」可同时记录「需要改进」和「值得重复」的行为。点击已有标签可修改，取消所有选择后保存即可清空。自定义标签可在当前账本复用，支持按类别、标签或未打标筛选，导出时分两列显示。 |
| 买卖点 | 按标的查看日 K、开平仓标记、合约张数和每日权利金净额。支持 Long／Short 筛选和自定义日期，美股和 ETF 优先读取 Nasdaq，失败、空数据或缓存过期且刷新失败时尝试 Yahoo Finance 已收盘日线。两者均无可用日 K 时，再尝试 Cboe 已收盘日线。SPX、XSP 使用 Cboe 指数行情。 |
| 连续复盘 | 用图下按钮，或在图表、标记获得焦点时按左右方向键。全部交易按有成交的日期移动，单笔按开平仓点移动，链路按操作逐步回看。原逐交易日按钮仍可查看无成交日。图下摘要随页面滚动。查看其他日 K 或手动翻段会保留当前操作，下一步从原操作继续。 |
| 交易链路 | 在买卖点图上点圆点，只有一笔时直接展开，多笔先选成交。点普通 K 线仍查看逐日明细。从已平仓或 Agent 卡片进入时，点「查看完整交易链路」展开，退出后回到原单笔。图上圆角矩形的 #序号与下方时间线联动，普通图和单笔图的圆点数字代表张数。绿色下方为买入，红色上方为卖出。跨度过长可切段，缺日 K 时仍可查看成交。 |
| 链路口径 | 连续成交和持仓快照能互相核实时，显示从开仓到清仓或核实截止日的持仓阶梯、剩余均价和已实现盈亏。展开每次平仓核对批次净贡献、评级与标签，复盘信息只读。仅有上传配对、归档不全或证据冲突时，只显示可核实的记录和小计，未知仓位用「—」。旧记录缺少账户映射时，可查看本次平仓的全部相符批次。 |
| 交易信号 | 仅支持 SPY。观察回撤与趋势，比较历史收益和继续下跌的频率。 |
| 风险工作台 | 设置最低净值，比较 SPY 跌 10% 的三种情景余量，查看资金调整后的账户回撤与按持仓标的切换的期权价格 × 时间热力图。 |
| 全局 Agent | 点击对话图标打开侧栏，查找功能、筛选平仓、查看交易证据、管理当前空间的记忆。 |

### 写一笔复盘

- 可写空间中，笔记最长 300 字，停笔或离开输入框会自动保存。可用 ⌘/Ctrl + Enter 立即保存。失败时草稿只留在当前页面，可重试或放弃修改。游客和示例交易只读。
- 同一笔 IBKR 平仓的多个开仓批次共用一份复盘。修改或清空笔记都保留原始批次备注，可在「成交明细」核对。交易记录导出同时保留复盘和原始批次备注。
- 日线是标的的收盘价。橙色区间从首次开仓到平仓，断线表示缺行情。拖动、移动鼠标或按方向键可逐日查看。开仓超出 366 天区间时在图下注明，完整交易仍可打开买卖点分段查看。

## 工作台 Agent

在「交易与持仓 → 当前持仓」选好账户，输入「当前持仓」可核对最近报表的持仓和浮盈亏，最多列出 12 个合约。在风险工作台选好账户和币种，输入「风险概览」可核对金额回撤、数据日和缺口。两类查询均在本地执行，后续授权模型请求会跳过这两类历史问答。持仓列表的搜索、分页和盈亏筛选不限制账户快照。

独立复盘助手已下线。请点击对话图标打开全局 Agent。旧版偏好和规则保留在原数据库中，不会自动写入 Agent 记忆。

1. 输入「记住我主要做超卖抄底」。登录后，明确的记住指令写入当前空间的 MySQL。游客使用「临时记忆」。模型提出的建议需确认，记忆支持新增、编辑和删除。
2. 输入「查看近三个月交易表现」。以浏览器当天为截止日，向前推三个日历月，月末取目标月最后一个有效日期，含首尾两天。按平仓日汇总可计算盈亏的期权，保留来源账户范围，替换交易页原先的搜索和方向等筛选。汇总包含全部匹配记录，证据最多列出最近 12 笔。点击交易行后可追问「这笔呢」。
3. 点「新对话」，问「近三个月交易是否符合我的理念？」。仅有“超卖抄底”时会追问判据。第一版仅核对单一入场日 VIX 下限，例如单独保存「VIX ≥ 30」为规则。阈值只是输入示例。使用本地交易信号数据中的当日 VIX，缺行情、缺开仓日期或同一平仓对应多个开仓日时标为无法判断。
4. 输入「找到亏损最大的交易，并在 K 线图上展示买入和平仓点」。先合并同一平仓的开仓批次，再按净盈亏找负值最小的一笔。缺省沿用明确的页面日期，其次采用已保存的日期偏好，没有偏好时查全部历史。只标记该笔期权在标的日 K 上的成交日，空头显示卖出开仓、买入平仓。缺行情会提示缺少的日期，跨度超过 366 天不能同时展示。在 Agent 侧栏点「退出单笔聚焦」可重新显示全部交易。
5. 输入「找出今年盈利的 Top 3 交易，并展示买卖点」。按今年 1 月 1 日至当天的平仓净盈亏降序选取正收益交易。默认打开第一笔，在 Agent 对话中按排名显示 1 至 12 张交易卡片。点卡片或「买卖点」切换标的和成交标记，点「交易记录」定位原始平仓。当前交易会在侧栏高亮，窄屏下侧栏自动收起，点 Agent 可回到刚才的卡片。

   逐笔排名和最近 N 笔支持 1 至 12 笔。「近三个月 Long Call 盈利排名」等未指定笔数的盈利或亏损排名默认展示最多 12 笔。两条查询路径都从本地平仓合并结果生成卡片，模型不能填写金额或编造交易。亏损只取负数并按净盈亏升序，盈利只取正数并降序。数量不足时显示实际笔数。举例：

   - 「近半年亏损 Top10」只展示卡片，保留当前页面。也可以问「最近 5 笔已平仓交易」。
   - 「近半年亏损 Top10，展示买卖点」同时打开第一笔的日 K。
   - 「在交易记录中筛选近半年亏损 Top10」按卡片顺序打开已平仓列表。清除筛选恢复普通排序。

   日期按平仓日含首尾两天。以 2026-12-22 为例，近半年从 06-22 开始，近 180 天从 06-26 开始，近一年从 2025-12-22 开始。近 N 周按 7N 天，本周从周一开始。支持上月、上季度、去年、2025 年第一季度及「2025-02-01 至 2025-03-15」。无效、冲突或全未来区间需要重新指定。

   支持在已平仓查询中组合标的、方向和期权类型，例如「近一年 SPY Short Put 亏损 Top10」「在交易记录中筛选最近 5 笔 Long Call」。Long 是买入开仓，Short 是卖出开仓，Call 与 Put 分别是看涨和看跌期权。英文关键词忽略大小写。股票代码与关键词重名时请加美元符号，如 `$LONG`。仅说看多或看空会请求澄清。暂不支持 Delta、DTE、持仓时长、合约张数和金额阈值筛选。

6. 可连续询问「最近三个月哪个标的亏损最多」「展示这个标的的全部交易」「把其中亏损最大的一笔放到 K 线上」。范围按会话保存。
7. 输入「工作台有哪些功能？」查看目录。支持直接打开复盘总览、按日期和标的查期权平仓、核对理念、定位证据和展示交易日 K。其余页面提供操作指引。Agent 无权修改交易、导入数据、调整风险设置或下单。

明确的排名和打开第几笔等快捷操作在本地执行。「近半年亏损前两笔，不要画图」只返回卡片。若要求解释、对比或带有无法识别的条件，助手会在获得授权后交给 DeepSeek 规划。模型可以追问缺失条件。只有一组匹配的排名时，分析文字可与本地生成的卡片同时显示。

### 让记忆影响工具

单独输入「记住 K 线图打开时默认使用逐日明细」。点「记忆」检查是否显示「工具偏好 · K 线 · 逐日明细」。已保存的同义默认指令按原始文本识别，无需重复保存。首版支持以下参数，每条记忆只写一个偏好。

| 参数 | 可用的记忆示例 |
| --- | --- |
| K 线显示 | K 线默认使用逐日明细 |
| 平仓查询范围 | 默认查询今年交易、默认查询全部历史交易 |
| 交易列表排序 | 默认按净盈亏降序、默认按净盈亏升序、默认按平仓日期降序 |

同类偏好以最近更新为准。当前明确指令优先，指定范围和追问对象优先于默认期间。模型和本地查询都经过相同的参数补全，回复末尾显示执行工具及偏好来源。未识别为工具偏好的文字以「认知记忆」保留，不会直接操作工作台。偏好变更从下次请求生效，手动打开图表不受影响。

例如查今年盈利 Top 3 并展示买卖点，切换三笔时均显示逐日明细。输入「这些交易符合我的交易理念吗」可核对本组交易。排名保留最多 12 个有序引用，重新查询前若记录被删除或账户改变会提示重新查询。不能用盈利结果替代策略证据。

每组交易卡片绑定对应的回复。继续提问后可以上翻，已登录用户刷新后也可以从当前空间的历史会话打开。恢复会话不执行动作。点击时本地核实交易，使用原问题指定的模式或当前偏好，不调用模型。原交易已删除或关键字段变化时请重新查询。升级前只存了文字的回复仍以文字展示。

登录用户的会话和记忆按用户与空间保存在业务库中，每个历史会话显示最近 100 轮。游客各页面在服务内存中独立保留最近 100 轮以内的对话（合计最多 256 KiB）和 20 条临时记忆。删除记忆后，新会话不会再从记忆中召回该条目，原对话文字仍保留。切换会话不会重放页面操作。

上述快捷操作在本地执行。其他自然语言请求使用下文的 DeepSeek 配置。首次外发前弹窗确认，授权持续到页面刷新。发送内容包括当前问题、当前会话最近三轮问答、页面和筛选条件、匹配记忆、功能说明。模型最多连续调用五轮，可以收到查询返回的合约、日期、数量、权利金、盈亏等摘要及交易引用。旧回答可能包含交易汇总或已删除记忆的文字。拒绝后仍可使用本地快捷操作。

管理员、普通用户和游客共用服务端的 DeepSeek 密钥。使用模型会消耗站点额度，不设每日或每页提问次数上限。单个服务进程最多同时处理 4 个游客模型问题，繁忙时可稍后重试或继续本地查询。密钥不会发到浏览器。

## QuantSkills 交易复盘（可选）

登录后在全局 Agent 输入「复盘近三个月的交易」或「trade-review 今年 long call」可直接在本机复盘。日期、账户和筛选沿用交易查询，统计全部匹配平仓。复杂问题经原有授权后，DeepSeek 可调用 `trade_review` 获取汇总。

使用 [QuantSkills 上游源码](https://github.com/quantskills/skill-trade-review/tree/4c274da0404173856340491c4146362921f13df0)（GPL-3.0-only）。在项目根目录安装，使用 Python 3.9～3.12。源码及环境留在本机，默认 Docker 镜像和服务包不含 Python 运行环境。

```sh
git clone https://github.com/quantskills/skill-trade-review.git data/devtools/trade-review
git -C data/devtools/trade-review checkout --detach 4c274da0404173856340491c4146362921f13df0
python3 -m venv data/devtools/trade-review-env
data/devtools/trade-review-env/bin/python -m pip install pandas==2.2.3 numpy==1.26.4
go test ./internal/workbench -run TestTradeReview -count=1 -v
```

适配器只向本地脚本传入标的、开仓方向和净盈亏（USD），调用上游汇总、归因及模式识别函数。未启用未平仓分析、外部行情、下单建议或上游 LLM。升级前请核对上游内部函数和规则。

## 架构

[目标架构](docs/target-architecture.md)说明模块如何协作、数据由谁维护，以及如何验收可选功能。下图展示当前运行结构。

按任务查阅 [业务领域与目录](docs/module-boundaries.md)、[前端模块与下线清单](docs/frontend-lifecycle.md)、[开发入口](AGENTS.md)、[模块依赖与数据流](docs/architecture.md) 和 [领域口径](docs/domain.md)。

第二轮后端改造见[表级所有权地图](docs/table-ownership.md)和[模块化实施方案](docs/backend-modularization-v2.md)。 参见[模块化单体验收与技术债评估](docs/architecture-acceptance.md)。

```mermaid
flowchart TB
    CI["GitHub Actions · Go 检查、构建与测试"] -->|集成测试| TestDB[("临时 MySQL 8.4")]
    CI -->|main 推送且检查通过| GHCR["GHCR · huikan:prod 和提交 SHA"]
    Archive[("旧复盘与研究历史 · 保留数据，无旧功能入口")]
    Public["公网浏览器"] -->|HTTPS · tradeview.work| Caddy["可选 Caddy 反向代理"]
    Caddy -->|容器网络 huikan:8080| Auth
    PageFrame["shell.html / shell.css · 共用标志、页头和基础样式"] --> SignIn["auth.html / auth.css · 登录、受邀注册与首次改密"]
    PageFrame --> AdminPage["admin.html / admin.js · 邀请码与用户管理"]
    AdminPage --> UsagePage["usage.js / usage.css · 游客分析、访问时间线与管理页样式"]
    UsagePage --> SharedCharts
    PageFrame --> UI["浏览器 · index.html / app.css / rewind.css<br/>日志 / 日历 / 买卖点 · 总览 / 交易与持仓 · 交易信号 / 风险<br/>搜索 / Agent / 按权限显示的操作与账户菜单"]
    UI --> Shell["app.js · 导航、历史链接与页面切换"]
    Shell --> JournalUI["journal.js · 平仓日志、评级、标签与日历"]
    JournalUI -->|读取交易、保存复盘| Auth
    JournalUI --> ReplayUI["replay.js · 标的收盘价回放"]
    ReplayUI -->|行情与交易日| Auth
    Shell --> SignalUI["leaps.js / signal-paths.js · 历史路径与行情"]
    Shell --> RiskUI["risk.js / budget.js / sizing.js · 预算与模拟"]
    SignalUI & RiskUI --> Auth
    ReplayUI & SignalUI --> SharedCharts
    Shell --> SharedCharts["charts.js · 月份刻度、日期标签与折线"]
    Shell -.->|管理员启用 PMCC| Lifecycle["page.js · 挂载、刷新、取消请求与解绑"]
    Lifecycle --> StrategyUI["pmcc.html / pmcc.css / pmcc.js / pmcc-scenario.js"]
    StrategyUI --> PMCC
    Shell --> OverviewPage["复盘总览 · 账户表现、回撤、已平仓期权统计与同步"]
    OverviewPage --> OverviewChart["overview.js · 逐日报表、区间参照、周月采样与选日"]
    OverviewChart --> SharedCharts
    RiskUI -->|按账户和币种查看回撤| OverviewPage
    Shell --> TradesPage["交易与持仓 #trades · 当前持仓与已平仓<br/>展开或收起批次时保留横向位置"]
    OverviewPage -->|净值快照、资金调整、平仓与覆盖| Auth
    TradesPage --> Auth
    TradesPage -->|单笔平仓聚焦| Chart
    Trades -->|修改复盘或删除交易| TradeApp["tradeapp · 交易与复盘事务"]

    subgraph Backend["Go 模块化单体 · 本机运行或 Docker Compose"]
        Boot["app · 配置与启动"] --> API["同源 HTTP API"]
        Boot --> Pools["mysqlstore · MySQL 连接与建表"]
        Boot -->|仅 migrate-sqlite| Offline["migration · 离线复制与行数核对"]
        Offline --> Pools
        API --> Workbench["workbench · 授权、查询与事务编排"]
        Workbench --> Queries["query · 平仓、持仓、风险概览与估值快照"]
        Queries --> LedgerDomain & PositionDomain & AccountDomain & BudgetDomain
        Workbench --> LedgerDomain["ledger · FIFO、平仓与已实现盈亏"]
        Workbench --> PositionDomain["positions · 日终快照、合约与持仓估值"]
        Workbench --> TradeApp
        TradeApp --> LedgerDomain
        TradeApp --> ReviewDomain["review · 平仓笔记、评级和标签"]
        Workbench --> Policy["identity · 注册、邀请、会话与空间授权"]
        Workbench --> Spaces["workspace · 成员选库、游客库、服务缓存、示例初始化与笔记"]
        Spaces -->|读取会话绑定| Policy
        Spaces -->|同一事务写入样例| LedgerDomain & AccountDomain & PositionDomain
        Spaces -->|游客模拟底线| BudgetDomain
        Workbench --> Agent
        Workbench --> Adapter["deepseek · 模型通信与流式校验"]
        Workbench --> BudgetDomain["risk · 压力测试、热力图与预算"]
        Workbench --> Valuation["riskapp · 预算与压力测试编排"]
        Valuation --> Queries & BudgetDomain
        Valuation -->|注入同日行情| Market
        BudgetDomain --> PositionDomain
        BudgetDomain --> Pricing
        Workbench --> Sync["ingestion · 报表导入、覆盖核对、同步与回填、按项重试"]
        Sync --> AccountDomain
        Sync --> HTTPX["httpx · HTTP 客户端、系统代理与 JSON 响应"]
        Sync --> LedgerDomain
        Sync --> PositionDomain
        BudgetDomain --> AccountDomain["account · 资金调整序列"]
        Workbench --> StrategyDomain["strategy/leaps · 信号与回测"]
        StrategyDomain --> Sessions["calendar · 美股交易日"]
        BudgetDomain --> Sessions
        API -->|GET /api/positions| Positions["按账户查看日终持仓"]
        Positions --> Queries
        API -->|GET /api/trade-chain| Chain["买卖点 · 当前空间只读链路"]
        Chain -->|按平仓键核对批次，缺账户映射时只查本笔| Queries
        Chain -->|注入事务内归档读取| Sync
        Queries -->|事务外还原持仓周期| LedgerDomain
        PositionDomain --> Snapshots[("持仓快照与合约资料")]
        Trades["交易管理"]
        Risk["风险工作台 · 风险预算 · 当前余量 / 三期限情景 / 回撤预警<br/>压力测试默认展开 · 价格 × 时间热力图 / 情景余量 / 模拟调仓"]
        API -.->|HUIKAN_PMCC=1| PMCC["PMCC 持仓工作台 · 默认关闭"]
        Workbench --> Market["market · 日线存取、公开行情缓存、SPY 与 VIX"]
        Market --> HTTPX
        LEAPS["交易信号 · SPY 指标、信号与历史表现"]
        Workbench -->|启动、收盘后、缺口重试| History["market.History · 按交易日核对 SPY 与 VIX"]
        History -->|仅查询缺项| Market
        History <-->|已确认收盘、来源、采集时间| SignalDB[("MySQL 系统库 · signal_daily")]
        History -->|共享公开行情快照| LEAPS
        Builtin["内置近期行情"] -->|游客和非参考模式缺项| LEAPS
        API --> Agent["全局 Agent · 功能说明 / 动作校验 / 个人记忆"]
        API --> Trades & Risk & Market & LEAPS
        Risk -->|定位来源缺口| Sync
    end

    SignIn <-->|登录 / 注册 / 改密| Auth["身份认证与权限检查"]
    AdminPage <-->|仅管理员 · 邀请码和账号状态| Auth
    UsagePage -->|仅管理员 · 查询游客记录| Auth
    SignIn -->|游客体验| Guest
    UI -->|仅游客页 · 不带凭证的事件| Auth
    Auth -->|POST /telemetry/guest| Collect["匿名统计入口 · 限流与事件白名单"]
    Auth -->|仅管理员查询| UsageAdmin["游客分析 · 访问列表与时间线"]
    Collect --> Analytics["guestanalytics · 幂等写入 / 按需汇总 / 到期清理"]
    UsageAdmin --> Analytics
    Analytics -->|独立连接池 · guest_events| SystemDB
    Auth -->|/guest| Guest["游客体验 · 模拟数据只读"]
    Guest -->|固定模拟库| Spaces
    Guest -->|POST /guest/api/agent| GuestChat["本页临时对话与记忆 · 服务内存"]
    GuestChat -->|只读模拟账户| Agent
    Spaces -->|游客专用| GuestDB[("MySQL · huikan_guest")]
    Auth --> Policy
    Policy <-->|用户 / 邀请码 / 会话 / 空间选择| SystemDB[("MySQL · huikan_system")]
    Auth <-->|管理员已完成改密| API
    Auth -->|普通用户| Member["个人工作台 · 服务端权限检查"]
    Member -->|会话身份与空间选择| Spaces
    Spaces -->|登录成员| Store["每人独立的业务服务"]
    Member -->|POST /api/agent| Agent
    Agent <-->|成员当前空间的会话与记忆| Store
    Store --> Personal[("MySQL · 每人独立个人库")]
    Store --> Demo[("MySQL · 每人独立示例库")]
    Member -->|公共行情| Market
    Trades -->|读写交易| DB[("MySQL · huikan_trades<br/>业务数据 / 同步进度与运行记录 / Agent 记忆")]
    Sync -->|成交 / 净值 / 资金 / 持仓报表| IBKR["IBKR Flex Web Service"]
    Sync -->|核对覆盖与保存结果| DB
    Risk -->|读取风险概览| Queries
    Risk -->|预算与压力测试| Valuation
    Risk --> Budget["手动风险底线 / 独立回撤预警 / 最近完整交易日三期限估值与滞后提示"]
    Budget <-->|美元账户预算，以美分保存| DB
    Budget -->|即时、30 天和 90 天固定冲击| Pricing
    Risk --> CloseHistory["按持仓日回溯同日收盘价，显示目标日不可用原因"]
    Market <-->|当前空间的收盘价、来源与 SPY / VIX 日线| DB
    CloseHistory -->|补取缺失行情| Market
    Market -->|日线缺失时核对 SPY 下一交易日昨收| Yahoo["Yahoo Finance"]
    Risk -->|逐合约校准与重估| Pricing[美式 Call / Put 定价]
    Agent <-->|管理员的会话与记忆| DB
    Agent -->|只读本地 VIX| Market
    Agent -->|本地持仓与风险概览| Queries
    Execution -->|平仓查询与引用核对| Queries
    Agent -->|新回复与历史回答| Markdown["本地 Markdown 渲染 · 表格和代码块独立滚动"]
    Agent --> Intent["识别查询约束、展示动作与分析需求"]
    Intent <-->|各角色确认后发送问题、上下文与工具结果| Adapter
    Adapter <--> DeepSeek
    Intent -->|本地快捷操作或校验后的模型计划| Execution["统一工具执行 · 偏好补全 / 引用核对 / 执行记录"]
    Execution -->|已平仓期权| QuantSkills["本地 trade-review · 统计、归因和模式识别"]
    Execution --> OptionFilters["开仓方向、期权类型与标的校验 / 排名笔数解析"] --> Cards["本地与模型共用逐笔结果 · 卡片与可选页面操作"]
    Cards -->|按会话核实平仓| Execution
    Execution -->|定位原记录| Trades
    Execution -->|展示单笔并核实标记| Chart["买卖点 · 标的日 K 逐日明细"]
    Chart --> ReviewSteps["浏览器内复盘 · 成交日 / 单笔开平点 / 链路操作"]
    ReviewSteps -->|按选择更新| ReviewReadout["图下摘要与选中标记"]
    Chart --> Market
    Market -->|获取日 K 与 VIX 收盘序列| Feeds["公开行情源"]
    Market -->|补取美股和 ETF 买卖点日 K| Yahoo
    Market -->|买卖点前两源均不可用| Cboe["Cboe 美股与 ETF 日线"]
    LEAPS -->|区间及策略参数| StrategyDomain
```

## 运行

需要 Go 1.23 或更高版本。首次部署时，在项目目录创建私密配置。已有配置请保留，勿覆盖。

```sh
mkdir -p data
(umask 077 && cp -n huikan.env.example data/huikan.env)
```

新身份库需要在 `data/huikan.env` 填入 `ADMIN_PASSWORD`，也可直接提供同名环境变量，环境变量优先。本机文件使用单行无引号的 `KEY=value`。选用随机且唯一的初始密码（8–64 个字符）。已初始化时无需再次提供。

### 本机 MySQL 8.4

新安装时生成数据库密码，已有 `data/mysql.env` 请保留。该文件只放一行 `MYSQL_PASSWORD=...`，更改文件不会更新已建库的密码。开发环境使用独立 Compose 项目，数据库只监听本机 `127.0.0.1:13306`。

```sh
test -e data/mysql.env || (umask 077 && echo "MYSQL_PASSWORD=$(openssl rand -hex 32)" > data/mysql.env)
docker compose -p huikan-dev -f compose.yaml -f compose.dev.yaml up -d --wait mysql
# 从 SQLite 升级时先执行下方的一次性迁移
go run .
```

打开 <http://127.0.0.1:8080>。开发时可用 `python3 dev.py` 启动。MySQL 服务重启后数据保存在 `huikan-dev_mysql-data` 卷。服务启动时自动建库建表，连接失败时直接报错。

自管 MySQL 可通过环境变量覆盖 `MYSQL_ADDR`、`MYSQL_USER`（默认 huikan）、`MYSQL_PASSWORD`、`MYSQL_PREFIX`（默认 huikan）及 `MYSQL_TLS`（远程连接建议设为 true，使用可信证书）。库名和权限范围必须匹配，参考 [mysql-init.sql](mysql-init.sql)。应用需要在此前缀下创建数据库及表、建立外键和读写数据。连接地址使用 host:port。

### 从 SQLite 一次性迁移

停止旧服务，备份整个数据目录，保留 WAL、身份库和成员目录。先启动空的 MySQL，再执行 `go run . migrate-sqlite`。默认只读 `data/trades.db`、`data/system.db` 和身份库映射下已有的 `workspaces/<随机标识>/{personal,demo}.db`。自定义旧路径可设置 `DB_PATH` 和 `AUTH_DB_PATH`。已停用的网页研究原型历史文件保留原处。

迁移命令先建表，在同一 InnoDB 事务中复制用户、密码哈希、会话、邀请和各空间的数据，逐表核对行数后提交。遇到非空目标表、未知旧表或写入失败会回滚本次数据写入，已建的空表会保留。原文件可用于回退，切换后新增的记录只写入 MySQL。迁移成功后再启动应用。

### 账号与邀请

- 首次启动自动创建唯一管理员 `dongyu`。先在本机登录并设置不同的新密码，再用新密码重新登录。删除配置中的初始密码。重启不会重置账号。
- 在右上角菜单进入「系统管理 → 邀请码」，生成邀请码并私下发给朋友。完整码只在生成后显示一次，关闭前请先复制。列表可按状态筛选，未使用的码可以撤销。朋友打开同一站点的 `/register`，填写用户名、两次密码和邀请码。普通用户可参阅[快速上手](#普通用户快速上手)。
- 管理页可禁用或恢复普通账号。禁用清除全部会话，恢复后须重新登录。登录有效期 7 天，退出仅结束当前会话。登录注册失败过多时请稍后重试。
- 游客首次查询时创建独立的 `huikan_guest` 库，沿用 `MYSQL_PREFIX` 和业务库建库权限。该库仅用于自动生成模拟数据，无需从旧库迁移。
- 使用与浏览器完全一致的 `APP_ORIGIN`，包括协议、主机和端口，不带路径。默认由本机监听地址推导。公网须设置 HTTPS 来源，例如 `https://tradeview.work`，反向代理须保留 Host，禁止缓存私有页面。完成本机首次改密后再发布。
- 身份库 `huikan_system` 保存账号及随机空间标识，管理员使用 `huikan_trades`，成员使用 `huikan_w_<标识>_personal` 和 `huikan_w_<标识>_demo`。停服后一并备份和恢复所有关联库与私密配置。恢复时先关闭公网入口，在身份库执行 `DELETE FROM sessions`，核对账号和邀请码后再开放访问。

### Docker Compose 运行

先准备 `data/huikan.env` 和 `data/mysql.env`。新安装需填写初始密码。默认 Compose 项目与本机开发项目使用独立的数据卷，MySQL 端口不对宿主机开放。

```sh
docker compose up -d --build
docker compose ps
curl -fsS http://127.0.0.1:18080/api/health
```

访问 <http://127.0.0.1:18080>。默认使用独立的空数据库，不挂载本机交易库，凭证由环境文件提供。容器内监听 8080，宿主机只绑定回环地址，避免与本地开发服务冲突。可用 `HUIKAN_PORT=18081 docker compose up -d --build` 更换宿主机端口。公网使用前先设置带身份验证的 HTTPS 入口，保护页面及所有 API。

容器 MySQL 使用 `mysql-data` 卷，旧版 `huikan-data` 仍挂载在 `/app/data`。升级旧容器前先备份，执行 `docker compose stop huikan`、`docker compose up -d --wait mysql`、`docker compose build huikan` 和 `docker compose run --rm huikan migrate-sqlite`，成功后再启动应用。避免执行 `docker compose down -v`，该操作会删除数据卷。

Compose 读取 `data/huikan.env`，首次创建容器身份库前单独填写初始密码。变更配置后执行 `docker compose up -d --force-recreate`，完成首次改密后移除初始密码并重建容器。配置文件由 Git 和 Docker 构建上下文排除。拥有 Docker 管理权限的人可以查看容器环境变量。公网来源通过宿主环境的 `APP_ORIGIN` 传入。

用 `docker compose logs --tail=100 huikan` 查看日志。代码更新后重新运行 `docker compose up -d --build`。

## API

| 功能 | 路由 |
| --- | --- |
| 游客体验 | `GET /guest` 和 `/guest/api/` 下的指定 GET 查询，见 [serveGuest](internal/workbench/member.go)。游客交易链路须携带 `X-Workspace: guest` |
| 游客事件 | `POST /telemetry/guest` 仅同源匿名事件，无读取能力 |
| 游客分析 | 管理员专属 `GET /api/admin/usage/overview`、`GET /api/admin/usage/visits`、`GET /api/admin/usage/visits/{key}`。列表可用 days、offset、source、device、depth、feature 筛选 |
| 登录注册 | `POST /api/auth/register`、`/api/auth/login`、`/api/auth/change-password`、`/api/auth/logout`，`GET /api/me` |
| 系统管理 | `GET /admin`、`GET/POST /api/admin/invites`、`POST /api/admin/invites/revoke`、`GET/POST /api/admin/users` |
| 服务健康 | `GET /api/health` |
| 当前持仓 | `GET /api/positions?account=…` 返回可选账户、目标交易日、实际快照日、配置状态和合约行。省略账户时默认按编号排序的首个账户。 |
| 交易记录 | `GET /api/trades`、`POST /api/trades`、`PUT /api/trades/{id}`、`DELETE /api/trades/{id}` |
| 复盘笔记、评级、标签 | `PATCH /api/trades/{id}`，按需提交 `note`、`rating` 或 `tags`。未提交的字段保持原值。 |
| 数据同步概览与运行记录 | `GET /api/ibkr/coverage`、`GET /api/ibkr/runs` |
| IBKR 批量导入 | `POST /api/import/ibkr` |
| 买卖点交易链路 | `GET /api/trade-chain?lotId=批次ID&event=open` 或 `event=close`，同源会话与当前空间头，只读 |
| 买卖点与日志日线 | `GET /api/market/candles`，日志附加 `sessions=1` 取得请求区间内已完成的交易日 |
| 交易信号与历史表现 | `GET /api/leaps/research`、`POST /api/leaps/research` |
| 全局 Agent | 登录用户使用 `POST /api/agent`。游客使用 `POST /guest/api/agent`，须带 `X-Workspace: guest`，首次 `start` 后携带本页的 `X-Guest-Agent`，离页时发 `end` |

迁移时缺失的期权字段使用默认值。旧版通用交易因缺少期权细节，不会计入期权盈亏统计；可在页面点击“补全”填写信息。仅管理员页面中符合期权字段格式的旧版 localStorage 记录会在同一浏览器来源下迁入 MySQL，迁移成功后才清除旧数据。浏览器会隔离 `file://` 与 `http://127.0.0.1` 的存储来源，因此从旧版 `file://` 页面写入的数据不会被新服务自动读取。

## 盈亏口径

普通期权按「方向调整后的权利金变化 × 合约张数 × 乘数 − 净手续费」计算。返佣冲减手续费。平仓日用于日历和期间统计。缺开仓明细、行权或指派的记录可按 IBKR 报表中的期权已实现盈亏入账。总览的「已平仓期权净盈亏」、胜率、盈亏比、笔数和手续费按当前空间全部可统计的美元期权平仓汇总。切换账户图的范围、币种或选日不会筛选这些交易。账户净值还包含未平仓估值等影响，两组结果可以不同。

## 批量导入 IBKR 成交

1. 在 IBKR 客户端门户建立 Activity Flex Query，输出选择 XML，在 Trades 区块选择 Executions。参见 [IBKR Flex 成交字段说明](https://www.ibkrguides.com/reportingreference/reportguide/tradesfq.htm)。
2. 导出时选择 Account ID、Conid、Trade ID、Asset Category、Currency、Level of Detail、Underlying Symbol、Expiry、Strike、Put/Call、Multiplier、Date/Time、Trade Date、Buy/Sell、Open/Close Indicator、Quantity、Trade Price、IB Commission、IB Commission Currency、Taxes、FIFO Realized P/L（XML 字段 `fifoPnlRealized`）和 Notes/Codes。日期选 `yyyyMMdd`，时间选 `HHmmss`，日期与时间以分号分隔。
3. 从右上角菜单打开「数据同步 → 历史补齐」中的「上传成交报表」，选择覆盖开仓和平仓的 XML 文件。上传请求总大小上限为 20 MiB。先检查预计影响，确认后才写入。导入后页面会显示新增笔数、已有笔数、忽略的行数和报表范围内的未平仓张数。

导入按账户、合约和交易方向做 FIFO 配对，支持分批开仓、分批平仓和空头交易。每组开平仓配对生成一条独立复盘记录，按配对张数分摊佣金和交易税。FIFO 结果可能与 IBKR 采用指定税务批次时的报表不同。处理美元期权成交。到期记录按报表价格平仓；行权或指派使用券商已实现盈亏，缺少盈亏时列入待补。反手成交根据可匹配的开仓批次拆分平仓和开仓，无法确定拆分时列入待补。净返佣以负手续费反映。检测到待手工复核的复杂头寸、取消或更正代码时，整批取消写入。批次内的重复成交会合并，相同配对重复导入会跳过已有记录。缺少对应开仓时，使用 IBKR 报表的已实现盈亏入账，手续费已包含在券商结果中。缺少开仓且没有可用盈亏的成交进入本次待补清单，其余成交继续导入。后续补齐开仓后，完整配对会替换同一笔券商盈亏记录；已有完整配对发生冲突时，整批取消写入。

`POST /api/import/ibkr` 接收 multipart 表单，可重复提交 `files` 字段，请求需带有 `X-IBKR-Import: 1`。

### 直接同步历史成交

在 IBKR Client Portal 启用 [Flex Web Service](https://www.ibkrguides.com/brokerportal/performanceandstatements/flex3.htm)，创建或选用包含上述字段的 Activity Flex Query。将 Flex Token 与 Query ID 配置为服务进程的环境变量 `IBKR_FLEX_TOKEN` 和 `IBKR_FLEX_QUERY_ID`，也可在 Git 忽略的 `data/ibkr-flex.json` 中配置 `{"token":"你的Token","queryId":"你的QueryID"}`。两个字段均使用字符串，环境变量配置优先。

从右上角菜单打开「数据同步 → 历史补齐」，选择成交及起止日期并点击「同步所选区间」。单次最多 365 天。服务下载报表后复用手动上传的配对和去重流程，结果区会显示新增、重复、待补及失败原因。若已入库平仓在新报表中出现不同配对，同步保留原记录并列出配对差异，其余有效成交继续入库。同步由用户触发。总览保留最近一次成功同步的时间、报表请求范围及待补和配对差异明细，刷新后仍可查看。也可从「总览」的同步状态或「交易与持仓」进入「数据同步」，可回看最近 20 条活动，包括同步进度、失败记录、待补成交和配对差异。新版批次有写入时，可从「查看本批交易」回到按批次筛选的交易记录。

### 一键更新最新数据

首页与数据同步页的「同步最新数据」会在后台依次更新成交、账户净值、资金流水和已配置的日终持仓。成交、净值与资金流水分别根据各自已有数据确定起点，重拉最近已覆盖的 7 个日历日以接收补记，再补到最近已结束的报表日。无对应历史时从最近 30 天开始。成交增量复用一键历史同步归档的开仓，净值按报表日更新，资金流水对账后入库。「同步概览」按账户及适用币种展示目标日、实际截至日和已核对区间。查看范围仅筛选页面，下载覆盖由 Flex 报表配置决定。报告晚到时，已保存的较早数据仍可查看。

「历史补齐」可按日期补成交、净值、资金和日终持仓，也可启动历史回填或上传 XML。资金流水会列出已核对区间之间的缺口，点击区间即可带入日期。「运行记录」保存每轮目标和分项结果，重试可以沿用原目标仅同步未完成的一项。复盘总览、交易记录与风险工作台可定位到对应数据项。缺少同日标的收盘价时，风险工作台提示缺失日期和标的。同步由用户点击触发。

### 一键同步历史成交

在「数据同步 → 历史补齐」点击「回填成交历史」。使用现有成交 Flex Query，后台按最多 365 天分段归档美元期权逐笔成交，从最近报表日向前查找本年及前四个日历年的历史。任务可在本地服务重启后继续，页面会列出券商未提供的区间。

按账户合并相邻报表后执行 FIFO，可配对跨年开平仓。遇到历史中段缺口后，较新区间的平仓会优先使用券商已实现盈亏，缺少该字段的成交列为待补。补齐缺口后重新配对，可升级原券商盈亏记录。与已有完整配对不一致时保留原记录并报告差异。

### 同步 IBKR 日终账户净值

1. 在 IBKR 新建一份独立的 Activity Flex Query，格式选 XML，勾选 [Net Asset Value (NAV) Summary in Base](https://ibkrguides.com/reportingreference/reportguide/net%20asset%20value%20%28nav%29%20summary%20in%20base.htm) 中的 Account ID、Report Date 和 Total。使用账户级汇总，日期选 `yyyyMMdd` 或 `yyyy-MM-dd`。
2. 在本地 `data/ibkr-flex.json` 保留原有 `token` 和成交 `queryId`，追加 `"navQueryId": "你的净值报表QueryID"`。若 XML 没有基础币种字段，追加 `"navCurrency": "USD"`（填写实际基础币种）。同步不同基础币种的账户时，由各账户的 XML 提供币种。也可通过 `IBKR_FLEX_NAV_QUERY_ID` 和 `IBKR_FLEX_NAV_CURRENCY` 设置。
3. 打开「数据同步 → 历史补齐」，选择账户净值和日期区间并点击「同步所选区间」。回到「复盘总览」的「账户表现」，按账户和币种查看 IBKR 报表快照。读取接口是 `GET /api/ibkr/nav`，同步接口是 `POST /api/ibkr/nav/sync`。

净值采用报表日期，只保存所选区间内的快照。若 IBKR 返回额外日期，页面会显示跳过的记录数。重复同步会更新该账户和币种当日的快照。账户净值包含出入金的影响，图表只排列有快照的报表日，并略过开头连续全为零的快照。

### 在复盘总览查看账户表现

资金可核对时默认显示「区间盈亏」。纵轴只看区间内的逐日盈亏和零线。即使本金是 100 万美元，也能直接读出哪天最高、哪天最低，波动有多少。绿色和正号表示高于期初，红色和负号表示低于期初。「本金与净值」另用一组刻度，虚线是本金，实线是净值。

点按任一图，或用日期滑块及方向键，核对所选日的两种盈亏、本金、净值、累计出入金、回撤和高点日。切换视图保留选日。顶部四项摘要不会随选日变化。当前回撤对应最近已核对报表日，区间最大回撤只统计所选范围内的已核对日期，高点可以早于范围起点。

以所选账户和币种的最新净值报表日为终点。默认近 6 月，近 1、3、6 月逐日展示，今年以来和近 1 年按周，全部按月。周、月可展开查看逐日数据，返回后恢复原视图和选日。切换范围不改变账户盈亏核算基线。

所有摘要与回撤都先按逐日报表计算。周月图保留范围首日、每周或每月最后一份快照、盈亏高低点、最深回撤日、出入金变化日和核对覆盖边界。例如 8 月累计盈亏从 0 降到 7 日的 −100 美元，12 日升到 +600，19 日回落到 +100，28 日以 +200 收尾。若此前高点为 0，最低点在 7 日，最深回撤却在 19 日，金额为 500 美元。这两个日期都会保留。

账户回撤以扣除本金后累计盈亏的历史高点为准。可按回撤深度、持续自然日或发生时间浏览历史，查看峰值次日至恢复或核算截至日的本地平仓记录。回撤详情以峰值收盘到谷底收盘的账户盈亏为准，其中包含未平仓估值。区间内开仓并平仓的同账户期权盈亏单独列示，跨期或缺开仓日期的批次留在其余账户变动。按标的、方向、Call／Put 的分组展示已核对平仓的全周期盈亏。

「数据同步 → 历史补齐」中的「回填净值历史」会在后台从最近报表日向前按最多 365 天分批回填，目标范围是本年及前四个日历年。任务和已写入快照会在 MySQL 中持久化。服务重启后自动恢复运行中的任务；有未获取区间时可点击「继续未完成区间」。页面显示实际取到的报表日期和失败区间。批次返回数据仅代表实际收到的快照，不能据此假定区间内每个营业日都齐全。

### 计算扣除出入金后的累计盈亏

1. 创建一份 XML Activity Flex Query，选中 **Cash Transactions** 的明细（Account ID、Type、Report Date 或 Date/Time、Amount、Currency、FX Rate to Base，以及可选的 Transaction ID），**Change in NAV** 的 Account ID、From Date、To Date、Deposits/Withdrawals（以及可选的 Currency、Internal Cash Transfers、Asset Transfers）和 **Transfers** 的资产类别。报表应涵盖所有现金出入金与划转，使用账户级字段。资金流明细会与券商区间净额核对。
2. 在本地 `data/ibkr-flex.json` 中追加 `"cashFlowQueryId": "你的资金报表QueryID"`，或设置 `IBKR_FLEX_CASH_FLOW_QUERY_ID`。基础币种优先读取报表，缺少时使用已有的 `navCurrency`。
3. 在「数据同步 → 历史补齐」选择资金流水和覆盖 NAV 的日期，点击「同步所选区间」。单次最多 365 天，可以连续同步相邻区间。回到「复盘总览」，按账户和基础币种查看结果。调整数据来自 `GET /api/ibkr/nav/adjusted`。

本金 = 基线日净值 + 基线日之后的净入金。累计盈亏 = 当日 NAV − 本金。资金基线取最近一段已核对且至少有两份净值快照的连续区间内的首份快照。显示的累计出入金从基线日之后算起。有证券转仓或资金流水无法对账的区间会提示错误。

区间盈亏 = 当日累计盈亏 − 期初累计盈亏。期初取首个可见报表日的前一份快照，要求已核对且基线相同。从账户首份有效快照开始查看时，以该快照为参照，图上注明「首末快照」。例如期初累计盈利 20,000 美元，首日和期末分别为 19,800 和 20,120 美元，图中首点为 −200 美元，末点为 +120 美元。

缺少可比期初时自动展示可用的本金与净值。净值已更新、资金核算滞后时，盈亏和回撤曲线止于实际核算日，末端未核对的金额留空。可通过「同步资金流水」定位相应账户及币种。游客和示例空间只读模拟报表。

## 风险工作台

在美元账户下点击「设置最低净值」，输入美元金额并保存。每个账户单独保存，清除底线后停止预算判断。零美元也是有效底线。管理员可通过 `GET /api/risk/budget?account=账户编号&currency=USD` 读取报告，返回的 `floor` 单位为美分。对同一地址 POST `{"floor":"180000.00"}` 按美元设置，或 POST `{"clear":true}` 清除。

- 最新净值余量为最新日终净值减手动底线。目标日数据不完整时，接口保留目标日和最新净值，在 `fallback` 返回最近完整交易日的估值。页面标注数据滞后、情景日期和目标日，历史情景余量按该日净值加该行期权盈亏减当前底线计算，不与当前调仓模拟对比。无完整交易日时显示数据不足。负数为缺口，零表示触线。实际净值已触线时优先提示，底线不会因出入金、历史高点或预警自动变化。
- 20% 回撤只触发预警。以最近已核对且净值连续的区间起点为 1，逐日乘以（日终净值减当日净入金）除以前一日净值，将所得单位净值与区间峰值比较。按日末资金流处理，资料不足或滞后显示待核对。原金额回撤仍按累计盈亏计算。
- SPY 从同一美东日终收盘价分别即时、30 和 90 个自然日跌至 90%，远期线性到价，固定各合约 IV，途中到期按路径折算内在价值。只重估 SPY 期权，其他资产不变。只检查三个终点，无法保证途中不触线。日期不齐、持仓覆盖不全或任一行无效时不判定整体通过。
- 点即时、30 天或 90 天，查看该行损益与情景净值。「情景金额明细」列出各行完整金额。黑条表示当前正余量，斜纹表示情景正余量，红条表示缺口，竖线为底线。
- SPY 预算与热力图来自目标日同一完整快照时，可打开「对比仓位减半」。每份合约保留原方向，目标张数除以二后向下取整，1 张会变为 0 张。橙点和模拟列显示结果。手动改张数后沿用自定义模拟，退出模拟可恢复实际持仓。模拟不会下单。
- 在下方压力测试中选择 SPY 并模拟调仓，回到预算面板可对比各期限的实际余量、模拟余量及差额。自由选点不会改变固定情景。估值基准变化后需重新模拟。

打开 <http://127.0.0.1:8080/#risk>，在预算区查看已核对区间的金额回撤和美东截至日。「查看回撤详情」跳转至同一账户的复盘总览，可查看区间最大回撤和持续时间。缺少日终估值时，在压力测试的「待核对」中选择「补齐持仓估值」。

压力测试按快照列出未平仓美元期权标的。默认选中持有的 SPY，否则按代码顺序选中首个标的。切换标的会退出模拟并重置选点。接口可用 `symbol=MSFT` 指定标的，`symbols` 返回可选列表。

压力测试按标的和美东交易日把已收盘的日线收盘价、来源保存到当前空间的 MySQL 表 `market_closes`。最近已收盘交易日的 SPY 日线缺失时，工作台会核对 Yahoo 分时行情的交易日期，只在它紧接目标交易日时采用 `previousClose`，来源记为「Yahoo Finance 昨收」。后续获取的正式日线可覆盖该值。即使行情源尚未返回目标日，也保存已返回的历史交易日。缺少目标日持仓、缺少同日收盘价或全部合约无法估值时，按日期倒序查找同账户、同标的最近可估值快照，显示实际估值日和原因（`fallbackReason`）。确认空仓时保留空仓状态。刷新时重新检查目标日，数据齐备后恢复。历史情景不代表当前持仓。

压力测试使用所选账户最近可用的 IBKR 快照、同一美东交易日所选标的收盘及期权日终价。按所选标的全部可估值的多空 Call 和 Put 汇总，独立于策略归档。热力图第 0 天对每个合约以日终价反推隐波，固定期限、隐波、年利率 4% 和股息率 1%，股票和 ETF 按美式、SPX 和 XSP 等指数按欧式估值，计算价差乘以净张数及乘数。零冲击变化为零。覆盖率按合约种数统计，部分覆盖时基准及情景净市值仅含同一批已覆盖合约。净值影响仅在同日美元净值为正时计算。

`GET /api/risk` 提供账户、快照日期、资金调整后的净值序列及同步缺口。旧参数 `exDate` 已忽略，响应不再包含 `alerts`、`exDate` 或 `stress`。兼容的即时估值接口为 `GET /api/risk/stress?account=账户编号&currency=USD&range=0.1`，可将 `range` 换为 `amount=30` 表示上下各 30 美元。默认 ±10%，21 个等距情景中第 6 个为 −5%。`target` 是目标日，`date` 是实际快照日，`covered` 是已估值合约数，`contracts` 含待核对所选标的合约，`unknown` 列出标的未知项。按相同索引核对 `points` 的分组贡献和各合约的 `changes`。

进入风险工作台时，「压力测试」默认展开，点击标题可以收起。切换持仓标的、幅度、期限、路径或显示单位时，热力图在原处更新，页面不会跳回顶部。

价格 × 时间热力图默认显示 ±20%、180 天。点击格子核对各合约贡献，点击日期下方到期张数查看多空明细。第 0 天显示即时价格冲击。未来各格独立假设所选标的从快照价线性到达目标价，固定各合约 IV、利率及股息率，按剩余自然日重估。到期按路径上的标的价计算内在价值并保留结算损益，不模拟指派、实物交割、提前行权、滚仓、费用或结算利息。完整覆盖且同日美元净值为正时，情景账户净值假设其他资产不变。

**选中格预算余量**在完整覆盖、美元净值为正且目标日与估值基准一致时显示。手动底线设定后，余量等于同日净值加选中格盈亏减底线。负值显示缺口。图内仅以蓝点或蓝色区间标记盈亏平衡。点击任意格查看当列临界价。相邻有效点线性插值，不跨缺失格推算，多交点或连续触线区间在图下列出。临界价只反映所选路径下各列终点，无法保证途中不触线。

切换实际和模拟持仓时，选中格的余量与临界价随当前持仓更新。查看调仓影响时，图下保留两组余量和差额。改变热力图路径不改变上方固定三情景测试。

热力图请求在即时估值接口上增加 `view=heatmap&days=180&range=0.2&path=linear`。支持 30、90、180、365 天和 ±5%、±10%、±20%、±30%。返回按日期排序的 columns，points 和逐合约数组按列排列，每列 21 个价格由低到高，页面按高到低展示。

切换到「立即到价」时传入 `path=instant`，假设所选标的当即到达目标价并保持，跨到期结算可能因此与线性路径不同。蓝色标记表示每列采样到的零盈亏价格或相邻异号格的线性插值，选中单元格可查看全部标记。连续零值合并为区间，不跨缺失格插值。采样可能漏掉格子之间的交点。

### 模拟调仓

在压力测试右侧进入模拟调仓。逐行输入目标张数，Short 同样填正数，填 0 表示平仓。折叠后可继续比较，退出、离开页面、刷新快照或换账户会清空临时方案。热力图支持悬停预览、点选锁定和按住查看原仓位。调仓影响为模拟减实际，两者共用快照日 NAV。

压力接口对已覆盖合约返回每单位 `unit.delta`、`unit.theta`（下一自然日价差）、`unit.down/up`（当日所选标的 −10%/+10% 价差）。浏览器用带方向的净张数乘实际乘数汇总。净现金流为目标与原张数之差乘报价、乘数后取负。例如以 $3 回补一张乘数 100 的空头，支出 $300，期权净市值增加 $300，初始净值不变。仅作情景比较，不下单，不计滑点和费用，不校验购买力、保证金或指派。可用 `node internal/workbench/sizing.test.cjs` 验证汇总逻辑。

### 压力测试的合约核对

风险工作台合并持仓快照和截至快照日的同账户、同 conid 期权成交。快照资料完整时无需历史成交。测试空间的 101 号 SPY 合约使用模拟基准价 640 美元，页面标明来源，个人空间仍要求同日真实收盘价。若提示缺资料，在「数据同步」选择对应账户，补齐覆盖开仓日的历史成交，再刷新风险工作台。已有 Open Positions 快照可直接重算。若标的、类型、行权价、到期日或乘数冲突，请按列出的合约编号核对原始成交。未知标的单列，已确认属于所选标的但无法估值的合约计入覆盖分母。


## PMCC 持仓工作台（暂时下线）

默认关闭桌面和移动导航、策略页面、Agent 目录和策略专用接口。旧链接回到复盘总览。策略档案和历史数据保留，普通持仓、风险工作台及共享的持仓报表导入与同步继续可用。恢复时设置环境变量 `HUIKAN_PMCC=1` 后重启服务。以下说明仅适用于启用后。

打开「PMCC」可切换「持仓」「价格情景」「策略历史」。默认显示最近完整美股交易日的持仓。策略标题下展示组合总盈亏、最近到期和短腿覆盖，以及 IBKR 快照状态和日期。新建档案时选择同账户、同标的的 Long Call 和 Short Call 开仓。候选来自历史回填或增量同步归档。每笔开仓只能归属一个策略。覆盖按成交时间、剩余张数和更远到期的标准乘数合约核对。券商报表精确到秒，同一秒的开平仓按该秒全部成交后的持仓核对。一张长腿只能在同一时点分配给一张短腿。长腿减仓后，工作台会提示仍在持的超配短腿。覆盖字段描述已有归属的策略腿关系。同账户、同标的仍在持有且尚未归入任何 PMCC 档案的短 Call 单独显示为「待归档」，确认归属后才纳入覆盖计算。

组合总盈亏 = 已实现盈亏 + 未实现盈亏。未实现盈亏按逐批剩余张数与开仓权益金计算，并计入剩余张数对应的开仓费。短腿历史净现金流包含已归档的期权收付和费用，单独列在资金明细中。持仓估值根据实际快照日的成交、日终报价和已核对张数计算。缺报价会保留已知张数。结算尚未核对时显示提示；行权或指派产生的交割头寸与成本需要继续核对，当前组合估值留空。时间线显示券商结算交易 ID。

长腿市值与短腿估算回补成本用同一零起点的条形刻度比较。默认按每张合约，可切换为按剩余张数汇总。条形总长使用已核对的 IBKR 日终报价 × 合约乘数，分段显示内在价值和时间价值。缺同日标的收盘时，灰色条仍展示已核对的总价值。期权报价或持仓张数待核对时，残值暂留空。点击条形可查看报价、行权价和估值日。接口为 `GET /api/pmcc/residual?strategyId=…&date=…`。

### 导入或同步日终持仓

在「交易与持仓 → 当前持仓」选择账户。页面按实际报表日展示剩余美元期权，按自然日计算到期天数。数据滞后时请从持仓页进入数据同步。首次打开「交易与持仓」默认显示已平仓，之后记住手动选择。持仓只读，浮盈亏不计入已平仓统计。

按标的、类型、方向、到期时间和盈亏筛选后，各标的与全部匹配合约分别汇总。净市值按带方向张数 × 乘数 × 日终价计算。优先使用券商未实现盈亏，缺失时用同日单位价差 × 带方向张数 × 乘数估算。各金额单独显示可计算合约数，无可用值时显示「—」。折叠和分页不改变范围。

建议在下方 Summary 增选 Underlying Symbol、Put/Call、Strike、Expiry、Cost Basis Price、Cost Basis Money、Position Value 和 FIFO Unrealized PNL 后重新同步。旧快照仍能查看数量，合约资料可从截至报表日的归档成交补齐。

1. 创建 IBKR **Activity Flex Query**，输出 XML，选择最近一个营业日。选中 [Open Positions](https://ibkrguides.com/reportingreference/reportguide/open%20positionsfq.htm)，使用账户级 **Summary**，关闭按模型或按日分列。包含 Account ID、Report Date、Asset Class、Currency、Conid、Quantity、Side、Multiplier、Mark Price 和 Level of Detail。使用真实账户编号，Date Format 可选 `yyyyMMdd` 或 `yyyy-MM-dd`。
2. 要导入到期、行权与指派，可同选 [Option Exercises, Assignments and Expirations](https://www.ibkrguides.com/reportingreference/reportguide/options_exercises_expirations_fq.htm)，包含 Account ID、Currency、Asset Class、Conid、Put/Call、Date、Transaction Type、Trade ID、Quantity、Trade Price 和 Comm/Tax。导入某个历史区间的结算也可使用独立 XML。
3. 在 IBKR「业绩与报告 → Flex Queries」查看含 **Open Positions** 的报表并复制它的数字 **Query ID**。在本机 `data/ibkr-flex.json` 将 `positionsQueryId` 设置为该数字，也可设置 `IBKR_FLEX_POSITIONS_QUERY_ID`。保存后可以直接重试，服务会重新读取配置。
4. 缺快照时从 PMCC 前往「数据同步」，定位到对应账户的日终持仓。在「历史补齐」可按日同步，或在「上传持仓与结算报表」上传券商 XML，支持仅包含结算事件的报表。首页「同步最新数据」也会请求已配置的持仓报表。

若最新完整交易日的报表尚不可用（错误码 1003），在线同步会再查前一个美股交易日。目标日报表待更新时，持仓、盈亏、残值及可计算的价格情景沿用最近的已存快照，并显示实际估值日。较新的成交或结算会提示待纳入快照。

同账户同报表日的持仓快照会更新，结算事件按账户和券商交易 ID 去重。状态和持仓估值由 `GET /api/pmcc` 提供。报表上传使用 `POST /api/pmcc/positions/import`，同步使用 `POST /api/pmcc/positions/sync`。

在「策略历史」查看资金明细、成交与结算，并确认滚仓。同日且同张数的旧短腿回补与不同合约的新卖出，可确认为同一次滚仓。记录分别展示滚仓净收付与旧腿已实现盈亏。

### 标的价格情景

在 PMCC 打开「价格情景」。以同一美东交易日的标的收盘价、已核对的日终持仓与 IBKR 期权报价为基准。可直接选择 ±5%、±10%、±$25 或 ±$50，也可在「自定义范围与图表设置」里调整范围、横轴单位和定价假设。悬停可同时预览两条曲线在该价位的数值，点按可选中该情景并更新滑块和明细。也可用滑块和明细行选择情景。展开逐点明细可同时查看涨跌幅与涨跌额，以及相对当前的盈亏变化、长短腿贡献和计入已实现盈亏的组合总盈亏。行情缺失时，可手工填写同日报价。基准日期变化后先刷新 PMCC。

每张合约按照其剩余自然日建二叉树，用日终报价反推隐含波动率。情景重新定价时只改变标的价格，维持全部期限、波动率、利率和股息率假设。利率与连续股息率初值分别为年化 4% 和 1%，可在页面修改。美式加入提前行权比较；欧式以到期收益贴现。相对当前的策略盈亏变化 = 各腿理论价变化 × 带多空符号的剩余张数 × 合约乘数。情景组合总盈亏 = 当前已核对的组合总盈亏 + 价格情景变动。情景值未包含假设平仓的价差和费用。

价格情景默认以左轴显示相对当前盈亏变化、右轴显示净 Theta。两条曲线共用标的价格横轴和零线，各自采用独立的纵轴刻度。左右指标可切换，右轴也可关闭。左轴选择「净 Delta」或「净 Theta」时，明细显示长短腿各自的贡献。净 Delta 是标的上涨 1 美元时的局部组合估值变化，用期权二叉树的首步上下节点估算。净 Theta 是维持该价位与波动率等假设、经过一个自然日后的组合估值变化。到期时使用合约到期价值。两项均按剩余张数、合约乘数和多空方向汇总，不含已平仓腿。接口为 `POST /api/pmcc/scenario`。

## 用 OpenSpec 管理功能变更

项目内的 Codex 工作流使用 `.agents/skills/openspec-*/`。已上线的行为写在 `openspec/specs/`，第一份规格是[风险工作台](openspec/specs/risk-workbench/spec.md)。正在讨论的改动放在 `openspec/changes/`。

1. 在 Codex 对话中输入 `$openspec-propose` 加一句需求，例如「增加单个策略的压力损失阈值」。Codex 会生成提案、规格增量、设计和任务清单。
2. 审查提案后，用 `$openspec-apply-change` 实现。代码修改沿用项目的 `huikan-development` skill。
3. 验收通过后，用 `$openspec-archive-change` 把变更归档并更新正式规格。

终端可校验规格。本机的独立 CLI 安装在项目忽略的 `data/devtools/` 下。

```sh
./data/devtools/openspec/openspec validate --all --strict
```

在配有全局 CLI 的开发机可直接执行 `openspec validate --all --strict`。工作流命令和 CLI 用法见 [OpenSpec 官方文档](https://github.com/Fission-AI/OpenSpec/blob/main/docs/getting-started.md)。

## 本地开发自动重启

用 Python 3 启动开发服务：

```sh
python3 dev.py
```

保存 Go 源文件、`internal/workbench/web/` 中的 HTML、CSS 或 JavaScript、`go.mod` 或 `go.sum` 后，脚本会自动构建并重启服务。构建失败时继续运行上一个成功版本。浏览器刷新后即可查看新页面。可沿用 `LISTEN_ADDR` 和 MySQL 配置，也可通过 `GO_BIN` 指定 Go 可执行文件路径。

## 全局 Agent 的 DeepSeek 配置

Docker Compose 使用服务器 `data/huikan.env` 中的 `DEEPSEEK_API_KEY`。修改环境文件后需要按现有 Compose 配置重建应用容器。也可以在容器持久卷中提供仅应用用户可读的 `/app/data/deepseek.key`，下一次提问生效。镜像和发布包不包含本机密钥。

如果已在 zsh 中设置 `DEEPSEEK_API_KEY`，在项目目录执行一次：

```zsh
[[ -n "${DEEPSEEK_API_KEY:-}" ]] && (umask 077; printf '%s\n' "$DEEPSEEK_API_KEY" > data/deepseek.key)
```

服务会在调用模型时读取密钥文件，保存后即可使用。该文件位于 Git 忽略的 `data/` 目录。如果服务启动时已设置 `DEEPSEEK_API_KEY`，环境变量优先。可通过 `DEEPSEEK_MODEL` 更换模型，默认使用 `deepseek-flash`。参见 [DeepSeek Chat Completions 文档](https://api-docs.deepseek.com/api/create-chat-completion/)。

## 目录结构

```text
.
├── main.go                  # 启动程序
├── dev.py                   # 本地开发与自动重启
├── docs/module-boundaries.md # 领域职责、数据归属与迁移范围
├── internal/
│   ├── app/                  # 配置、身份库检查、HTTP 启动与离线命令
│   ├── mysqlstore/           # MySQL 连接、库名校验和嵌入式 DDL
│   ├── migration/            # 停服后从 SQLite 迁移到 MySQL
│   ├── identity/             # 用户、邀请、会话与空间授权
│   ├── workspace/            # 成员选库、服务缓存与示例初始化
│   ├── ledger/               # 交易写入、FIFO、平仓聚合与盈亏
│   ├── query/                # 页面和 Agent 共用的工作空间查询
│   ├── review/               # 交易复盘笔记、评级与标签
│   ├── tradeapp/             # 交易删除和复盘更新的跨域事务
│   ├── positions/            # 快照、合约与日终估值
│   ├── account/              # 净值与资金调整
│   ├── riskapp/              # 预算与压力测试取数、行情及估值编排
│   ├── risk/                 # 预算、回撤预警、压力情景与热力图
│   ├── httpx/                # HTTP 客户端、代理与响应
│   ├── ingestion/            # IBKR 报表、导入事务、同步、回填与恢复
│   ├── strategy/leaps/       # 信号与回测
│   ├── agent/                # 会话、记忆、工具执行、证据与卡片
│   ├── model/                # 消息和工具调用协议
│   ├── deepseek/             # 模型请求、流式解析与工具参数拼接
│   ├── market/               # 日线存取、行情请求与缓存
│   ├── calendar/             # 交易日历
│   ├── optionpricing/        # 期权定价
│   ├── architecture/         # 包依赖测试
│   └── workbench/            # HTTP、空间授权、请求编排与尚未迁移的业务
│       └── web/              # 嵌入式页面与脚本
└── data/                    # 本地数据库和配置，由 Git 忽略
```

## 代码入口

| 文件 | 职责 |
| --- | --- |
| [main.go](main.go) | 命令分派，启动与配置见 [app](internal/app/run.go) |
| [server.go](internal/workbench/server.go) | API 路由，[handler.go](internal/workbench/handler.go) 绑定空间服务并恢复管理员任务 |
| [mysql.go](internal/mysqlstore/mysql.go) / [migrate.go](internal/migration/migrate.go) | MySQL 连接、分库建表和 SQLite 迁移 |
| [web/](internal/workbench/web/) | 页面结构、样式和交互脚本，由 Go 嵌入二进制 |
| [ingestion](internal/ingestion/) | 按空间管理 Flex 报表、导入事务、任务互斥、覆盖证据和重试 |
| [ledger](internal/ledger/) | 配对、写入冲突处理、平仓聚合与盈亏 |
| [query](internal/query/) | 平仓筛选及引用、持仓报告、风险概览、估值快照与预算候选日 |
| [riskapp](internal/riskapp/valuation.go) | 只读事务结束后请求行情，协调预算与压力测试 |
| [positions](internal/positions/) / [报表适配](internal/ingestion/positions.go) | 快照读写与券商报表适配 |
| [risk](internal/risk/) | 预算底线、情景重估、日期回退与数据缺口 |
| [agent.go](internal/workbench/agent.go) / [agent](internal/agent/) | HTTP 入口、会话、记忆、交易查询、模型授权与工具执行 |
| [model](internal/model/) / [deepseek](internal/deepseek/) | 通用消息与工具调用结构、DeepSeek 请求和流式响应校验 |
| [spy.go](internal/workbench/spy.go) / [market.go](internal/workbench/market.go) | 日 K 接口与行情客户端装配，调用 [Market](internal/market/) |

[GitHub Actions CI](.github/workflows/ci.yml) 在推送到 `main` 或创建、更新拉取请求时运行，也可从 Actions 页面手动触发。工作流使用与 Dockerfile 一致的 Go 1.27，检查格式、执行 `go vet`、构建并运行默认测试，再使用独立的 MySQL 8.4 服务容器运行集成测试。容器随任务结束销毁，无需配置仓库密钥。

运行 `go test ./...` 验证项目。真实 MySQL 集成测试需显式设置 `HUIKAN_TEST_MYSQL=1`、`MYSQL_ADDR` 和 `MYSQL_PASSWORD`，在临时实例运行 `go test ./internal/app ./internal/workbench -run ^TestMySQL -count=1`。测试创建随机前缀的数据库，完成后销毁临时实例。开发工作流见 [huikan-development 技能](.agents/skills/huikan-development/SKILL.md)。


## 交易信号

运行 `go run .` 后，打开 <http://127.0.0.1:8080/#leaps>。开发时可运行 `python3 dev.py`，保存代码后会自动重启服务。

- 首屏选取信号条件与 20、63、252 日观察期。「历史路径」以信号次日收盘为起点，按交易日对齐。选择信号日、点线条或展开样本列表可以切换路径。每组最多同时绘制 36 条，统计使用整个合格样本集。逐日数据或回测终点无法核对时保留统计并提示。
- 「最近行情」可切换 63、126、252 个交易日，查看收盘价、长期均线与满足条件的日期。鼠标、触屏和方向键可以逐日核对。「指标与信号明细」保留全部条件，点击后回到对应历史路径。
- 「SPY 历史表现」默认使用截至最新可用收盘日的近两个自然年，比较全部合格交易日、主回撤达标且在长期均线上方、主回撤达标且在均线下方或相等。可选择 20、63、252 个交易日，每个窗口只纳入已走完对应天数的样本。点击上涨或再跌频率查看计数和样本，明细按信号日期从新到旧排列。
- 「研究设置」可更改信号区间、指标窗口、阈值、去重日数和一年期对照门槛。把去重日数设为 20 即可做敏感性检验，点击「恢复参考设置」可回到文档默认值。

### 历史行情自动同步

服务启动后自动补齐 **2000-01-03 至最近已收盘交易日** 的 SPY 未复权收盘价和 VIX 收盘值。无需上传文件、连接 IBKR 或保持页面打开。首次运行需要能访问公开行情源。重启时先读系统库，已齐全的日期无需重新下载。

```mermaid
flowchart TD
    Clock["服务启动 · 美东收盘 · 缺口重试"] --> Check["按交易日分别检查 SPY 与 VIX"]
    Store[("系统库 signal_daily")] -->|读取已确认行情| Check
    Check -->|SPY 缺失区间| SPY["Yahoo Finance 未复权收盘<br/>Nasdaq、Cboe 补缺"]
    Check -->|VIX 缺日| VIX["Cboe VIX 历史文件"]
    SPY & VIX --> Verify["核对交易日、采集时间、价格和来源"]
    Verify -->|只保存已核实的缺项| Store
    Check -->|已有数据| Public["共享公开行情快照"]
    Verify -->|补入本次可用数据| Public
    Public --> Report["按区间计算指标、信号与回测样本"]
    Builtin["内置近期行情"] -.->|游客与非参考区间补缺| Report
    Report --> UI["交易信号 · 历史表现 · 覆盖提示"]
```

- SPY 优先向 Yahoo Finance 请求缺失区间，缺日再核对 Nasdaq 和 Cboe。VIX 单独下载 Cboe 的历史文件，只合并缺少的日期。两个序列分开计数。
- 美东收盘后自动增量同步，按交易日历处理节假日、提前收市和夏令时。上游未更新、限流或保存失败时，继续显示可用数据并自动重试。页面显示各自覆盖、缺口与来源。
- 管理员和成员共用系统库的公开行情。示例空间只读共享快照，游客只读内置行情。旧工作空间的 `leaps_daily` 记录原样保留，交易信号不再读取这些记录。
- 「文档参考区间」只用 **2000-01-03 至 2025-12-31** 的公开行情，统计 **2001 至 2024 年** 的信号。三个观察期共用具有完整 252 个交易日后续行情的样本。近两年、最新和自定义模式可用内置近期行情临时补缺，内置值不写入公共行情库。指标先预热再截取区间，缺日保留空位，跨缺口的指标与回测窗口跳过计算。

### 模块与数据模型

| 模块 | 输入与输出 |
| --- | --- |
| [market/history.go](internal/market/history.go) 与 [market/snapshot.go](internal/market/snapshot.go) | 维护共享快照，按交易日分别补齐 SPY 与 VIX，合并并发请求。 |
| [market/history_store.go](internal/market/history_store.go) | 系统库 `signal_daily` 按标的、美东交易日存储公开收盘价、来源和采集时间。 |
| `internal/strategy/leaps/indicators.go` | `[]Day` 与 `Settings` 生成每日 `Indicators`。 |
| `internal/strategy/leaps/signals.go` | 每日指标生成各自独立的 `Condition`，返回实际值、阈值和是否满足。 |
| `internal/strategy/leaps/backtest.go` | 指标、参数与日期范围生成事件 `Sample`、各窗口 `Outcome` 和分组统计。 |
| `internal/strategy/leaps/option.go` | 同一时点输入、单张合约报价与所选组样本生成 `OptionResult`。 |
| `internal/workbench/leaps.go` | 按模式裁剪共享行情并补充允许的内置值，向中文页面返回研究结果。研究配置和手填报价随请求传入。 |

执行 `go test ./...` 运行验证。用例覆盖文档中的信号、均线边界、跨组去重、次日入场、下行阈值、缺数据和到期成本。完整交易日历用合成价格验证 6,034 个合格信号日及最后日期。参考收益分布按实际取得的公开行情计算。

## 从 GHCR 更新已部署的工作台

推送到 `main` 且检查通过后，CI 使用仓库的 `GITHUB_TOKEN` 发布 Linux AMD64 镜像，更新 `ghcr.io/ccdongyu-didi/huikan:prod` 并保留完整提交 SHA 标签。拉取请求和手动运行只做检查。发布不会重启服务器。

首次发布的镜像默认私有。在服务器用有包读取权限的 GitHub 用户登录，密码提示处输入带 `read:packages` 权限的个人访问令牌（classic）。公开包可跳过登录。

```sh
sudo docker login ghcr.io -u ccdongyu-didi
sudo docker pull ghcr.io/ccdongyu-didi/huikan:prod
```

已有 MySQL 部署可在原项目目录加入 [compose.ghcr.yaml](compose.ghcr.yaml)，保留原有项目名、环境文件和数据卷。使用公网 Caddy 时执行下列命令，未启用公网入口时去掉 `-f compose.public.yaml`。更新应用会短暂中断服务。

```sh
sudo docker compose -f compose.yaml -f compose.public.yaml -f compose.ghcr.yaml up -d --no-build --no-deps --wait huikan
```

## 阿里云 Ubuntu 部署 tradeview.work

使用全新目录和空数据库。服务器须有公网 IP、Docker Engine 和 Compose 插件，SSH 用户须可运行 Docker。安全组先仅向自己的 IP 放行 SSH。在 Mac 项目根目录执行，替换登录名和 IP。打包采用源码白名单，包含当前未提交的源码，不复制本机数据库或私密配置。

```sh
server=ubuntu@公网IP
bundle=$(sh package-server.sh) && scp "$bundle" "$server:huikan.tar.gz"
ssh "$server"
```

在服务器首次安装，若目录已存在请先检查原有部署。

```sh
mkdir ~/huikan && cd ~/huikan && tar xzf ~/huikan.tar.gz
mkdir -m 700 data
cp -n huikan.env.example data/huikan.env
chmod 600 data/huikan.env
(umask 077 && echo "MYSQL_PASSWORD=$(openssl rand -hex 32)" > data/mysql.env)
nano data/huikan.env
# 填入唯一随机 ADMIN_PASSWORD 后保存
docker compose up -d --build
curl -fsS http://127.0.0.1:18080/api/health
```

在 Mac 新终端运行 `ssh -N -L 18080:127.0.0.1:18080 ubuntu@公网IP` 并保持连接。浏览器打开 http://127.0.0.1:18080 ，使用 dongyu 登录，改密并重新登录。服务器上删除 data/huikan.env 中的 ADMIN_PASSWORD 行，执行 `docker compose up -d --force-recreate`。若要迁移已有身份库，请先按上文的停服恢复流程操作。

完成阿里云 ICP 备案后，按要求在首页展示备案号和链接。将根域名 A 记录指向公网 IP，检查无错误 AAAA 记录。确认主机 80、443 空闲，在安全组和主机防火墙放行 TCP 80、443。无需安装宿主机 Caddy。仅配置根域名。服务器在 ~/huikan 下执行，后续更新也须使用两个 Compose 文件。

```sh
docker compose -f compose.yaml -f compose.public.yaml up -d --build
docker compose -f compose.yaml -f compose.public.yaml ps
docker compose -f compose.yaml -f compose.public.yaml logs --tail 50 caddy
```

证书签发后从外网执行，预期依次为 200 和 401，再用浏览器确认登录。

```sh
curl -sS -o /dev/null -w '%{http_code}\n' https://tradeview.work/api/health
curl -sS -o /dev/null -w '%{http_code}\n' https://tradeview.work/api/trades
```

关闭公网入口可执行 `docker compose -f compose.yaml -f compose.public.yaml stop caddy`，再用 `docker compose up -d --force-recreate huikan` 恢复 SSH 隧道访问。勿删除数据卷。

## 独立交易研究原型 V0.1

用自然语言发起一次研究。原型在 macOS/Linux 命令行运行，使用 Python 3.9–3.12、Docker 和 DeepSeek。无需启动 Go 服务。数据快照由用户事先准备，原型不连接工作台数据库。

```mermaid
flowchart LR
    S[授权 Parquet] -->|字段筛选| P[本地快照]
    C[Python CLI] -->|目标、字段、覆盖范围和聚合统计| L[DeepSeek]
    L -->|计划和代码| C
    C --> D[断网 Docker]
    P -->|只读| D
    D -->|本机校验与统计| C
    C --> R[本地研究目录和报告]
```

首次在项目根目录准备环境。合成样本输出到新目录，已存在时请换目录名。

```sh
mkdir -p data
python3 -m venv data/research-env
source data/research-env/bin/activate
pip install -r research_agent/requirements.txt
docker build -t huikan-research:v1 research_agent
python research_agent/research.py --help
python research_agent/snapshot.py data/example-snapshots
python research_agent/research.py --snapshot data/example-snapshots/1 '独立研究成交时间与规模的行为规律，检验其稳定性'
```

沿用 DEEPSEEK_API_KEY 或 data/deepseek.key，可设置 DEEPSEEK_MODEL。确认后产生模型费用。用 --directed 标注定向假设，默认自由探索。研究目标原文会发给模型，请勿包含身份信息或交易明细。模型生成的代码仅在容器运行。每组至少五个引用才回传计数和均值，这不能保证匿名性，只使用已授权脱敏快照。

默认 --calls 6、--experiments 5、--seconds 480，单实验最多 25 秒、512 MiB 内存和 1 MiB 输出。Ctrl+C 停止。每次运行打印 data/research-runs 下的目录，内含本地快照、manifest.json、plan.md、实验代码和结果，成功后生成 report.md 和 evidence.json。按本地敏感数据保管。保留同一 Docker 镜像及目录，用下面的命令复算。复算检验代码和样本结果，模型解释仍需核对。

```sh
python research_agent/research.py --replay data/research-runs/运行编号
TEST_DOCKER=1 python -m unittest discover research_agent
```

### 快照约定

schema.md 首行示例为 `timezone=America/New_York`。按该时区计算成交日。以下各列为白名单。日期范围由快照决定，须自行限定账户与区间。

| Parquet 文件 | 字段和口径 |
|---|---|
| trades.parquet | account 匿名账户、ref 唯一成交引用、ts 带时区时间戳、symbol 合约、side 买卖、qty 正数量、price 非负价格、currency 币种 |
| 成交可选列 | order_id、action、multiplier、close_group、fee、net_pnl。配对组按账户和币种区分，组内重复填写同一已扣费净额，只保留最后一笔上的净额。费用缺失或金额冲突时排除该组。 |
| positions.parquet 可选 | account、day、symbol、qty |
| nav.parquet 可选 | account、day、nav、currency |
| market.parquet 可选 | symbol、day、close |

day 为估值日期，缺失日不可用。盘中研究只能使用当时已知数据。阅读[合成数据盲测记录](research_agent/validation.md)了解能力边界。

## 交易研究工作台（已下线）

工作台不再加载交易研究页面、注册研究接口或打开研究任务库。原有 `HUIKAN_RESEARCH=1` 配置不再生效。交易库同级的 `research-web/` 目录保留历史任务、报告和证据。独立命令行原型、全局 Agent 和交易信号不受影响。

<details>
<summary>历史设计与操作记录（V0.2 至 V0.3，仅供开发参考）</summary>

1. 在「数据同步」完成 IBKR 历史成交同步。只导入配对结果时，系统没有可供研究的原始成交。
2. 填写研究目标，选择账户和纽约日期。留空表示全部可用范围。确认 Flex 报表使用纽约时间，其他时区请先更正数据源。
3. 点击「预览研究范围」。检查可用数据和排除原因。目标原文会发送给 DeepSeek，勿包含个人信息。另会发送研究规范、字段说明、时区、日期覆盖及分组统计。每次确认后最多 6 次调用、5 次实验、480 秒，按模型用量计费。取消不会退回已发生的模型费用。
4. 离开页面后任务继续运行。回到研究历史，打开实验核对代码、统计、分组顺序和匿名成交样本。统计不能证明模型解释正确。

```mermaid
flowchart LR
    UI[交易研究页面] --> V{目标、日期和时区校验}
    V -->|缺项提示| UI
    V -->|预览与确认| G[Go 研究接口]
    DB[(本地交易库)] -->|只读| G
    G -->|脱敏数据管道| P[Python worker]
    P -->|计划与汇总| L[DeepSeek]
    P -->|只读 Parquet| D[断网实验容器]
    P -->|结构化事件| G
    G --> H[(独立任务库)]
    P --> R[报告与实验档案]
    R -->|按归属和编号读取| G
```

范围只包含当前 Flex 查询配置的美元美股期权成交。最高每表 5 万行，转换请求上限 32 MiB。每个原始成交按账户及成交号去重。开平仓匹配完整且费用已知的平仓才计净盈亏，按方向计算价差乘数量与合约乘数，扣除净费用。跨区间配对、反手及缺少开仓的券商已实现收益不计入。辅助表限已选账户及日期，持仓仅含匹配合约的 PMCC 日终数据，行情仅含有 SPY 成交时的本地 SPY 日线，缺失日不补零。

任务历史存放于交易库同级 research-web/tasks.db。每次研究的匿名快照、证据、代码和报告保留在 research-web 下的独立任务目录，不自动过期。预览不生成快照文件，确认凭据 10 分钟失效。工作台重启会中断运行中的任务，不自动重新计费。CLI 旧目录不自动导入。需要离线复验时使用上方 --replay 命令，指定对应网页任务目录。

### 领域知识增强的交易研究 V0.3

在旧版交易研究页面输入「研究近半年的交易，找出问题」。系统在预览阶段按纽约日期回退六个日历月，含起止日。近 N 天含今天，今年从 1 月 1 日起。也可输入一对 YYYY-MM-DD 日期。日期解析使用规则，其他表述请手动选日期并核对预览。日期冲突时选择目标或选择器范围再确认。CLI 使用同一解析器，冲突时追加 --choose goal 或 --choose picker 配合 --start 和 --end。历史数据的最后成交日可能早于请求终点。

```mermaid
flowchart LR
  A[研究目标与日期] --> B[范围确认与快照复核]
  B --> C[本地盈亏概览]
  C --> D[选择方法及竞争假设]
  D --> E[隔离实验选择样本]
  E --> F[本地计算命名统计与证据编号]
  F -->|反例或换题| D
  F --> G[数字与引用核验]
  G --> H[独立上下文审查]
  H -->|预算允许时补验| D
  H --> I[报告及样本复核]
```

[方法卡](research_agent/methods.json)提供期权、LEAPS、PMCC、行为序列与统计检验的适用条件。模型预先声明分组和指标，实验仅返回匿名引用列表，宿主按原始列复算张数、价格、费用、净盈亏或成交计数。分母为该指标可用的全部引用数，分组允许重叠。小组和可拆分出小组的组合不发布数值，个人账户、逐笔记录和集中度留在本地。外发数据包括目标、方法说明、日期范围、字段、通过检查的盈亏和分组统计。

独立审查复用同一模型和总预算，使用隔离上下文。完成仅表示执行结束。审查降级时仅列本地统计，驳回的判断不作为发现；补验额度不足显示部分完成。旧版报告不会自动补审。新档案增加 overview.json、分组定义、审查记录和证据索引。完整对照见[验证记录](research_agent/validation.md)。

</details>
