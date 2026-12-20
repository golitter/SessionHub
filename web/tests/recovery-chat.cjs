const assert = require("node:assert/strict");
const { test } = require("node:test");

module.exports = function recoveryChat({ open, connect, button }) {
  for (const agent of ["codex", "dsh"]) {
    test("long task survives 330s and reconciles after losing " + agent + " heartbeats", async t => {
      const page = await open(t, 390);
      await page.clock.install();
      await connect(page, agent);
      let finished = false;
      await page.evaluate(agent => {
        const fetch = window.fetch;
        window.sent = [];
        window.fetch = (url, init) => {
          if (!url.endsWith("/A/messages")) return fetch(url, init);
          const data = JSON.parse(init.body);
          window.sent.push(data);
          const target = agent === "codex" ? { turnId: "t2" } : { requestId: data.requestId };
          return new Response(new ReadableStream({
            start(controller) {
              const emit = event => controller.enqueue(new TextEncoder().encode(
                JSON.stringify({ sessionId: "A", ...target, ...event }) + "\n"));
              emit({ type: "turn.accepted", stopToken: "a".repeat(64) });
              window.beat = (id = "A") => emit({ type: "turn.heartbeat", sessionId: id });
              init.signal.addEventListener("abort", () => controller.error(init.signal.reason));
            },
          }));
        };
      }, agent);
      const input = page.locator("#message");
      await input.fill("长任务");
      await button(page, "发送消息").click();
      await page.getByText("已接受", { exact: true }).waitFor();
      const [post] = await page.evaluate(() => window.sent);
      assert.equal(post.recovery, true);
      for (let i = 0; i < 12; i++) {
        await page.clock.fastForward(30000);
        await page.evaluate(() => window.beat());
      }
      assert.ok(await button(page, "停止生成").isVisible());
      await page.route("**/sessions/A/history*", route => route.fulfill({ json: {
        sessionId: "A", runningForMs: finished ? undefined : 430000,
        turns: [{ id: "t2", status: finished ? "completed" : "inProgress", items: [
          { type: "userMessage", requestId: post.requestId, content: [{ type: "text", text: post.text }] },
          ...(finished ? [{ type: "agentMessage", text: "已完成长任务" }] : []),
        ] }, { id: "t1", status: "completed", items: [] }],
      } }));
      // A suspended tab can wake with overdue timers before queued reads.
      await page.evaluate(() => {
        Object.defineProperty(document, "hidden", { value: true, configurable: true });
        document.dispatchEvent(new Event("visibilitychange"));
      });
      await page.clock.fastForward(90000);
      assert.ok(await button(page, "停止生成").isVisible());
      await page.evaluate(() => {
        delete document.hidden;
        document.dispatchEvent(new Event("visibilitychange"));
        window.beat();
      });
      await page.clock.fastForward(45000);
      await page.evaluate(() => window.beat("other"));
      // Network flapping without a valid heartbeat must not postpone detection.
      await page.evaluate(() => window.dispatchEvent(new Event("online")));
      await page.clock.fastForward(16000);
      await page.getByText(/回复连接超时/).waitFor();
      await page.evaluate(() => window.dispatchEvent(new Event("online")));
      const recovering = page.getByText("原任务运行中，正在同步记录");
      await recovering.waitFor();
      assert.equal(await button(page, "停止生成").count(), 0);
      assert.ok(await button(page, "发送消息").isDisabled());
      finished = true;
      await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")));
      await page.getByText("已完成长任务", { exact: true }).waitFor();
      await recovering.waitFor({ state: "hidden" });
      assert.equal(await input.inputValue(), "");
      assert.equal(await page.evaluate(() => window.sent.length), 1);
    });
  }
};
