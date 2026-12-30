const { chromium } = require("playwright");
const assert = require("node:assert/strict");

(async () => {
  const base = process.argv[2];
  assert.match(base, /^http:\/\/127\.0\.0\.1:\d+$/);
  const browser = await chromium.launch({ channel: "chrome" });
  try {
    const page = await browser.newPage({ viewport: { width: 1360, height: 820 } });
    const errors = [], calls = [];
    page.setDefaultTimeout(6500);
    page.on("pageerror", e => errors.push(e.message));
    page.on("request", r => {
      const url = new URL(r.url());
      if (url.origin !== base) errors.push(url.origin);
      if (url.pathname.startsWith("/api/")) calls.push(url.pathname);
    });

    const submit = page.locator('form button[type="submit"]');
    const username = page.getByLabel("用户名", { exact: true });
    const password = page.locator("#password");
    const notice = page.getByRole("alert");
    const brand = (part = "") => page.locator(".brand" + part).evaluate(node => {
      const box = node.getBoundingClientRect();
      return [box.x, box.y, box.width, box.height, getComputedStyle(node).font,
        getComputedStyle(node.querySelector("svg") || node).color];
    });
    const noOverflow = () => page.evaluate(() => document.documentElement.scrollWidth <= innerWidth);
    await page.goto(base + "/");
    await page.waitForURL(base + "/login");
    const logo = await brand();
    assert.equal(await page.title(), "登录工作台 · 回看");
    assert.equal(await page.getByRole("link", { name: "游客体验" }).getAttribute("href"), "/guest");
    const reveal = page.locator("#reveal");
    assert.equal(await reveal.getAttribute("aria-expanded"), "false");
    await reveal.press("Enter");
    assert.equal(await reveal.getAttribute("aria-expanded"), "true");
    assert.match(await page.innerText("#sample-outcome"), /平仓后/);
    await reveal.press("Space");
    assert.equal(await page.innerText("#sample-outcome"), "");

    await username.fill("dongyu");
    await password.fill("wrong-password");
    const show = page.getByRole("button", { name: "显示密码", exact: true });
    await show.click();
    assert.equal(await password.getAttribute("type"), "text");
    await show.click();
    assert.equal(await password.getAttribute("type"), "password");
    assert.deepEqual(calls, [], "public pages and example must be self-contained");
    await password.press("Enter");
    await notice.waitFor();
    assert.match(await notice.innerText(), /用户名或密码错误/);
    await password.fill("test-secret");
    assert.equal(await notice.innerText(), "");
    await submit.click();
    await page.getByRole("heading", { name: "设置新密码" }).waitFor();
    assert.equal(await page.isVisible("#visit"), false);
    assert.equal(await page.isVisible("#example"), false);
    assert.equal(await password.getAttribute("autocomplete"), "new-password");
    await password.fill("new-admin-secret");
    await page.fill("#confirm", "not-the-same");
    await submit.click();
    assert.match(await notice.innerText(), /两次密码不一致/);
    assert(!calls.includes("/api/auth/change-password"));
    await page.fill("#confirm", "new-admin-secret");
    await submit.click();
    await page.waitForURL(base + "/login");
    assert.deepEqual(await brand(), logo);

    await page.setViewportSize({ width: 320, height: 568 });
    assert(await noOverflow());
    const mark = await brand(" svg");
    assert((await submit.boundingBox()).y < (await page.locator("#example").boundingBox()).y);
    await page.click('a[href="/register"]');
    assert(await noOverflow());
    assert.equal(await page.locator('input[type="password"]').count(), 2);
    await page.click('a[href="/login"]');
    // At 320px the signed-in navigation intentionally keeps only the mark.
    // Compare the full wordmark at a width where it appears on both pages.
    await page.setViewportSize({ width: 390, height: 844 });
    const smallLogo = await brand();
    await page.click('a[href="/register"]');
    await username.fill("login-user");
    await password.fill("member-secret");
    await page.fill("#confirm", "member-secret");
    await page.fill("#invite", "invite-one");
    await submit.click();
    await page.waitForSelector("html[data-demo=true] #log-view #words");
    assert.deepEqual(await brand(), smallLogo);
    await page.setViewportSize({ width: 320, height: 568 });
    assert.deepEqual(await brand(" svg"), mark);
    await page.click("#workspace-menu summary");
    await page.click("[data-logout]");
    await page.waitForURL(base + "/login");
    await page.setViewportSize({ width: 1360, height: 820 });
    await username.fill("login-user");
    await password.fill("member-secret");
    await submit.click();
    await page.waitForSelector("html[data-demo=true] #log-view #words");
    assert.deepEqual(await brand(), logo);
    assert.deepEqual(errors, []);
  } finally {
    await browser.close();
  }
})().catch(e => { console.error(e); process.exitCode = 1; });
