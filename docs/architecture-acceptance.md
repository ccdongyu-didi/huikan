# 复盘工作台模块化单体验收与技术债

2026-12-26 · 依据[第一轮目标](architecture-roadmap.md)、[第二轮完成条件](backend-modularization-v2.md)和[表级所有权](table-ownership.md)。本次验收覆盖当前工作树，Strategy / PMCC 迁移按原决定暂缓。

> 后续更新：以下为清理前的历史验收记录。旧复盘助手、网页研究与市场温度的专属实现已移除，D5 的旧入口已清理。当前写入例外见[表级所有权](table-ownership.md)，保留能力见[下线清单](frontend-lifecycle.md)。

## 验收决定

**整体有条件通过。** 单进程交付、核心业务拆分、工作空间隔离、页面与 Agent 共用查询，以及策略临时关闭都有代码和测试证据。可以在现有边界内继续开发。建议结束以搬迁目录为主的工作，先补可复现的交付基线，再收拢剩余跨域读取。

有两项决定仍需单独验收。

- **上线与回退**。本次验证了候选构建。尚无线上版本对应关系、前一版 MySQL 升级演练和可回退产物的成对证据。涉及结构变更时，在发布前补齐。
- **永久移除 PMCC**。保留表和共享接口时，开关符合[正式规格](../openspec/specs/pmcc-workbench/spec.md)。风险概览仍依赖策略归属，旧复盘代码仍引用策略类型。直接删表或删文件会破坏现有功能。

## 原目标逐项验收

| 目标 | 结论 | 证据与保留条件 |
| --- | --- | --- |
| 单 Go Module、单进程、同源前端、按空间分库 | 通过 | [app](../internal/app/run.go) 管理启动与离线命令，[mysqlstore](../internal/mysqlstore/) 执行建库建表。发布包解压后独立 Go 构建和 Docker 构建通过 |
| 交易日历、平仓、持仓和风险计算能独立验证 | 通过 | [Calendar](../internal/calendar/)、[Ledger](../internal/ledger/)、[Positions](../internal/positions/)、[Risk](../internal/risk/) 无 Workbench 或策略依赖。复跑提前收市、跨年日历、零值与缺数、预算固定冲击和日期回退用例。未与线上旧二进制做全量差分 |
| 身份和空间先于业务访问 | 通过 | [认证入口](../internal/workbench/auth.go) 校验会话与旧页面标识，[Workspace](../internal/workspace/store.go) 按服务端绑定选库。TestMemberIsolation、TestInviteOnlyAuth、TestWorkspaceRollback 覆盖跨用户同 ID、切换、禁用与失败重试 |
| 页面和 Agent 使用相同业务口径，模型调用可替换 | 通过 | [查询回归](../internal/workbench/query_test.go) 覆盖拆批、返佣、券商零值、账户与日期。TestTradeModelResults、TestAgentTurnCards 覆盖授权、引用与旧卡片。普通成员走本地能力，模型使用替身 |
| 报表导入、幂等、恢复、事务边界 | 通过，限单进程 | [Ingestion](../internal/ingestion/service.go) 按空间持有锁和任务，[启动入口](../internal/workbench/handler.go) 只恢复管理员任务。MySQL 复用导入、回填、中断与重试用例。多副本互斥未验证 |
| 每张表有明确写入方 | 部分通过 | 38 张表全部登记。常规或开关启用的 33 张写入表中，31 张已收拢，2 张策略表仍由 Workbench 写。另有 2 张旧入口写入表和 3 张仅见结构与迁移路径的表 |
| 跨域读取有明确契约 | 部分通过 | [Query](../internal/query/) 的业务联查已登记，风险概览在一个只读事务内读取。Ingestion 仍直接读取 Account 和 Positions 表，部分覆盖口径重复，详见 D3 |
| 模块依赖自动检查 | 部分通过 | [架构测试](../internal/architecture/) 对当前 internal 包逐条检查直接依赖，隔离反例确实失败。包内调用、间接 SQL、动态 SQL 最终内容与新增文件的读取范围仍需复核。仓库内未找到 CI 强制执行证据 |
| 策略关闭、前端模块化和功能下线 | 关闭通过，永久删除未通过 | TestPMCCOffline、TestPMCCAssetAccess、TestPMCCBrowser 及默认关闭的浏览器回归通过。[页面生命周期](frontend-lifecycle.md) 目前只有 PMCC 采用 createPage。未在目标部署环境观察完整业务周期 |
| 可重复基线与回退 | 部分通过 | 本轮重复运行关键用例并构建发布包。原清单要求的旧版对照、发布标识和恢复演练仍缺证据。历史清单未勾选项不能直接等同于功能缺失 |

