const assert = require("node:assert/strict");
const { chromium } = require("playwright");
const openView = require("./navigation.cjs");

// TestMarketChartBoundaries supplies real handler responses with a fixed clock.
(async () => {
  const base = process.argv[2], fixtures = JSON.parse(process.argv[3]);
  const browser = await chromium.launch({ channel: "chrome" });
  try {
    for (const width of [1460, 390]) {
      const page = await browser.newPage({ viewport: { width, height: 880 } });
      page.setDefaultTimeout(5000);
      await page.clock.install({ time: new Date("2026-03-23T22:00:00Z") });
      let recovered = false;
      await page.route("**/api/market/candles?*", route => {
        const q = new URL(route.request().url()).searchParams;
        if (q.get("from") === "2026-03-18") {
          if (q.get("to") === "2026-03-19") return route.fulfill({ json: fixtures.partial });
          if (!recovered) return route.fulfill({ status: 502, json: fixtures.limited });
          return route.fulfill({ json: fixtures.recovered });
        }
        return route.fulfill({ json: q.get("from") === "2026-03-19" ? fixtures.missingPrior : fixtures.weekend });
      });
      assert.equal((await (await page.request.get(base + "/api/health")).json()).status, "ok");
      await page.goto(base);
      await openView(page, "spy");
      await page.selectOption("#spy-range", "custom");
      const choose = async (from, to = from) => {
        await page.fill("#spy-from", from);
        await page.fill("#spy-to", to);
        await page.click("#spy-custom-dates button");
      };
      const readout = page.locator("#spy-price-readout");
      const retry = page.locator("#spy-retry");
      await choose("2026-03-19");
      await readout.filter({ hasText: "2026-03-19" }).waitFor();
      assert.match(await readout.innerText(), /无上一交易日收盘价/);
      await choose("2026-03-23");
      await readout.filter({ hasText: "2026-03-23" }).waitFor();
      assert.match(await readout.innerText(), /\+3\.00%/);
      await choose("2026-03-18");
      await retry.waitFor();
      assert.equal(await retry.isDisabled(), true);
      await page.clock.fastForward(60000);
      assert.equal(await retry.isEnabled(), true);
      recovered = true;
      await retry.click();
      await readout.filter({ hasText: "2026-03-18" }).waitFor();
      assert.match(await readout.innerText(), /102\.00/);
      assert.equal(await retry.isVisible(), false);
      await choose("2026-03-18", "2026-03-19");
      await retry.waitFor();
      assert.equal(await retry.isEnabled(), true);
      await page.close();
    }
  } finally {
    await browser.close();
  }
})().catch(err => { console.error(err); process.exitCode = 1; });
