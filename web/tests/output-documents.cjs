// node web/tests/output-documents.cjs — isolated production assets and fixture APIs.
const { test, before, after } = require("node:test");
const assert = require("node:assert/strict");
const { chromium } = require("playwright");
const { mkdtemp, readFile, rm } = require("node:fs/promises");
const { tmpdir } = require("node:os");
const path = require("node:path");

const root = path.dirname(__dirname);
const markdown = "# 交付报告\n\n**结果** <img src='/leak'> ![图](/leak) [链接](https://example.invalid)";
const code = 'const num = 42;\nconsole.log("<img src=/leak>");\n';
const text = "<script>alert(1)</script>\n纯文本";
const files = [];
let browser, server, outDir;

function documentFile(name, kind, data) {
  const bytes = Buffer.from(data);
  const id = (files.length + 1).toString().repeat(64);
  files.push({ id, name, kind, size: bytes.length, data: bytes.toString("base64") });
}

before(async () => {
  const { build, preview } = await import("vite");
  outDir = await mkdtemp(path.join(tmpdir(), "sessionhub-output-"));
  const config = { root, base: "/web/", logLevel: "error", build: { outDir } };
  await build(config);
  server = await preview({ ...config, preview: {
    host: "127.0.0.1", port: 0, strictPort: true,
    headers: {
      "Content-Security-Policy": "default-src 'self'; img-src 'self' data:; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'",
      "X-Content-Type-Options": "nosniff",
    },
  } });
  browser = await chromium.launch();
  const doc = await browser.newPage();
  await doc.setContent("<h1>Report</h1><h2 style='break-before:page'>Page two</h2>");
  documentFile("报告.md", "markdown", markdown);
  documentFile("test.js", "code", code);
  documentFile("notes.txt", "text", text);
  documentFile("report.pdf", "pdf", await doc.pdf());
  await doc.close();
});
after(async () => {
  await browser?.close();
  await server?.close();
  if (outDir) await rm(outDir, { recursive: true, force: true });
});

