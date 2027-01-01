const { chromium } = require("playwright");
const assert = require("node:assert/strict");
const openView = require("./navigation.cjs");

const base = process.argv[2];
const key = (account, currency = "USD") => JSON.stringify([account, currency]);
const view = name => `[data-nav-view="${name}"]`;
const period = name => `[data-nav-period="${name}"]`;
const line = '#nav-chart .nav-series[data-series="periodProfit"]';
const pageErrors = [];

async function open(browser, width) {
  const page = await browser.newPage({ viewport: { width, height: 940 }, hasTouch: width < 720 });
  page.setDefaultTimeout(6000);
  page.on("pageerror", error => pageErrors.push(error.message));
  return page;
}

async function shot(page, name) {
  if (process.env.HUIKAN_OVERVIEW_SHOTS) {
    await page.locator(".performance-panel").screenshot({ path: process.env.HUIKAN_OVERVIEW_SHOTS + "/" + name + ".png" });
  }
}

async function selectAccount(page, account, currency = "USD") {
  await page.selectOption("#nav-account", key(account, currency));
  await page.waitForFunction(() => !document.querySelector("#nav-status").textContent.includes("正在读取"));
}

async function checkSelection(page, date) {
  assert.equal(await page.textContent("#nav-value"), date);
  assert.ok((await page.getAttribute("#nav-point", "aria-valuetext")).includes(date));
  const guides = await page.locator(".nav-selection-guide").evaluateAll(nodes => nodes.map(node => Number(node.getAttribute("x1"))));
  assert.equal(guides.length, 2);
  assert.equal(guides[0], guides[1]);
  assert.ok((await page.textContent("#drawdown-selection")).includes(date));
}

async function geometry(page) {
  return page.locator(line).evaluate(path => ({
    d: path.getAttribute("d"), ticks: [...path.ownerSVGElement.querySelectorAll("text")].map(node => node.textContent),
    span: path.getBBox().height, height: path.ownerSVGElement.clientHeight,
  }));
}

