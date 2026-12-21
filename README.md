# 回看 · 美股期权复盘系统

回看是一套本地美股期权复盘工作台，支持从 IBKR 批量导入成交、查看已平仓表现，并用 DeepSeek 对交易做多轮复盘。Go 服务同时提供页面与 HTTP API，交易和偏好存放在本地 SQLite。

## 功能概览

| 页面 | 功能 |
| --- | --- |
| 复盘总览 | 净盈亏、胜率、盈亏比和净手续费。账户表现按 IBKR 有净值快照的报表日展示本金、账户净值和扣除本金盈亏。 |
| 交易记录 | 手动记录和编辑、IBKR 批量导入、分页、排序及开仓批次展开。 |
| 盈亏日历 | 按平仓日显示净盈亏，切换月份时同步显示当月净盈亏。 |
| 买卖点 | 按标的查看日 K、开平仓标记、合约张数和每日权利金净额。支持 Long／Short 筛选和自定义日期，SPX、XSP 使用 Cboe 指数行情。 |
| 抄底信号 | 观察回撤与趋势，比较历史收益和继续下跌的频率，试算长期 Call 的到期成本。 |
| PMCC 持仓工作台 | 查看长短腿剩余张数、到期日和覆盖关系。用 IBKR 日终快照核对持仓与组合盈亏，回看滚仓和结算。 |
| 风险工作台 | 设置最低净值，比较 SPY 跌 10% 的三种情景余量，查看资金调整后的账户回撤与账户级 SPY 期权价格 × 时间热力图。 |
| 市场温度 | SPY 超卖与企稳、VIX 恐慌观察、CNN 贪恐指数、有效联邦基金利率和市场事件。 |
| 复盘助手 | 多轮追问、复盘偏好、逐笔交易引用、日 K 跳转和模型调用调试。 |
| 全局 Agent | 从右下角打开侧栏，查找功能、筛选平仓、查看交易证据、维护个人长期记忆。 |

## 工作台 Agent

1. 输入「记住我主要做超卖抄底」。明确的记住指令直接写入本地 SQLite，模型提出的建议需确认。点「记忆」可新增、编辑和删除。
2. 输入「查看近三个月交易表现」。以浏览器当天为截止日，向前推三个日历月，月末取目标月最后一个有效日期，含首尾两天。按平仓日汇总可计算盈亏的期权，保留来源账户范围，替换交易页原先的搜索和方向等筛选。汇总包含全部匹配记录，证据最多列出最近 12 笔。点击交易行后可追问「这笔呢」。
3. 点「新对话」，问「近三个月交易是否符合我的理念？」。仅有“超卖抄底”时会追问判据。第一版仅核对单一入场日 VIX 下限，例如单独保存「VIX ≥ 30」为规则。阈值只是输入示例。使用本地抄底信号数据中的当日 VIX，缺行情、缺开仓日期或同一平仓对应多个开仓日时标为无法判断。
4. 输入「找到亏损最大的交易，并在 K 线图上展示买入和平仓点」。先合并同一平仓的开仓批次，再按净盈亏找负值最小的一笔。缺省沿用明确的页面日期，否则查全部历史。只标记该笔期权在标的日 K 上的成交日，空头显示卖出开仓、买入平仓。缺行情会提示缺少的日期，跨度超过 366 天不能同时展示。点「显示全部交易」退出聚焦。
5. 可连续询问「最近三个月哪个标的亏损最多」「展示这个标的的全部交易」「把其中亏损最大的一笔放到 K 线上」。范围按会话保存。
6. 输入「工作台有哪些功能？」查看目录。支持直接打开复盘总览、按日期和标的查期权平仓、核对理念、定位证据和展示交易日 K。其余页面提供操作指引。Agent 无权修改交易、导入数据、调整风险设置或下单。

会话和记忆按登录用户保存在业务库中。历史会话显示最近 100 轮。删除记忆后，新会话不会再从记忆中召回该条目，原对话文字仍保留。切换会话不会重放页面操作。

上述快捷操作在本地执行。其他自然语言请求沿用复盘助手的 DeepSeek 配置。首次外发前弹窗确认，授权持续到页面刷新。发送内容包括当前问题、当前会话最近三轮问答、页面和筛选条件、匹配记忆、功能说明。模型最多连续调用五轮，可以收到查询返回的合约、日期、数量、权利金、盈亏等摘要及交易引用。旧回答可能包含交易汇总或已删除记忆的文字。拒绝后仍可使用本地快捷操作。模型调用可能产生费用。

## 架构

