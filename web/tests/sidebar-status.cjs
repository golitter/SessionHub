const assert = require("node:assert/strict");
const { test } = require("node:test");

module.exports = function sidebarStatus({ open, connect, topic, button }) {
  for (const [agent, width] of [["codex", 320], ["dsh", 1280]]) {
    test("sidebar status for " + agent + " follows list updates without reading background histories", async t => {
      const page = await open(t, width);
      await connect(page, agent);
      if (width === 320) await button(page, "打开会话列表").click();

      const current = topic("A", agent);
      const other = { ...topic("B", agent), title: "后台会话".repeat(30) };
      let backgroundReads = 0;
      await page.route("**/sessions/B/history*", route => {
        backgroundReads++;
        return route.fallback();
      });
      await page.route("**/api/v1/sessions", route =>
        route.fulfill({ json: { sessions: [current, other] } }));
      const selected = page.locator("nav .row[aria-current]");
      const background = page.locator("nav .row").filter({ hasText: "后台会话" });
      const refresh = button(page, "刷新会话列表");
      current.runStatus = "running";
      other.runStatus = "approval";
      await refresh.click();
      await selected.locator('[data-run-status="running"]').waitFor();
      const badge = background.locator('[data-run-status="approval"]');
      assert.equal(await badge.innerText(), "等待审批");
      assert.equal(await background.getAttribute("aria-description"), "等待审批");
      assert.ok(await background.evaluate(el => el.scrollWidth <= el.clientWidth));

      current.runStatus = "idle";
      other.runStatus = "failed";
      await refresh.click();
      await background.locator('[data-run-status="failed"]').waitFor();
      assert.equal(await selected.locator("[data-run-status]").count(), 0);

      delete other.runStatus;
      await refresh.click();
      await background.locator("[data-run-status]").waitFor({ state: "detached" });
      assert.ok(await background.isVisible());
      assert.equal(await background.getAttribute("aria-description"), null);
      assert.equal(backgroundReads, 0);
    });
  }
};
