# 回看 · 美股期权复盘系统

回看是一套本地美股期权复盘工作台，支持从 IBKR 批量导入成交、查看已平仓表现，并用 DeepSeek 对交易做多轮复盘。Go 服务同时提供页面与 HTTP API，交易和偏好存放在本地 SQLite。

## 功能概览

| 页面 | 功能 |
| --- | --- |
| 复盘总览 | 净盈亏、胜率、盈亏比和净手续费。累计盈亏曲线支持按日、周、月显示，也可按数据密度自动切换。 |
| 交易记录 | 手动记录和编辑、IBKR 批量导入、分页、排序及开仓批次展开。 |
| 盈亏日历 | 按平仓日显示净盈亏，切换月份时同步显示当月净盈亏。 |
| 买卖点 | 按标的查看日 K、开平仓标记、合约张数和每日权利金净额。支持 Long／Short 筛选和自定义日期，SPX、XSP 使用 Cboe 指数行情。 |
| 市场温度 | CNN 贪恐指数、VIX、有效联邦基金利率，以及近期官方公告和市场报道。 |
| 复盘助手 | 多轮追问、复盘偏好、逐笔交易引用、日 K 跳转和模型调用调试。 |

## 架构

```mermaid
flowchart TB
    UI["浏览器 · index.html<br/>复盘总览 / 交易记录 / 盈亏日历 / 买卖点 / 市场温度 / 复盘助手"]

    subgraph Backend["本地 Go 服务"]
        API["同源 HTTP API"]
        Trades["交易管理与 IBKR 批量导入"]
        Market["行情与市场事件"]
        Review["复盘 Agent · Tool Manager"]
        API --> Trades & Market & Review
    end

    UI <-->|请求与响应| API
    Trades -->|读写交易| DB[("SQLite · 交易与复盘偏好")]
    Review -->|读取交易快照与偏好| DB
    Market -->|获取日 K、指标和事件| Feeds["行情与新闻源"]
    Review <-->|Function Calling · 流式回答| DeepSeek["DeepSeek"]
```

复盘时，Go 从 SQLite 读取选定区间的交易，生成本轮快照。DeepSeek 根据问题选择工具，Tool Manager 直接调用本地 Go 函数执行筛选、汇总或逐笔查询，再将结果交回模型。模型可以继续补查，也可以流式输出回答。

## 运行

需要 Go 1.23 或更高版本。进入项目目录后执行：

```sh
go run .
```

打开 <http://127.0.0.1:8080>。默认数据库路径是 `./data/trades.db`，首次运行会自动创建目录和数据库表。

可通过环境变量调整监听地址和数据库文件：

```sh
LISTEN_ADDR=127.0.0.1:8080 DB_PATH=./data/trades.db go run .
```

服务默认只监听本机，且没有用户认证；不要将监听地址改为公网可访问地址，除非先配置认证和访问控制。需要部署到云端时，应使用持久化磁盘保存 SQLite 文件，并做好备份。

## API

| 功能 | 路由 |
| --- | --- |
| 服务健康 | `GET /api/health` |
| 交易记录 | `GET /api/trades`、`POST /api/trades`、`PUT /api/trades/{id}`、`DELETE /api/trades/{id}` |
| IBKR 批量导入 | `POST /api/import/ibkr` |
| 买卖点日线 | `GET /api/market/candles` |
| 市场指标与事件 | `GET /api/market/snapshot`、`GET /api/market/events` |
| DeepSeek 复盘 | `POST /api/review`，网页使用 NDJSON 流式响应 |
| 复盘偏好 | `/api/review/preferences`、`/api/review/rules` |

服务启动时会为旧版 SQLite 表补充期权字段，不会删除旧记录。旧版通用交易因缺少期权细节，不会计入期权盈亏统计；可在页面点击“补全”填写信息。符合期权字段格式的 localStorage 记录会在同一浏览器来源下迁入 SQLite，迁移成功后才清除旧数据。浏览器会隔离 `file://` 与 `http://127.0.0.1` 的存储来源，因此从旧版 `file://` 页面写入的数据不会被新服务自动读取。

## 盈亏口径

普通期权按「方向调整后的权利金变化 × 合约张数 × 乘数 − 净手续费」计算。返佣冲减手续费。平仓日用于日历和期间统计。缺开仓明细、行权或指派的记录可按 IBKR 报表中的期权已实现盈亏入账。账户表现覆盖已平仓期权，未平仓市值、保证金和多腿策略组合收益不在统计范围内。

## 批量导入 IBKR 成交

