# Proposal

## Why

持仓待办使用频率低，旧摘要重复展示预算和图表已有的信息，且会额外触发 PMCC 测算。用户希望打开风险页就能核对预算并分析情景。

## What Changes

- 删除三张旧摘要卡、持仓待办及除息日设置，不向 PMCC 迁移。金额回撤与详情入口并入预算区。
- **BREAKING** 风险首页接口停止返回 alerts、exDate、stress，不再处理除息日参数。保留数据同步提示、独立的账户压力测试与复盘助手所需的策略测算。
- 不删除账户、交易、持仓和策略数据。

## Capabilities

### New Capabilities

无。

### Modified Capabilities

- `risk-workbench` 调整回撤展示，移除持仓待办，限定首页数据与情景联动范围。

## Impact

涉及风险页及其导航、Go 风险接口、复盘助手内部调用、文档和测试。无数据库迁移。