async function open(t, { width = 1260, agent = "codex", onFile, stream = false } = {}) {
  const page = await browser.newPage({ viewport: { width, height: 800 }, permissions: ["clipboard-read", "clipboard-write"] });
  const errors = [];
  page.setDefaultTimeout(5500);
  page.on("pageerror", error => errors.push(error.message));
  page.on("request", request => {
    if (request.url().includes("/leak") || request.url().includes("example.invalid")) errors.push(request.url());
  });
  await page.addInitScript(() => {
    window.violations = [];
    document.addEventListener("securitypolicyviolation", e => window.violations.push(e.blockedURI));
  });
  t.after(async () => {
    const violations = await page.evaluate(() => window.violations);
    await page.close();
    assert.deepEqual(errors, []);
    assert.deepEqual(violations, []);
  });
  let sent = false;
  const dshLink = "/home/demo/.sessionhub/dsh/fixture/test.js";
  const metadata = files.map(({ data, ...info }) => ({ ...info, targets: [info.name] }));
  if (agent === "dsh") metadata[1].targets = [dshLink];
  await page.route("**/api/v1/**", async route => {
    const { pathname, searchParams } = new URL(route.request().url());
    if (pathname.endsWith("/browser-session")) return route.fulfill({ json: { connected: true } });
    if (pathname.endsWith("/projects")) return route.fulfill({ json: { projects: [] } });
    if (pathname.endsWith("/sessions")) return route.fulfill({ json: { sessions: ["A", "B"].map(id => ({
      id, agent, title: "会话 " + id, cwd: "/fixture",
    })) } });
    const id = pathname.match(/sessions\/(A|B)\//)?.[1];
    if (pathname.endsWith("/history")) {
      const turns = [{ id: "old", status: "completed", files: stream ? [] : metadata,
        items: [{ type: "agentMessage", text: "输出 " + id + (agent === "dsh" ? "\n\n[查看代码](" + dshLink + ")" : "") }] }];
      if (sent) turns.unshift({ id: "new", status: "completed", files: metadata.slice(0,1),
        items: [{ type: "agentMessage", text: "报告已写入\n\n[查看报告](./报告.md)" }] });
      return route.fulfill({ json: { sessionId: id, turns } });
    }
    if (pathname.endsWith("/messages")) {
      sent = true;
      const events = [
        { type: "turn.accepted", sessionId: id, turnId: "new" },
        { method: "item/completed", params: { threadId: id, item: { type: "agentMessage", text: "报告已写入\n\n[查看报告](./报告.md)" } } },
        { method: "turn/completed", params: { threadId: id, turn: { id: "new", status: "completed" } } },
      ];
      return route.fulfill({ contentType: "application/x-ndjson", body: events.map(item => JSON.stringify(item)).join("\n") });
    }
    if (!pathname.endsWith("/files")) return route.abort();
    const file = files.find(f => f.id === searchParams.get("id"));
    assert.equal(route.request().method(), "GET");
    assert.equal(route.request().headers()["x-sessionhub"], "web");
    const data = { ...file, sessionId: id };
    return onFile ? onFile(route, data) : route.fulfill({ json: data });
  });
  await page.goto(server.resolvedUrls.local[0]);
  await page.getByText("输出 A", { exact: true }).waitFor();
  return page;
}
const button = (page, name) => page.getByRole("button", { name, exact: true });
const drawer = page => page.getByRole("dialog");
async function download(page, target, file) {
  const pending = page.waitForEvent("download");
  await target.click();
  const saved = await pending;
  assert.equal(saved.suggestedFilename(), file.name);
  assert.deepEqual(await readFile(await saved.path()), Buffer.from(file.data, "base64"));
}

test("metadata is lazy, Markdown stays inert and both downloads retain the exact bytes", async t => {
  let requests = 0;
  const page = await open(t, { onFile: (route, json) => { requests++; return route.fulfill({ json }); } });
  assert.equal(await page.locator(".output-file").count(), 4);
  assert.equal(requests, 0);
  await button(page, "预览 报告.md").click();
  await drawer(page).getByRole("heading", { name: "交付报告" }).waitFor();
  assert.equal(await drawer(page).locator("a,img,script,iframe,object").count(), 0);
  const rect = await drawer(page).boundingBox();
  assert.ok(rect.x > 300 && rect.x + rect.width === 1260);
  await button(page, "源码").click();
  assert.equal(await drawer(page).locator("pre").textContent(), markdown);
  await button(page, "预览").click();
  await download(page, button(drawer(page), "下载"), files[0]);
  assert.equal(requests, 1);
  await page.keyboard.press("Escape");
  await drawer(page).waitFor({ state: "hidden" });
  await download(page, button(page, "下载 notes.txt"), files[2]);
});

test("a phone shows full screen highlighted code with line numbers, copy, and inert text for DSH", async t => {
  const page = await open(t, { agent: "dsh", width: 375 });
  await button(page, "预览 test.js").waitFor();
  await button(page, "查看代码").click();
  const view = drawer(page);
  await view.locator(".hljs-keyword").waitFor();
  assert.equal((await view.boundingBox()).width, 375);
  assert.equal(await view.locator("pre[aria-hidden]").textContent(), "1\n2");
  assert.equal(await view.locator("code").textContent(), code);
  await button(view, "复制代码").click();
  assert.equal(await page.evaluate(() => navigator.clipboard.readText()), code);
  await button(view, "关闭").click();
  await button(page, "预览 notes.txt").click();
  assert.equal(await view.locator("pre").textContent(), text);
  assert.equal(await view.locator("script").count(), 0);
  assert.equal(await page.evaluate(() => document.body.scrollWidth), 375);
});

test("the bundled PDF worker renders, pages and zooms under the application CSP", async t => {
  const page = await open(t, { width: 375 });
  await button(page, "预览 report.pdf").click();
  const view = drawer(page);
  const canvas = view.locator("canvas");
  await canvas.waitFor();
  const before = (await canvas.boundingBox()).width;
  await button(view, "下一页").click();
  await view.getByText("2 / 2").waitFor();
  await canvas.waitFor();
  await button(view, "放大").click();
  await page.waitForFunction(w => document.querySelector("canvas")?.getBoundingClientRect().width > w, before);
  await button(view, "缩小").click();
  await button(view, "上一页").click();
  await view.getByText("1 / 2").waitFor();
  await download(page, button(view, "下载"), files[3]);
});

test("a pending preview cannot cross sessions, and a changed file never opens", async t => {
  const pending = Promise.withResolvers();
  const page = await open(t, { onFile: async (route, file) => {
    if (file.sessionId === "A") await pending.promise;
    return route.fulfill({ json: { ...file, sessionId: "A" } });
  } });
  await button(page, "预览 报告.md").click();
  await drawer(page).getByText("正在加载文件…").waitFor();
  await page.getByText("会话 B", { exact: true }).click();
  pending.resolve();
  await page.getByText("输出 B", { exact: true }).waitFor();
  assert.ok(await drawer(page).isHidden());
  await button(page, "预览 报告.md").click();
  await drawer(page).getByRole("alert").waitFor();
  assert.ok(await button(drawer(page), "下载").isDisabled());
  assert.doesNotMatch(await drawer(page).innerText(), /交付报告/);
});

test("a streamed reply receives its file cards from the subsequent compact history", async t => {
  const page = await open(t, { stream: true });
  assert.equal(await page.locator(".output-file").count(), 0);
  await page.locator("#message").fill("生成");
  await button(page, "发送消息").click();
  await page.getByText(/报告已写入/).first().waitFor();
  await button(page, "预览 报告.md").waitFor({ timeout: 3500 });
  const link = button(page, "查看报告");
  await link.focus();
  await page.keyboard.press("Enter");
  await drawer(page).getByRole("heading", { name: "交付报告" }).waitFor();
  assert.equal(await page.getByText("报告已写入", { exact: true }).count(), 1);
});

test("an open preview warns when a later history sync removes its file", async t => {
  const page = await open(t);
  await button(page, "预览 报告.md").click();
  await drawer(page).getByRole("heading", { name: "交付报告" }).waitFor();
  await page.route("**/sessions/A/history**", route => route.fulfill({ json: {
    sessionId: "A", turns: [{ id: "old", status: "completed",
      items: [{ type: "agentMessage", text: "输出 A" }] }],
  } }));
  await page.evaluate(() => window.dispatchEvent(new Event("online")));
  await page.locator(".output-file").first().waitFor({ state: "detached" });
  await drawer(page).getByRole("alert").waitFor();
  assert.ok(await button(drawer(page), "下载").isDisabled());
});

test("a failed read can be retried and a broken PDF leaves the download available", async t => {
  let first = true;
  const page = await open(t, { onFile: (route, file) => {
    if (first) {
      first = false;
      return route.fulfill({ status: 404, json: { error: "文件不可用，请刷新会话后重试。" } });
    }
    return route.fulfill({ json: { ...file, data: Buffer.alloc(file.size).toString("base64") } });
  } });
  await button(page, "预览 report.pdf").click();
  const view = drawer(page);
  await view.getByText(/文件不可用/).waitFor();
  assert.ok(await button(view, "下载").isDisabled());
  await button(view, "重新读取").click();
  await view.getByText(/无法预览此 PDF/).waitFor();
  assert.ok(await button(view, "下载").isEnabled());
  await button(view, "关闭").click();
  await page.getByText("输出 A", { exact: true }).waitFor();
});

test("a late card download cannot save a file removed by a history update", async t => {
  const pending = Promise.withResolvers();
  const page = await open(t, { onFile: async (route, file) => {
    await pending.promise;
    return route.fulfill({ json: file });
  } });
  await page.evaluate(() => {
    window.saves = [];
    const click = HTMLAnchorElement.prototype.click;
    HTMLAnchorElement.prototype.click = function () {
      if (this.download) window.saves.push(this.download);
      else click.call(this);
    };
  });
  const request = page.waitForRequest("**/A/files?*");
  await button(page, "下载 报告.md").click();
  await request;
  await page.route("**/sessions/A/history**", route => route.fulfill({ json: {
    sessionId: "A", turns: [{ id: "old", status: "completed", items: [] }],
  } }));
  await page.evaluate(() => window.dispatchEvent(new Event("online")));
  await page.locator(".output-file").first().waitFor({ state: "detached" });
  const response = page.waitForResponse("**/A/files?*");
  pending.resolve();
  await (await response).finished();
  await page.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))));
  assert.deepEqual(await page.evaluate(() => window.saves), []);
});
