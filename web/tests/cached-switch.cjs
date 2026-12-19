// Run with node web/tests/cached-switch.cjs. All APIs use isolated fixtures.
const { test } = require("node:test");
const assert = require("node:assert/strict");
const path = require("node:path");
const { chromium } = require("playwright");

test("switching displays only the selected cache and keeps sending locked until the refresh settles", async t => {
  const { createServer } = await import("vite");
  const vite = await createServer({
    root: path.dirname(__dirname),
    server: { port: 0, host: "127.0.0.1", strictPort: true, hmr: false, watch: { usePolling: true } },
    logLevel: "warn",
  });
  await vite.listen();
  t.after(() => vite.close());
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const page = await browser.newPage();
  page.setDefaultTimeout(6000);
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  let sends = 0;
  const refreshed = Promise.withResolvers();
  const failed = Promise.withResolvers();
  let reads = 0;
  await page.route("**/api/v1/**", async route => {
    const { pathname } = new URL(route.request().url());
    if (pathname.endsWith("/browser-session")) return route.fulfill({ json: { connected: true } });
    if (pathname.endsWith("/projects")) return route.fulfill({ json: { projects: [] } });
    if (pathname.endsWith("/sessions")) return route.fulfill({ json: { sessions: ["A", "B"].map(id => ({
      id, agent: "codex", cwd: "/fixture", title: "会话 " + id,
    })) } });
    if (pathname.endsWith("/messages")) sends++;
    const id = pathname.match(/sessions\/(A|B)\/history$/)?.[1];
    if (!id) return route.abort();
    if (id === "A") {
      reads++;
      if (reads === 2) await refreshed.promise;
      if (reads === 3) {
        await failed.promise;
        return route.fulfill({ status: 502, json: { error: "模拟刷新失败" } });
      }
    }
    const text = id === "A" && reads > 1 ? "最新 A" : "原记录 " + id;
    return route.fulfill({ json: { sessionId: id, turns: [{
      id: "shared", status: "completed", items: [{ type: "agentMessage", text }],
    }] } });
  });
  await page.goto(vite.resolvedUrls.local[0], { timeout: 30000 });
  const log = page.getByRole("log");
  const input = page.locator("#message");
  const send = page.getByRole("button", { name: "发送消息" });
  const choose = id => page.getByText("会话 " + id, { exact: true }).click();
  await log.getByText("原记录 A").waitFor();
  await input.fill("草稿 A");
  await choose("B");
  await log.getByText("原记录 B").waitFor();
  assert.equal(await input.inputValue(), "");
  await choose("A");
  await log.getByText("原记录 A").waitFor();
  assert.doesNotMatch(await log.innerText(), /原记录 B|正在读取会话/);
  assert.equal(await input.inputValue(), "草稿 A");
  await input.fill("更新草稿");
  assert.ok(await send.isDisabled());
  await input.press("Enter");
  refreshed.resolve();
  await log.getByText("最新 A").waitFor();
  assert.equal(sends, 0);
  assert.ok(await send.isEnabled());
  await choose("B");
  await log.getByText("原记录 B").waitFor();
  await choose("A");
  await log.getByText("最新 A").waitFor();
  failed.resolve();
  await page.getByText("模拟刷新失败").waitFor();
  assert.match(await log.innerText(), /最新 A/);
  assert.doesNotMatch(await log.innerText(), /原记录 B|读取失败/);
  assert.equal(await input.inputValue(), "更新草稿");
  assert.deepEqual(errors, []);
});
