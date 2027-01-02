const openView = require("./navigation.cjs");
const { chromium } = require("playwright");
const assert = require("node:assert/strict");

(async function journalBrowser() {
  const base = process.argv[2],
    browser = await chromium.launch({ channel: "chrome" });
  try {
    const page = await browser.newPage({ viewport: { width: 1120, height: 820 } });
    const errors = [],
      patches = [];
    page.setDefaultTimeout(6000);
    page.on("pageerror", (e) => errors.push(e.stack));
    const goto = async (width) => {
      await page.setViewportSize({ width, height: 790 });
      await page.goto(base + "/");
      await page.waitForSelector("#scenery svg");
      const groups = process.env.HUIKAN_REVIEW_GROUPS !== "0";
      assert.equal(await page.locator('[data-log="groups"]').count(), Number(groups));
      assert.equal(await page.locator("#group-closed").count(), Number(groups));
      if (!groups) {
        const snapshot = await page.request.get(base + "/api/trades", { headers: {"X-Workspace":"1-false","X-Review-Groups":"1"} });
        assert.equal(snapshot.status(),404);
        assert.equal(await page.locator('script[src*="review-groups"],script[src*="trade-units"],link[href*="review-groups"],#show-groups,#spy-unit').count(),0);
        for (const url of ["/assets/review-groups.js", "/assets/trade-units.js", "/assets/review-groups.css", "/api/review-groups?date=2026-01-15"]) {
          const res = await page.request.get(base + url, { headers: {"X-Workspace":"1-false"} });
          assert.equal(res.status(),404,url);
        }
      }
      assert.equal(await page.innerText(".identity h1"), "SPY");
      assert.match(await page.innerText("#journal-turn"), /1 \/ 4 笔/);
      const tabs = page.locator(".workspace-nav button:visible");
      assert.deepEqual(await tabs.allInnerTexts(), [
        "日志", "日历", "买卖点", "总览", width < 350 ? "交易" : "交易与持仓",
        width <= 720 ? "信号" : "交易信号", "风险",
      ]);
      assert.equal(await page.getAttribute(".workspace-nav [aria-current=page]", "data-view"), "journal");
      const layout = await tabs.evaluateAll(buttons => {
        const rects = buttons.map(b => b.getBoundingClientRect());
        const tools = document.querySelector(".nav-tools").getBoundingClientRect();
        const header = document.querySelector(".app-header").getBoundingClientRect();
        return {
          singleRow: rects.every((r, i) => r.top === rects[0].top && (!i || rects[i - 1].right <= r.left)),
          belowTools: rects[0].top >= tools.bottom,
          besideTools: rects.at(-1).right <= tools.left,
          touchSize: rects.every(r => r.width >= 44 && r.height >= 44),
          scrollOffset: parseFloat(getComputedStyle(document.documentElement).scrollPaddingTop) === header.height,
        };
      });
      assert.ok(layout.singleRow && layout.scrollOffset);
      if (width <= 610) assert.ok(layout.belowTools && layout.touchSize);
      else assert.ok(layout.besideTools);
    };
    const visible = (selector) => page.waitForSelector(selector);
    let restored = false, noData = true,
      release;
    const hold = new Promise((r) => (release = r));
    await page.route("**/api/market/candles?*", async (route) => {
      const query = new URL(route.request().url()).searchParams;
      if (query.get("sessions") !== "1") errors.push("missing sessions request");
      const symbol = query.get("symbol"),
        from = query.get("from"),
        to = query.get("to");
      const sessions = [],
        candles = [];
      for (let t = Date.parse(from); t <= Date.parse(to); t += 86400000) {
        const d = new Date(t),
          date = d.toISOString().slice(0, 10);
        if (!d.getUTCDay() || d.getUTCDay() === 6 || date === "2026-01-01") continue;
        sessions.push(date);
        if (restored || date !== "2026-01-07") candles.push({ date, close: 600 + candles.length * 0.25 });
      }
      const empty = symbol === "MSFT" && noData;
      const byDate = Object.fromEntries(candles.map(c => [c.date, {source: c.date === "2026-01-15" ? "Cboe" : "Nasdaq"}]));
      const gaps = restored || !sessions.includes("2026-01-07") ? [] : [
        {date:"2026-01-07", reason:"rate_limited", retryAt:new Date(Date.now()+600000).toISOString()}
      ];
      // Another source is already eligible while this one remains throttled.
      const retryAt = gaps.length ? new Date(Date.now()-1000).toISOString() : undefined;
      await route.fulfill({ json: empty ? { candles: [] } : { sessions, candles, source: "多来源", coverage:{byDate,gaps,retryAt} } });
    });
    let fail = false;
    await page.route("**/api/trades/*", async (route) => {
      const req = route.request();
      if (req.method() !== "PATCH") return route.continue();
      const patch = req.postDataJSON();
      patches.push([req.url().split("/").pop(), patch]);
      if (patch.note === "草稿一") await hold;
      if (fail && Object.hasOwn(patch, "note"))
        return route.fulfill({ status: 503, json: { error: "测试写入失败" } });
      return route.continue();
    });
    await goto(1120);
    assert.match(await page.inputValue("#words"), /来源 A/);
    assert.match(await page.innerText(".quote-meta"), /分 2 日开仓.*1 日缺行情/);
    assert.equal(await page.locator(".line.active").count(), 2);
    assert.match(await page.innerText("#outcome"), /已隐藏/);
    assert.equal(await page.locator(".line.after").count(), 0);
    await page.click("[data-log=details]");
    assert.match(await page.innerText("#log-fills"), /来源 B/);
    assert.match(await page.innerText("#log-fills"), /已隐藏/);
    await page.click("#play");
    await page.click("#play");
    assert.match(await page.innerText("#play"), /继续/);
    await page.press("#scenery", "End");
    assert.match(await page.getAttribute("#scenery", "aria-valuetext"), /2026-01-15/);
    await page.click("#result");
    assert.match(await page.innerText("#outcome"), /\+\$199\.00/);
    await visible("#log-follow [data-log=signal]");
    assert.match(await page.innerText("#stockInfo"), /Cboe/);
    restored = true;
    await page.click(".quote-meta button");
    await page.waitForFunction(() => document.querySelectorAll(".line.active").length === 1);
    assert.doesNotMatch(await page.innerText(".quote-meta"), /缺行情|重试/);
    assert.match(await page.innerText("#outcome"), /199/);
    restored = false;
    await page.press("#scenery", "End");
    assert.ok((await page.getAttribute("#scenery", "aria-valuetext")) > "2026-01-16");
    await page.click("#result");
    await page.click("#find-trade");
    assert.equal(await page.evaluate(() => document.activeElement.id), "journal-query");
    assert.equal(await page.innerText("[data-cal=scope]"), "全部月份");
    await page.fill("#journal-query", "十二月");
    assert.equal(await page.locator(".daymatch").count(), 1);
    await page.click(".daymatch");
    await visible(".quote-status button");
    noData = false;
    await page.click(".quote-status button");
    await visible("#scenery svg");
    await page.click("[data-log=next]");
    await visible("#scenery svg");
    assert.match(await page.innerText(".quote-meta"), /开仓超出范围/);
    assert.equal(await page.isVisible("#open-pin"), false);
    await goto(375);
    const years = await page.locator("#scenery .chart-date-month").allTextContents();
    assert.ok(years.includes("2025年12月") && years.includes("2026年1月"), years.join(" "));
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= 375));
    const first = page.waitForRequest((r) => r.method() === "PATCH" && r.postDataJSON().note === "草稿一");
    await page.fill("#words", "草稿一");
    await first;
    await page.fill("#words", "第一笔 <回看> 复盘");
    await page.click("[data-grade=A]");
    await visible("[data-grade=A][aria-pressed=true]");
    await page.click("[data-log=next]");
    assert.equal(await page.innerText(".identity h1"), "QQQ");
    assert.match(await page.innerText("#outcome"), /已隐藏/);
    await visible("#close-pin");
    assert.match(await page.innerText("#close-pin"), /当日开平仓/);
    assert.equal(await page.isVisible("#open-pin"), false);
    await page.fill("#words", "第二笔实测");
    await page.press("#words", "Control+Enter");
    await page.getByText("已保存", { exact: true }).first().waitFor();
    const again = page.waitForResponse(
      (r) => r.request().method() === "PATCH" && r.request().postDataJSON().note === "第一笔 <回看> 复盘",
    );
    release();
    assert.equal((await again).status(), 204);
    assert.deepEqual(
      patches.filter(([, p]) => p.note).map(([, p]) => p.note),
      ["草稿一", "第二笔实测", "第一笔 <回看> 复盘"],
    );
    assert.equal(patches.find(([, p]) => p.note === "第二笔实测")[0], "single");
    await page.click("[data-log=prev]");
    await page.click("#journal-tags .addtag");
    await page.locator("#tag-groups input").first().fill("等待确认");
    await page.click("#tag-save");
    await page.locator("#journal-tags").getByText("等待确认").waitFor();
    await goto(390);
    assert.equal(await page.inputValue("#words"), "第一笔 <回看> 复盘");
    await visible("[data-grade=A][aria-pressed=true]");
    await page.click("[data-log=pending]");
    assert.equal(await page.inputValue("#words"), "第二笔实测");
    assert.equal(await page.getAttribute("[data-log=pending]", "aria-pressed"), "true");
    fail = true;
    await page.fill("#words", "离开后待重试");
    await page.click("[data-log=next]");
    await visible("#journal-recover");
    await page.click("#journal-recover");
    await visible("#retry-note");
    assert.equal(await page.inputValue("#words"), "离开后待重试");
    fail = false;
    await page.click("#retry-note");
    await page.locator("#note-status").getByText("已保存").waitFor();
    fail = true;
    await page.fill("#words", "临时修改");
    await visible("#discard-note");
    page.once("dialog", (d) => d.accept());
    await page.click("#discard-note");
    assert.equal(await page.inputValue("#words"), "离开后待重试");
    fail = false;
    await page.click("[data-log=date]");
    assert.equal(await page.locator(".daymatch").count(), 1);
    await page.click("[data-cal=clear]");
    assert.equal(await page.locator(".daymatch").count(), 2);
    await page.click("[data-cal=profit]");
    assert.match(await page.innerText("#calendar-total"), /\+\$298\.50/);
    await page.click("[data-filter=A]");
    assert.equal(await page.locator(".daymatch").count(), 1);
    await page.fill("#journal-query", "spy 等待确认");
    await page.click(".daymatch");
    await page.click("[data-log=details]");
    assert.match(await page.innerText("#log-fills"), /来源 A/);
    assert.match(await page.innerText("#log-fills"), /来源 B/);
    await page.fill("#words", "");
    const cleared = page.waitForResponse(
      (r) => r.request().method() === "PATCH" && r.request().postDataJSON().note === "",
    );
    await page.click("[data-view=calendar]");
    assert.equal((await cleared).status(), 204);
    await goto(320);
    await page.click("#workspace-menu summary");
    await page.keyboard.press("Escape");
    assert.ok(await page.locator("#workspace-menu summary:focus").isVisible());
    await page.click("#workspace-menu summary");
    await page.click("#menu-new-trade");
    assert.ok(await page.locator(".modal").evaluate((n) => n.scrollWidth <= n.clientWidth));
    await page.keyboard.press("Escape");
    await page.waitForSelector(".modal", { state: "hidden" });
    assert.equal(await page.inputValue("#words"), "");
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= 320));
    await page.click("#find-trade");
    await page.waitForFunction(() => {
      const query = document.querySelector("#journal-query");
      return query === document.activeElement && query.getBoundingClientRect().top < innerHeight / 2;
    });
    await openView(page, "trades");
    await visible("#trade-rows [data-log-key]");
    await page.locator("#trade-rows [data-log-key]").nth(1).click();
    assert.equal(await page.inputValue("#words"), "离开后待重试");
    assert.deepEqual(errors, []);
  } finally {
    await browser.close();
  }
})().catch((e) => {
  console.error(e);
  process.exitCode = 1;
});
