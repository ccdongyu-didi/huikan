import argparse
import json
import os
from pathlib import Path
import re
import signal
import sys
import time
import urllib.request
import uuid

from snapshot import duckdb, digest, prepare
from runner import execute, image_id, summarize

HERE = Path(__file__).resolve().parent
DATA = HERE.parent / "data"


def save(path, obj):
    tmp = path.with_suffix(".tmp")
    tmp.write_text(json.dumps(obj, ensure_ascii=False, allow_nan=False, indent=2))
    tmp.replace(path)


def load(path):
    return json.loads(path.read_text())


def ask(messages, model):
    key = os.getenv("DEEPSEEK_API_KEY") or (DATA / "deepseek.key").read_text().strip()
    payload = dict(
        model=model,
        messages=messages,
        max_tokens=3500,
        thinking={"type": "disabled"},
        stream=False,
    )
    if messages[0]["content"].startswith("独立审稿") or messages[-1][
        "content"
    ].startswith("收尾"):
        payload["response_format"] = {"type": "json_object"}
    req = urllib.request.Request(
        "https://api.deepseek.com/chat/completions",
        json.dumps(payload).encode(),
        {"Authorization": "Bearer " + key, "Content-Type": "application/json"},
    )
    with urllib.request.urlopen(req, timeout=100) as response:
        result = json.load(response)
    return result["choices"][0]["message"]["content"], result["usage"]["total_tokens"]


def inputs(folder):
    files = list(folder.iterdir())
    if any(f.is_symlink() or not f.is_file() for f in files):
        raise ValueError("快照文件异常")
    return {f.name: digest(f) for f in files}


def references(folder):
    with duckdb.connect() as db:
        return {
            str(r[0])
            for r in db.read_parquet(str(folder / "trades.parquet"))
            .project("ref")
            .fetchall()
        }


def replay(root):
    m = load(root / "manifest.json")
    folder = root / "data"
    if not m["completed"]:
        raise ValueError("没有可复验的实验")
    if folder.is_symlink() or inputs(folder) != m["hashes"] or image_id() != m["image"]:
        raise ValueError("数据或环境版本不一致")
    refs = references(folder)
    for i, expected in m["completed"].items():
        script = root / f"{int(i)}.py"
        if digest(script) != expected:
            raise ValueError("代码版本不一致")
        groups = execute(folder, m["image"], script.read_text())
        if m.get("protocol") == 3:
            from quality import Guard, facts, evaluate

            if (
                i in m.get("plans", {})
                and digest(root / f"{i}.plan.json") != m["plans"][i]
            ):
                raise ValueError("分组定义变化")
            rows, _ = facts(folder, m.get("period", {}))
            groups, computed, _ = evaluate(
                load(root / f"{i}.plan.json"), groups, rows, Guard(rows)
            )
        else:
            computed = summarize(groups, refs)
        if computed != load(root / f"{i}.stats.json") or groups != load(
            root / f"{i}.json"
        ):
            raise ValueError(f"实验 {i} 差异")
        print("复验一致", i)


def parse_object(text):
    answer = json.loads(text[text.index("{") : text.rindex("}") + 1])
    if not isinstance(answer, dict):
        raise ValueError("需要对象")
    return answer


