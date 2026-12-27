"""只把约定列复制到私有研究目录。"""

import hashlib
import random
from pathlib import Path
from zoneinfo import ZoneInfo

import duckdb

CORE = "account ref ts symbol side qty price currency".split()
TABLES = {
    "trades": CORE + "order_id close_group fee net_pnl multiplier action".split(),
    "positions": "account day symbol qty".split(),
    "nav": "account day nav currency".split(),
    "market": "symbol day close".split(),
}


def digest(file):
    h = hashlib.sha256()
    with file.open("rb") as stream:
        for block in iter(lambda: stream.read(65536), b""):
            h.update(block)
    return h.hexdigest()


def coverage(db, name):
    day = "ts::date" if name == "trades" else "day::date"
    n, valid, first, last, days = db.execute(
        f"select count(*), count({day}), min({day}), max({day}), count(distinct {day}) from {name}"
    ).fetchone()
    return dict(rows=n, dated=valid, first=str(first), last=str(last), days=days)


def prepare(source, target, period=None):
    schema = source / "schema.md"
    if schema.is_symlink() or not schema.is_file():
        raise ValueError("需要 schema.md")
    zone = schema.read_text().splitlines()[0].removeprefix("timezone=")
    ZoneInfo(zone)
    target.mkdir(mode=0o755)
    meta = {}
    with duckdb.connect() as db:
        db.execute("SET TimeZone = ?", [zone])
        for name, fields in TABLES.items():
            path = source / (name + ".parquet")
            if name != "trades" and not path.exists():
                continue
            if path.is_symlink() or not path.is_file():
                raise ValueError(path.name)
            table = db.read_parquet(str(path))
            cols = [c for c in fields if c in table.columns]
            required = CORE if name == "trades" else fields
            if set(required) - set(cols):
                raise ValueError(f"{name} 缺列 {set(required) - set(cols)}")
            view = table.project(",".join('"' + c + '"' for c in cols))
            if period:
                col = (
                    "timezone('America/New_York',ts)::date"
                    if name == "trades"
                    else "day::date"
                )
                for field, op in [("start", ">="), ("end", "<=")]:
                    if period.get(field):
                        from datetime import date

                        bound = date.fromisoformat(period[field])
                        view = view.filter(f"{col} {op} DATE '{bound}'")
            view.create_view(name)
            if name == "trades":
                if str(view.types[cols.index("ts")]) != "TIMESTAMP WITH TIME ZONE":
                    raise ValueError("ts 必须含时区")
                invalid = " OR ".join(f'"{c}" is null' for c in CORE)
                n, refs, bad = db.execute(f"""select count(*),count(distinct ref),
                    count(*) filter(where {invalid} or qty<=0 or price<0) from trades""").fetchone()
                if not n or refs != n or bad:
                    raise ValueError("成交为空、引用重复或必填值无效")
                accounts = [
                    str(x[0])
                    for x in db.execute(
                        "select distinct account from trades order by account"
                    ).fetchall()
                ]
            elif (
                name != "market"
                and db.execute(
                    f"select account from {name} except select account from trades"
                ).fetchall()
            ):
                raise ValueError("辅助表包含范围外账户")
            meta[name] = dict(columns=cols, **coverage(db, name))
            if name == "trades":
                if "order_id" in cols:
                    meta[name]["orders"] = db.execute(
                        "select count(distinct (account,order_id)) from trades where order_id is not null"
                    ).fetchone()[0]
                if "net_pnl" in cols:
                    eligible = "false"
                    if {"fee", "close_group"} <= set(cols):
                        eligible = """close_group is not null and fee is not null
                            and count(*) filter(where fee is null) over w=0
                            and count(distinct net_pnl) over w=1
                            and row_number() over w=1"""
                    window = (
                        (
                            "window w as (partition by account,currency,close_group order by ts desc,ref "
                            "rows between unbounded preceding and unbounded following)"
                        )
                        if eligible != "false"
                        else ""
                    )
                    view = db.sql(f"""select * replace(
                        case when {eligible} then net_pnl end as net_pnl) from trades {window}""")
                    meta[name]["eligible_closes"] = view.aggregate(
                        "count(net_pnl)"
                    ).fetchone()[0]
            out = target / path.name
            view.write_parquet(str(out))
            out.chmod(0o444)
    return dict(timezone=zone, accounts=accounts, tables=meta)


def fixture(folder, pattern):
    """两组样本仅改变数量与星期的关系，答案不写进快照。"""
    folder.mkdir(parents=True)
    (folder / "schema.md").write_text("timezone=America/New_York\n")
    rng = random.Random(17)
    sizes = [10 + rng.randrange(6) + (30 if i % 5 == 0 else 0) for i in range(200)]
    if not pattern:
        rng.shuffle(sizes)
    with duckdb.connect() as db:
        db.execute(
            """create table sample as select 'A' account, i::varchar as ref,
          timestamptz '2024-01-08 16:00:00+00' + (i+i//5*2)*interval '1 day' ts,
          'XYZ' symbol, 'BUY' side, list_extract(?::int[],i+1) qty,
          100 + i%13 price, 'USD' currency from range(200) t(i)""",
            [sizes],
        )
        db.table("sample").write_parquet(str(folder / "trades.parquet"))


if __name__ == "__main__":
    import sys

    for i in range(2):
        fixture(Path(sys.argv[1]) / str(i), bool(i))
