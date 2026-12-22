# Proposal

## Why

「近一年 Short Put 亏损 Top10」会混入买入开仓或 Call，全部大写的方向词还可能被当作代码。用户需要看到实际执行的筛选条件，避免用错误样本复盘。

## What Changes

- 在 Agent 已平仓查询中识别中英文开仓方向和期权类型，支持与标的、时间、排名组合。
- 本地与模型工具共用筛选协议，先过滤、再合并平仓并计算净盈亏。回复和列表显示生效条件。
- 对冲突、行情观点歧义及已识别但未支持的数值条件给出提示，停止本次查询。

## Capabilities

### New Capabilities

### Modified Capabilities

- `agent-tool-composition`：规范方向、类型、标的消歧与条件完整性。

## Impact

涉及 Go Agent、交易记录页、README 和测试。复用 SQLite 已有字段、只读权限和原卡片结构。本期不实现数值比较、组合策略、持仓查询及交互标签。