async function overview(page, width) {
  const health = await page.request.get(base + "/api/health");
  assert.equal((await health.json()).status, "ok");
  const raw = await (await page.request.get(base + "/api/ibkr/nav")).json();
  const adjusted = await (await page.request.get(base + "/api/ibkr/nav/adjusted?account=A&currency=USD")).json();
  assert.equal(raw.filter(r => r.account === "A").length, 20);
  assert.deepEqual(adjusted.map(r => r.profit).slice(-3), [230, 150, 120]);
  assert.equal(adjusted[0].baseline, "2026-08-03");
  await page.goto(base + "/#overview");
  await selectAccount(page, "A");
  await page.waitForSelector(line);
  await page.waitForFunction(() => document.querySelector("#total-pnl").textContent.includes("800"));
  const summary = await page.innerText(".nav-summary");
  assert.deepEqual(await page.locator(".nav-summary strong").allTextContents(), ["+$120.00", "+$120.00", "$180.00", "$500.00"]);
  assert.match(await page.innerText("#nav-period-summary"), /2026-08-03 至 2026-08-28 · 逐日/);
  assert.match(await page.innerText("#nav-basis"), /2026-08-03.*首末快照/);
  assert.equal(await page.getAttribute(period("6m"), "aria-pressed"), "true");
  assert.equal(await page.getAttribute("#nav-point", "max"), "19");
  const stats = await page.innerText("#stats-section");
  assert.match(stats, /已平仓期权净盈亏/);
  assert.match(stats, /800.00/);
  assert.match(stats, /当前空间全部.*美元/);
  assert.ok(await page.evaluate(() => {
    const top = id => document.querySelector(id).getBoundingClientRect().top;
    return top("#nav-chart") < top("#drawdown-panel") && top("#drawdown-panel") < top("#stats-section") &&
      top("#stats-section") < top(".ibkr-status-bar") && document.documentElement.scrollWidth <= innerWidth;
  }));
  await shot(page, "overview-" + width);
  const shape = await geometry(page);
  assert.ok(shape.span >= shape.height / 2);
  console.log(`${width}px: profit span ${shape.span}px / ${shape.height}px`);
  assert.deepEqual(await page.locator("#nav-extremes span").allTextContents(), ["最高 2026-08-10+$300.00", "最低 2026-08-18-$200.00"]);
  assert.equal(await page.locator("#nav-sign stop").count(), 3);
  const low = page.locator("#nav-chart .nav-static.negative");
  if (width < 720) await low.tap();
  else await low.click();
  await checkSelection(page, "2026-08-18");
  assert.equal(await page.inputValue("#nav-point"), "11");
  assert.deepEqual(await page.locator("#nav-metrics strong").allTextContents(),
    ["-$200.00", "-$200.00", "$99,800.00", "$100,000.00", "$500.00"]);
  assert.match(await page.innerText("#drawdown-selection"), /2026-08-10.*500.00/);
  assert.match(await page.innerText("#nav-funding-summary"), /累计入金 \$0.00.*累计出金 \$0.00/);
  assert.equal(await page.innerText(".nav-summary"), summary);
  await page.click(view("capital"));
  await checkSelection(page, "2026-08-18");
  assert.deepEqual(await page.locator("#nav-chart .nav-series").evaluateAll(nodes => nodes.map(n => n.dataset.series)), ["nav", "principal"]);
  assert.match(await page.getAttribute('#nav-chart .nav-series[data-series="principal"]', "d"), /H .* V /);
  await shot(page, "capital-" + width);
  const at = Number(await page.getAttribute("#drawdown-chart .nav-selection-guide", "x1"));
  await page.press("#nav-point", "Home");
  await checkSelection(page, "2026-08-03");
  const dd = page.locator("#drawdown-chart svg");
  if (width < 720) await dd.tap({ position: { x: at, y: 44 } });
  else await dd.click({ position: { x: at, y: 44 } });
  await checkSelection(page, "2026-08-18");
  await page.press("#nav-point", "ArrowRight");
  await checkSelection(page, "2026-08-19");
  await page.press("#nav-point", "ArrowLeft");
  await page.click(view("profit"));
  await checkSelection(page, "2026-08-18");
  await selectAccount(page, "B");
  assert.equal(await page.innerText("#nav-principal"), "$1,000,000.00");
  assert.deepEqual(await geometry(page), shape);
  await selectAccount(page, "C");
  assert.equal(await page.innerText("#nav-end-profit"), "+$510.00");
  await page.click(view("capital"));
  await page.click(period("1m"));
  assert.equal(await page.innerText("#stats-section"), stats);
  await page.click(view("profit"));
  await page.click(period("6m"));
}

async function reconcile(page) {
  await openView(page, "risk");
  await page.waitForSelector("#risk-account option", { state: "attached" });
  await page.selectOption("#risk-account", key("A"));
  await page.waitForFunction(() => document.querySelector("#risk-drawdown").textContent.includes("180.00"));
  assert.match(await page.innerText("#risk-drawdown"), /180.00.*2026-08-28/);
  await page.click("#risk-open-drawdown");
  await page.waitForSelector("#drawdown-list button");
  assert.equal(await page.inputValue("#nav-account"), key("A"));
  assert.equal(await page.innerText("#drawdown-current"), "$180.00");
  assert.match(await page.innerText("#nav-period-summary"), /当前回撤截至 2026-08-28/);
  await page.locator("#drawdown-list button").first().click();
  await page.waitForSelector("#drawdown-open-scoped");
  assert.match(await page.innerText("#drawdown-detail-window"), /峰值 2026-08-10.*谷底 2026-08-18/);
  assert.match(await page.innerText("#drawdown-closed-pnl"), /800.00/);
  await page.click("#drawdown-open-scoped");
  assert.match(await page.innerText("#drawdown-trade-range"), /已核对平仓.*2026-08-11 至 2026-08-18/);
  await page.click("#drawdown-back");
  await page.waitForSelector("#drawdown-open-scoped");
  assert.equal(await page.inputValue("#nav-account"), key("A"));
  assert.match(await page.innerText("#drawdown-detail-window"), /峰值 2026-08-10.*谷底 2026-08-18/);
  await page.keyboard.press("Escape");
  await page.click(period("1y"));
  await page.press("#nav-point", "Home");
  await page.click("#nav-drill");
  await checkSelection(page, "2026-08-03");
  assert.ok(await page.isVisible("#nav-return-period"));
  await openView(page, "risk");
  await page.click("#risk-open-drawdown");
  await page.waitForSelector("#drawdown-list button");
  assert.ok(await page.isHidden("#nav-return-period"));
  await checkSelection(page, "2026-08-28");
  assert.equal(await page.innerText("#drawdown-current"), "$180.00");
}

