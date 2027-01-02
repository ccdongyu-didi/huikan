const openView = require("./navigation.cjs");
const { chromium } = require("playwright");
const assert = require("node:assert/strict");

(async () => {
  const browser = await chromium.launch({ channel: "chrome" });
  try {
    for (const timezoneId of ["America/Los_Angeles", "Asia/Shanghai", "America/New_York"]) {
      const page = await browser.newPage({ timezoneId });
      const errors = [];
      page.on("pageerror", e => errors.push(e.message));
      page.setDefaultTimeout(6000);
      await page.clock.setFixedTime(new Date("2026-07-01T03:59:59Z"));
      await page.goto(process.argv[2] + "/");
      await openView(page, "trades");
      await page.click("#new-trade");
      const date = page.locator("#trade-date");
      assert.equal(await date.inputValue(), "2026-06-30");
      await page.clock.setFixedTime(new Date("2026-07-01T04:00:00Z"));
      await date.focus();
      assert.equal(await date.getAttribute("max"), "2026-07-01");
      assert.equal(await date.inputValue(), "2026-06-30");
      await page.click("#close-modal");
      await page.clock.setFixedTime(new Date("2026-12-16T05:30:00Z"));
      await page.click("#new-trade");
      assert.equal(await date.inputValue(), "2026-12-16");
      await page.fill("#asset","SPY");
      await page.selectOption("#option-type","call");
      await page.fill("#strike","500");
      await page.fill("#expiration","2027-01-15");
      await page.fill("#entry","2");
      await page.fill("#exit","3");
      await page.fill("#quantity","1");
      const save = page.locator('#trade-form button[type="submit"]');
      await page.clock.setFixedTime(new Date("2026-12-31T17:00:00Z"));
      await date.fill("2027-01-01");
      await save.click();
      assert.match(await page.innerText("#form-error"), /美东今天 2026-12-31/);
      assert.equal(await date.inputValue(),"2027-01-01");
      await date.fill("2026-12-16");
      const insert = page.waitForResponse(r => r.request().method() === "POST" && r.url().endsWith("/api/trades"));
      await save.click();
      const created = await insert;
      assert.equal(created.status(),201);
      await page.locator('[data-edit="' + (await created.json()).id + '"]').click();
      assert.equal(await date.inputValue(), "2026-12-16");
      await date.fill("2026-12-31");
      const reply = page.waitForResponse(r => r.request().method() === "PUT");
      await save.click();
      assert.equal((await reply).status(),200);
      assert.deepEqual(errors,[]);
      await page.close();
    }
  } finally { await browser.close(); }
})().catch(e => { console.error(e); process.exitCode = 1; });
