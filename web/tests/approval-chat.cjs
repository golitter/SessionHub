const assert = require("node:assert/strict");
const { test } = require("node:test");

module.exports = function approvalChat({ open, connect, button }) {
  for (const [agent, width] of [["codex", 320], ["dsh", 1280]]) {
    test("approval for " + agent + " displays literal details and acts only on the current request", async t => {
      const page = await open(t, width);
      await page.clock.install();
      await page.route("**/api/v1/projects", r => r.fulfill({ json: { projects: [], approvals: true } }));
      await connect(page, agent);
      const posts = [];
      const first = Promise.withResolvers();
      t.after(() => first.resolve());
      await page.route("**/sessions/A/approval", async route => {
        const req = route.request();
        assert.equal(req.method(), "POST");
        assert.equal(req.headers()["x-sessionhub"], "web");
        posts.push(req.postDataJSON());
        if (posts.length === 1) await first.promise;
        else return route.fulfill({ status: 409, json: {} });
        return route.fulfill({ status: 202, json: { sessionId: "A", accepted: true } });
      });
      await page.route("**/sessions/A/stop", route =>
        route.fulfill({ status: 202, json: { sessionId: "A", accepted: true } }));
      await page.evaluate(agent => {
        const fetch = window.fetch;
        window.fetch = (url, init) => {
          if (!url.endsWith("/A/messages")) return fetch(url, init);
          window.sent = JSON.parse(init.body);
          window.target = agent === "dsh" ? { requestId: window.sent.requestId } : { turnId: "t" };
          return new Response(new ReadableStream({
            start(controller) {
              const emit = event => controller.enqueue(new TextEncoder().encode(
                JSON.stringify({ sessionId: "A", ...window.target, ...event }) + "\n"));
              emit({ type: "turn.accepted", stopToken: "f".repeat(64) });
              window.ask = (token, allowTurn, timeoutSeconds = 90, kind = "command") => emit({
                type: "approval.requested", approvalToken: token.repeat(64),
                approval: {
                  kind, title: "执行命令 " + token, cwd: "/work", reason: "测试",
                  detail: "<img src=x>\u202e" + "x".repeat(5000) + "\n最后一行", allowTurn, timeoutSeconds,
                },
              });
              window.resolveApproval = token => emit({ type: "approval.resolved", approvalToken: token.repeat(64) });
              window.disconnect = () => controller.close();
              window.ask("a", agent === "codex", 90, agent === "codex" ? "permissions" : "file");
            },
          }));
        };
      }, agent);
      await page.locator("#message").fill("测试审批");
      await button(page, "发送消息").click();
      const card = page.locator("#approval");
      await card.waitFor();
      const target = await page.evaluate(() => window.target);
      assert.equal(await page.evaluate(() => window.sent.approvals), true);
      assert.equal(posts.length, 0);
      assert.equal(await button(page, "本轮允许").count(), Number(agent === "codex"));
      assert.equal(await card.locator("img").count(), 0);
      assert.match(await card.locator("pre").textContent(), /^<img src=x>\\u\{202e\}x+\n最后一行$/);
      assert.ok(await card.getByRole("region").evaluate(el =>
        el.clientWidth >= el.scrollWidth && el.clientHeight > 40 && el.scrollHeight > el.clientHeight));
      assert.equal(await page.evaluate(() => document.body.scrollWidth), width);
      if (width === 320) {
        await page.setViewportSize({ width: 650, height: 320 });
        assert.ok(await card.getByRole("region").evaluate(el => el.clientHeight >= 40));
        assert.ok(await button(page, "停止生成").evaluate(el => el.getBoundingClientRect().bottom <= window.innerHeight));
        await page.setViewportSize({ width, height: 800 });
      }
      const choose = agent === "codex" ? "本轮允许" : "允许一次";
      const post = page.waitForRequest("**/sessions/A/approval");
      await button(page, choose).click();
      await post;
      assert.ok(await button(page, "拒绝").isDisabled());
      await page.evaluate(() => { window.resolveApproval("a"); window.ask("a", true); window.ask("b", false); });
      await card.getByText("执行命令 b").waitFor();
      const receipt = page.waitForResponse("**/sessions/A/approval");
      first.resolve();
      await receipt;
      await button(page, "拒绝").click();
      await card.getByText("审批已失效").waitFor();
      assert.ok(await button(page, "允许一次").isDisabled());
      assert.deepEqual(posts, [
        { approvalToken: "a".repeat(64), ...target, decision: agent === "codex" ? "turn" : "accept" },
        { approvalToken: "b".repeat(64), ...target, decision: "decline" },
      ]);
      await page.evaluate(() => { window.resolveApproval("b"); window.ask("c", false, 2); });
      await card.getByText("执行命令 c").waitFor();
      await page.clock.fastForward(2500);
      await card.getByText("审批已超时").waitFor();
      assert.ok(await button(page, "允许一次").isDisabled());
      if (agent === "codex") {
        await page.evaluate(() => { window.resolveApproval("c"); window.ask("e", true, 90, "permissions"); });
        await card.getByText("执行命令 e").waitFor();
        assert.equal(await button(page, "允许一次").count(), 0);
        assert.equal(await button(page, "本轮允许").count(), 1);
      }
      await page.evaluate(agent => { window.resolveApproval(agent === "codex" ? "e" : "c"); window.ask("d", false); }, agent);
      await card.getByText("执行命令 d").waitFor();
      await button(page, "停止生成").click();
      assert.ok(await button(page, "允许一次").isDisabled());
      await page.evaluate(() => window.disconnect());
      await card.waitFor({ state: "detached" });
      assert.equal(posts.length, 2);
      assert.ok(!await page.evaluate(() =>
        JSON.stringify([localStorage, sessionStorage]).includes("a".repeat(64))));
    });
  }
};
