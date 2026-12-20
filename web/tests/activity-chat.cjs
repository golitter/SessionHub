const assert = require("node:assert/strict");
const { test } = require("node:test");

module.exports = function activityChat({ open, connect, button }) {
  for (const [agent, width] of [["codex", 320], ["dsh", 1280]]) {
    test("activity for " + agent + " updates one row and survives stream completion", async t => {
      const page = await open(t, width);
      await connect(page, agent);
      await page.evaluate(agent => {
        const fetch = window.fetch;
        window.fetch = (url, init) => {
          if (!url.endsWith("/A/messages")) return fetch(url, init);
          window.sent = JSON.parse(init.body);
          const target = agent === "dsh" ? { requestId: window.sent.requestId } : { turnId: "t2" };
          return new Response(new ReadableStream({
            start(controller) {
              const emit = event => controller.enqueue(new TextEncoder().encode(
                JSON.stringify({ sessionId: "A", ...target, ...event }) + "\n"));
              const activity = { id: "read", kind: "file", label: "读取 README.md", status: "running", args: "PRIVATE" };
              emit({ type: "turn.accepted" });
              emit({ type: "turn.activity", activity });
              window.finishTool = () => emit({ type: "turn.activity", activity: { ...activity, durationMs: 163, status: "completed" } });
              window.finishReply = () => {
                emit({ method: "item/completed", params: { item: { type: "agentMessage", text: "已阅读" } } });
                emit({ method: "turn/completed", params: { turn: { id: "t2", status: "completed" } } });
                controller.close();
              };
            },
          }));
        };
      }, agent);
      await page.locator("#message").fill("读取说明");
      await button(page, "发送消息").click();
      const log = page.locator("[data-activity]");
      await log.getByText("执行中 · 读取 README.md").waitFor();
      assert.equal(await page.evaluate(() => window.sent.activity), true);
      await log.locator("summary").click();
      await page.evaluate(() => window.finishTool());
      await log.getByText("163 ms").waitFor();
      assert.equal(await log.locator("li").count(), 1);
      assert.doesNotMatch(await log.innerText(), /PRIVATE|执行中/);
      assert.ok(await log.evaluate(el => el.scrollWidth <= el.clientWidth));
      await page.evaluate(() => window.finishReply());
      await page.getByText("已阅读", { exact: true }).waitFor();
      await log.locator("summary").click();
      await log.getByText("163 ms").waitFor();
      assert.equal(await page.getByText(/已用 \d+ 秒/).count(), 0);
    });
  }
};