def research(root, m, model_call=ask, progress=None):
    from quality import CARDS, Guard, evaluate, facts, validate, methods

    folder = root / "data"
    period = m.get("period", {})
    rows, overview = facts(folder, period)
    guard = Guard(rows)
    cards = methods(m["tables"])
    m.update(protocol=3, methods=CARDS["version"], review="未审查")
    save(root / "overview.json", overview)
    # Emit only aggregates with sufficient support; concentration stays local.
    summary = []
    for item in overview:
        if item["closed"] >= 5 and item["excluded"] not in range(1, 5):
            selected = {
                k
                for k, r in rows.items()
                if r["account"] == item["account"]
                and r["currency"] == item["currency"]
                and r.get("net_pnl") is not None
            }
            if guard.allow(selected):
                entry = {"closed": item["closed"], "net": item["net"]}
                # Only split a total if every resulting cohort is safe to release.
                for side, label in (("BUY", "买入平仓"), ("SELL", "卖出平仓")):
                    refs = {ref for ref in selected if rows[ref].get("side") == side}
                    if refs and guard.allow(refs):
                        entry[label] = item["legs"][label]
                summary.append(entry)
    tables = {
        k: {field: t[field] for field in ("columns", "first", "last")}
        for k, t in m["tables"].items()
    }
    context = dict(
        goal=m["goal"],
        period=period,
        tables=tables,
        timezone=m["timezone"],
        methods=cards,
        overview=summary,
    )
    messages = [
        dict(role="system", content=(HERE / "RESEARCH.md").read_text()),
        dict(role="user", content=json.dumps(context, ensure_ascii=False)),
    ]
    evidence = {}
    public = {}
    log = []
    accepted = []
    observations = []
    decisions = []
    keys = {}

    def normalized(claim):
        if "key" not in claim:
            return claim
        if set(claim) != {"key", "stat", "text"}:
            raise ValueError("证据键字段错误")
        number, name = keys[claim["key"]]
        return dict(
            experiment=number, group=name, stat=claim["stat"], text=claim["text"]
        )

    def call(history, stage):
        m["calls"] += 1
        save(root / "manifest.json", m)
        if progress:
            progress(stage)
        raw, tokens = model_call(history, m["model"])
        m["tokens"] += tokens
        return raw

    def publish():
        save(
            root / "evidence.json",
            dict(
                version=3,
                experiments=evidence,
                decisions=decisions,
                checks=log,
                accepted=accepted,
                observations=observations,
            ),
        )
        lines = [
            f"# {m['mode']} · {m['goal']}",
            f"审查状态 · {m['review']}",
            f"请求范围 · {period.get('start') or '快照起点'} 至 {period.get('end') or '快照终点'}（纽约时间）",
            "## 研究发现",
        ]
        lines += accepted or ["暂无通过审查的发现。"]
        if not accepted and m["review"] == "通过":
            lines.append("本轮未确认稳定规律。")
        if observations:
            lines += [
                "## 仅限本次样本的统计",
                "以下仅列已复算的结果，候选解释未通过完整审查。",
                *observations,
            ]
        lines += ["## 本地核算"]
        for o in overview:
            lines.append(
                f"- {o['account']} · {o['currency']} · {o['trades']} 笔成交，{o['closed']} 笔可核对平仓，净额 {o['net'] if o['closed'] else '不可用'}，其余 {o['excluded']} 笔未计入。"
            )
            for name, leg in o["legs"].items():
                lines.append(
                    f"- {name} · {leg['n']} 笔 · {leg['net']} {o['currency']}（仅平仓腿）"
                )
            if o["top_loss_share"] is not None:
                lines.append(
                    f"- 金额最大的至多四笔亏损占全部已实现亏损 {o['top_loss_share']:.1%}，不能由此推断可避免损失。"
                )
        for k, t in m["tables"].items():
            lines.append(f"- {k} · {t['first']} 至 {t['last']}，{t['days']} 个有效日期")
        lines += [
            "## 限制与待验证事项",
            *[text for key, text in cards.items() if key.startswith("coverage_")],
            "缺失日不可用，日终估值不能解释当日盘中决策。模型解释需人工核对。",
            *log,
        ]
        lines += ["## 复核"] + [
            f"- 实验 {i} [代码]({i}.py) [样本]({i}.json) [统计]({i}.stats.json)"
            for i in evidence
        ]
        (root / "report.md").write_text("\n\n".join(lines))

    try:
        while m["calls"] < m["limit"] - 1:
            final = m["calls"] == m["limit"] - 2 or m["attempts"] >= m["experiments"]
            prompt = (
                '收尾，只返回 JSON {"claims":[{"key":"选择已有key","stat":"mean","text":"不含数字和排名的解释"}],"limits":"数据局限"}。'
                if final
                else "选择下一项实验或证据足够时收尾。"
            )
            messages.append(dict(role="user", content=prompt))
            raw = call(messages, "整理发现" if final else "选择假设")
            messages.append(dict(role="assistant", content=raw))
            block = re.search(r"```(?:python|py)[ \t]*\n(.*?)```", raw, re.S | re.I)
            try:
                item = parse_object(raw[: block.start()] if block else raw)
                if not block:
                    claims = item["claims"]
                    if (
                        not evidence
                        or not isinstance(claims, list)
                        or not isinstance(item["limits"], str)
                    ):
                        raise ValueError("缺实验或限制")
                    if claims and len(evidence) < 2:
                        raise ValueError("缺反例检查")
                    claims = [normalized(c) for c in claims]
                    texts = [validate(c, evidence) for c in claims]
                else:
                    if (
                        final
                        or not isinstance(item["hypotheses"], list)
                        or len(set(item["hypotheses"])) < 2
                        or not all(
                            isinstance(h, str) and h.strip() for h in item["hypotheses"]
                        )
                        or not item["why"]
                        or not item["cards"]
                        or not set(item["cards"]) <= cards.keys()
                    ):
                        raise ValueError("需要竞争假设和可用方法")
                    m["attempts"] += 1
                    i = str(m["attempts"])
                    plan = (
                        " → ".join(item["hypotheses"])
                        + " · "
                        + item["why"]
                        + " · "
                        + ", ".join(item["cards"])
                    )
                    decisions.append(dict(number=i, plan=item))
                    with (root / "plan.md").open("a") as f:
                        f.write(f"\n## 实验 {i}\n{plan}\n")
                    if progress:
                        progress("执行实验", i, plan)
                    else:
                        print(i, plan, flush=True)
                    script = root / f"{i}.py"
                    script.write_text(block[1])
                    output = execute(folder, m["image"], block[1])
                    groups, stats, visible = evaluate(item, output, rows, guard)
                    if any(
                        groups == load(root / f"{old}.json")
                        and item["metric"] == exp["plan"]["metric"]
                        for old, exp in evidence.items()
                    ):
                        raise ValueError("重复实验")
                    save(root / f"{i}.json", groups)
                    save(root / f"{i}.stats.json", stats)
                    save(root / f"{i}.plan.json", item)
                    m.setdefault("plans", {})[i] = digest(root / f"{i}.plan.json")
                    m["completed"][i] = digest(script)
                    evidence[i] = dict(
                        plan=item, stats=stats, public=visible, samples=i + ".json"
                    )
                    for index, (name, values) in enumerate(visible.items(), 1):
                        if values:
                            key = f"E{i}G{index}"
                            keys[key] = (i, name)
                            values["key"] = key
                    public[i] = dict(plan=item, groups=visible)
                    if progress:
                        progress("实验完成", i)
                    messages.append(
                        dict(
                            role="user",
                            content=f"实验 {i} "
                            + json.dumps(visible, ensure_ascii=False),
                        )
                    )
                    continue
            except (
                KeyError,
                ValueError,
                TypeError,
                IndexError,
                TimeoutError,
                OverflowError,
            ) as e:
                reason = (
                    "证据校验失败，检查引用、单位、排名和文本数字"
                    if not block
                    else "实验失败，检查声明、分组名、样本引用及重复结果"
                )
                if block and m["attempts"] and str(m["attempts"]) not in evidence:
                    num = str(m["attempts"])
                    (root / f"{num}.error").write_text(str(e))
                    if progress:
                        progress("实验失败", num)
                if not block:
                    decisions.append(dict(rejected=raw))
                log.append(reason)
                messages.append(dict(role="user", content=reason))
                continue
            decisions.append(dict(candidate=item))
            reviewer = [
                dict(
                    role="system",
                    content='独立审稿。检查目标、替代解释、数据覆盖、时点、因果越界、是否遗漏重要异常。仅返回 JSON {"decision":"通过","reason":"简短中文原因"}。可选通过、降级、补验、驳回。不得引用未提供的数据或输出具体数字。',
                ),
                dict(
                    role="user",
                    content=json.dumps(
                        dict(
                            **context,
                            experiments=public,
                            candidate=item,
                            instruction="请严格返回 JSON。decision 必须逐字选自 通过、降级、补验、驳回。reason 为中文字符串。",
                        ),
                        ensure_ascii=False,
                    ),
                ),
            ]
            try:
                review_raw = call(reviewer, "独立审查")
                save(root / "review.json", dict(response=review_raw))
                review = parse_object(review_raw)
                verdict = review["decision"]
                if verdict not in ("通过", "降级", "补验", "驳回") or not isinstance(
                    review["reason"], str
                ):
                    raise ValueError()
            except (KeyError, ValueError, TypeError):
                log.append("审查格式无效")
                break
            decisions.append(dict(candidate=item, review=review))
            log.extend([item["limits"], verdict + " · " + review["reason"]])
            m["review"] = verdict
            if verdict in ("降级", "补验"):
                observations[:] = ["- " + v for v in texts]
            if verdict == "补验":
                if m["calls"] + 3 <= m["limit"] and m["attempts"] < m["experiments"]:
                    messages.append(
                        dict(role="user", content="需要补验：" + review["reason"])
                    )
                    continue
                break
            if verdict in ("通过", "驳回"):
                observations.clear()
            if verdict == "通过":
                accepted.extend(
                    f"- {fact}。{claim['text']}" for fact, claim in zip(texts, claims)
                )
            m["status"] = "完成"
            return
        m["status"] = "部分完成 · 预算或证据不足"
    except BudgetExpired:
        if not evidence:
            raise
        log.append("已达时间上限，尚未完成核验。")
        m["status"] = "部分完成 · 时间耗尽"
    finally:
        publish()


