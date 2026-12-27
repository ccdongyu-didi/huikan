# Proposal
## Why
美股收盘后，报表尚未覆盖最新交易日，风险预算无法查看最近一次完整估值。用户需要在等待期间继续核对三个期限的余量，并清楚区分历史情景与最新账户状态。
## What Changes
按交易日倒序选择可完整估值的快照，明确区分历史结果与当前底线告警。
## Capabilities
### New Capabilities
### Modified Capabilities
- `risk-workbench` 固定预算支持回看最近完整交易日。
## Impact
调整预算 GET 接口、风险页和测试，保留同步策略和数据结构。