// Supply coverage edges and currencies that don't occur together in a single
// broker response. The main path above always uses the real handlers.
function series(account, values, currency = "USD") {
  return values.map(([day, profit, deposits = 0, withdrawals = 0]) => {
    const date = typeof day === "number" ? "2026-08-" + String(day).padStart(2, "0") : day;
    const principal = 100000 + deposits - withdrawals;
    return { account, currency, date, nav: principal + profit, profit, principal, deposits, withdrawals };
  });
}

async function fixtures(page, groups, respond) {
  const all = groups.flat();
  await page.route("**/api/ibkr/nav", route => route.fulfill({
    json: all.map(({ account, currency, date, nav }) => ({ account, currency, date, nav }))
  }));
  await page.route("**/api/ibkr/nav/adjusted?*", async route => {
    const query = new URL(route.request().url()).searchParams;
    const account = query.get("account"), currency = query.get("currency");
    const selected = all.filter(row => row.account === account && row.currency === currency);
    const rows = selected.map(row => ({ ...row, baseline: selected[0].date }));
    const result = await respond?.(account, currency, rows);
    await route.fulfill(result ?? { json: rows });
  });
  await page.goto(base + "/#overview");
}

async function datesAligned(page) {
  const labels = await page.evaluate(() => {
    const charts = [...document.querySelectorAll(".performance-panel svg")];
    return charts.map(chart => {
      const dates = [...chart.querySelectorAll(".chart-date-month")];
      const rects = dates.map(node => node.getBBox());
      return {
        labels: dates.map(node => [node.textContent, node.getAttribute("x")]),
        ticks: [...chart.querySelectorAll(".chart-date-tick")].map(node => node.getAttribute("x1")),
        overlap: rects.some((a, i) => rects.slice(i+1).some(b =>
          a.x < b.x + b.width && a.x + a.width > b.x && a.y < b.y + b.height && a.y + a.height > b.y)),
        clipped: rects.some(r => r.x < 0 || r.x + r.width > chart.clientWidth),
      };
    });
  });
  assert.equal(labels.length, 2);
  assert.deepEqual(labels[0], labels[1]);
  assert.equal(labels[0].overlap, false);
  assert.equal(labels[0].clipped, false);
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
  return labels[0];
}

