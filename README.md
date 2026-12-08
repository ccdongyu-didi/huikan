# 回看 · 美股期权复盘系统

Go 提供同源 HTTP API，单腿美股期权交易记录保存在 SQLite 文件中；网页由服务端提供，不需要单独启动前端开发服务器。

盈亏按“权利金变化 × 合约张数 × 合约乘数 − 手续费”计算；买入期权使用出场减入场，卖出期权反向计算。乘数默认 100，可按具体合约修改。当前版本记录已平仓单腿交易，不计算行权、指派、保证金或多腿策略盈亏。

## 运行

需要 Go 1.23 或更高版本。进入项目目录后执行：

```sh
go mod tidy
go run .
```

打开 <http://127.0.0.1:8080>。默认数据库路径是 `./data/trades.db`，首次运行会自动创建目录和数据库表。

可通过环境变量调整监听地址和数据库文件：

```sh
LISTEN_ADDR=127.0.0.1:8080 DB_PATH=./data/trades.db go run .
```

服务默认只监听本机，且没有用户认证；不要将监听地址改为公网可访问地址，除非先配置认证和访问控制。需要部署到云端时，应使用持久化磁盘保存 SQLite 文件，并做好备份。

## API

- `GET /api/health`：服务健康状态
- `GET /api/trades`：列出交易
- `POST /api/trades`：新增交易
- `PUT /api/trades/{id}`：按 ID 幂等写入，用于迁移旧浏览器记录
- `DELETE /api/trades/{id}`：删除交易

服务启动时会为旧版 SQLite 表补充期权字段，不会删除旧记录。旧版通用交易因缺少期权细节，不会计入期权盈亏统计；可在页面点击“补全”填写信息。符合期权字段格式的 localStorage 记录会在同一浏览器来源下迁入 SQLite，迁移成功后才清除旧数据。浏览器会隔离 `file://` 与 `http://127.0.0.1` 的存储来源，因此从旧版 `file://` 页面写入的数据不会被新服务自动读取。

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

在首页的「复盘助手」选择平仓日期范围，点击「开始复盘」。服务从 SQLite 读取区间内已平仓期权，计算净盈亏，再将合约、日期、成交价格、张数、乘数、手续费和盈亏发送给 DeepSeek。账户标识、内部交易 ID 和备注保留在本地。单次上限为 500 笔，超过时可缩小日期范围。首轮报告生成后，可以在同一交易区间继续追问。每次追问会把最近对话随区间数据发送给 DeepSeek。本次对话和证据链接仅保留在当前页面，刷新后需重新开始复盘。可在「复盘偏好」设置默认日期范围、关注标的和首轮是否对照 Long／Short。偏好仅在明确保存时更新，当前问题的要求优先。

复盘助手可按标的、多空、期权类型和平仓日期筛选，按标的、多空、期权类型或月份汇总，并查看平仓批次。流式界面按平仓成交统计笔数，报告中的「查看交易」可跳转对应记录。

## 复盘工具管理

Tool Manager 在 `review_tool_manager.go` 中统一注册工具定义和 Go 处理函数。DeepSeek 通过 Function Calling 选择工具，Agent loop 将调用交给 Tool Manager。管理器以本次复盘的日期范围和交易快照为作用域，校验参数、执行只读查询，并将结果或参数错误交回模型。