```mermaid
flowchart TB
    UI["浏览器 · index.html<br/>复盘总览 / 交易记录 / 盈亏日历 / 买卖点 / 市场温度 / 抄底信号 / 复盘助手"]

    subgraph Backend["Go 服务 · 本机运行或 Docker 单容器"]
        API["同源 HTTP API"]
        Trades["交易管理与 IBKR 批量导入"]
        Market["行情与市场事件"]
        Review["Eino 复盘 Graph · ToolsNode"]
        LEAPS["抄底信号 · 指标 / 信号 / 回测 / Call 试算"]
        Risk["风险工作台 · 风险预算与回撤 / 价格 × 时间热力图及预算耗尽线 / 模拟调仓"]
        API --> Agent["全局 Agent · 功能说明 / 动作校验 / 个人记忆"]
        API --> Risk & Trades & Market & Review & LEAPS
    end

    UI <-->|登录 / 注册 / 邀请管理| Auth["身份认证与权限检查"]
    Auth <-->|用户 / 邀请码 / 会话| SystemDB[("SQLite · system.db")]
    Auth <-->|管理员已完成改密| API
    Trades -->|读写交易| DB[("SQLite · 本机 data 或 Docker 命名卷 huikan-data<br/>业务数据 / 同步进度与运行记录 / 复盘偏好")]
    Risk -->|读取净值 / 资金 / 持仓与同账户合约成交| DB
    Risk -->|读取同日 SPY 收盘| Market
    Risk --> Budget["手动风险底线 / 独立回撤预警 / 三种期限的实际与模拟余量"]
    Budget <-->|美元账户预算，以美分保存| DB
    Budget -->|即时、30 天和 90 天固定冲击| Pricing
    Risk -->|逐合约校准与重估| Pricing[美式 Call / Put 定价]
    Agent <-->|会话与记忆 / 只读平仓和 VIX| DB
    Agent <-->|授权后连续工具调用| DeepSeek
    Agent -->|按平仓引用核实开平仓标记| Chart["买卖点 · 标的日 K"]
    Chart --> Market
    Review -->|读取交易快照与偏好| DB
    Market -->|获取日 K、指标和事件| Feeds["行情与新闻源"]
    LEAPS -->|读取近期收盘与 VIX| Market
    LEAPS -->|读写导入行情| DB
    Review <-->|Function Calling · 流式回答| DeepSeek["DeepSeek"]
```

复盘时，Go 从 SQLite 读取选定区间的交易，生成本轮快照。DeepSeek 根据问题选择工具，Eino ToolsNode 分发给本地 Go 函数执行筛选、汇总或逐笔查询，再将结果交回模型。模型可以继续补查，也可以流式输出回答。

## 运行

需要 Go 1.23 或更高版本。首次部署时，在项目目录创建私密配置。已有配置请保留，勿覆盖。

```sh
mkdir -p data
(umask 077 && cp -n huikan.env.example data/huikan.env)
```

新身份库需要在 `data/huikan.env` 填入 `ADMIN_PASSWORD`，也可直接提供同名环境变量，环境变量优先。本机文件使用单行无引号的 `KEY=value`。选用随机且唯一的初始密码（8–64 个字符）。已初始化时无需再次提供。

启动服务。

```sh
go run .
```

打开 <http://127.0.0.1:8080>。默认数据库路径是 `./data/trades.db`，首次运行会自动创建目录和数据库表。

可通过环境变量调整监听地址和数据库文件：

```sh
LISTEN_ADDR=127.0.0.1:8080 DB_PATH=./data/trades.db go run .
```

### 账号与邀请

- 首次启动自动创建唯一管理员 `dongyu`。先在本机登录并设置不同的新密码，再用新密码重新登录。删除配置中的初始密码。重启不会重置账号。
- 在顶部进入「系统管理」，生成邀请码并立即私下复制给朋友。每个码只能注册一次，未使用时可撤销。朋友打开同一站点的 `/register`，填写用户名、两次密码和邀请码。当前版本普通用户只看到待开放提示，无法访问管理员的交易、同步或 AI 服务。
- 管理页可禁用或恢复普通账号。禁用清除全部会话，恢复后须重新登录。登录有效期 7 天，退出仅结束当前会话。登录注册失败过多时请稍后重试。
- 使用与浏览器完全一致的 `APP_ORIGIN`，包括协议、主机和端口，不带路径。默认由本机监听地址推导。公网须设置 HTTPS 来源，例如 `https://tradeview.work`，反向代理须保留 Host，禁止缓存私有页面。完成本机首次改密后再发布。
- 身份库默认位于交易库同目录的 `system.db`，可设置 `AUTH_DB_PATH`，两库必须分离。备份时停止服务，安全保存整个数据目录和两个 SQLite 库及其日志文件。恢复时先关闭公网入口，停服恢复配套文件，用 SQLite 在身份库执行 `DELETE FROM sessions`，核对账号状态并撤销不再需要的邀请码，再恢复公网访问。不要通过删除身份库重置密码。

### Docker Compose 运行

先按上文为容器准备 `data/huikan.env` 和初始密码，再在项目根目录执行以下命令。

```sh
docker compose up -d --build
docker compose ps
curl -fsS http://127.0.0.1:18080/api/health
```

访问 <http://127.0.0.1:18080>。默认使用独立的空数据库，不挂载本机交易库，凭证由环境文件提供。容器内监听 8080，宿主机只绑定回环地址，避免与本地开发服务冲突。可用 `HUIKAN_PORT=18081 docker compose up -d --build` 更换宿主机端口。公网使用前先设置带身份验证的 HTTPS 入口，保护页面及所有 API。

SQLite 文件位于容器的 `/app/data/trades.db`。命名卷 `huikan-data` 在重建及 `docker compose down` 后保留。避免执行 `docker compose down -v`，该操作会删除数据卷。迁移旧数据时请使用 SQLite 一致性备份，确保容器用户 UID 10001 对数据库和目录可读写。