async function dailyAndBuckets(page) {
  const months = ["2025-12-31"];
  for (let i = 1; i <= 10; i++) {
    for (const day of ["05", "20"]) months.push("2026-" + String(i).padStart(2, "0") + "-" + day);
  }
  await fixtures(page, [
    series("flat", [[3, 0], [4, 0], [6, 0]]),
    series("single", [["2026-06-01", 0], [17, 5]]),
    series("weekly", [[7, 0], [10, 100], [11, 300], [12, -200], [13, 50, 50000], [14, 120, 50000]]),
    series("prior", [[3, 0], [12, 900], [14, 700], [17, 800], [18, 400], [21, 750], [28, 820]]),
    series("months", months.map((date, i) => [date, i * 10])),
  ]);
  await page.waitForSelector(line, { state: "attached" });
  assert.equal((await geometry(page)).span, 0);
  assert.equal(await page.locator(line).evaluate(p => p.getBBox().y), Number(await page.getAttribute("#nav-chart .performance-zero", "y1")));
  assert.equal(await page.textContent("#nav-period-profit"), "$0.00");
  assert.equal(await page.getAttribute("#nav-point", "max"), "2");
  assert.equal(await page.locator("#nav-extremes span").count(), 1);
  assert.match(await page.innerText("#nav-extremes"), /持平/);
  await page.press("#nav-point", "ArrowLeft");
  await checkSelection(page, "2026-08-04");
  await shot(page, "flat");
  await page.click(period("1m"));
  await selectAccount(page, "single");
  assert.ok(await page.isHidden("#nav-point"));
  assert.equal(await page.textContent("#nav-period-profit"), "+$5.00");
  assert.doesNotMatch(await page.getAttribute(line, "d"), /[LHV]/);
  assert.equal(await page.locator("#nav-chart .nav-static").count(), 1);
  await shot(page, "single");

  await selectAccount(page, "weekly");
  await page.click(period("1y"));
  assert.equal(await page.getAttribute("#nav-point", "max"), "4");
  await page.press("#nav-point", "ArrowLeft");
  await checkSelection(page, "2026-08-13");
  assert.match(await page.innerText("#nav-funding-summary"), /累计入金 \$50,000.00.*净入金 \$50,000.00/);
  await page.click(view("capital"));
  await page.click("#nav-drill");
  assert.match(await page.innerText("#nav-period-summary"), /08-10 至 2026-08-14 · 逐日/);
  assert.match(await page.innerText("#nav-basis"), /2026-08-07/);
  assert.equal(await page.getAttribute("#nav-point", "max"), "4");
  await checkSelection(page, "2026-08-13");
  await page.click(view("profit"));
  await page.press("#nav-point", "ArrowLeft");
  await checkSelection(page, "2026-08-12");
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.waitForFunction(() => document.querySelector("#nav-chart svg").viewBox.baseVal.width > 900);
  await checkSelection(page, "2026-08-12");
  await page.click("#nav-return-period");
  await checkSelection(page, "2026-08-13");
  assert.equal(await page.getAttribute(view("capital"), "aria-pressed"), "true");
  assert.equal(await page.getAttribute(period("1y"), "aria-pressed"), "true");

  await page.click(view("profit"));
  await selectAccount(page, "prior");
  await page.press("#nav-point", "ArrowLeft");
  await page.click("#nav-drill");
  await page.press("#nav-point", "ArrowLeft");
  await checkSelection(page, "2026-08-18");
  assert.match(await page.innerText("#drawdown-selection"), /2026-08-12.*500.00/);
  assert.match(await page.innerText("#nav-period-summary"), /当前回撤截至 2026-08-28/);
  assert.deepEqual(await page.locator(".nav-summary strong").allTextContents(), ["+$50.00", "+$750.00", "$80.00", "$500.00"]);
  assert.equal(await page.innerText("#nav-selected-profit"), "-$300.00");
  await selectAccount(page, "months");
  await page.click(period("all"));
  await page.setViewportSize({ width: 390, height: 900 });
  await page.waitForFunction(() => document.querySelector("#nav-chart svg").viewBox.baseVal.width < 390);
  const first = await datesAligned(page);
  assert.equal(first.ticks.length, 11);
  for (const label of ["2025年12月", "2026年1月", "4月", "7月", "10月"]) {
    assert.ok(first.labels.some(([name]) => name === label), JSON.stringify(first.labels));
  }
  await shot(page, "months");
  await page.press("#nav-point", "Home");
  for (const [i, tick] of first.ticks.entries()) {
    if (i > 1) await page.press("#nav-point", "ArrowRight");
    if (i) await page.press("#nav-point", "ArrowRight");
    assert.equal(await page.getAttribute("#nav-chart .nav-selection-guide", "x1"), tick);
  }
  await page.click(period("3m"));
  assert.match((await datesAligned(page)).labels[0][0], /2026年7月/);
  await page.click(period("all"));
  assert.deepEqual(await datesAligned(page), first);
}

