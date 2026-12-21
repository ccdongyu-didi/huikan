# Proposal

## Why

用户要求找到亏损最大的一笔并在 K 线上展示开平仓，现有侧栏只能执行一次动作，不能把查询的结果传给图表。

## What Changes

- 支持按已平仓期权净盈亏排序、按标的汇总和连续追问，保留账户与平仓日期范围。
- 通过交易引用打开标的日 K，核实开平仓标记并报告缺失。

## Capabilities

### New Capabilities

- `agent-tool-composition` 在工作台 Agent 中组合查询和页面动作。

### Modified Capabilities

## Impact

依赖 add-workbench-agent。涉及 Go 工具调度、侧栏、交易列表及买卖点页，复用复盘交易合并和盈亏口径。无交易写入。
