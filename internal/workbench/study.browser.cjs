const { chromium } = require("playwright");
const assert = require("node:assert/strict");

(async function studyBrowser() {
  const base = process.argv[2],
    browser = await chromium.launch({ channel: "chrome" });
  try {
    const page = await browser.newPage({ viewport: { width: 1200, height: 880 }, hasTouch: true });
    page.setDefaultTimeout(6500);
    const errors = [],
      budgetWrites = [];
    page.on("pageerror", (e) => errors.push(e.stack));
    page.on("request", (r) => {
      if (r.url().includes("/api/risk/") && r.method() !== "GET") budgetWrites.push(r.url());
    });
    // Simulate a single day supplied by the public fallback without
    // connecting the guest fixture to any external feed.
    await page.route("**/api/leaps/research", async (route) => {
      const response = await route.fetch();
      const report = await response.json();
      report.series.find(p => p.date === "2026-12-17").source = "Cboe";
      await route.fulfill({response, json: report});
    });
    await page.goto(base + "/guest#leaps");
    await page.waitForSelector("#leaps-brief strong");
    for (const h of [20, 63, 252]) {
      await page.click(`[data-window="${h}"]`);
      assert.equal(await page.inputValue("#leaps-horizon"), String(h));
      assert.equal(await page.getAttribute("#leaps-path-plot", "aria-valuemax"), String(h));
      const count = await page.locator("#leaps-signal-day option").count();
      assert.equal(await page.locator("#leaps-brief strong").first().innerText(), String(count));
      const days = await page.locator("#leaps-signal-day option").allTextContents();
      const next = days.at(-1);
      await page.selectOption("#leaps-signal-day", next);
      assert.equal(await page.getAttribute("#leaps-path-plot [data-highlight]", "data-highlight"), next);
      await page.press("#leaps-path-plot", "Home");
      assert.match(await page.innerText("#leaps-readout"), /入场日.*0\.00%/);
      await page.press("#leaps-path-plot", "ArrowRight");
      assert.match(await page.innerText("#leaps-readout"), /第 1 个交易日/);
      await page.press("#leaps-path-plot", "End");
      assert.equal(await page.getAttribute("#leaps-path-plot", "aria-valuenow"), String(h));
    }
    await page.selectOption("#leaps-history-group", "all");
    await page.click("#leaps-list-toggle");
    assert.equal(await page.locator("#leaps-case-list [data-sample]").count(), 36);
    await page.click('[data-offset="36"]');
    assert.match(await page.innerText("#leaps-list-toggle"), /37–72/);
    await page.locator("#leaps-case-list [data-sample]").nth(2).click();
    assert.equal(
      await page.inputValue("#leaps-signal-day"),
      await page.getAttribute("#leaps-case-list [aria-pressed=true]", "data-sample"),
    );
    await page.click("[data-plot=recent]");
    assert.equal(await page.isVisible("#leaps-met-legend"), false);
    await page.selectOption("#leaps-history-group", "drawdown");
    await page.fill("#leaps-chart-end", "2026-12-18");
    await page.dispatchEvent("#leaps-chart-end", "change");
    for (const width of [1100, 350]) {
      await page.setViewportSize({ width, height: 830 });
      for (const range of ["63", "252"]) {
        await page.selectOption("#leaps-chart-range", range);
        const graph = "#leaps-price-plot svg";
        await page.press(graph, "Home");
        assert.equal(await page.getAttribute(graph, "aria-valuenow"), "1");
        await page.press(graph, "End");
        assert.equal(await page.getAttribute(graph, "aria-valuenow"), range);
        assert.match(await page.innerText("#leaps-price-detail"), /2026-12-18.*收盘.*内置 SPY 日线/);
        await page.press(graph, "ArrowLeft");
        assert.match(await page.innerText("#leaps-price-detail"), /2026-12-17.*SPY Cboe/);
        await page.press(graph, "End");
        const labels = await page.locator(graph + " .chart-date-month").evaluateAll((nodes) =>
          nodes.map((n) => {
            const { x, y, right, bottom } = n.getBoundingClientRect();
            return { text: n.textContent, x, y, right, bottom };
          }),
        );
        const text = labels.map((l) => l.text);
        assert.ok(
          text.some((l) => l.endsWith("10月")),
          text,
        );
        if (range === "252")
          for (const label of ["2025年12月", "2026年1月", "4月", "7月"])
            assert.ok(text.includes(label), text.join(","));
        for (let i = 0; i < labels.length; i++) {
          const a = labels[i];
          for (const b of labels.slice(i + 1))
            assert.ok(
              a.right <= b.x || b.right <= a.x || a.bottom <= b.y || b.bottom <= a.y,
              JSON.stringify([a, b]),
            );
        }
      }
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
    }
    await page.route("**/api/risk/stress?*", async (route) => {
      const response = await route.fetch();
      const data = await response.json();
      data.quoteStatus = {date: data.date, persistence: "failed"};
      await route.fulfill({response, json: data});
    }, {times: 1});
    await page.click("#leaps-go-risk");
    await page.waitForSelector("#risk-half");
    assert.equal(await page.locator("#risk-ruler [data-term]").count(), 3);
    await page.waitForSelector("#risk-grid [data-cell]");
    assert.match(await page.innerText("#risk-stress-status"), /本次行情未保存/);
    await page.click("#risk-stress-panel > summary");
    assert.equal(await page.isVisible("#risk-grid"), false);
    const actual = await page.locator("#risk-ruler .leftnum").allTextContents();
    await page.click('#risk-ruler [data-term="1"]');
    assert.match(await page.innerText("#risk-reading"), /30 天/);
    await page.click("#risk-half");
    assert.deepEqual(await page.locator("#risk-ruler .leftnum").allTextContents(), actual);
    assert.equal(await page.locator(".halfmark").count(), 3);
    assert.match(await page.innerText("#risk-reading"), /余量变化/);
    assert.match(await page.innerText("#risk-half-note"), /向下取整/);
    await page.click("#risk-stress-panel > summary");
    await page.waitForSelector("#risk-grid [data-cell]");
    const input = page.locator("#risk-plan input").first();
    const leg = await page.locator("#risk-plan .size-leg").first().innerText();
    assert.equal(await input.inputValue(), String(Math.floor(Number(leg.match(/实际 (\d+) 张/)[1]) / 2)));
    // Check both the pending request and the new grid, including its own scroll position.
    const position = () => page.locator("#risk-grid").evaluate((grid) =>
      [window.scrollY, grid.scrollLeft, grid.scrollTop]);
    for (const [width, filter, value] of [[350, "span", "10"], [1100, "days", "365"], [350, "path", "instant"]]) {
      await page.setViewportSize({ width, height: 830 });
      await page.locator("#risk-" + filter).evaluate((select) => {
        select.scrollIntoView({block: "center"});
        select.focus();
        document.querySelector("#risk-grid").scrollTo(60, 80);
      });
      const before = await position();
      assert.ok(before[0] > 0 && before[2] > 0);
      if (width === 350) assert.ok(before[1] > 0);
      let resume;
      const pending = new Promise((resolve) => { resume = resolve; });
      await page.route("**/api/risk/stress?*", async (route) => {
        await pending;
        await route.continue();
      }, { times: 1 });
      await page.selectOption("#risk-" + filter, value);
      await page.waitForSelector("#risk-simulation[aria-busy=true]", { state: "attached" });
      assert.equal(await page.isVisible("#risk-grid"), false);
      assert.deepEqual(await position(), before);
      assert.equal(await page.evaluate(() => document.activeElement.id), "risk-" + filter);
      resume();
      await page.waitForSelector("#risk-grid [data-cell]");
      assert.deepEqual(await position(), before);
    }
    const beforeDisplay = await position();
    await page.selectOption("#risk-display", "nav");
    assert.deepEqual(await position(), beforeDisplay);
    assert.equal(await page.getAttribute("#risk-half", "aria-checked"), "true");
    await page.click("#risk-half");
    assert.equal(await page.isVisible("#risk-plan"), false);
    assert.equal(await page.locator(".halfmark").count(), 0);
    await page.click("#risk-size");
    await page.click('#risk-editor [data-act="zero"]');
    await page.waitForFunction(() =>
      [...document.querySelectorAll("#risk-ruler button .newnum")].every(
        (e) => e.textContent === document.querySelector(".actualrow .leftnum").textContent,
      ),
    );
    assert.equal(await page.isVisible("#risk-half"), false);
    await page.click("#risk-size");
    assert.equal(await page.isVisible("#risk-half"), true);
    // The same account can have partial or older data, or no configured floor.
    let state;
    await page.route("**/api/risk/budget?*", async (route) => {
      const res = await route.fetch(),
        j = await res.json();
      if (state === "unsaved") j.stress.quoteStatus = {persistence: "failed"};
      if (state === "partial") j.stress.contracts.push({ quantity: 1, id: "missing", reason: "缺少日终报价" });
      if (state === "under") {
        j.floor = Math.round(j.nav * 100) + 500;
        j.stress.unknown.push("other");
      }
      if (state === "unset") j.floor = null;
      if (state === "older") {
        j.fallback = { ...j.stress, date: "2025-09-16", nav: j.nav - 200 };
        j.stress = undefined;
      }
      await route.fulfill({ response: res, json: j });
    });
    for (state of ["partial", "under", "older", "unset", "unsaved"]) {
      await page.click("#risk-refresh");
      await page.waitForSelector("#risk-budget-content");
      assert.equal(await page.isVisible("#risk-half"), state === "unsaved");
      const lead = await page.innerText("#risk-lead");
      if (state === "partial") {
        assert.match(lead, /数据不足/);
        assert.match(await page.innerText("#risk-budget-issues"), /日终报价/);
        assert.equal(await page.locator("button.bLine .barpos").count(), 0);
        assert.doesNotMatch(await page.innerText("#risk-reading"), /情景净值/);
      } else if (state === "under") assert.match(lead, /实际净值已低于底线 \$5/);
      else if (state === "older") {
        assert.match(lead, /历史情景/);
        assert.match(await page.innerText("#risk-budget-asof"), /2025-09-16/);
        assert.notEqual(
          await page.innerText("#risk-budget-nav"),
          await page.textContent(".actualrow .totalnum"),
        );
      } else if (state === "unsaved") {
        assert.match(await page.innerText("#risk-budget-issues"), /本次行情未保存/);
        assert.doesNotMatch(lead, /数据不足/);
        assert.equal(await page.locator("#risk-ruler [data-term]").count(), 3);
      } else {
        assert.match(lead, /设置最低净值/);
        assert.equal(await page.isVisible("#risk-ruler"), false);
      }
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
    }
    assert.deepEqual(budgetWrites, []);
    assert.deepEqual(errors, []);
  } finally {
    await browser.close();
  }
})().catch((e) => {
  console.error(e);
  process.exitCode = 1;
});