async function coverage(page) {
  const reports = ["trades", "nav", "cash", "positions"].map(kind => ({
    kind, configured: true, verified: true, included: true, status: "done", accounts: [{ account: "A" }],
    through: "2026-08-28", target: "2026-08-28", authorized: [{ account: "A" }],
  }));
  reports[3].gaps = ["2026-08-05", "2026-08-06"].map(date => ({ date, accounts: reports[3].accounts }));
  await page.route("**/api/ibkr/flex-config", route => route.fulfill({
    json: { state: "connected", reports: Object.fromEntries(reports.map(row => [row.kind, row])) }
  }));
  await page.route("**/api/ibkr/schedule", route => route.fulfill({
    json: { enabled: true, total: 4, complete: 4, gapCount: 2, reports }
  }));
  const failed = { status: 503, json: { error: "fixture unavailable" } };
  await fixtures(page, [
    series("A", [[3, 0], [17, 400], [26, 350], [28, 700]]),
    series("rebase", [[14, 0], [17, 0], [21, 400]]),
    series("pending", [[3, 0], [4, 13]]),
    series("failed", [[3, 0], [4, 15]]),
    series("zero", [[3, -100000], [4, -100000]]),
  ], (account, currency, rows) => {
    if (account === "A") return { json: rows.slice(0, -1) };
    if (account === "rebase") return { json: rows.slice(1).map(row => ({ ...row, baseline: rows[1].date })) };
    if (account === "failed") return failed;
    return { json: [] };
  });
  await page.waitForSelector(line);
  assert.match(await page.innerText("#nav-period-summary"), /净值截至 2026-08-28.*盈亏与当前回撤截至 2026-08-26/s);
  assert.match(await page.innerText("#nav-status"), /待核对.*08-26 之后仅有净值/);
  assert.match(await page.innerText("#drawdown-status"), /仅按.*08-26.*已核对/);
  assert.match(await page.innerText("#drawdown-maximum-label"), /仅已核对日/);
  assert.deepEqual(await page.locator(".nav-summary strong").allTextContents(), ["待核对", "待核对", "$50.00", "$50.00"]);
  assert.deepEqual(await page.locator("#nav-metrics strong").allTextContents(), ["—", "—", "$100,700.00", "—", "—"]);
  await checkSelection(page, "2026-08-28");
  for (const selector of [line, "#drawdown-chart .nav-series"]) {
    assert.ok(await page.locator(selector).evaluate(path => path.getBBox().x + path.getBBox().width <
      Number(path.ownerSVGElement.querySelector(".nav-selection-guide").getAttribute("x1"))));
  }
  await shot(page, "coverage");
  const hasSchedule = await page.locator("#flex-schedule-summary").count() > 0;
  if (hasSchedule) {
    await page.waitForSelector("#flex-schedule-brief");
    assert.match(await page.innerText("#flex-schedule-brief"), /最新数据已到齐.*4\/4.*历史待补 2 项/);
  }
  await page.click("#nav-open-import");
  const params = new URLSearchParams(new URL(page.url()).hash.split("?")[1]);
  assert.deepEqual(Object.fromEntries(params), { kind: "cash", account: "A", currency: "USD" });
  await page.waitForSelector('#import-source-grid [data-source="cash"].selected');
  assert.equal(await page.inputValue("#import-account"), key("A"));
  if (hasSchedule) {
    await page.click("#flex-schedule-progress summary");
    await page.waitForSelector("#flex-schedule-progress button");
    assert.equal(await page.locator("#flex-schedule-progress button").count(), 2);
  }
  await page.click("#ibkr-import-back");
  await page.waitForSelector(line);
  await selectAccount(page, "rebase");
  await page.click(period("1y"));
  await page.click("#nav-drill");
  assert.match(await page.innerText("#nav-status"), /区间盈亏待核对.*08-14/);
  assert.equal(await page.getAttribute(view("capital"), "aria-pressed"), "true");
  assert.equal(await page.innerText("#nav-end-profit"), "+$400.00");
  assert.equal(await page.innerText("#nav-period-profit"), "待核对");
  for (const [account, reason] of [["pending", /资金流水待核对/], ["failed", /读取失败/]]) {
    await selectAccount(page, account);
    assert.match(await page.innerText("#nav-status"), reason);
    assert.equal(await page.locator("#nav-chart .nav-series").count(), 1);
    assert.ok(await page.isVisible('#nav-chart .nav-series[data-series="nav"]'));
    assert.equal(await page.innerText("#nav-profit"), "—");
    assert.ok(await page.isHidden("#drawdown-chart"));
    assert.ok(await page.isHidden("#nav-return-period"));
    assert.ok(await page.isDisabled(view("profit")));
  }
  await selectAccount(page, "zero");
  assert.match(await page.innerText("#nav-status"), /只有零值快照/);
  assert.ok(await page.isVisible("#nav-account"));
  assert.equal(await page.locator(".performance-panel svg").count(), 0);
  assert.equal(await page.textContent("#nav-amount"), "—");
  await page.route("**/api/ibkr/nav", route => route.fulfill({ json: [] }));
  await page.reload();
  await page.locator("#nav-status").filter({ hasText: "暂无 IBKR 日终净值" }).waitFor();
  assert.ok(await page.isVisible("#nav-open-import"));
  await page.route("**/api/ibkr/nav", route => route.fulfill(failed));
  await page.reload();
  await page.locator("#nav-status").filter({ hasText: "暂时无法读取" }).waitFor();
  assert.ok(await page.isHidden("#nav-review"));
}