Compose 读取 `data/huikan.env`，首次创建容器身份库前单独填写初始密码。变更配置后执行 `docker compose up -d --force-recreate`，完成首次改密后移除初始密码并重建容器。配置文件由 Git 和 Docker 构建上下文排除。拥有 Docker 管理权限的人可以查看容器环境变量。公网来源通过宿主环境的 `APP_ORIGIN` 传入。

用 `docker compose logs --tail=100 huikan` 查看日志。代码更新后重新运行 `docker compose up -d --build`。

## API

| 功能 | 路由 |
| --- | --- |
| 登录注册 | `POST /api/auth/register`、`/api/auth/login`、`/api/auth/change-password`、`/api/auth/logout`，`GET /api/me` |
| 系统管理 | `GET /admin`、`GET/POST /api/admin/invites`、`POST /api/admin/invites/revoke`、`GET/POST /api/admin/users` |
| 服务健康 | `GET /api/health` |
| 交易记录 | `GET /api/trades`、`POST /api/trades`、`PUT /api/trades/{id}`、`DELETE /api/trades/{id}` |
| IBKR 批量导入 | `POST /api/import/ibkr` |
| 买卖点日线 | `GET /api/market/candles` |
| 抄底信号研究与导入 | `GET /api/leaps/research`、`POST /api/leaps/research`、`POST /api/leaps/import` |
| 市场指标与事件 | `GET /api/market/snapshot`、`GET /api/market/events` |
| DeepSeek 复盘 | `POST /api/review`，网页使用 NDJSON 流式响应 |
| 复盘偏好 | `/api/review/preferences`、`/api/review/rules` |

服务启动时会为旧版 SQLite 表补充期权字段，不会删除旧记录。旧版通用交易因缺少期权细节，不会计入期权盈亏统计；可在页面点击“补全”填写信息。符合期权字段格式的 localStorage 记录会在同一浏览器来源下迁入 SQLite，迁移成功后才清除旧数据。浏览器会隔离 `file://` 与 `http://127.0.0.1` 的存储来源，因此从旧版 `file://` 页面写入的数据不会被新服务自动读取。

## 盈亏口径

普通期权按「方向调整后的权利金变化 × 合约张数 × 乘数 − 净手续费」计算。返佣冲减手续费。平仓日用于日历和期间统计。缺开仓明细、行权或指派的记录可按 IBKR 报表中的期权已实现盈亏入账。账户表现覆盖已平仓期权，未平仓市值、保证金和多腿策略组合收益不在统计范围内。

## 批量导入 IBKR 成交

