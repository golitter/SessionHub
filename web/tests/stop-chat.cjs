const assert = require("node:assert/strict");
const { test } = require("node:test");

module.exports = function stopChat({ open, connect, button }) {
  for (const [agent, width] of [["codex", 320], ["dsh", 1280]]) {
    test("stop generation keeps the original " + agent + " stream until its result", async t => {
      const page = await open(t, width);
      await connect(page, agent);
      const posts = [];
      await page.route("**/sessions/A/stop", route => {
        const req = route.request();
        assert.equal(req.method(), "POST");
        assert.equal(req.headers()["x-sessionhub"], "web");
        assert.equal(req.headers().authorization, undefined);
        posts.push(req.postDataJSON());
        return route.fulfill({ status: 202, json: { sessionId: "A", accepted: true } });
      });
      const stopToken = "c".repeat(64);
      await page.evaluate(({ agent, stopToken }) => {
        const fetch = window.fetch;
        window.fetch = (url, init) => {
          if (!url.endsWith("/A/messages")) return fetch(url, init);
          const { requestId } = JSON.parse(init.body);
          window.stopTarget = agent === "dsh" ? { requestId } : { turnId: "t" };
          return new Response(new ReadableStream({
            start(controller) {
              const emit = event => controller.enqueue(new TextEncoder().encode(JSON.stringify(event) + "\n"));
              emit({ type: "turn.accepted", sessionId: "A", stopToken, ...window.stopTarget });
              window.finishTurn = () => {
                if (init.signal.aborted) throw new Error("stop aborted stream");
                if (agent === "codex") {
                  emit({ method: "turn/completed", params: { threadId: "A", turn: { id: "t", status: "interrupted" } } });
                } else {
                  emit({ method: "item/completed", requestId, params: { threadId: "A", item: { type: "agentMessage", text: "正常结束" } } });
                  emit({ method: "turn/completed", requestId, params: { threadId: "A", turn: { id: "dsh-4", status: "completed" } } });
                }
                controller.close();
              };
            },
          }));
        };
      }, { agent, stopToken });
      const stop = button(page, "停止生成");
      const input = page.locator("#message");
      assert.equal(await stop.count(), 0);
      await input.fill("原始草稿");
      await button(page, "发送消息").click();
      await stop.waitFor();
      const box = await stop.boundingBox();
      assert.ok(box.width >= 36 && box.x + box.width <= width);
      const receipt = page.waitForResponse("**/sessions/A/stop");
      await stop.click();
      await receipt;
      assert.ok(await stop.isDisabled());
      await page.getByText("正在停止生成…", { exact: true }).waitFor();
      assert.deepEqual(posts, [{ stopToken, ...await page.evaluate(() => window.stopTarget) }]);
      assert.ok(!await page.evaluate(token =>
        JSON.stringify([localStorage, sessionStorage]).includes(token), stopToken));
      await page.evaluate(() => window.finishTurn());
      await page.getByText(agent === "codex" ? "已停止生成" : "正常结束", { exact: true }).waitFor();
      assert.equal(await input.inputValue(), agent === "codex" ? "原始草稿" : "");
      assert.equal(await stop.count(), 0);
    });
  }
};