async function staleResponses(page) {
  const delayed = () => new Promise(resolve => { release = resolve; });
  let release;
  await fixtures(page, [
    series("A", [[3, 0], [7, 750]]),
    series("B", [[3, 0], [4, 12], [5, 8]]),
    series("A", [[3, 0], [6, -37]], "EUR"),
  ], (account, currency) => account === "A" && currency === "USD" ? delayed() : undefined);
  for (const [account, currency, expected, date] of [["B", "USD", "+$8.00", "2026-08-05"], ["A", "EUR", "-€37.00", "2026-08-06"]]) {
    if (currency === "EUR") await page.selectOption("#nav-account", key("A"));
    await page.locator("#nav-status").filter({ hasText: "正在读取已核对" }).waitFor();
    assert.equal(await page.innerText("#nav-end-profit"), "—");
    assert.ok(await page.isHidden("#drawdown-chart"));
    await selectAccount(page, account, currency);
    const old = page.waitForResponse(response => response.url().endsWith("/nav/adjusted?account=A&currency=USD"));
    release(currency === "EUR" ? { status: 503, json: {} } : undefined);
    await (await old).finished();
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    assert.equal(await page.inputValue("#nav-account"), key(account, currency));
    assert.equal(await page.innerText("#nav-end-profit"), expected);
    assert.equal(await page.innerText("#nav-selected-profit"), expected);
    assert.equal(await page.innerText("#drawdown-current"), currency === "EUR" ? "€37.00" : "$4.00");
    assert.ok(await page.isHidden("#nav-open-import"));
    assert.ok(await page.isHidden("#nav-status"));
    await checkSelection(page, date);
  }
}

(async () => {
  const browser = await chromium.launch({ channel: "chrome" });
  try {
    for (const width of [1440, 390]) {
      const page = await open(browser, width);
      await overview(page, width);
      await reconcile(page);
      await page.close();
    }
    for (const check of [dailyAndBuckets, coverage, staleResponses]) {
      const page = await open(browser, 390);
      await check(page);
      await page.close();
    }
    assert.deepEqual(pageErrors, []);
  } finally {
    await browser.close();
  }
})().catch(error => { console.error(error, pageErrors); process.exitCode = 1; });
