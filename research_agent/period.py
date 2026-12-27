"""Shared New York calendar contract for the web preview and standalone CLI."""

import calendar
import json
import re
import sys
from datetime import date, datetime, timedelta
from zoneinfo import ZoneInfo


def resolve(goal, start="", end="", choice="", today=None):
    today = today or datetime.now(ZoneInfo("America/New_York")).date()
    ranges = []

    def add(a, b):
        ranges.append([a.isoformat(), b.isoformat()])

    for n in re.findall(r"(?:近|过去)\s*(\d+)\s*[天日]", goal):
        if not 1 <= int(n) <= 36500:
            raise ValueError("日期范围无效")
        add(today - timedelta(days=int(n) - 1), today)
    if re.search(r"半年|(?:近|过去)\s*(6|六)个月", goal) and not re.search(
        "上半年|下半年", goal
    ):
        y, m = divmod(today.year * 12 + today.month - 7, 12)
        add(date(y, m + 1, min(today.day, calendar.monthrange(y, m + 1)[1])), today)
    if "今年" in goal:
        add(today.replace(month=1, day=1), today)
    dates = re.findall(r"\d{4}-\d\d-\d\d", goal)
    if len(dates) == 2:
        add(*map(date.fromisoformat, dates))
    for v in (start, end):
        if v:
            date.fromisoformat(v)
    inferred = ranges[0] if len(ranges) == 1 else []
    ambiguous = (
        len(ranges) > 1
        or len(dates) not in (0, 2)
        or bool(
            re.search(
                r"上半年|下半年|上个月|上月|去年|交易日|(?:近|过去)\s*(?!半年|6个月|六个月)[0-9一二三四五六七八九十几]+个?[月周年]|\d{4}年",
                goal,
            )
        )
    )
    if choice == "goal" and inferred and not ambiguous:
        start, end = inferred
    elif choice == "picker" and start and end:
        pass
    elif ambiguous or (
        inferred and ((start and start != inferred[0]) or (end and end != inferred[1]))
    ):
        return dict(
            conflict=True, inferred=[] if ambiguous else inferred, anchor=str(today)
        )
    elif inferred:
        start, end = inferred
    if start and end and start > end:
        raise ValueError("起止日期倒置")
    return dict(
        anchor=str(today), start=start, end=end, inferred=inferred, choice=choice
    )


if __name__ == "__main__":
    print(json.dumps(resolve(*json.load(sys.stdin))))
