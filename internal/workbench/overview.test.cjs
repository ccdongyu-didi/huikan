const assert = require("node:assert/strict");
const test = require("node:test");
const { navHistory, navRange } = require("./web/overview.js");

const day = n => "2026-08-" + String(n).padStart(2, "0");

function statements(values) {
  const adjusted = values.map(([n, profit, deposits = 0, withdrawals = 0]) => {
    const principal = 100000 + deposits - withdrawals;
    return { account: "A", currency: "USD", date: day(n), nav: principal + profit, principal, profit,
      deposits, withdrawals, baseline: day(values[0][0]) };
  });
  const nav = adjusted.map(({ account, currency, date, nav }) => ({ account, currency, date, nav }));
  return { nav, adjusted };
}

test("a week uses the preceding daily statement and keeps the original profit baseline", () => {
  const { nav, adjusted } = statements([[3, 0], [14, 20000], [17, 19800], [21, 20120]]);
  const history = navHistory(nav, adjusted);
  const week = navRange(history, "1y", day(17));
  assert.equal(week.opening.date, day(14));
  assert.equal(week.from.periodProfit, -200);
  assert.equal(week.to.periodProfit, 120);
  assert.equal(week.to.profit, 20120);
  assert.equal(week.to.baseline, day(3));
  assert.equal(navRange(history, "all").to.periodProfit, 20120);
  assert.equal(week.to.periodProfit, 120);
});

test("full history starts at the first active statement and ignores pure transfers", () => {
  const { nav, adjusted } = statements([[3, 0], [13, 150], [14, 150, 50000], [17, 150, 50000, 20000], [28, 120, 50000, 20000]]);
  nav.unshift({ ...nav[0], date: "2026-07-31", nav: 0 });
  const range = navRange(navHistory(nav, adjusted), "all");
  assert.equal(range.opening.date, day(3));
  assert.deepEqual(range.daily.map(row => row.periodProfit), [0, 150, 150, 150, 120]);
  assert.deepEqual(range.daily.map(row => row.principal), [100000, 100000, 150000, 130000, 130000]);
  assert.equal(range.to.profit, 120);
  assert.deepEqual(range.daily.map(row => row.drawdown), [0, 0, 0, 0, 30]);
});

test("daily drawdowns retain the earlier high and current as-of date when drilling into a past week", () => {
  const { nav, adjusted } = statements([[3, 0], [12, 900], [14, 700], [17, 800], [18, 400], [21, 750], [28, 820]]);
  const history = navHistory(nav, adjusted);
  const week = navRange(history, "ytd", day(18));
  assert.equal(week.to.profit, 750);
  assert.equal(week.to.periodProfit, 50);
  assert.equal(week.to.drawdown, 150);
  assert.equal(week.maximum, 500);
  assert.equal(week.daily[1].peak, day(12));
  assert.equal(week.current, 80);
  assert.equal(history.latest.date, day(28));
  assert.deepEqual(history.episodes, [{ peak: day(12), trough: day(18), end: day(28), depth: 500 }]);
  assert.deepEqual(navRange(history, "ytd", day(21)), week);
});

test("no NAV, all-zero NAV, real zero profit, unverified data and read errors are distinct", () => {
  const { nav, adjusted } = statements([[3, 0], [4, 0]]);
  assert.equal(navHistory([]).status, "empty");
  assert.equal(navHistory(nav.map(row => ({ ...row, nav: 0 }))).status, "zero");
  for (const [history, status] of [[navHistory(nav), "unverified"], [navHistory(nav, [], "failed"), "failed"],
    [navHistory(nav, [], "loading"), "loading"]]) {
    assert.equal(history.status, status);
    const range = navRange(history, "6m");
    assert.equal(range.to.nav, 100000);
    assert.equal(range.to.periodProfit, undefined);
    assert.equal(range.current, undefined);
    assert.equal(range.maximum, undefined);
  }
  const flat = navRange(navHistory(nav, adjusted), "6m");
  assert.equal(flat.to.periodProfit, 0);
  assert.equal(flat.maximum, 0);
  assert.equal(flat.current, 0);
});

