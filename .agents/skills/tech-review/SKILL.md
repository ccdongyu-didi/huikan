---
name: tech-review
description: 为回看项目的 OpenSpec 变更做编码前技术方案设计、架构评审或复审。用 LikeC4 展示现状、目标和关键流程，核对源码、验收场景与接口契约，给出阻塞项和决策建议。适用于“出技术评审稿”“独立审查设计”“复核 R01”等请求。普通代码审查或直接实现用对应开发流程。
---

# 回看技术评审

先给出最影响决策的结论。用中文，区分已核实的运行行为、拟议设计、用户决定和仍待验证的假设。按本次请求选择工作范围。

- **设计**。用户要生成评审材料时，在 `docs/reviews/<change-id>/` 写评审稿、模型和图，按需补契约。沿用能从提案链接或评审稿反向链接确认的已有目录，例如 `add-trade-chain-focus` 对应 `trade-chain-focus`。不复制第二套。只讨论方案时直接在对话中回答。
- **审查**。从场景和源码独立推导约束，再核对作者方案。仅请求评审时只读，先报告发现。要求落盘时写 `review.md`，保留原稿与历史结论。说明实际审查方式，同一上下文的自查不能声称由独立人员复核。
- **复审**。沿用 R 编号，逐条核对变动和反例。只在用户要求修改的范围更新材料。需要调整 OpenSpec 时按 [openspec-update-change](../openspec-update-change/SKILL.md) 更新相应工件，再复核图、契约和任务。产品行为改变时同步场景。

## 定位变更与证据

从仓库根执行 `git status --short`，保留在途工作。使用 PATH 中的 openspec，缺失时追加 `$PWD/data/devtools/openspec`。按 [OpenSpec](../openspec/SKILL.md) 核对项目根。无明确 ID 时先看 `openspec list --json`，结合对话和提案定位，仍有多个候选才询问。不要默认取最新项。

```sh
tool=.agents/skills/tech-review/scripts/review.py
python3 "$tool" "$change"
```

将 `change` 设为已选 ID。脚本读取项目内的 list 和 status JSON，列出工件实际路径、缺口和任务进度。逐一读 proposal、规格增量、已有 design 和 tasks。通过 `openspec list --specs` 和 `openspec show "$capability" --type spec` 核对相关正式场景。缺设计可以出建议，缺关键行为时说明哪些结论待定。独立 store 按 OpenSpec 的 --store 流程手动定位，不混用本地变更。

对照 AGENTS.md、docs/target-architecture.md、docs/module-boundaries.md，按风险补读领域口径、表归属、具体处理器、调用方和测试。用路径和符号标注证据。记录提交和相关未提交变动，特别区分部分实现与原设计基线。运行库是 MySQL。不要加载真实账本、报表、凭据或启动工作台来理解实现。

## 组织评审

按 [评审与复审指引](references/review.md) 走查高风险分支。把关键场景串到接口、模块、数据责任、失败结果、验证方式及任务。设计稿先给推荐方案和取舍。审查报告按阻塞程度排序，给出可复现反例。轻量变更只覆盖受影响的边界。

涉及架构图时，复用已有模型或参考 [最小模型](assets/review.c4)，在评审目录的 model/ 下编写独立模型。将示例全部换为有依据的元素和关系。用 current 表示核实的现状，target 表示拟议目标，focus 用动态时序展示最关键的一次操作。在正文解释拒绝、回滚或降级路径。注明视图省略范围，避免把包画成独立部署的服务。

```sh
python3 "$tool" "$change" --check
python3 "$tool" "$change" --render
```

`--check` 严格校验该变更和模型，`--render` 校验后仅更新三张 PNG。已有目录名与 ID 不同时追加 `--folder trade-chain-focus` 等目录名，脚本会核对该目录 README.md 内的提案链接。仅在生成或更新图稿时运行 `--render`。逐图查看中文、连线、顺序与正文是否一致。修改规格后另跑 `openspec validate --all --strict`。

脚本使用 Python 3.9+。LikeC4 优先 PATH，其次项目本地安装。工具缺失时继续可行的源码评审，说明未验证项，勿引用未生成或过期图。需要在其他机器复现本地工具时，可用 Node 24 和 npm 从仓库根执行以下命令，第二行仅导图需要。

```sh
npm install --prefix data/devtools/likec4 --save-exact likec4@1.62.0
PLAYWRIGHT_BROWSERS_PATH="$PWD/data/devtools/likec4/browsers" data/devtools/likec4/node_modules/.bin/playwright install chromium --only-shell
```

## 结论与交接

分别报告技术建议、用户决定、编码授权和实际验证范围。OpenSpec 规划完成、模型校验成功或评审建议通过都不能代替用户批准。只记录用户明确作出的决定，确认某一选项不等于批准全部方案。重大范围、权限或数据归属变动需标出受影响的原决定，保留历史。

仅评审时不改运行代码、勾选开发任务、同步正式规格或归档。用户已经明确授权实施时，将已确定的方案、剩余限制、场景和任务交给 [openspec-apply-change](../openspec-apply-change/SKILL.md)，无需重复确认。不要将本技能变成所有开发的强制前置步骤。