1. 在 IBKR 客户端门户建立 Activity Flex Query，输出选择 XML，在 Trades 区块选择 Executions。参见 [IBKR Flex 成交字段说明](https://www.ibkrguides.com/reportingreference/reportguide/tradesfq.htm)。
2. 导出时选择 Account ID、Conid、Trade ID、Asset Category、Currency、Level of Detail、Underlying Symbol、Expiry、Strike、Put/Call、Multiplier、Date/Time、Trade Date、Buy/Sell、Open/Close Indicator、Quantity、Trade Price、IB Commission、IB Commission Currency、Taxes、FIFO Realized P/L（XML 字段 `fifoPnlRealized`）和 Notes/Codes。日期选 `yyyyMMdd`，时间选 `HHmmss`，日期与时间以分号分隔。
3. 在「交易记录」打开「数据导入 → 上传 XML」，选择覆盖开仓和平仓的 XML 文件。上传请求总大小上限为 20 MiB。先检查预计影响，确认后才写入。导入后页面会显示新增笔数、已有笔数、忽略的行数和报表范围内的未平仓张数。

导入按账户、合约和交易方向做 FIFO 配对，支持分批开仓、分批平仓和空头交易。每组开平仓配对生成一条独立复盘记录，按配对张数分摊佣金和交易税。FIFO 结果可能与 IBKR 采用指定税务批次时的报表不同。处理美元期权成交。到期记录按报表价格平仓；行权或指派使用券商已实现盈亏，缺少盈亏时列入待补。反手成交根据可匹配的开仓批次拆分平仓和开仓，无法确定拆分时列入待补。净返佣以负手续费反映。检测到待手工复核的复杂头寸、取消或更正代码时，整批取消写入。批次内的重复成交会合并，相同配对重复导入会跳过已有记录。缺少对应开仓时，使用 IBKR 报表的已实现盈亏入账，手续费已包含在券商结果中。缺少开仓且没有可用盈亏的成交进入本次待补清单，其余成交继续导入。后续补齐开仓后，完整配对会替换同一笔券商盈亏记录；已有完整配对发生冲突时，整批取消写入。

`POST /api/import/ibkr` 接收 multipart 表单，可重复提交 `files` 字段，请求需带有 `X-IBKR-Import: 1`。

### 直接同步历史成交

在 IBKR Client Portal 启用 [Flex Web Service](https://www.ibkrguides.com/brokerportal/performanceandstatements/flex3.htm)，创建或选用包含上述字段的 Activity Flex Query。将 Flex Token 与 Query ID 配置为服务进程的环境变量 `IBKR_FLEX_TOKEN` 和 `IBKR_FLEX_QUERY_ID`，也可在 Git 忽略的 `data/ibkr-flex.json` 中配置 `{"token":"你的Token","queryId":"你的QueryID"}`。两个字段均使用字符串，环境变量配置优先。

在「交易记录」打开「数据导入 → 补同步历史」，选择成交及起止日期并点击「同步所选区间」。单次最多 365 天。服务下载报表后复用手动上传的配对和去重流程，结果区会显示新增、重复、待补及失败原因。若已入库平仓在新报表中出现不同配对，同步保留原记录并列出配对差异，其余有效成交继续入库。同步由用户触发。首页保留最近一次成功同步的时间、报表请求范围及待补和配对差异明细，刷新后仍可查看。独立的「数据导入」页面可从首页同步状态或交易记录进入，可回看最近 20 条活动，包括同步进度、失败记录、待补成交和配对差异。新版批次有写入时，可从「查看本批交易」回到按批次筛选的交易记录。

### 一键更新最新数据

首页与数据导入页的「同步最新数据」会在后台依次更新成交、账户净值、资金流水和已配置的日终持仓。成交、净值与资金流水分别根据各自已有数据确定起点，重拉最近已覆盖的 7 个日历日以接收补记，再补到最近已结束的报表日。无对应历史时从最近 30 天开始。成交增量复用一键历史同步归档的开仓，净值按报表日更新，资金流水对账后入库。数据导入页显示各来源的实际截至日期和失败原因，可仅重试未完成项。本功能由用户点击触发。

### 一键同步历史成交

在「数据导入 → 补同步历史」点击「回填成交历史」。使用现有成交 Flex Query，后台按最多 365 天分段归档美元期权逐笔成交，从最近报表日向前查找本年及前四个日历年的历史。任务可在本地服务重启后继续，页面会列出券商未提供的区间。

按账户合并相邻报表后执行 FIFO，可配对跨年开平仓。遇到历史中段缺口后，较新区间的平仓会优先使用券商已实现盈亏，缺少该字段的成交列为待补。补齐缺口后重新配对，可升级原券商盈亏记录。与已有完整配对不一致时保留原记录并报告差异。

### 同步 IBKR 日终账户净值

1. 在 IBKR 新建一份独立的 Activity Flex Query，格式选 XML，勾选 [Net Asset Value (NAV) Summary in Base](https://ibkrguides.com/reportingreference/reportguide/net%20asset%20value%20%28nav%29%20summary%20in%20base.htm) 中的 Account ID、Report Date 和 Total。使用账户级汇总，日期选 `yyyyMMdd` 或 `yyyy-MM-dd`。
2. 在本地 `data/ibkr-flex.json` 保留原有 `token` 和成交 `queryId`，追加 `"navQueryId": "你的净值报表QueryID"`。若 XML 没有基础币种字段，追加 `"navCurrency": "USD"`（填写实际基础币种）。同步不同基础币种的账户时，由各账户的 XML 提供币种。也可通过 `IBKR_FLEX_NAV_QUERY_ID` 和 `IBKR_FLEX_NAV_CURRENCY` 设置。
3. 打开「数据导入 → 补同步历史」，选择账户净值和日期区间并点击「同步所选区间」。回到「复盘总览」的「账户表现」，按账户和币种查看 IBKR 报表快照。读取接口是 `GET /api/ibkr/nav`，同步接口是 `POST /api/ibkr/nav/sync`。

净值采用报表日期，只保存所选区间内的快照。若 IBKR 返回额外日期，页面会显示跳过的记录数。重复同步会更新该账户和币种当日的快照。曲线包含出入金对账户净值的影响。图表仅排列有快照的报表日，并省略开头连续全为零的快照。默认近半年逐日展示。今年以来和近一年取每周最后一份快照，全部取每月最后一份快照，并保留资金累计值发生变化的报表日。快捷区间以最新报表日为终点，切换范围保留原有盈亏基线。账户回撤使用扣除本金盈亏的历史高点，保留周/月最深回撤报表日。可按回撤深度、持续自然日或发生时间浏览历史，查看峰值次日至恢复或核算截至日的本地平仓记录。回撤详情以峰值收盘到谷底收盘的账户盈亏为准，其中包含未平仓估值。区间内开仓并平仓的同账户期权盈亏单独列示，跨期或缺开仓日期的批次留在其余账户变动。按标的、方向、Call／Put 的分组展示已核对平仓的全周期盈亏。

「数据导入 → 补同步历史」中的「回填净值历史」会在后台从最近报表日向前按最多 365 天分批回填，目标范围是本年及前四个日历年。任务和已写入快照会在 SQLite 中持久化。服务重启后自动恢复运行中的任务；有未获取区间时可点击「继续未完成区间」。页面显示实际取到的报表日期和失败区间。批次返回数据仅代表实际收到的快照，不能据此假定区间内每个营业日都齐全。

### 计算扣除出入金后的累计盈亏

1. 创建一份 XML Activity Flex Query，选中 **Cash Transactions** 的明细（Account ID、Type、Report Date 或 Date/Time、Amount、Currency、FX Rate to Base，以及可选的 Transaction ID），**Change in NAV** 的 Account ID、From Date、To Date、Deposits/Withdrawals（以及可选的 Currency、Internal Cash Transfers、Asset Transfers）和 **Transfers** 的资产类别。报表应涵盖所有现金出入金与划转，使用账户级字段。资金流明细会与券商区间净额核对。
2. 在本地 `data/ibkr-flex.json` 中追加 `"cashFlowQueryId": "你的资金报表QueryID"`，或设置 `IBKR_FLEX_CASH_FLOW_QUERY_ID`。基础币种优先读取报表，缺少时使用已有的 `navCurrency`。
3. 在「数据导入 → 补同步历史」选择资金流水和覆盖 NAV 的日期，点击「同步所选区间」。单次最多 365 天，可以连续同步相邻区间。回到「复盘总览」的「账户表现」，在同一张图查看本金、账户净值和扣除本金盈亏。

本金 = 基线日净值 + 基线日之后的净入金。扣除本金盈亏 = 当日 NAV − 本金。基线取最近一个已核对的连续区间内的首份净值，不跨越未经核对的缺口。显示的累计出入金从基线日之后算起。有证券转仓或资金流水无法对账的区间会提示错误，避免把无法确认的资金变动算入盈亏。

## 风险工作台

在美元账户下点击「设置最低净值」，输入美元金额并保存。每个账户单独保存，清除底线后停止预算判断。零美元也是有效底线。管理员可通过 `GET /api/risk/budget?account=账户编号&currency=USD` 读取报告，返回的 `floor` 单位为美分。对同一地址 POST `{"floor":"180000.00"}` 按美元设置，或 POST `{"clear":true}` 清除。

- 当前余量为目标日净值减手动底线。情景余量再加该行的期权盈亏。负数为缺口，零表示触线。实际净值已触线时优先提示，底线不会因出入金、历史高点或预警自动变化。
- 20% 回撤只触发预警。以最近已核对且净值连续的区间起点为 1，逐日乘以（日终净值减当日净入金）除以前一日净值，将所得单位净值与区间峰值比较。按日末资金流处理，资料不足或滞后显示待核对。原金额回撤仍按累计盈亏计算。
- SPY 从同一美东日终收盘价分别即时、30 和 90 个自然日跌至 90%，远期线性到价，固定各合约 IV，途中到期按路径折算内在价值。只重估 SPY 期权，其他资产不变。只检查三个终点，无法保证途中不触线。日期不齐、持仓覆盖不全或任一行无效时不判定整体通过。
- 在下方压力测试中模拟调仓，回到预算面板可对比各期限的实际余量、模拟余量及差额。自由选点不会改变固定情景。估值基准变化后需重新模拟。

打开 <http://127.0.0.1:8080/#risk>，在预算区查看已核对区间的金额回撤和美东截至日。「查看回撤详情」跳转至同一账户的复盘总览，可查看区间最大回撤和持续时间。缺少日终估值时，在压力测试的「待核对」中选择「补齐持仓估值」。

压力测试使用所选账户最近可用的 IBKR 快照、同一美东交易日 SPY 收盘及期权日终价。按全部可估值的 SPY 多空 Call 和 Put 汇总，独立于策略归档。热力图第 0 天对每个合约以日终价反推隐波，固定期限、隐波、年利率 4% 和股息率 1%，用美式树模型计算价差乘以净张数及乘数。零冲击变化为零。覆盖率按合约种数统计，部分覆盖时基准及情景净市值仅含同一批已覆盖合约。净值影响仅在同日美元净值为正时计算。

`GET /api/risk` 提供账户、快照日期、资金调整后的净值序列及同步缺口。旧参数 `exDate` 已忽略，响应不再包含 `alerts`、`exDate` 或 `stress`。兼容的即时估值接口为 `GET /api/risk/stress?account=账户编号&currency=USD&range=0.1`，可将 `range` 换为 `amount=30` 表示上下各 30 美元。默认 ±10%，21 个等距情景中第 6 个为 −5%。`target` 是目标日，`date` 是实际快照日，`covered` 是已估值合约数，`contracts` 含待核对 SPY 合约，`unknown` 列出标的未知项。按相同索引核对 `points` 的分组贡献和各合约的 `changes`。

打开风险工作台即可查看 SPY 价格 × 时间热力图。默认 ±20%、180 天，点击格子核对各合约贡献，点击日期下方到期张数查看多空明细。第 0 天显示即时价格冲击。未来各格独立假设 SPY 从快照价线性到达目标价，固定各合约 IV、利率及股息率，按剩余自然日重估。到期按路径上的标的价计算内在价值并保留结算损益，不模拟指派、实物交割、提前行权、滚仓、费用或结算利息。完整覆盖且同日美元净值为正时，情景账户净值假设其他资产不变。

**预算耗尽线**在完整覆盖、美元净值为正且目标日与估值基准一致时显示。手动底线设定后，余量等于同日净值加选中格盈亏减底线。负值显示缺口。红线标记余量为零的估算价格，蓝点标记盈亏平衡，虚线标记范围内的 SPY −10%。点击任意格查看当列临界价。相邻有效点线性插值，不跨缺失格推算，多交点或连续触线区间单独标记。边界只反映所选路径下各列终点，无法保证途中不触线。

切换实际和模拟持仓时，红线随当前持仓更新。查看调仓影响时隐藏红线，图下保留两组余量和差额。改变热力图路径不改变上方固定三情景测试。

热力图请求在即时估值接口上增加 `view=heatmap&days=180&range=0.2&path=linear`。支持 30、90、180、365 天和 ±5%、±10%、±20%、±30%。返回按日期排序的 columns，points 和逐合约数组按列排列，每列 21 个价格由低到高，页面按高到低展示。

切换到「立即到价」时传入 `path=instant`，假设 SPY 当即到达目标价并保持，跨到期结算可能因此与线性路径不同。蓝色标记表示每列采样到的零盈亏价格或相邻异号格的线性插值，选中单元格可查看全部标记。连续零值合并为区间，不跨缺失格插值。采样可能漏掉格子之间的交点。

### 模拟调仓

在压力测试右侧进入模拟调仓。逐行输入目标张数，Short 同样填正数，填 0 表示平仓。折叠后可继续比较，退出、离开页面、刷新快照或换账户会清空临时方案。热力图支持悬停预览、点选锁定和按住查看原仓位。调仓影响为模拟减实际，两者共用快照日 NAV。

压力接口对已覆盖合约返回每单位 `unit.delta`、`unit.theta`（下一自然日价差）、`unit.down/up`（当日 SPY −10%/+10% 价差）。浏览器用带方向的净张数乘实际乘数汇总。净现金流为目标与原张数之差乘报价、乘数后取负。例如以 $3 回补一张乘数 100 的空头，支出 $300，期权净市值增加 $300，初始净值不变。仅作情景比较，不下单，不计滑点和费用，不校验购买力、保证金或指派。可用 `node internal/workbench/sizing.test.cjs` 验证汇总逻辑。

### 压力测试的合约核对

风险工作台按账户和 conid 查找截至实际快照日的 IBKR 原始期权成交。若提示缺资料，在「数据同步」选择对应账户，补齐覆盖开仓日的历史成交，再刷新风险工作台。已有 Open Positions 快照可直接重算。若标的、类型、行权价、到期日或乘数冲突，请按列出的合约编号核对原始成交。未知标的单列，已确认 SPY 但无法估值的合约计入覆盖分母。

## PMCC 持仓工作台

打开「PMCC」可查看策略在最近完整美股交易日的持仓。策略标题下展示组合总盈亏、最近到期和短腿覆盖，以及 IBKR 快照状态和日期。新建档案时选择同账户、同标的的 Long Call 和 Short Call 开仓。候选来自历史回填或增量同步归档。每笔开仓只能归属一个策略。覆盖按成交顺序、剩余张数和更远到期的标准乘数合约核对。一张长腿只能在同一时点分配给一张短腿。长腿减仓后，工作台会提示仍在持的超配短腿。覆盖字段描述策略腿关系。

组合总盈亏 = 已实现盈亏 + 未实现盈亏。未实现盈亏按逐批剩余张数与开仓权益金计算，并计入剩余张数对应的开仓费。短腿历史净现金流包含已归档的期权收付和费用，单独列在资金明细中。需要最新同日快照和相符的账户持仓张数才能显示持仓估值。缺报价会保留已知张数。结算尚未核对时显示提示；行权或指派产生的交割头寸与成本需要继续核对，当前组合估值留空。时间线显示券商结算交易 ID。

### 导入或同步日终持仓

1. 创建 IBKR **Activity Flex Query**，输出 XML，选择最近一个营业日。选中 [Open Positions](https://ibkrguides.com/reportingreference/reportguide/open%20positionsfq.htm)，使用账户级 **Summary**，关闭按模型或按日分列。包含 Account ID、Report Date、Asset Class、Currency、Conid、Quantity、Side、Multiplier、Mark Price 和 Level of Detail。使用真实账户编号，Date Format 可选 `yyyyMMdd` 或 `yyyy-MM-dd`。
2. 要导入到期、行权与指派，可同选 [Option Exercises, Assignments and Expirations](https://www.ibkrguides.com/reportingreference/reportguide/options_exercises_expirations_fq.htm)，包含 Account ID、Currency、Asset Class、Conid、Put/Call、Date、Transaction Type、Trade ID、Quantity、Trade Price 和 Comm/Tax。导入某个历史区间的结算也可使用独立 XML。
3. 在 IBKR「业绩与报告 → Flex Queries」查看含 **Open Positions** 的报表并复制它的数字 **Query ID**。在本机 `data/ibkr-flex.json` 将 `positionsQueryId` 设置为该数字，也可设置 `IBKR_FLEX_POSITIONS_QUERY_ID`。保存后可以直接重试，服务会重新读取配置。
4. 打开「PMCC → 核对券商持仓与结算」点击「同步日终持仓」，也可以上传券商导出的 XML。首页「同步最新数据」会带上已配置的持仓报表，未配置时单独显示原因。补齐更早的结算记录可上传对应区间 XML。

若最新完整交易日的报表尚不可用（错误码 1003），在线同步会再查前一个美股交易日。页面显示实际快照日期，估值继续等待目标日数据。

同账户同报表日的持仓快照会更新，结算事件按账户和券商交易 ID 去重。状态和持仓估值由 `GET /api/pmcc` 提供。报表上传使用 `POST /api/pmcc/positions/import`，同步使用 `POST /api/pmcc/positions/sync`。

原有滚仓确认可继续使用。同日且同张数的旧短腿回补与不同合约的新卖出，可确认为同一次滚仓。记录分别展示滚仓净收付与旧腿已实现盈亏。

### 标的价格情景

在持仓工作台展开「标的价格情景」。以同一美东交易日的标的收盘价、已核对的日终持仓与 IBKR 期权报价为基准。可直接选择 ±5%、±10%、±$25 或 ±$50，也可在「自定义范围与图表设置」里调整范围、横轴单位和定价假设。悬停可同时预览两条曲线在该价位的数值，点按可选中该情景并更新滑块和明细。也可用滑块和明细行选择情景。明细同时显示涨跌幅与涨跌额，以及相对当前的盈亏变化、长短腿贡献和计入已实现盈亏的组合总盈亏。行情缺失时，可手工填写同日报价。基准日期变化后先刷新 PMCC。

每张合约按照其剩余自然日建二叉树，用日终报价反推隐含波动率。情景重新定价时只改变标的价格，维持全部期限、波动率、利率和股息率假设。利率与连续股息率初值分别为年化 4% 和 1%，可在页面修改。美式加入提前行权比较；欧式以到期收益贴现。相对当前的策略盈亏变化 = 各腿理论价变化 × 带多空符号的剩余张数 × 合约乘数。情景组合总盈亏 = 当前已核对的组合总盈亏 + 价格情景变动。情景值未包含假设平仓的价差和费用。

价格情景默认以左轴显示相对当前盈亏变化、右轴显示净 Theta。两条曲线共用标的价格横轴和零线，各自采用独立的纵轴刻度。左右指标可切换，右轴也可关闭。左轴选择「净 Delta」或「净 Theta」时，明细显示长短腿各自的贡献。净 Delta 是标的上涨 1 美元时的局部组合估值变化，用期权二叉树的首步上下节点估算。净 Theta 是维持该价位与波动率等假设、经过一个自然日后的组合估值变化。到期时使用合约到期价值。两项均按剩余张数、合约乘数和多空方向汇总，不含已平仓腿。接口为 `POST /api/pmcc/scenario`。

### 市场温度的日线观察

使用 SPY 收盘价计算 Wilder RSI(14)、5 日均线和相对近 20 日最高收盘的回撤，使用 Cboe 日收盘值观察 VIX。抄底观察要求最近 10 个交易日出现过 RSI < 30 或 VIX ≥ 30，并且当日 SPY 收盘站上 5 日均线、RSI 回升、同期 VIX 回落。组合条件以美东已完成交易日核对。数据缺失或过期时显示待确认。阈值用于统一复盘观察口径。点击任一观察卡片可在原页展开近 1、3 或 6 个月的走势。点图或使用日期选择条可核对逐日读数，SPY 相关指标和 SPY 收盘价共用时间轴。

## 本地开发自动重启

用 Python 3 启动开发服务：

```sh
python3 dev.py
```

保存 Go 源文件、`internal/workbench/web/` 中的 HTML、CSS 或 JavaScript、`go.mod` 或 `go.sum` 后，脚本会自动构建并重启服务。构建失败时继续运行上一个成功版本。浏览器刷新后即可查看新页面。可沿用 `LISTEN_ADDR` 和 `DB_PATH`，也可通过 `GO_BIN` 指定 Go 可执行文件路径。

## DeepSeek 交易复盘

如果已在 zsh 中设置 `DEEPSEEK_API_KEY`，在项目目录执行一次：

```zsh
[[ -n "${DEEPSEEK_API_KEY:-}" ]] && (umask 077; printf '%s\n' "$DEEPSEEK_API_KEY" > data/deepseek.key)
```

服务会在生成复盘时读取密钥文件，保存后即可使用。该文件位于 Git 忽略的 `data/` 目录。如果服务启动时已设置 `DEEPSEEK_API_KEY`，环境变量优先。可通过 `DEEPSEEK_MODEL` 更换模型，默认使用 `deepseek-flash`。参见 [DeepSeek Chat Completions 文档](https://api-docs.deepseek.com/api/create-chat-completion/)。

打开「复盘助手」，选择平仓日期范围并点击「开始复盘」。单次最多读取 500 条交易记录，同一笔平仓拆出的开仓批次会合并后统计。追问沿用当前复盘区间，可按标的、多空、Call／Put 和平仓日期筛选，并按平仓月份、合约到期日等维度汇总，也可按交易引用查看逐笔明细。

后端会向 DeepSeek 发送区间汇总、近期对话、启用的相关偏好和工具返回的数据。账户标识、内部交易 ID 和交易备注保留在本地。对话和调试记录仅保留在当前页面，刷新后需要重新开始。长期偏好保存在 SQLite，可从对话顶部启用或在「管理偏好」里编辑。

### Agent 与工具

[工具适配层](internal/workbench/review_tool_manager.go) 统一注册 `search_trades`、`group_trades` 和 `get_trade` 的参数定义与 Go 处理函数。DeepSeek 通过 Function Calling 选择工具，[Eino Graph](internal/workbench/review_agent.go) 负责轮次编排，Eino ToolsNode 根据工具名分发调用并关联结果。各工具在本轮交易快照中执行只读查询。每条消息最多执行 3 批工具调用，每批最多 6 个。达到上限后，模型根据已有证据流式回答。

开启「调试模式」后，可以逐轮检查模型输入和原始流式响应，也可以在下一轮输入中核对工具结果。平均持有天数与开仓时平均剩余到期天数按自然日计算，缺少开仓日期的平仓仍计入总笔数，天数均值只采用有效样本。

## 目录结构

```text
.
├── main.go                  # 启动程序
├── dev.py                   # 本地开发与自动重启
├── internal/workbench/       # HTTP、SQLite、各功能及其测试
│   └── web/                 # index.html、app.css、app.js
└── data/                    # 本地数据库和配置，由 Git 忽略
```

## 代码入口

| 文件 | 职责 |
| --- | --- |
| [main.go](main.go) | 项目启动入口 |
| [server.go](internal/workbench/server.go) | HTTP 服务、API 路由和 SQLite 初始化 |
| [web/](internal/workbench/web/) | 页面结构、样式和交互脚本，由 Go 嵌入二进制 |
| [ibkr.go](internal/workbench/ibkr.go) | Flex XML 解析、FIFO 配对、去重和事务写入 |
| [review.go](internal/workbench/review.go) / [review_tools.go](internal/workbench/review_tools.go) | 复盘请求、DeepSeek 流式响应与查询统计 |
| [review_agent.go](internal/workbench/review_agent.go) | Eino Graph、模型与工具节点、查询预算 |
| [review_tool_manager.go](internal/workbench/review_tool_manager.go) / [review_memory.go](internal/workbench/review_memory.go) | Eino 工具适配与参数校验、持久化偏好 |
| [spy.go](internal/workbench/spy.go) / [market.go](internal/workbench/market.go) / [market_events.go](internal/workbench/market_events.go) | 日 K、市场指标和新闻事件 |

运行 `go test ./...` 验证项目。开发工作流见 [huikan-development 技能](.agents/skills/huikan-development/SKILL.md)。


## 抄底信号

运行 `go run .` 后，打开 <http://127.0.0.1:8080/#leaps>。开发时可运行 `python3 dev.py`，保存代码后会自动重启服务。

- 「SPY 市场概览」显示已完成的美东交易日。图中叠加长期均线和所选条件的信号。点击信号条件进入对应历史样本，点击样本日期可回看价格图。
- 「SPY 历史表现」默认使用截至最新可用收盘的行情，比较全部合格交易日、主回撤达标且在长期均线上方、主回撤达标且在均线下方或相等。可选择 20、63、252 个交易日，每个窗口只纳入已走完对应天数的样本。点击上涨或再跌频率查看计数和样本，明细按信号日期从新到旧排列。
- 「行情数据与研究设置」可更改信号区间、指标窗口、阈值、去重日数和一年期对照门槛。把去重日数设为 20 即可做敏感性检验，点击「恢复参考设置」可回到文档默认值。
- 「合约到期情景」录入同一时刻的 SPY 价格与多张 Call 报价，时间按北京时间填写。支持卖一价、中间价和手动成交价。剩余天数按美东自然日计算。一年期覆盖率使用 SPY 标的收益样本，和到期每张损益分开展示。

「文档参考区间」使用 **2000-01-03 至 2025-12-31** 的收盘数据，信号日期为 **2001 至 2024 年**，三个窗口共用具有完整 252 日后续行情的样本。参考模式的 SPY 历史收盘价来自 CSV，缺项 VIX 可使用同日 Cboe 数据。最新和自定义区间使用本地 CSV 与近期 Nasdaq 日线，重叠日期优先用 CSV。启用「仅读取本地 CSV」可固定数据来源。CSV 示例仅用于说明格式。

```csv
date,close,vix
2000-01-03,145.44,
```

`close`、`vix` 支持分别导入。空值和 `.` 不会覆盖已有值，相同日期的非空字段会更新。接口接收 `text/csv`，大小上限为 4 MiB，需要请求头 `X-LEAPS-Import: 1`。交易日历包含规则假日与历史临时休市，缺收盘价的交易日保留为空，跨缺口的指标和回测窗口跳过计算。[NYSE 交易时间与假日](https://www.nyse.com/trade/hours-calendars?os=0)、[NYSE 2025-01-09 休市公告](https://ir.theice.com/press/news-details/2024/The-New-York-Stock-Exchange-Will-Close-Markets-on-January-9-to-Honor-the-Passing-of-Former-President-Jimmy-Carter-on-National-Day-of-Mourning/default.aspx)。

### 模块与数据模型

| 模块 | 输入与输出 |
| --- | --- |
| `internal/leaps/data.go` | CSV 和交易日历生成 `Day`。SQLite 表 `leaps_daily` 以美东日期为主键，收盘价和 VIX 可为空。 |
| `internal/leaps/indicators.go` | `[]Day` 与 `Settings` 生成每日 `Indicators`。 |
| `internal/leaps/signals.go` | 每日指标生成各自独立的 `Condition`，返回实际值、阈值和是否满足。 |
| `internal/leaps/backtest.go` | 指标、参数与日期范围生成事件 `Sample`、各窗口 `Outcome` 和分组统计。 |
| `internal/leaps/option.go` | 同一时点输入、单张合约报价与所选组样本生成 `OptionResult`。 |
| `internal/workbench/leaps.go` | 聚合 SQLite 和近期行情，向中文页面返回研究结果。研究配置和手填报价随请求传入。 |

执行 `go test ./...` 运行验证。用例覆盖文档中的信号、均线边界、跨组去重、次日入场、下行阈值、缺数据和到期成本。完整交易日历用合成价格验证 6,034 个合格信号日及最后日期。参考收益分布需导入与文档同口径的真实价格才能核对。
