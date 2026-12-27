"""Local facts and publication rules. Only predeclared groups cross the model boundary."""

import json
import math
import re
from pathlib import Path

import duckdb

CARDS = json.loads(Path(__file__).with_name("methods.json").read_text())
METRICS = {
    "qty": "张",
    "price": "报价",
    "fee": "费用",
    "net_pnl": "已实现净盈亏",
    "count": "成交",
}
STATS = {
    "n": "样本数",
    "mean": "均值",
    "median": "中位数",
    "p25": "下四分位数",
    "p75": "上四分位数",
    "share": "占有效样本比例",
    "sum": "合计",
}


def methods(tables):
    available = {
        key: rule
        for key, (field, rule) in CARDS["cards"].items()
        if field in tables["trades"]["columns"]
    }
    if "positions" not in tables:
        available["coverage_positions"] = (
            "缺少日终持仓。移仓只能标注为候选，单腿盈利不能证明组合获利，不得断言仓位风险。"
        )
    if "market" not in tables:
        available["coverage_market"] = "缺少行情，无法确定入场信号和市场位置。"
    return available


def facts(folder, period):
    with duckdb.connect() as db:
        db.execute("SET TimeZone='America/New_York'")
        for file in folder.glob("*.parquet"):
            table = db.read_parquet(str(file))
            col = "ts" if file.stem == "trades" else "day"
            a, b, bad = table.aggregate(
                f"min({col}::date),max({col}::date),count(*)-count({col})"
            ).fetchone()
            if (
                bad
                or (a and period.get("start") and str(a) < period["start"])
                or (b and period.get("end") and str(b) > period["end"])
            ):
                raise ValueError("快照日期越界")
        table = db.read_parquet(str(folder / "trades.parquet"))
        rows = {
            str(row[0]): dict(zip(table.columns, row[1:]))
            for row in table.project("ref,*").fetchall()
        }
    overview = []
    partitions = {}
    for ref, r in rows.items():
        partitions.setdefault((r["account"], r["currency"]), []).append(ref)
    for (account, unit), refs in partitions.items():
        closed = [
            float(rows[k]["net_pnl"])
            for k in refs
            if rows[k].get("net_pnl") is not None
        ]
        losses = sorted(-v for v in closed if v < 0)
        legs = {}
        for k in refs:
            row = rows[k]
            if row.get("net_pnl") is None:
                continue
            key = {"BUY": "买入平仓", "SELL": "卖出平仓"}.get(
                row.get("side"), "其他平仓"
            )
            legs.setdefault(key, []).append(row["net_pnl"])
        overview.append(
            dict(
                account=account,
                currency=unit,
                trades=len(refs),
                legs={
                    name: dict(n=len(values), net=round(math.fsum(values), 4))
                    for name, values in legs.items()
                },
                closed=len(closed),
                excluded=len(refs) - len(closed),
                net=round(math.fsum(closed), 4) if closed else None,
                top_loss_share=round(sum(losses[-4:]) / sum(losses), 5)
                if losses
                else None,
            )
        )
    return rows, overview


def quantile(values, p):
    x = (len(values) - 1) * p
    i = int(x)
    return values[i] + (values[math.ceil(x)] - values[i]) * (x - i)


class Guard:
    """Maintain indistinguishable sets across all released groups."""

    def __init__(self, rows):
        self.atoms = [set(rows)]

    def allow(self, refs):
        if len(refs) < 5:
            return False
        split = [
            part for atom in self.atoms for part in (atom & refs, atom - refs) if part
        ]
        if any(len(part) < 5 for part in split):
            return False
        self.atoms = split
        return True


def evaluate(plan, output, rows, guard):
    names = plan["groups"]
    metric = plan["metric"]
    if (
        metric not in METRICS
        or not isinstance(names, list)
        or not 1 <= len(names) <= 24
        or any(not isinstance(k, str) or not k.strip() or len(k) > 60 for k in names)
        or len(set(names)) != len(names)
        or not isinstance(output, dict)
        or set(output) != set(names)
    ):
        raise ValueError("分组声明不匹配")
    eligible = {
        k for k, r in rows.items() if metric == "count" or r.get(metric) is not None
    }
    samples = []
    stats = []
    public = {}
    currencies = set()
    for name in names:
        refs = output[name]
        if (
            not isinstance(refs, list)
            or not set(refs) <= rows.keys()
            or len(set(refs)) != len(refs)
        ):
            raise ValueError("样本引用无效")
        group = {
            k: 1 if metric == "count" else float(rows[k][metric])
            for k in refs
            if k in eligible
        }
        if not all(math.isfinite(v) for v in group.values()):
            raise ValueError("无效数值")
        if metric in ("net_pnl", "fee", "price"):
            currencies.update(rows[k]["currency"] for k in group)
        samples.append(group)
    if len(currencies) > 1 or any(
        c not in {"USD", "EUR", "HKD", "JPY", "CAD", "GBP", "CNY", "CHF", "AUD", "SGD"}
        for c in currencies
    ):
        raise ValueError("混合币种")
    unit = next(iter(currencies), METRICS[metric])
    for name, group in zip(names, samples):
        v = sorted(group.values())
        n = len(v)
        stat = dict(
            group=name,
            metric=metric,
            unit=unit,
            n=n,
            denominator=len(eligible),
            share=n / len(eligible) if eligible else None,
            excluded=len(output[name]) - n,
        )
        if n:
            stat.update(
                sum=math.fsum(v),
                mean=math.fsum(v) / n,
                median=quantile(v, 0.5),
                p25=quantile(v, 0.25),
                p75=quantile(v, 0.75),
            )
        stat = {k: round(x, 6) if isinstance(x, float) else x for k, x in stat.items()}
        stats.append(stat)
        if guard.allow(set(group)):
            public[name] = {
                k: stat[k] for k in ("n", "sum", "mean", "median", "p25", "p75", "unit")
            }
        else:
            public[name] = None
    return samples, stats, public


def validate(claim, evidence):
    i = str(claim["experiment"])
    exp = evidence[i]
    key = claim["stat"]
    data = next((g for g in exp["stats"] if g["group"] == claim["group"]), None)
    if (
        not data
        or key not in STATS
        or data.get(key) is None
        or not exp["public"][data["group"]]
    ):
        raise ValueError("无有效引用")
    if (
        set(claim) - {"experiment", "group", "stat", "text", "rank"}
        or not isinstance(claim["text"], str)
        or re.search(
            r"\d|第[一二三四五六七八九十]|最[高低大小多少]|居首|排名", claim["text"]
        )
    ):
        raise ValueError("请使用证据键表示数值和排名")
    rank = 1 + sum(g.get(key) is not None and g[key] > data[key] for g in exp["stats"])
    if "rank" in claim and (
        type(claim["rank"]) is not int
        or rank != claim["rank"]
        or not all(exp["public"].values())
    ):
        raise ValueError("排名不符或组不完整")
    metric_name = {
        "qty": "成交张数",
        "price": "成交价格",
        "fee": "费用",
        "net_pnl": "净盈亏",
        "count": "成交",
    }.get(data["metric"])
    label = "笔" if key == "n" else ("比例" if key == "share" else data["unit"])
    return (
        f"实验 {i} · {data['group']} · {metric_name}{STATS[key]} {data[key]} {label}"
        + (f" · 降序第 {rank}" if "rank" in claim else "")
    )
