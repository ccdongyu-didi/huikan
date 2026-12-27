# Proposal

## Why
全局 Agent 会把包含排名词的复杂问题直接当作查询，漏掉解释、对比或否定要求。上轮交易追问也可能误开图表。

## What Changes
- 统一解析查询目标、展示动作和分析需求。明确快捷操作留在本地，无法完整理解的请求经授权交给模型规划。
- 条件不明时允许模型明确追问，保留服务器对交易证据和页面操作的校验。

## Capabilities

### New Capabilities

### Modified Capabilities
- `agent-tool-composition` 增加意图路由和澄清要求。

## Impact
涉及全局侧栏的 Go 后端和工具协议。沿用现有平仓日、账户、合并及净盈亏口径，无数据库迁移。