1. 在 IBKR 客户端门户建立 Activity Flex Query，输出选择 XML，在 Trades 区块选择 Executions。参见 [IBKR Flex 成交字段说明](https://www.ibkrguides.com/reportingreference/reportguide/tradesfq.htm)。
2. 导出时选择 Account ID、Conid、Trade ID、Asset Category、Currency、Level of Detail、Underlying Symbol、Expiry、Strike、Put/Call、Multiplier、Date/Time、Trade Date、Buy/Sell、Open/Close Indicator、Quantity、Trade Price、IB Commission、IB Commission Currency、Taxes、FIFO Realized P/L（XML 字段 `fifoPnlRealized`）和 Notes/Codes。日期选 `yyyyMMdd`，时间选 `HHmmss`，日期与时间以分号分隔。
3. 在「交易记录」点击「导入 IBKR」，一次选择覆盖开仓和平仓的 XML 文件。上传请求总大小上限为 20 MiB。导入后页面会显示新增笔数、已有笔数、忽略的行数和报表范围内的未平仓张数。

导入按账户、合约和交易方向做 FIFO 配对，支持分批开仓、分批平仓和空头交易。每组开平仓配对生成一条独立复盘记录，按配对张数分摊佣金和交易税。FIFO 结果可能与 IBKR 采用指定税务批次时的报表不同。处理美元期权成交。到期记录按报表价格平仓；行权或指派使用券商已实现盈亏，缺少盈亏时列入待补。反手成交根据可匹配的开仓批次拆分平仓和开仓，无法确定拆分时列入待补。净返佣以负手续费反映。检测到待手工复核的复杂头寸、取消或更正代码时，整批取消写入。批次内的重复成交会合并，相同配对重复导入会跳过已有记录。缺少对应开仓时，使用 IBKR 报表的已实现盈亏入账，手续费已包含在券商结果中。缺少开仓且没有可用盈亏的成交进入本次待补清单，其余成交继续导入。后续补齐开仓后，完整配对会替换同一笔券商盈亏记录；已有完整配对发生冲突时，整批取消写入。

`POST /api/import/ibkr` 接收 multipart 表单，可重复提交 `files` 字段，请求需带有 `X-IBKR-Import: 1`。

## 本地开发自动重启

用 Python 3 启动开发服务：

```sh
python3 dev.py
```

保存 Go 源文件、`index.html`、`go.mod` 或 `go.sum` 后，脚本会自动构建并重启服务。构建失败时继续运行上一个成功版本。浏览器刷新后即可查看新页面。可沿用 `LISTEN_ADDR` 和 `DB_PATH`，也可通过 `GO_BIN` 指定 Go 可执行文件路径。

## DeepSeek 交易复盘

如果已在 zsh 中设置 `DEEPSEEK_API_KEY`，在项目目录执行一次：

```zsh
[[ -n "${DEEPSEEK_API_KEY:-}" ]] && (umask 077; printf '%s\n' "$DEEPSEEK_API_KEY" > data/deepseek.key)
```

服务会在生成复盘时读取密钥文件，保存后即可使用。该文件位于 Git 忽略的 `data/` 目录。如果服务启动时已设置 `DEEPSEEK_API_KEY`，环境变量优先。可通过 `DEEPSEEK_MODEL` 更换模型，默认使用 `deepseek-flash`。参见 [DeepSeek Chat Completions 文档](https://api-docs.deepseek.com/api/create-chat-completion/)。

打开「复盘助手」，选择平仓日期范围并点击「开始复盘」。单次最多读取 500 条交易记录，同一笔平仓拆出的开仓批次会合并后统计。追问沿用当前复盘区间，可按标的、多空、Call／Put 和平仓日期筛选，并按平仓月份、合约到期日等维度汇总，也可按交易引用查看逐笔明细。

后端会向 DeepSeek 发送区间汇总、近期对话、启用的相关偏好和工具返回的数据。账户标识、内部交易 ID 和交易备注保留在本地。对话和调试记录仅保留在当前页面，刷新后需要重新开始。长期偏好保存在 SQLite，可从对话顶部启用或在「管理偏好」里编辑。

### Agent 与工具

[Tool Manager](review_tool_manager.go) 统一注册 `search_trades`、`group_trades` 和 `get_trade` 的参数定义与 Go 处理函数。DeepSeek 通过 Function Calling 选择工具，Agent loop 把参数交给管理器，在本轮交易快照中执行只读查询。每条消息最多执行 3 批工具调用，每批最多 6 个。达到上限后，模型根据已有证据流式回答。

开启「调试模式」后，可以逐轮检查模型输入和原始流式响应，也可以在下一轮输入中核对工具结果。平均持有天数与开仓时平均剩余到期天数按自然日计算，缺少开仓日期的平仓仍计入总笔数，天数均值只采用有效样本。

## 代码入口

| 文件 | 职责 |
| --- | --- |
| [main.go](main.go) / [index.html](index.html) | HTTP 服务、SQLite 初始化和浏览器界面 |
| [ibkr.go](ibkr.go) | Flex XML 解析、FIFO 配对、去重和事务写入 |
| [review.go](review.go) / [review_tools.go](review_tools.go) | 复盘请求、DeepSeek 流式响应、Agent loop 与查询统计 |
| [review_tool_manager.go](review_tool_manager.go) / [review_memory.go](review_memory.go) | 工具注册与调用、持久化偏好 |
| [spy.go](spy.go) / [market.go](market.go) / [market_events.go](market_events.go) | 日 K、市场指标和新闻事件 |

运行 `go test ./...` 验证项目。开发工作流见 [huikan-development 技能](.agents/skills/huikan-development/SKILL.md)。