class BudgetExpired(Exception):
    pass


def stop(*_):
    raise BudgetExpired("总时间耗尽")


def main():
    p = argparse.ArgumentParser(description="独立交易研究原型")
    options = p.add_mutually_exclusive_group(required=True)
    options.add_argument("--snapshot", type=Path)
    options.add_argument("--replay", type=Path)
    p.add_argument("goal", nargs="?")
    p.add_argument("--directed", action="store_true", help="定向验证主观假设")
    p.add_argument(
        "--confirm",
        action="store_true",
        help="预先确认向 DeepSeek 发送目标、字段、日期范围与聚合统计",
    )
    p.add_argument("--calls", type=int, default=6)
    p.add_argument("--experiments", type=int, default=5)
    p.add_argument("--seconds", type=int, default=480)
    p.add_argument("--start", default="")
    p.add_argument("--end", default="")
    p.add_argument("--choose", choices=["picker", "goal"], default="")
    a = p.parse_args()
    if a.replay:
        return replay(a.replay)
    if not a.goal or min(a.calls, a.experiments, a.seconds) < 1:
        p.error("需要目标与正数预算")
    root = DATA / "research-runs" / uuid.uuid4().hex
    root.mkdir(mode=0o700, parents=True)
    print(root, flush=True)
    folder = root / "data"
    from period import resolve

    period = resolve(a.goal, a.start, a.end, a.choose)
    if period.get("conflict"):
        p.error(
            "日期冲突，请用 --choose goal 或 --start 和 --end 配合 --choose picker 明确范围 "
            + str(period)
        )
    m = prepare(a.snapshot, folder, period)
    m["period"] = period
    m.update(
        goal=a.goal,
        mode="定向验证" if a.directed else "自由探索",
        model=os.getenv("DEEPSEEK_MODEL", "deepseek-flash"),
        seed=17,
        limit=a.calls,
        experiments=a.experiments,
        seconds=a.seconds,
    )
    print(json.dumps(m, ensure_ascii=False), flush=True)
    print("DeepSeek 将收到目标、字段、时区、覆盖统计及分组统计。请勿输入隐私。")
    if not a.confirm and input("确认输入范围并允许调用？[y/N] ").lower() != "y":
        import shutil

        shutil.rmtree(root)
        return
    m.update(
        image=image_id(),
        hashes=inputs(folder),
        calls=0,
        tokens=0,
        attempts=0,
        completed={},
        status="未完成",
    )
    start = time.monotonic()
    signal.signal(signal.SIGALRM, stop)
    signal.alarm(a.seconds)
    try:
        research(root, m)
    except BudgetExpired:
        m["status"] = "未完成：总时间耗尽"
    except KeyboardInterrupt:
        m["status"] = "未完成：取消"
    except Exception as err:
        m["status"] = "未完成：" + str(err)
        raise
    finally:
        signal.alarm(0)
        m["elapsed"] = round(time.monotonic() - start, 2)
        save(root / "manifest.json", m)
        print(m["status"], m["tokens"], "tokens")
    return int(m["status"] != "完成")


if __name__ == "__main__":
    sys.exit(main())