test("rounding residue after a transfer does not create a visible spike", () => {
  const { nav, adjusted } = statements([[3, 0], [4, -1e-11, 112.22], [5, 0.01, 112.22]]);
  const range = navRange(navHistory(nav, adjusted), "6m");
  assert.deepEqual(range.daily.map(row => row.periodProfit), [0, 0, 0.01]);
  assert.equal(range.maximum, 0);
});

test("mismatched responses keep only the selected raw NAV facts", () => {
  const { nav, adjusted } = statements([[3, 0], [14, 250]]);
  for (const change of [{ account: "B" }, { currency: "EUR" }, { nav: 999 }, { date: day(20) }]) {
    const history = navHistory(nav, [adjusted[0], { ...adjusted[1], ...change }]);
    assert.equal(history.status, "conflict");
    assert.deepEqual(history.rows, nav);
    assert.equal(history.latest, undefined);
    assert.equal(history.drawdowns.size, 0);
  }
});

test("an unreconciled opening does not rebase; a trailing NAV doesn't extend confirmed profit", () => {
  const { nav, adjusted } = statements([[14, 0], [17, 0], [21, 400], [26, 350], [28, 100]]);
  const history = navHistory(nav, adjusted.slice(1, 4).map(row => ({ ...row, baseline: day(17) })));
  const week = navRange(history, "1y", day(17));
  assert.equal(week.opening.date, day(14));
  assert.equal(week.to.periodProfit, undefined);
  assert.equal(week.to.profit, 400);
  assert.equal(week.maximum, 0);
  const tail = navRange(history, "1y", day(26));
  assert.equal(tail.from.periodProfit, -50);
  assert.equal(tail.current, 50);
  assert.equal(tail.maximum, 50);
  assert.equal(tail.confirmedTo, day(26));
  assert.equal(tail.partial, true);
  assert.equal(tail.to.profit, undefined);
  assert.equal(tail.to.periodProfit, undefined);
  assert.equal(tail.to.drawdown, undefined);
  assert.equal(history.episodes[0].end, day(26));
  assert.equal(history.episodes[0].interrupted, undefined);
});

test("a missing NAV isn't fabricated; missing funding or a new baseline breaks the line", () => {
  const { accountSeriesPath } = require("./web/charts.js");
  const { nav, adjusted } = statements([[3, 0], [4, 500], [6, 400], [7, 0], [10, 50]]);
  const points = navRange(navHistory(nav, adjusted), "6m").daily;
  assert.deepEqual(points.map(row => row.date), [3, 4, 6, 7, 10].map(day));
  const changed = adjusted.map((row, i) => i < 3 ? row : { ...row, baseline: day(7) });
  for (const rows of [changed, adjusted.filter(row => row.date !== day(6))]) {
    const range = navRange(navHistory(nav, rows), "6m");
    assert.equal(range.to.periodProfit, undefined);
    assert.equal(range.to.drawdown, 0);
    const path = key => accountSeriesPath(range.daily, { key, byBaseline: key !== "nav" }, i => i, v => v);
    assert.equal(path("nav").match(/M/g).length, 1);
    assert.equal(path("drawdown").match(/M/g).length, 2);
    assert.equal(path("principal").match(/M/g).length, 2);
    assert.ok(!path("periodProfit").includes("L 4"));
  }
});

test("weekly samples preserve extremes, bucket ends and changes in gross flows even when the net is zero", () => {
  const { nav, adjusted } = statements([[7, 0], [10, 100], [11, 300], [12, -200], [13, 50, 50, 50], [14, 120, 50, 50]]);
  const week = navRange(navHistory(nav, adjusted), "ytd");
  assert.deepEqual(week.points.map(row => row.date), [7, 11, 12, 13, 14].map(day));
  assert.equal(week.maximum, 500);
  assert.equal(week.current, 180);
});

