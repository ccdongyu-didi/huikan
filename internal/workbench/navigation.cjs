// Exercise the same primary tabs and secondary menu at both viewport sizes.
module.exports = async function openView(page, view) {
  const button = page.locator('[data-view="' + view + '"]');
  if (!(await button.isVisible())) await page.click("#workspace-menu summary");
  await button.click();
};
