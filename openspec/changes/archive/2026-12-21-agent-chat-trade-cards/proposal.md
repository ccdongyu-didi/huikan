# Proposal

## Why

用户希望在 Agent 对话中选择交易并切换买卖点。当前排名由 K 线页管理，切换结果或恢复历史后，之前的交易只能阅读。

## What Changes

- 把排名与逐笔操作移动到产生结果的回复，图表只展示当前交易。
- 保留首笔自动展示，支持卡片查看买卖点或交易记录，真实页面状态决定高亮。
- 保存每轮的交易快照与有序引用，重开会话不自动执行。

## Capabilities

### New Capabilities

- `agent-chat-trade-cards` 对话中的多笔交易切换和历史卡片操作。

### Modified Capabilities

## Impact

涉及 Agent 会话存储、侧栏、买卖点及交易记录页。按已有平仓合并口径和美元净盈亏显示，不写交易或变更排序算法。