## 边界实测

### 临时关闭与物理移除

在工作树外复制源码，使用临时 SQLite 和合成持仓，令 `HUIKAN_PMCC=0`。通过工作台测试路由直接发起 GET，单独验证共享业务路径。认证与资产可达性由成员和浏览器用例另测。

| 隔离条件 | /api/pmcc | /api/positions | /api/risk |
| --- | ---: | ---: | ---: |
| 关闭策略，表结构完整 | 404 | 200 | 200 |
| 仅在临时夹具中移除 pmcc_strategy_legs | 404 | 200 | 500 |

[Risk 查询](../internal/query/risk.go) 每次都会调用 unreportedStrategyAccounts，读取策略腿的 open_id 来补充已有策略成交但尚无报表的账户。缺表时整个概览返回错误。故障点在账户候选查询，与期权压力估值公式无关。仅关闭策略不会触发这次缺表故障。

在另一项隔离编译试验中，移开 workbench/pmcc*.go 后，当时的 `review_pmcc.go` 引用的 pmccStrategy、pmccLeg 等类型无法解析。[路由](../internal/workbench/server.go) 和[嵌入资源](../internal/workbench/web.go) 也存在显式注册。该实验定位静态依赖，未执行正式下线流程。

### 自动化约束

在临时副本中增加两个反例，均被真实检查拒绝。Ledger 导入 Positions 触发 TestDomainDependencies，Query 执行 DELETE FROM trades 触发 TestSQLWriteOwnership，错误指出责任方 Ledger 和调用方 Query。原工作树未保留故障注入。

当前有 **10 处按调用位置登记的写入例外**，分别是策略写入 4 处、旧复盘偏好与规则 4 处、独立研究原型 jobs 2 处。jobs 不在 38 张 MySQL 表内。动态 SQL 另行登记，不能与例外数相加。[读取检查](../internal/architecture/reads_test.go) 以包和文件名单为范围，未扫描所有跨域消费者。

### 代码集中度

按 internal 下非测试 Go 文件统计，含空行与注释。第 0 批数据来自[第二轮方案](backend-modularization-v2.md)，当时也有未提交改动。

| 指标 | 第 0 批 | 当前 |
| --- | ---: | ---: |
| internal 文件 / 行 | 105 / 17,358 | 131 / 18,220 |
| workbench 文件 / 行 | 48 / 10,355 | 36 / 6,090 |
| workbench 行数占比 | 59.7% | 33.4% |

当前 23 个 internal 生产包有 59 条内部直接依赖，其中 Workbench 引用 18 个包。它承担 HTTP 装配，依赖数高本身不构成违规。更值得关注的是同包内 review*、research*、pmcc* 三组 Go 文件合计 4,233 行，占 Workbench 的 69.5%。这是按文件名前缀定位的审查范围，包含共享类型和兼容逻辑，不能直接按行数删除。

## 技术债与退出条件

P1 表示下一阶段优先处理或在相关变更发布前完成，P2 可随业务迭代推进，P3 由部署规模变化触发。没有发现现行默认配置下可复现的发布阻断故障。

