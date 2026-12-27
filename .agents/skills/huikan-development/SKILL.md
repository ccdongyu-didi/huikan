---
name: huikan-development
description: 在复盘工作台中新增或修改交易记录、盈亏统计、IBKR 导入和页面功能，并验证本地开发服务。
---

# 复盘工作台开发

- 项目由 Go 提供同源 API 和嵌入式前端 `internal/workbench/web/`，交易保存在 SQLite。涉及入库或 API 时先看 `internal/workbench/server.go`，涉及 IBKR 导入时同时看 `internal/workbench/ibkr.go` 和 README 中的 Flex Query 格式约定。
- 增加页面功能时，优先复用 `internal/workbench/web/app.css` 里的卡片、按钮、颜色变量和移动端断点。涉及盈亏展示时，复用 `calcPnl` 的已平仓计算口径，按需求选择时间维度。
- 横轴为日期的图表都标记关键月份。在首个可见月份和跨年处标明年份，优先标记 1、4、7、10 月的季度边界，并在空间允许时补齐其他月份。月份标记对齐该月首个已显示的数据点，避免标签重叠。实现时复用 `internal/workbench/web/app.js` 中的 `chartMonthTicks` 和 `chartDateLabels`，验证窄屏、跨年和切换时间范围后的显示。
- 修改导入时保留批次事务、重复导入处理和开平仓配对校验。用临时 SQLite 验证导入和迁移，避免向日常复盘数据库写测试交易。
- 修改运行代码后执行 `go test ./...`。开发服务通过 `python3 dev.py` 监听源文件并自动构建重启。先确认当前监听地址和数据库路径，再验证 `/api/health` 及改动对应的页面或 API。已有监听脚本时由它执行重启。
- 每次开发完成后，要在readme里更新架构图