test("monthly low before high is distinct from the deepest drawdown; ties keep the first day", () => {
  const { nav, adjusted } = statements([[3, 0], [7, -100], [10, -100], [12, 600], [13, 600], [19, 100], [20, 100], [28, 200]]);
  const month = navRange(navHistory(nav, adjusted), "all");
  assert.deepEqual(month.points.map(row => row.date), [3, 7, 12, 19, 28].map(day));
  assert.equal(month.maximum, 500);
  assert.equal(month.to.periodProfit, 200);
});

test("monthly sampling retains both sides of missing adjustments and changed baselines", () => {
  const { nav, adjusted } = statements([[3, 0], [4, 100], [5, 50], [6, 0], [7, 0], [10, 0], [11, 100], [12, 50], [13, 0], [14, 0]]);
  const rows = adjusted.filter(row => ![day(6), day(7)].includes(row.date))
    .map(row => ({ ...row, baseline: row.date >= day(13) ? day(13) : row.date >= day(10) ? day(10) : day(3) }));
  const month = navRange(navHistory(nav, rows), "all");
  assert.deepEqual(month.points.map(row => row.date), nav.map(row => row.date));
  assert.equal(month.to.periodProfit, undefined);
  assert.equal(month.to.drawdown, 0);
});

test("all six shortcuts use the latest statement; lookback handles short months and leap days", () => {
  const { createNAVSelection } = require("./web/overview.js");
  const state = createNAVSelection();
  assert.equal(state.period, "6m");
  const dates = ["2025-01-02", "2025-08-29", "2025-09-02", "2025-12-31", "2026-01-02", "2026-03-02", "2026-06-01", "2026-07-31", "2026-08-31"];
  const nav = dates.map((date, i) => ({ account: "A", currency: "USD", date, nav: 1000 + i * 10 }));
  const history = navHistory(nav, nav.map(row => ({ ...row, baseline: dates[0], principal: 1000, profit: row.nav - 1000 })));
  for (const [period, i, granularity] of [["1m",7,"day"],["3m",6,"day"],["6m",5,"day"],["ytd",4,"week"],["1y",2,"week"],["all",0,"month"]]) {
    state.reset(period);
    const range = state.range(history);
    assert.equal(range.granularity, granularity);
    assert.equal(range.from.date, dates[i]);
    assert.equal(range.opening.date, dates[Math.max(0, i - 1)]);
    assert.equal(range.to.periodProfit, (8 - Math.max(0, i - 1)) * 10);
    assert.equal(range.to.profit, 80);
    assert.equal(state.date, dates[8]);
  }
  const leap = ["2024-02-28", "2024-02-29", "2024-03-31"].map(date => ({ ...nav[0], date }));
  assert.equal(navRange(navHistory(leap), "1m").from.date, "2024-02-29");
});

test("week and month drills restore the parent view and selected date", () => {
  const { createNAVSelection } = require("./web/overview.js");
  const { nav, adjusted } = statements([[7, 0], [10, 100], [11, 300], [12, -200], [13, 50], [14, 120]]);
  const history = navHistory(nav, adjusted);
  const state = createNAVSelection();
  for (const [period, count] of [["1y",5],["all",6]]) {
    state.reset(period);
    state.view = "capital";
    const parent = state.range(history);
    state.date = day(12);
    state.drill();
    state.view = "profit";
    state.date = day(13);
    const detail = state.range(history);
    assert.equal(detail.points.length, count);
    assert.equal(detail.granularity, "day");
    assert.equal(detail.maximum, parent.maximum);
    assert.equal(state.date, day(13));
    state.back();
    assert.deepEqual(state.range(history), parent);
    assert.equal(state.view, "capital");
    assert.equal(state.date, day(12));
  }
});