| 编号 | 优先级与责任边界 | 证据、风险与建议 | 完成条件 |
| --- | --- | --- | --- |
| D1 | P1 · 交付与架构检查 | 当前代码含未提交和未跟踪文件。只检出 HEAD 无法还原验收候选。将构建清单、源码版本、DDL 摘要、功能开关和匿名回归样本纳入同一发布记录 | 干净检出可复建，CI 执行依赖、读写边界、Go 与独立 MySQL 测试，关键可选用例跳过时明确报错。保存上一版产物并演练回退 |
| D2 | P1 · mysqlstore 与各表责任方 | [建表逻辑](../internal/mysqlstore/mysql.go) 主要执行 CREATE TABLE IF NOT EXISTS。它不会为既有表补列。[离线迁移](../internal/migration/migrate.go) 面向空目标，不能证明 MySQL 旧版可升级 | 在下一次字段或索引改动前建立版本记录、按序升级和失败重试检查。拿上一版脱敏结构验证升级、重复启动、索引与旧版兼容。DDL 隐式提交需单独设计恢复 |
| D3 | P1 · Ingestion、Account、Positions | [刷新](../internal/ingestion/refresh.go) 与[来源状态](../internal/ingestion/source_status.go) 各自计算按账户和币种分组后最早的覆盖截止日。[覆盖证据](../internal/ingestion/evidence.go) 多次读取不同域且未共用读事务，并发写入时有混合时点风险，尚未复现错误结果 | 单域读取交给责任包，明确需要一致快照的覆盖查询，使用同一只读事务。保留请求范围和真实证据的区别。用多账户、多币种、空仓、并发刷新及单连接测试核对，扩展读取检查 |
| D4 | P1 · 永久下线前，当前暂缓 | 风险概览与旧复盘仍依赖 PMCC。先决定未报送账户提示是否保留，再迁移或替换查询。保留共享持仓导入、同步、快照与结算证据 | 关闭与启用双态回归通过。若决定永久删除，用移除策略实现和专属表的隔离副本验证构建、风险、持仓、Agent、同步和旧链接。独立审查历史数据保留 |
| D5 | P2 · Workbench 与旧功能 | 已关闭的复盘助手、研究原型与活跃 HTTP 入口同包。旧复盘直接读取多域表。Agent 仍使用 researchOwner 上下文键，清理时需保护身份传递 | 先区分活跃交易复盘、旧助手与研究原型，迁出共享契约，再按下线决定隔离旧实现。核对旧入口不可达、历史保留及 6 处旧写入例外去留 |
| D6 | P2 · 前端与授权 | PMCC 完成页面挂载试点。其余页面仍混用全局状态、脚本顺序和事件监听。新接口授权分布在认证、成员白名单和方法检查中 | 下次改动优先验证一个高频页面可重复进入、退出取消、空间切换拒绝迟到响应。为新增路由补角色、方法、空间、过期头的表驱动测试 |
| D7 | P3 · 运行与同步 | [工作空间缓存](../internal/workspace/store.go) 按库持有服务，单进程锁不能协调多个实例。单连接池内嵌套申请连接可能等待 | 先观测活跃空间、连接等待与任务恢复耗时。仅在准备多副本时引入跨进程任务协调，验证两个实例不会重复执行同一检查点 |

**建议顺序**。先做 D1，建立可回退的基线。随后以 D3 的覆盖截止日查询为首个小范围改造，D2 在下一次结构变更前完成。D4 继续暂缓。无需为完成验收引入微服务、消息队列或分库重命名。

## 本次验证记录

- 源码基准为 `97490b6` 加验收前工作树，开始时 git status --short 共 203 行，其中 92 行未跟踪。未读取真实账户报表或执行日常业务库迁移。
- 候选源码指纹为 `d654461d2c802d6a6a9bf9d8e39f67fa607a5e882e2ca78d6be1ff5655034231`。按 Python pathlib 路径排序，取 main.go、go.mod、go.sum 及 internal 下扩展名为 go、sql、csv、html、js、css、py、cjs 的文件，逐个追加相对路径 UTF-8 字节、零字节和文件 SHA-256 的 32 字节原值，再对整体求 SHA-256。它用于辨认本次源码，部署配置和镜像另行记录。
- `go test ./... -count=1 -json` 按顶层测试统计，159 通过、15 跳过。单独启用后 10 个 MySQL 用例和 4 个浏览器用例全部通过，共 173 个不同顶层用例通过。剩余 TestResearchBrowser 是已撤下研究原型的手工交互测试，本次未启用。TestResearchOffline 已通过。
- 可销毁 MySQL 8.4 上运行 `go test ./internal/app ./internal/workbench -run '^TestMySQL' -count=1 -v`。覆盖启动保护、跨库迁移回滚重试、会话、示例初始化、查询、模型边界、行情、复盘与估值。
- 25 个定向测试以 `-race -count=2` 各运行两次，覆盖日历、持仓、预算、权限、查询、模型替身、报表锁及任务恢复。未执行全仓竞态测试。
- 使用 Playwright 运行 Agent、Member、Positions、PMCC 浏览器用例。另执行 positions、budget、sizing 三个独立 JS 测试。浏览器中有外部行情请求取消日志，未验收外部行情可用性、真实模型或券商连接。
- go vet、gofmt、git diff --check 通过。执行 package-server.sh 并在临时目录解压，核对 PMCC 与共用页面资源，独立 go build 和 docker build 通过。没有部署到生产环境。

本轮仅新增验收记录与文档导航。没有改变运行行为、数据库结构、功能开关或正式规格。
