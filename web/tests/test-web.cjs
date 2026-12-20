// Run with Node and Playwright against a freshly built SessionHub binary.
// Only external session data is simulated. Use --dev to serve the UI through Vite.
const { test, before, after } = require("node:test");
const assert = require("node:assert/strict");
const { spawn } = require("node:child_process");
const { once } = require("node:events");
const { mkdtempSync, rmSync } = require("node:fs");
const { tmpdir } = require("node:os");
const path = require("node:path");
const { chromium } = require("playwright");

const token = "web-test-only";
const dev = process.argv[2] === "--dev";
const binary = process.argv[dev ? 3 : 2];
if (!binary) throw new Error("Usage: node tests/test-web.cjs [--dev] /path/to/sessionhub");
let proxy, browser, url, vite, home;
before(async () => {
  home = mkdtempSync(path.join(tmpdir(), "sessionhub-web-"));
  proxy = spawn(binary, [
    "serve", "-listen", "127.0.0.1:0", "-codex", "unused-test-codex",
    "-project", __dirname, "-project", path.dirname(__dirname),
  ], {
    env: { ...process.env, HOME: home, USERPROFILE: home, SESSIONHUB_TOKEN: token, SESSIONHUB_MAIL_CONFIG: "off" },
  });
  const [line] = await once(proxy.stderr, "data");
  url = String(line).match(/http:\/\/127\.0\.0\.1:\d+/)?.[0];
  assert.ok(url, String(line));
  if (dev) {
    process.env.SESSIONHUB_DEV_PORT = new URL(url).port;
    const { createServer } = await import("vite");
    vite = await createServer({
      root: path.dirname(__dirname),
      server: { port: 0, host: "127.0.0.1", strictPort: true },
      logLevel: "warn",
    });
    await vite.listen();
    url = new URL(vite.resolvedUrls.local[0]).origin;
  }
  browser = await chromium.launch();
});

after(async () => {
  proxy?.kill();
  await browser?.close();
  await vite?.close();
  if (home) rmSync(home, { recursive: true, force: true });
});

async function open(t, width = 1280, lan = false) {
  const context = await browser.newContext({ viewport: { width, height: 800 } });
  const page = await context.newPage();
  const errors = [];
  page.on("pageerror", e => errors.push(e.message));
  page.setDefaultTimeout(dev ? 15000 : 3500);
  t.after(async () => {
    await context.close();
    assert.deepEqual(errors, []);
  });
  // Exercise an ordinary HTTP origin without exposing the test server or
  // sending traffic to the example address. Only load assets from loopback.
  const origin = lan ? "http://192.168.1.5:3210" : url;
  if (lan) {
    await page.route("**/*", async route => {
      const { pathname } = new URL(route.request().url());
      if (pathname === "/api/v1/browser-session") {
        if (route.request().method() === "GET") return route.fulfill({ status: 204 });
        if (route.request().headers().authorization !== "Bearer " + token) return route.fulfill({ status: 401 });
        return route.fulfill({ json: { connected: true } });
      }
      if (pathname === "/api/v1/projects") return route.fulfill({ json: { projects: [] } });
      if (pathname !== "/" && !pathname.startsWith("/web/")) return route.abort();
      return route.fulfill({ response: await page.request.get(url + pathname) });
    });
  }
  const response = await page.goto(origin);
  assert.equal(response.status(), 200, "the proxy must serve its web interface");
  await page.locator("#token").waitFor();
  return page;
}

function button(page, name) {
  return page.getByRole("button", { name, exact: true });
}

const user = text => ({ type: "userMessage", content: [{ type: "text", text }] });
const reply = text => ({ type: "agentMessage", text });
const topic = (id, agent) => ({ id, agent, title: "测试会话 " + id, cwd: "/tmp/中文项目", updatedAt: 1720000000, modelProvider: "test" });

async function login(page, key = token) {
  await page.getByLabel("访问令牌", { exact: true }).fill(key);
  await page.getByRole("button", { name: /^连接(本机|代理)$/ }).click();
}

async function connect(page, agent, send) {
  await page.route("**/api/v1/**", route => {
    const request = route.request();
    const { pathname, searchParams } = new URL(request.url());
    const cursor = searchParams.get("cursor");
    if (!pathname.startsWith("/api/v1/sessions")) return route.fallback();
    assert.equal(request.headers()["x-sessionhub"], "web");
    assert.equal(request.headers().authorization, undefined);
    if (pathname === "/api/v1/sessions") {
      if (cursor === "page / 2") return route.fulfill({ json: { sessions: [topic("B", agent)], nextCursor: null } });
      return route.fulfill({ json: { sessions: [topic("A", agent)], nextCursor: "page / 2" } });
    }
    if (pathname.endsWith("/history")) {
      const id = pathname.split("/")[4];
      const older = cursor === "older+";
      const turns = older
        ? [{ id: "t0", status: "completed", items: [user("最早的问题")] }]
        : [{ id: "t1", status: "completed", items: [user("问题 " + id), reply("回复 " + id + " <b>原文</b>")] }];
      return route.fulfill({ json: { sessionId: id, turns, nextCursor: older ? null : "older+" } });
    }
    if (pathname === "/api/v1/sessions/A/messages") return send(route);
    return route.abort();
  });
  await login(page);
  await page.getByText("回复 A <b>原文</b>", { exact: true }).waitFor();
}

test("browser login survives reload and a second tab, logout clears the grant", async t => {
  const page = await open(t);
  assert.ok(await page.locator("main").isHidden());
  assert.equal(await page.locator("footer input").count(), 0);
  assert.match(await page.locator("#loginAddress").innerText(), /127\.0\.0\.1:\d+/);
  let logins = 0;
  const context = page.context();
  context.on("request", request => {
    if (request.url().endsWith("/browser-session") && request.method() === "POST") logins++;
  });
  await context.route("**/api/v1/sessions", route => {
    assert.equal(route.request().headers().authorization, undefined);
    return route.fulfill({ json: { sessions: [], nextCursor: null } });
  });
  await login(page);
  await button(page, "断开连接").waitFor();
  const [grant] = await context.cookies();
  assert.ok(grant.httpOnly && grant.sameSite === "Strict" && grant.value !== token);
  assert.ok(grant.expires > Date.now() / 1000 + 6 * 86400);
  assert.equal(await page.locator("#token").inputValue(), "");
  assert.deepEqual(await page.evaluate(() => [document.cookie, localStorage.length, sessionStorage.length]), ["", 0, 0]);
  await page.reload();
  await button(page, "断开连接").waitFor();
  // These two choices came through the CLI, authenticated project endpoint
  // and actual browser cookie. Only the native session list is mocked here.
  await button(page, "选择助手").waitFor();
  const shortcuts = [path.basename(__dirname), path.basename(path.dirname(__dirname))];
  assert.deepEqual(await page.locator("#projects .project span").allTextContents(), shortcuts);
  for (const name of shortcuts) assert.ok(await button(page, "在 " + name + " 新建会话").isEnabled());
  await button(page, "选择助手").click();
  await page.getByText("新建独立会话", { exact: true }).first().waitFor();
  assert.equal(await page.getByRole("dialog").count(), 0);
  const other = await context.newPage();
  other.setDefaultTimeout(3500);
  await other.goto(url);
  await button(other, "断开连接").click();
  await button(other, "连接本机").waitFor();
  await page.reload();
  await button(page, "连接本机").waitFor();
  assert.deepEqual(await context.cookies(), []);
  assert.equal(logins, 1);
});

test("choosing a project while chat is loading focuses the composer when it arrives", async t => {
  const page = await open(t);
  const chunk = Promise.withResolvers();
  await page.route(dev ? "**/features/chat/Chat.tsx*" : "**/web/assets/Chat-*.js", async route => {
    await chunk.promise;
    await route.continue();
  });
  await page.route("**/api/v1/sessions", r => r.fulfill({ json: { sessions: [] } }));
  await login(page);
  await page.getByText("正在加载对话…").waitFor();
  await button(page, "在 tests 新建会话").click();
  chunk.resolve();
  const message = page.locator("#message");
  await message.waitFor();
  assert.ok(await message.evaluate(el => el === document.activeElement));
});

test("new conversation uses only configured projects on a legacy proxy and attaches to the fresh native session", async t => {
  const page = await open(t);
  const projects = [
    { id: "allowed", name: "中文项目", cwd: "/tmp/中文项目", agent: "codex" },
    { id: "empty", name: "另一个项目", cwd: "/workspace/另一个项目", agent: "codex" },
  ];
  await page.route("**/api/v1/projects", route => route.fulfill({ json: { projects } }));
  const posts = [];
  await page.route("**/api/v1/**/sessions", route => {
    posts.push([new URL(route.request().url()).pathname, route.request().postDataJSON()]);
    return stream(route, [
      { type: "session.created", sessionId: "C", cwd: projects[1].cwd },
      { type: "turn.accepted", sessionId: "C" },
      { method: "item/completed", params: { threadId: "C", item: reply("已创建独立会话") } },
      { method: "turn/completed", params: { threadId: "C", turn: { status: "completed" } } },
    ]);
  });
  await connect(page, "codex");
  const input = page.getByRole("textbox", { name: "消息" });
  await input.fill("A 草稿");
  await button(page, "新建会话").click();
  const chooser = page.getByRole("dialog");
  assert.equal(await chooser.getByRole("textbox").count(), 0);
  assert.equal(await chooser.locator("input").count(), 0);
  await chooser.getByRole("button", { name: /另一个项目/ }).click();
  await page.getByRole("log").getByText(/发送第一条消息时/).waitFor();
  assert.equal(await input.inputValue(), "");
  await input.fill("独立问题");
  await button(page, "在 中文项目 新建会话").click();
  assert.equal(await input.inputValue(), "");
  await input.fill("另一份草稿");
  await button(page, "在 另一个项目 新建会话").click();
  const loaded = page.waitForResponse("**/api/v1/sessions");
  await button(page, "刷新会话列表").click();
  await loaded;
  assert.equal(await input.inputValue(), "独立问题");
  assert.deepEqual(posts, []);
  await input.press("Enter");
  await page.getByText("已创建独立会话").waitFor();
  assert.equal(await input.getAttribute("placeholder"), "输入消息，继续对话…");
  assert.deepEqual(posts, [["/api/v1/projects/empty/sessions", { text: "独立问题" }]]);
  await button(page, "会话详情").click();
  await page.getByRole("dialog").getByText("C", { exact: true }).waitFor();
  await button(page, "关闭").click();
  await page.route("**/sessions/C/messages", route => {
    posts.push([new URL(route.request().url()).pathname, route.request().postDataJSON()]);
    return stream(route, [
      { method: "item/completed", params: { threadId: "C", item: reply("续聊 C") } },
      { method: "turn/completed", params: { threadId: "C", turn: { status: "completed" } } },
    ]);
  });
  await input.fill("继续");
  await input.press("Enter");
  await page.getByText("续聊 C", { exact: true }).waitFor();
  assert.deepEqual(posts[1], ["/api/v1/sessions/C/messages", { text: "继续" }]);
  await page.getByRole("button", { name: /测试会话 A/ }).click();
  await page.getByText("问题 A", { exact: true }).waitFor();
  assert.equal(await input.inputValue(), "A 草稿");
  await button(page, "继续编辑「中文项目」的新会话").click();
  assert.equal(await input.inputValue(), "另一份草稿");
});

test("a removed project after reauthentication leaves the draft available for copying only", async t => {
  const page = await open(t);
  const project = { id: "p", name: "旧项目", cwd: "/tmp/旧项目", agent: "codex" };
  let projects = [project];
  await page.route("**/api/v1/projects", route => route.fulfill({ json: { projects } }));
  await connect(page, "codex");
  await button(page, "在 旧项目 新建会话").click();
  const input = page.getByRole("textbox", { name: "消息" });
  await input.fill("保留项目草稿");
  await page.route("**/api/v1/sessions", route => route.fulfill({ status: 401, json: {} }), { times: 1 });
  await button(page, "刷新会话列表").click();
  await page.getByRole("alert").filter({ hasText: /登录已失效/ }).waitFor();
  projects = [];
  await login(page);
  await input.waitFor();
  assert.equal(await input.inputValue(), "保留项目草稿");
  assert.ok(await button(page, "发送消息").isDisabled());
  await page.getByRole("alert").filter({ hasText: /项目已不在配置列表/ }).waitFor();
  assert.equal(await button(page, "在 旧项目 新建会话").count(), 0);
});

test("logout in one tab hides a pending session list in another", async t => {
  const page = await open(t);
  await connect(page, "codex");
  const other = await page.context().newPage();
  other.setDefaultTimeout(3500);
  let delayed;
  await other.route("**/api/v1/sessions", route => { delayed = route; });
  const list = other.waitForRequest("**/api/v1/sessions");
  await other.goto(url);
  await list;
  await button(page, "断开连接").click();
  await button(page, "连接本机").waitFor();
  await delayed.fulfill({ json: { sessions: [topic("B", "codex")], nextCursor: null } });
  await button(other, "连接本机").waitFor();
  assert.equal(await other.getByText("测试会话 B", { exact: true }).count(), 0);
});

test("a blank project keeps its first draft across login expiry, a missing creation receipt never resends", async t => {
  const page = await open(t);
  const project = { id: "p", name: "空项目", cwd: "/tmp/空项目", agent: "codex" };
  const input = page.getByRole("textbox", { name: "消息" });
  await page.route("**/api/v1/projects", route => route.fulfill({ json: { projects: [project] } }));
  await page.route("**/api/v1/sessions", route => route.fulfill({ json: { sessions: [], nextCursor: null } }));
  let posts = 0;
  await page.route("**/projects/p/sessions", route => ++posts === 1
    ? route.fulfill({ status: 401, json: {} }) : route.abort());
  await login(page);
  await button(page, "选择项目").click();
  await page.getByRole("dialog").getByRole("button", { name: /空项目/ }).click();
  await input.fill("首条草稿");
  await input.press("Enter");
  await page.getByRole("alert").filter({ hasText: /登录已失效/ }).waitFor();
  await login(page);
  await input.waitFor();
  assert.equal(await input.inputValue(), "首条草稿");
  assert.equal(posts, 1);
  await input.press("Enter");
  await page.getByRole("alert").filter({ hasText: /刷新会话列表/ }).waitFor();
  assert.equal(await input.inputValue(), "首条草稿");
  assert.equal(posts, 2);
  const loaded = page.waitForResponse("**/api/v1/sessions");
  await button(page, "刷新会话列表").click();
  await loaded;
  assert.equal(posts, 2);
});

test("a stale list cannot remove a just-created session and a second submit stays blocked", async t => {
  const page = await open(t);
  const project = { id: "p", name: "中文项目", cwd: "/tmp/中文项目", agent: "codex" };
  await page.route("**/api/v1/projects", route => route.fulfill({ json: { projects: [project] } }));
  await connect(page, "codex");
  await button(page, "在 中文项目 新建会话").click();
  let stale, first, posts = 0;
  await page.route("**/api/v1/sessions", route => { stale = route; });
  await page.route("**/projects/p/sessions", route => { first = route; posts++; });
  const input = page.getByRole("textbox", { name: "消息" });
  const refreshed = page.waitForRequest("**/api/v1/sessions");
  await button(page, "刷新会话列表").click();
  await refreshed;
  const create = page.waitForRequest("**/projects/p/sessions");
  await input.fill("第一次发送");
  await input.press("Enter");
  await create;
  assert.ok(await input.isDisabled());
  assert.ok(await button(page, "新建会话").isDisabled());
  await page.locator("#composer").evaluate(form => form.requestSubmit());
  await stream(first, [
    { type: "session.created", sessionId: "C", cwd: project.cwd },
    { type: "turn.accepted", sessionId: "C" },
    { method: "item/completed", params: { threadId: "C", item: reply("已写回") } },
    { method: "turn/completed", params: { threadId: "C", turn: { status: "completed" } } },
  ]);
  await page.getByText("已写回", { exact: true }).waitFor();
  await stale.fulfill({ json: { sessions: [topic("A", "codex")], nextCursor: null } });
  await page.waitForFunction(() => !document.querySelector("#reloadList").disabled);
  await input.fill("继续");
  assert.ok(await button(page, "发送消息").isEnabled());
  assert.equal(posts, 1);
  assert.ok(await page.getByRole("navigation").getByText("第一次发送").isVisible());
});

test("an unconfirmed sign-out clears the page and can be retried", async t => {
  const page = await open(t);
  await connect(page, "codex");
  await page.route("**/api/v1/browser-session", route => route.abort(), { times: 1 });
  await button(page, "断开连接").click();
  await button(page, "重试退出").waitFor();
  assert.equal(await page.getByText("问题 A", { exact: true }).count(), 0);
  await button(page, "重试退出").click();
  await page.locator("#token").waitFor();
  assert.equal((await page.context().cookies()).length, 0);
});

test("legacy history supplies no creation target and a phone can create in a configured empty project", async t => {
  const page = await open(t, 375, true);
  const project = { id: "p", name: "空项目", cwd: "/项目/空项目", agent: "dsh" };
  await page.route("**/api/v1/projects", route => route.fulfill({ json: { projects: [project] } }));
  await connect(page, "dsh");
  await button(page, "打开会话列表").click();
  assert.equal(await button(page, "在 中文项目 新建会话").count(), 0);
  await button(page, "在 空项目 新建会话").click();
  const input = page.getByRole("textbox", { name: "消息" });
  const requests = [];
  await page.route("**/projects/p/sessions", route => {
    requests.push(route.request().postDataJSON());
    if (requests.length === 1) return route.fulfill({ status: 409, json: {} });
    return stream(route, [
      { type: "session.created", sessionId: "N", requestId: "first", cwd: project.cwd },
      { type: "turn.accepted", sessionId: "N", requestId: "first" },
      { type: "turn.error", sessionId: "N", requestId: "first", message: "未确认结果" },
    ]);
  });
  await input.fill("开一个新会话");
  await input.press("Enter");
  await page.getByRole("alert").filter({ hasText: /项目目录/ }).waitFor();
  assert.equal(await input.inputValue(), "开一个新会话");
  await input.press("Enter");
  await page.getByRole("alert").filter({ hasText: /未确认结果/ }).waitFor();
  assert.equal(await input.inputValue(), "开一个新会话");
  await page.route("**/sessions/N/messages", route => {
    requests.push(route.request().postDataJSON());
    return stream(route, [
      { method: "item/completed", params: { threadId: "N", item: reply("已核对") } },
      { method: "turn/completed", params: { threadId: "N", turn: { status: "completed" } } },
    ]);
  });
  await input.press("Enter");
  await page.getByText("已核对", { exact: true }).waitFor();
  assert.deepEqual(requests, [{ text: "开一个新会话" }, { text: "开一个新会话" }, { text: "开一个新会话", requestId: "first" }]);
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 375);
});

test("phone can browse examples, search and reject a wrong token", async t => {
  const page = await open(t, 375);
  assert.equal(await page.getByRole("log").count(), 0);
  await button(page, "浏览示例").click();
  await button(page, "打开会话列表").click();
  const search = page.getByRole("searchbox");
  await search.fill("不存在的会话");
  await page.getByText("没有匹配的会话").waitFor();
  await search.fill("");
  await page.keyboard.press("Escape");
  assert.ok(await page.getByRole("log").locator("pre").first().evaluate(pre => pre.scrollWidth <= pre.clientWidth));
  await button(page, "返回登录").click();
  await page.getByLabel("访问令牌", { exact: true }).fill("wrong");
  await button(page, "连接本机").click();
  await page.getByRole("alert").filter({ hasText: "令牌" }).waitFor();
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 375);
  assert.equal(await page.getByLabel("访问令牌", { exact: true }).evaluate(i => i === document.activeElement), true);
});

test("LAN login identifies the proxy and warns about HTTP before entry", async t => {
  const page = await open(t, 375, true);
  await button(page, "连接代理").waitFor();
  assert.match(await page.locator("#hint").innerText(), /未加密/);
  await button(page, "查看指引").click();
  const guide = await page.getByRole("dialog").innerText();
  assert.match(guide, /局域网/);
  assert.match(guide, /SessionHub bearer token/);
  assert.equal(await page.evaluate(() => document.body.scrollWidth), 375);
});

test("copying on LAN HTTP uses only the requested plain text and reports a denied copy", async t => {
  const page = await open(t, 375, true);
  await button(page, "浏览示例").click();
  assert.equal(await page.evaluate(() => typeof navigator.clipboard), "undefined");
  await page.evaluate(() => {
    window.copies = [];
    document.execCommand = command => {
      const field = document.activeElement;
      window.copies.push([command, field.value.slice(field.selectionStart, field.selectionEnd)]);
      return window.copies.length < 3;
    };
  });
  const source = await page.locator("#log pre").first().textContent();
  await button(page, "复制代码").first().click();
  assert.deepEqual(await page.evaluate(() => window.copies), [["copy", source]]);
  await button(page, "复制回复").click();
  const response = await page.evaluate(() => window.copies[1][1]);
  assert.ok(response.includes(source) && response.includes("同一个请求 ID"));
  assert.equal(await page.locator("#toast").textContent(), "已复制");
  await button(page, "复制回复").click();
  assert.match(await page.locator("#toast").textContent(), /手动复制/);
  assert.equal(await page.locator("textarea").count(), 1);
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 375);
});

test("unified login offers email codes only when enabled and explains expired codes", async t => {
  const page = await open(t, 375);
  const headers = { "X-SessionHub-Mode": "unified" };
  await page.route("**/api/v1/browser-session", route => route.fulfill({
    headers, status: route.request().method() === "GET" ? 204 : 401,
  }));
  const submit = button(page, "连接统一后端");
  await page.reload();
  await submit.waitFor();
  assert.doesNotMatch(await page.locator("#connect").innerText(), /邮件登录/);

  headers["X-SessionHub-Mail-Login"] = "enabled";
  await page.reload();
  await submit.waitFor();
  assert.match(await page.locator("#connect label").innerText(), /令牌.*邮件登录码/);
  assert.match(await page.locator("#hint").innerText(), /1 小时/);
  await button(page, "查看指引").click();
  const guide = await page.getByRole("dialog").innerText();
  assert.match(guide, /SESSIONHUB_TOKEN/);
  assert.match(guide, /10 分钟.*一次/);
  await button(page, "关闭").click();
  await page.locator("#token").fill("SHM-0123456789abcdefghijklmn");
  await submit.click();
  await page.getByRole("alert").filter({ hasText: /登录码.*过期.*网页令牌/ }).waitFor();
  assert.equal(await page.locator("#token").inputValue(), "");
  assert.equal(await page.evaluate(() => document.body.scrollWidth), 375);
  await page.locator("#token").fill("wrong-web-token");
  await submit.click();
  await page.getByRole("alert").filter({ hasText: /访问令牌无效/ }).waitFor();
});

test("unified login distinguishes a persistent email key from the browser session", async t => {
  const page = await open(t, 375);
  const headers = { "X-SessionHub-Mode": "unified", "X-SessionHub-Mail-Login": "persistent" };
  await page.route("**/api/v1/browser-session", route => route.fulfill({
    headers, status: route.request().method() === "GET" ? 204 : 401,
  }));
  const submit = button(page, "连接统一后端");
  await page.reload();
  await submit.waitFor();
  assert.match(await page.locator("#connect label").innerText(), /邮件.*密钥/);
  assert.match(await page.locator("#hint").innerText(), /7 天/);
  await button(page, "查看指引").click();
  const guide = await page.getByRole("dialog").innerText();
  assert.match(guide, /SHK-.*更换/);
  assert.match(guide, /启用.*邮件/);
  assert.match(guide, /重启.*重新登录/);
  const transient = /一次性|10 分钟|1 小时/;
  assert.doesNotMatch(guide, transient);
  await button(page, "关闭").click();
  const input = page.locator("#token");
  await input.fill("SHM-0123456789abcdefghijklmn");
  await submit.click();
  await page.getByRole("alert").filter({ hasText: /SHK-/ }).waitFor();
  assert.doesNotMatch(await page.locator("#loginNotice").innerText(), /最新启动邮件/);
  assert.doesNotMatch(await page.locator("#loginPage").innerText(), transient);
  await input.fill("SHK-wrong-key");
  await submit.click();
  await page.getByRole("alert").filter({ hasText: /密钥无效/ }).waitFor();
  assert.equal(await input.inputValue(), "");
  assert.doesNotMatch(await page.locator("#loginPage").innerText(), transient);
  assert.equal(await page.evaluate(() => document.body.scrollWidth), 375);
  await button(page, "浏览示例").click();
  await button(page, "打开会话列表").click();
  await button(page, "如何连接").click();
  assert.doesNotMatch(await page.getByRole("dialog").innerText(), transient);
});

test("expired unified login updates mail hints without clearing input or restoring access", async t => {
  const page = await open(t);
  const replies = Promise.withResolvers();
  const headers = { "X-SessionHub-Mode": "unified", "X-SessionHub-Mail-Login": "enabled" };
  let expired = false;
  let reads = 0;
  await page.route("**/api/v1/browser-session", async route => {
    const method = route.request().method();
    if (expired && method === "GET") {
      assert.equal(route.request().headers().authorization, undefined);
      await replies.promise;
      // Another tab may already have signed in. This is a hints-only request.
      return route.fulfill({ headers, json: { connected: true } });
    }
    return route.fulfill({ headers, status: method === "GET" ? 204 : 200 });
  });
  await page.route("**/api/v1/projects", route => route.fulfill({ json: { projects: [], proxies: [] } }));
  await page.route("**/api/v1/sessions", route => {
    reads++;
    return route.fulfill(expired ? { status: 401, json: {} } : { json: { sessions: [], proxies: [] } });
  });
  await page.reload();
  const input = page.locator("#token");
  await input.fill("SHM-test");
  await button(page, "连接统一后端").click();
  const refresh = button(page, "刷新会话列表");
  await refresh.waitFor();
  expired = true;
  headers["X-SessionHub-Mail-Login"] = "persistent";
  await refresh.click();
  await input.fill("SHK-partial");
  replies.resolve();
  await page.locator("#hint").filter({ hasText: /重复使用/ }).waitFor();
  assert.equal(await input.inputValue(), "SHK-partial");
  assert.match(await page.locator("#loginNotice").innerText(), /登录已失效/);
  assert.equal(reads, 2);
  await button(page, "查看指引").click();
  assert.match(await page.getByRole("dialog").innerText(), /SHK-/);
});

test("email login retries just the session list after exchanging a single-use code", async t => {
  const page = await open(t, 375, true);
  const code = "SHM-0123456789abcdefghijklmn";
  const requests = [];
  let reads = 0;
  await page.route("**/api/v1/**", route => {
    const req = route.request();
    const path = new URL(req.url()).pathname;
    assert.equal(req.headers()["x-sessionhub"], "web");
    if (path === "/api/v1/projects") return route.fallback();
    requests.push([req.method(), req.url().includes(code), path, req.headers().authorization]);
    if (path === "/api/v1/browser-session") {
      if (req.method() === "DELETE") return route.fulfill({ status: 204 });
      return route.fulfill({ json: { connected: true } });
    }
    if (++reads === 1) return route.abort();
    return route.fulfill({ json: { sessions: [], nextCursor: null } });
  });
  await page.getByLabel("访问令牌", { exact: true }).fill(code);
  await button(page, "连接代理").click();
  await page.getByRole("alert").filter({ hasText: "无法连接" }).waitFor();
  await button(page, "重试加载").click();
  await page.getByText(/尚未配置可新建会话的项目/).waitFor();
  assert.deepEqual(requests, [
    ["POST", false, "/api/v1/browser-session", "Bearer " + code],
    ["GET", false, "/api/v1/sessions", undefined],
    ["GET", false, "/api/v1/sessions", undefined],
  ]);
  assert.equal(await page.locator("#token").inputValue(), "");
  assert.deepEqual(await page.evaluate(() => [localStorage.length, sessionStorage.length]), [0, 0]);
  await button(page, "打开会话列表").click();
  const refresh = page.waitForResponse("**/api/v1/sessions");
  await button(page, "刷新会话列表").click();
  await refresh;
  const logout = page.waitForRequest("**/api/v1/browser-session");
  await button(page, "断开连接").click();
  const request = await logout;
  assert.equal(request.method(), "DELETE");
  assert.equal(request.headers().authorization, undefined);
  await button(page, "连接代理").waitFor();
});

test("an expired email code is clearly distinguished from an ordinary wrong token", async t => {
  const page = await open(t);
  await page.getByLabel("访问令牌", { exact: true }).fill("SHM-0123456789abcdefghijklmn");
  await button(page, "连接本机").click();
  const alert = page.getByRole("alert");
  await alert.waitFor();
  assert.match(await alert.innerText(), /登录码.*过期/);
});

test("a stalled list after email login can be retried without consuming the code twice", async t => {
  const page = await open(t);
  await page.clock.install();
  let exchanges = 0, lists = 0;
  await page.route("**/api/v1/projects", route => route.fulfill({ json: { projects: [] } }));
  await page.route("**/api/v1/browser-session", route => {
    exchanges++;
    return route.fulfill({ json: { connected: true } });
  });
  await page.route("**/api/v1/sessions", route => {
    if (++lists === 1) return;
    return route.fulfill({ json: { sessions: [], nextCursor: null } });
  });
  const list = page.waitForRequest("**/api/v1/sessions");
  const input = page.getByLabel("访问令牌", { exact: true });
  const code = "SHM-0123456789abcdefghijklmn";
  await input.fill(code);
  await button(page, "连接本机").click();
  await list;
  await page.clock.fastForward(70000);
  await page.getByRole("alert").filter({ hasText: "超时" }).waitFor();
  assert.equal(await input.inputValue(), "");
  await button(page, "重试加载").click();
  await page.getByText(/尚未配置可新建会话的项目/).waitFor();
  assert.equal(exchanges, 1);
  assert.equal(lists, 2);
});

test("reload restores a later page by native ID, never the unsent text or an empty project", async t => {
  const page = await open(t);
  await connect(page, "codex");
  await button(page, "加载更多会话").click();
  await page.getByRole("button", { name: /测试会话 B/ }).click();
  await page.getByText("问题 B", { exact: true }).waitFor();
  await page.locator("#message").fill("未发的内容不落盘");
  await button(page, "新建会话").click();
  await page.getByText("新建独立会话", { exact: true }).first().waitFor();
  await page.locator("#message").fill("新会话也不保存");
  await page.reload();
  await page.getByText("问题 B", { exact: true }).waitFor();
  assert.equal(await page.locator("#message").inputValue(), "");
  assert.match(await page.locator("nav [aria-current]").innerText(), /测试会话 B/);
  assert.deepEqual(await page.evaluate(() => [Object.values(localStorage), Object.values(sessionStorage)]), [["B"], []]);
  await button(page, "断开连接").click();
  await button(page, "连接本机").waitFor();
  assert.deepEqual(await page.evaluate(() => Object.values(localStorage)), []);
  await login(page);
  await page.getByText("问题 A", { exact: true }).waitFor();
});

test("restore ignores a vanished thread and never uses a saved ID as a direct history URL", async t => {
  const page = await open(t);
  await connect(page, "dsh");
  const stored = await page.evaluate(() => Object.values(localStorage));
  assert.deepEqual(stored, ["A"]);
  let requestedMissing = false;
  await page.route("**/A/history*", route => { requestedMissing = true; return route.abort(); });
  await page.route("**/api/v1/sessions", route => route.fulfill({
    json: { sessions: [topic("B", "dsh")], nextCursor: null },
  }));
  await page.reload();
  await page.getByText("问题 B", { exact: true }).waitFor();
  assert.equal(requestedMissing, false);
  assert.deepEqual(await page.evaluate(() => Object.values(localStorage)), ["B"]);
});

test("unavailable browser storage does not block reading or switching chats", async t => {
  const page = await open(t);
  await page.addInitScript(() => Object.defineProperty(window, "localStorage", {
    get() { throw new DOMException("Storage denied", "SecurityError"); },
  }));
  await page.reload();
  await connect(page, "codex");
  await button(page, "加载更多会话").click();
  await page.getByRole("button", { name: /测试会话 B/ }).click();
  await page.getByText("问题 B", { exact: true }).waitFor();
  await page.reload();
  await page.getByText("问题 A", { exact: true }).waitFor();
});

test("Codex reports only native model and effort, with no switches or send overrides", async t => {
  const page = await open(t);
  const posts = [];
  await connect(page, "codex", route => {
    posts.push(route.request().postDataJSON());
    return stream(route, [
      { ...accepted, model: "new-native-model", reasoningEffort: "high" },
      { method: "item/completed", params: { threadId: "A", item: reply("原生设置") } }, completed,
    ]);
  });
  const toolbar = page.locator(".toolbar");
  assert.match(await toolbar.innerText(), /模型未知/);
  assert.doesNotMatch(await toolbar.innerText(), /test/);
  await page.route("**/api/v1/sessions", route => route.fulfill({ json: {
    sessions: [{ ...topic("A", "codex"), model: "native-" + "x".repeat(90), reasoningEffort: "medium" }], nextCursor: null,
  } }));
  await button(page, "刷新会话列表").click();
  await toolbar.getByText("Medium", { exact: true }).waitFor();
  await page.setViewportSize({ width: 320, height: 680 });
  assert.match(await toolbar.innerText(), /native-x/);
  assert.equal(await toolbar.locator("button, select, input, [role=button]").count(), 1);
  assert.equal(await page.evaluate(() => document.body.scrollWidth), 320);
  assert.ok(await button(page, "发送消息").isVisible());
  await button(page, "会话详情").click();
  assert.match(await page.getByRole("dialog").innerText(), /模型[^]*native-x{90}[^]*推理强度[^]*medium/i);
  await button(page, "关闭").click();
  await page.locator("#message").fill("继续");
  await page.locator("#message").press("Enter");
  await page.getByText("原生设置", { exact: true }).waitFor();
  assert.match(await toolbar.innerText(), /new-native-model[^]*High/);
  assert.deepEqual(posts, [{ text: "继续", approvals: true, activity: true, recovery: true }]);
});

test("new Codex session displays confirmed model only, missing effort never guesses a default", async t => {
  const page = await open(t);
  await connect(page, "codex");
  await page.route("**/api/v1/projects/independent/sessions", route => {
    assert.deepEqual(route.request().postDataJSON(), { text: "hi", approvals: true, activity: true, recovery: true });
    return stream(route, [
      { type: "session.created", sessionId: "fresh", cwd: independentCwd, independent: true, model: "configured-model" },
      { type: "turn.accepted", sessionId: "fresh", model: "configured-model" },
      { method: "item/completed", params: { threadId: "fresh", item: reply("你好") } },
      { method: "turn/completed", params: { threadId: "fresh", turn: { status: "completed" } } },
    ]);
  });
  await button(page, "新建会话").click();
  const toolbar = page.locator(".toolbar");
  assert.doesNotMatch(await toolbar.innerText(), /configured-model/);
  await page.locator("#message").fill("hi");
  await page.locator("#message").press("Enter");
  await page.getByText("你好", { exact: true }).waitFor();
  assert.match(await toolbar.innerText(), /configured-model[^]*强度未知/);
  assert.deepEqual(await page.evaluate(() => Object.values(localStorage)), ["fresh"]);
});

test("DSH toolbar never invents a Codex model", async t => {
  const page = await open(t);
  await connect(page, "dsh");
  assert.match(await page.locator(".toolbar").innerText(), /DSH/);
  assert.doesNotMatch(await page.locator(".toolbar").innerText(), /Codex|模型|强度/);
});

test("DSH opens a nonempty primary chat first and keeps child histories read-only across reload", async t => {
  const page = await open(t);
  const rows = [
    { ...topic("empty", "dsh"), blank: true },
    { ...topic("child", "dsh"), readOnly: true },
    topic("parent", "dsh"),
  ];
  let requests = 0;
  await page.route("**/api/v1/sessions", r => r.fulfill({ json: { sessions: rows } }));
  await page.route("**/api/v1/sessions/*/messages", r => { requests++; return r.abort(); });
  await page.route("**/api/v1/sessions/*/history*", r => {
    const sessionId = new URL(r.request().url()).pathname.split("/")[4];
    return r.fulfill({ json: { sessionId, turns: sessionId === "empty" ? [] : [
      { id: "dsh-1", status: "completed", items: [reply("记录 " + sessionId)] },
    ] } });
  });
  await login(page);
  await page.getByText("记录 parent", { exact: true }).waitFor();
  assert.equal(await page.locator("nav .row").count(), 3);
  const child = page.locator("nav .row").filter({ hasText: "测试会话 child" });
  assert.match(await child.innerText(), /子会话/);
  await child.click();
  const input = page.locator("#message");
  for (const reload of [false, true]) {
    if (reload) await page.reload();
    await page.getByText("记录 child", { exact: true }).waitFor();
    assert.ok(await input.isDisabled());
    assert.match(await input.getAttribute("placeholder"), /只读/);
    assert.ok(await button(page, "发送消息").isDisabled());
  }
  await page.locator("nav .row").filter({ hasText: "测试会话 empty" }).click();
  await page.getByText("暂无文字消息").waitFor();
  assert.ok(await input.isEnabled());
  assert.equal(requests, 0);
});

test("DSH explains unavailable child history and keeps other chats usable", async t => {
  const page = await open(t);
  const rows = [{ ...topic("child", "dsh"), readOnly: true }, topic("parent", "dsh")];
  await page.route("**/api/v1/sessions", r => r.fulfill({ json: { sessions: rows } }));
  await page.route("**/parent/history*", r => r.fulfill({ json: {
    sessionId: "parent", turns: [{ id: "dsh-1", status: "completed", items: [reply("父会话记录")] }],
  } }));
  await page.route("**/child/history*", r => r.fulfill({
    status: 502, json: { code: "subagent_unavailable", error: "native diagnostic" },
  }));
  await login(page);
  const parent = page.getByText("父会话记录", { exact: true });
  await parent.waitFor();
  await page.locator("nav .row").filter({ hasText: "测试会话 child" }).click();
  await page.locator("#notice").waitFor();
  assert.match(await page.locator("#notice").innerText(), /DSH.*子会话.*父会话/);
  assert.doesNotMatch(await page.getByRole("log").innerText(), /刷新|暂无文字消息/);
  assert.ok(await page.locator("#message").isDisabled());
  await page.locator("nav .row").filter({ hasText: "测试会话 parent" }).click();
  await parent.waitFor();
  assert.ok(await page.locator("#notice").isHidden());
  assert.ok(await page.locator("#message").isEnabled());
});

test("DSH keeps an old format session visible until native migration is complete", async t => {
  const page = await open(t);
  await connect(page, "dsh");
  const input = page.locator("#message");
  await input.fill("保留当前输入");
  const entry = { ...topic("A", "dsh"), requiresMigration: true };
  await page.route("**/api/v1/sessions", r => r.fulfill({ json: { sessions: [entry] } }));
  await button(page, "刷新会话列表").click();
  await page.waitForFunction(() => !document.querySelector("#reloadList").disabled);
  assert.ok(await input.isDisabled());
  assert.match(await input.getAttribute("placeholder"), /DSH.*升级/);
  assert.match(await page.locator("footer").innerText(), /DSH.*升级/);
  assert.ok(await page.getByText("问题 A", { exact: true }).isVisible());
  delete entry.requiresMigration;
  await button(page, "刷新会话列表").click();
  await page.waitForFunction(() => !document.querySelector("#reloadList").disabled);
  assert.ok(await input.isEnabled());
  assert.equal(await input.inputValue(), "保留当前输入");
  assert.doesNotMatch(await page.locator("footer").innerText(), /DSH.*升级/);
});

test("DSH retries an unreadable old history once after native migration", async t => {
  const page = await open(t);
  let old = true, reads = 0;
  await page.route("**/api/v1/sessions", r => r.fulfill({ json: {
    sessions: [{ ...topic("A", "dsh"), requiresMigration: old }],
  } }));
  await page.route("**/A/history*", r => {
    reads++;
    if (old) return r.fulfill({ status: 502, json: { error: "旧记录不可用" } });
    return r.fulfill({ json: { sessionId: "A", turns: [{ id: "1", items: [reply("已升级")] }] } });
  });
  await login(page);
  await page.getByText("旧记录不可用").waitFor();
  old = false;
  await button(page, "刷新会话列表").click();
  await page.getByText("已升级").waitFor();
  assert.ok(await page.locator("#message").isEnabled());
  assert.ok(await page.locator("#notice").isHidden());
  assert.equal(reads, 2);
});

test("DSH uses selected history metadata when the session list contains only cached hints", async t => {
  const page = await open(t);
  await connect(page, "dsh");
  await page.route("**/A/history*", r => r.fulfill({ json: {
    sessionId: "A", model: "history-model", reasoningEffort: "low", modelProvider: "native-provider",
    turns: [{ id: "dsh-1", status: "completed", items: [reply("按需读取")] }],
  } }));
  await button(page, "刷新对话").click();
  await page.getByText("按需读取", { exact: true }).waitFor();
  await button(page, "刷新会话列表").click();
  await page.waitForFunction(() => !document.querySelector("#reloadList").disabled);
  assert.match(await page.locator(".toolbar").innerText(), /history-model[^]*Low/);
  await button(page, "会话详情").click();
  assert.match(await page.getByRole("dialog").innerText(), /native-provider/);
  await button(page, "关闭").click();
  await button(page, "加载更多会话").click();
  await page.locator("nav .row").filter({ hasText: "测试会话 B" }).click();
  await page.getByText("问题 B", { exact: true }).waitFor();
  assert.doesNotMatch(await page.locator(".toolbar").innerText(), /history-model|Low/);
});

test("DSH keeps authoritative model details across pagination and stale list references", async t => {
  const page = await open(t);
  const cached = { ...topic("A", "dsh"), model: "older", reasoningEffort: "low" };
  await page.route("**/api/v1/sessions*", r => r.fulfill({ json: new URL(r.request().url()).search
    ? { sessions: [topic("B", "dsh")] } : { sessions: [cached], nextCursor: "two" } }));
  await page.route("**/A/history*", r => r.fulfill({ json: {
    sessionId: "A", model: "actual", reasoningEffort: "high", modelProvider: "native-provider",
    modelSeq: 42, turns: [{ id: "1", items: [reply("已加载")] }],
  } }));
  await login(page);
  await page.getByText("已加载").waitFor();
  await button(page, "加载更多会话").click();
  await page.getByText("测试会话 B", { exact: true }).waitFor();
  assert.match(await page.locator(".toolbar").innerText(), /actual[^]*High/);
  await button(page, "刷新会话列表").click();
  await page.getByText("测试会话 B", { exact: true }).waitFor({ state: "hidden" });
  assert.match(await page.locator(".toolbar").innerText(), /actual[^]*High/);
  await button(page, "会话详情").click();
  assert.match(await page.getByRole("dialog").innerText(), /native-provider/);
});

test("DSH refreshes the new session model even when the sidebar is unavailable", async t => {
  const page = await open(t);
  await page.clock.install();
  const project = { id: "p", name: "新项目", cwd: "/tmp/新项目", agent: "dsh" };
  const turns = [];
  await page.route("**/api/v1/projects", r => r.fulfill({ json: { projects: [project] } }));
  await page.route("**/api/v1/sessions", r => turns.length
    ? r.fulfill({ status: 502, json: { error: "暂时无法读取列表" } })
    : r.fulfill({ json: { sessions: [] } }));
  await page.route("**/N/history*", r => {
    const params = new URL(r.request().url()).searchParams;
    if (params.get("view") !== "messages") return r.abort();
    const compact = !params.has("model");
    const info = compact ? {} : { model: "from-history", modelSeq: 9 };
    return r.fulfill({ json: { sessionId: "N", turns, ...info } });
  });
  await page.route("**/projects/p/sessions", r => {
    turns.push({ id: "dsh-1", status: "completed", items: [
      { ...user("新建"), requestId: "first" }, reply("新会话完成"),
    ] });
    return stream(r, [
      { type: "session.created", sessionId: "N", cwd: project.cwd, requestId: "first" },
      { type: "turn.accepted", sessionId: "N", requestId: "first" },
      { method: "item/completed", params: { threadId: "N", item: reply("新会话完成") } },
      { method: "turn/completed", params: { threadId: "N", turn: { id: "dsh-1", status: "completed" } } },
    ]);
  });
  await login(page);
  await button(page, "在 新项目 新建会话").click();
  const input = page.locator("#message");
  await input.fill("新建");
  await input.press("Enter");
  await page.getByText("已完成", { exact: true }).waitFor();
  await input.fill("下一条");
  await page.clock.fastForward(9000);
  await page.getByText("from-history", { exact: true }).waitFor();
  assert.equal(await input.inputValue(), "下一条");
  assert.equal(await page.getByText("新会话完成", { exact: true }).count(), 1);
});

for (const slow of ["history", "list"]) {
  test("DSH ignores older model metadata from delayed " + slow, async t => {
    const page = await open(t);
    await connect(page, "dsh");
    const older = { modelSeq: 41, model: "stale", reasoningEffort: "low" };
    const newer = { modelSeq: 42, model: "current", reasoningEffort: "high" };
    const gate = Promise.withResolvers();
    await page.route("**/api/v1/sessions", async r => {
      if (slow === "list") await gate.promise;
      return r.fulfill({ json: { sessions: [{
        ...topic("A", "dsh"), ...(slow === "list" ? older : newer),
      }] } });
    });
    await page.route("**/A/history*", async r => {
      if (slow === "history") await gate.promise;
      return r.fulfill({ json: {
        sessionId: "A", ...(slow === "history" ? older : newer),
        turns: [{ id: "1", items: [reply("刷新完成")] }],
      } });
    });
    const list = button(page, "刷新会话列表"), history = button(page, "刷新对话");
    const started = page.waitForRequest(slow === "history" ? "**/A/history*" : "**/api/v1/sessions");
    await (slow === "history" ? history : list).click();
    await started;
    await (slow === "history" ? list : history).click();
    await page.locator(".toolbar").getByText("current", { exact: true }).waitFor();
    gate.resolve();
    await page.waitForFunction(() => !document.querySelector("#reload").disabled && !document.querySelector("#reloadList").disabled);
    assert.match(await page.locator(".toolbar").innerText(), /current[^]*High/);
    assert.ok(await page.getByText("刷新完成").isVisible());
  });
}

test("DSH updates its model on new desktop messages even with a cached list", async t => {
  const page = await open(t);
  await page.clock.install();
  let round = 1, lookups = 0;
  const turns = [{ id: "dsh-1", status: "completed", items: [reply("第一次回复")] }];
  await page.route("**/api/v1/sessions", r => r.fulfill({ json: {
    sessions: [{ ...topic("A", "dsh"), updatedAt: round }],
  } }));
  await page.route("**/A/history*", r => {
    const params = new URL(r.request().url()).searchParams;
    if (params.get("view") !== "messages") return r.abort();
    const compact = !params.has("model");
    if (!compact) lookups++;
    const info = round === 1 ? { model: "first", reasoningEffort: "low" } : { model: "second" };
    return r.fulfill({ json: { sessionId: "A", turns, ...(!compact && { ...info, modelSeq: round }) } });
  });
  await login(page);
  await page.getByText("第一次回复").waitFor();
  round++;
  turns.unshift({ id: "dsh-2", status: "completed", items: [reply("来自桌面")] });
  await page.clock.fastForward(9000);
  await page.getByText("来自桌面").waitFor();
  await page.getByText("second", { exact: true }).waitFor();
  assert.ok(await page.locator("#effort").isHidden());
  const next = page.waitForResponse("**/A/history*");
  await page.clock.fastForward(9000);
  await next;
  assert.equal(lookups, 2);
});

for (const [agent, name] of [["dsh", "DSH"], ["codex", "Codex"]]) {
  test(name + " tab identifies the assistant only while connected", async t => {
    const page = await open(t);
    assert.equal(await page.title(), "SessionHub");
    await connect(page, agent);
    assert.equal(await page.title(), name + " · SessionHub");
    await page.evaluate(() => { location.hash = "/examples"; });
    await button(page, "返回登录").waitFor();
    assert.equal(await page.title(), "SessionHub");
    await button(page, "返回登录").click();
    await page.getByText("问题 A", { exact: true }).waitFor();
    assert.equal(await page.title(), name + " · SessionHub");
    await button(page, "断开连接").click();
    await button(page, "连接本机").waitFor();
    assert.equal(await page.title(), "SessionHub");
  });
}

test("DSH shows the recorded model and optional effort without offering switches", async t => {
  const page = await open(t, 375);
  await connect(page, "dsh");
  const current = { ...topic("A", "dsh"), model: "dsh-model-test", reasoningEffort: "high" };
  await page.route("**/api/v1/sessions", route => route.fulfill({ json: { sessions: [current] } }));
  const refresh = async () => {
    await button(page, "打开会话列表").click();
    await button(page, "刷新会话列表").click();
    await page.keyboard.press("Escape");
  };
  await refresh();
  await page.locator("#model").waitFor();
  assert.equal(await page.locator("#model").innerText(), current.model);
  assert.equal(await page.locator("#effort").innerText(), "High");
  assert.equal(await page.locator(".toolbar button:not(#send), .toolbar select").count(), 0);
  assert.equal(await page.evaluate(() => document.body.scrollWidth), 375);
  await button(page, "会话详情").click();
  const details = page.getByRole("dialog");
  assert.match(await details.innerText(), /上次使用的模型[^]*dsh-model-test[^]*上次推理强度[^]*high/);
  await button(page, "关闭").click();
  delete current.reasoningEffort;
  await refresh();
  await page.locator("#effort").waitFor({ state: "hidden" });
  assert.equal(await page.locator("#model").innerText(), current.model);
});

test("DSH explains the wait for the complete response after acceptance", async t => {
  const page = await open(t);
  await connect(page, "dsh");
  await page.evaluate(() => {
    const fetch = window.fetch;
    window.fetch = (url, init) => {
      if (!url.endsWith("/A/messages")) return fetch(url, init);
      const { requestId } = JSON.parse(init.body);
      return new Response(new ReadableStream({
        start(controller) {
          const emit = event => controller.enqueue(new TextEncoder().encode(JSON.stringify(event) + "\n"));
          emit({ type: "turn.accepted", requestId, sessionId: "A" });
          window.finishDSH = () => {
            emit({ method: "item/completed", params: { threadId: "A", item: { type: "agentMessage", text: "完整回答" } } });
            emit({ method: "turn/completed", params: { threadId: "A", turn: { id: "dsh-2", status: "completed" } } });
            controller.close();
          };
        },
      }));
    };
  });
  await page.locator("#message").fill("等回复");
  await button(page, "发送消息").click();
  await page.getByText("已接受", { exact: true }).waitFor();
  assert.match(await page.getByRole("log").innerText(), /等待 DSH 返回完整回复/);
  await page.evaluate(() => window.finishDSH());
  await page.getByText("完整回答", { exact: true }).waitFor();
  assert.doesNotMatch(await page.getByRole("log").innerText(), /等待 DSH/);
  assert.equal(await page.getByText("完整回答", { exact: true }).count(), 1);
});

test("live sync merges desktop turns, preserves older pages, updates model and respects scroll", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex");
  await button(page, "加载更早的消息").click();
  await page.getByText("最早的问题").waitFor();
  await button(page, "加载更多会话").click();
  await page.getByRole("navigation").getByText("测试会话 B").waitFor();
  const input = page.locator("#message");
  await input.fill("还没写完");
  let active = true;
  const old = { id: "t1", status: "completed", items: [user("问题 A"), reply("回复 A <b>原文</b>")] };
  const fresh = { ...topic("A", "codex"), model: "desktop-model", reasoningEffort: "high" };
  await page.route("**/api/v1/sessions*", route => route.fulfill({ json: {
    sessions: [topic("C", "codex"), fresh], nextCursor: "later",
  } }));
  await page.route("**/A/history*", route => route.fulfill({ json: {
    sessionId: "A", nextCursor: "older+", turns: [
      { id: "desktop", status: active ? "inProgress" : "completed",
        items: [user("桌面追问"), reply("很长的正文\n".repeat(90) + (active ? "第一段" : "桌面完成"))] },
      old,
    ],
  } }));
  await page.clock.fastForward(9000);
  await page.getByText("桌面追问").waitFor();
  await page.getByText("本轮尚未结束").waitFor();
  await page.locator(".toolbar").getByText("desktop-model").waitFor();
  assert.ok(await page.getByRole("navigation").getByText("测试会话 B").isVisible());
  assert.ok(await page.getByRole("navigation").getByText("测试会话 C").isVisible());
  assert.ok(await page.evaluate(() => {
    const box = document.querySelector("#scroll");
    return box.scrollTop > 0 && box.scrollHeight - box.scrollTop - box.clientHeight < 2;
  }));
  await page.locator("#scroll").evaluate(e => { e.scrollTop = 12; });
  active = false;
  await page.clock.fastForward(3600);
  await page.getByText(/桌面完成/).waitFor();
  assert.equal(await page.locator("#scroll").evaluate(e => e.scrollTop), 12);
  assert.equal(await page.getByText("桌面追问").count(), 1);
  assert.equal(await page.getByText("本轮尚未结束").count(), 0);
  assert.ok(await page.getByText("最早的问题").isVisible());
  assert.ok(await button(page, "加载更早的消息").isHidden());
  assert.equal(await input.inputValue(), "还没写完");
  assert.ok(await input.evaluate(e => document.activeElement === e));
  assert.ok(await button(page, "发送消息").isEnabled());
});

test("sync respects a reader who has moved before the browser delivers the scroll event", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex");
  const turns = [{ id: "t1", status: "completed", items: [user("问题 A"), reply("较长的回答\n".repeat(75))] }];
  await page.route("**/A/history*", r => r.fulfill({ json: { sessionId: "A", turns } }));
  await button(page, "刷新对话").click();
  await page.getByText(/较长的回答/).waitFor();
  const scroll = page.locator("#scroll");
  assert.ok(await scroll.evaluate(el => el.scrollTop > 100));
  await scroll.evaluate(el => {
    // The DOM has the new scrollTop immediately. Delivery to React may
    // follow the next history update, so withhold this one notification.
    el.addEventListener("scroll", e => e.stopImmediatePropagation(), { capture: true, once: true });
    el.scrollTop = 23;
  });
  turns.unshift({ id: "t2", status: "completed", items: [reply("刚到达的桌面消息")] });
  await page.clock.fastForward(9000);
  await page.getByText("刚到达的桌面消息").waitFor();
  assert.equal(await scroll.evaluate(el => el.scrollTop), 23);
});

test("a slow automatic read never blocks composing and cannot overwrite another chat", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex");
  await button(page, "加载更多会话").click();
  await page.getByRole("navigation").getByText("测试会话 B").waitFor();
  let stalled;
  await page.route("**/A/history*", route => { stalled = route; });
  const poll = page.waitForRequest("**/A/history*");
  await page.clock.fastForward(9000);
  await poll;
  await page.locator("#message").fill("下一条");
  assert.ok(await button(page, "发送消息").isEnabled());
  await page.getByRole("button", { name: /测试会话 B/ }).click();
  await page.getByText("问题 B", { exact: true }).waitFor();
  await stalled.fulfill({ json: {
    sessionId: "A", turns: [{ id: "late", items: [reply("上个会话的旧响应")] }],
  } }).catch(() => {});
  assert.equal(await page.getByText("上个会话的旧响应").count(), 0);
  assert.match(await page.locator("#title").innerText(), /测试会话 B/);
  assert.equal(await page.locator("#message").inputValue(), "");
});

test("foreground sync pauses while hidden and expires login on a rejected poll", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "dsh");
  const visible = hidden => page.evaluate(value => {
    Object.defineProperty(document, "hidden", { configurable: true, value });
    document.dispatchEvent(new Event("visibilitychange"));
  }, hidden);
  let reads = 0;
  await page.route("**/A/history*", route => { reads++; return route.fulfill({ status: 401, json: {} }); });
  await visible(true);
  await page.clock.fastForward(80000);
  assert.equal(reads, 0);
  await visible(false);
  await page.getByRole("alert").filter({ hasText: "登录已失效" }).waitFor();
  await page.clock.fastForward(80000);
  assert.equal(reads, 1);
});

test("automatic list sync discovers the first desktop chat in an empty workspace", async t => {
  const page = await open(t);
  await page.clock.install();
  let chats = [];
  await page.route("**/api/v1/sessions*", route => route.fulfill({ json: { sessions: chats } }));
  await page.route("**/A/history*", route => route.fulfill({ json: {
    sessionId: "A", turns: [{ id: "external", status: "completed", items: [user("来自桌面")] }],
  } }));
  await login(page);
  await button(page, "选择助手").waitFor();
  chats = [topic("A", "codex")];
  await page.clock.fastForward(26000);
  await page.getByText("来自桌面", { exact: true }).waitFor();
  assert.equal(await page.getByText("来自桌面", { exact: true }).count(), 1);
});

test("sync restores pagination when an initially empty chat acquires several desktop turns", async t => {
  const page = await open(t);
  await page.clock.install();
  await page.route("**/api/v1/sessions", route => route.fulfill({ json: { sessions: [topic("A", "codex")] } }));
  let newTurns = [];
  await page.route("**/A/history*", route => {
    const params = new URL(route.request().url()).searchParams;
    const older = params.has("cursor");
    return route.fulfill({ json: {
      sessionId: "A", nextCursor: newTurns.length && !older ? "t0" : null,
      turns: older ? [{ id: "t0", items: [user("最初")] }] : newTurns,
    } });
  });
  await login(page);
  await page.getByText("暂无文字消息").waitFor();
  newTurns = [3, 2, 1].map(i => ({ id: "t" + i, status: "completed", items: [user("新增 " + i)] }));
  await page.clock.fastForward(9000);
  await page.getByText("新增 3").waitFor();
  await button(page, "加载更早的消息").click();
  await page.getByText("最初", { exact: true }).waitFor();
  assert.match(await page.locator("#log").innerText(), /最初[^]*新增 1[^]*新增 2[^]*新增 3/);
});

test("a missing thread can be removed from the list even when its history stops working", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "dsh");
  await page.locator("#message").fill("不要发错");
  await page.route("**/api/v1/sessions", route => route.fulfill({ json: { sessions: [], nextCursor: null } }));
  await page.route("**/A/history*", route => route.fulfill({ status: 404, json: { error: "not found" } }));
  await page.clock.fastForward(26000);
  await page.getByText(/已不在会话列表/).waitFor();
  assert.ok(await button(page, "发送消息").isDisabled());
  assert.equal(await page.locator("#message").inputValue(), "不要发错");
});

test("Markdown keeps tables scrollable, raw HTML inert and code fences copyable", async t => {
  const page = await open(t, 375, true);
  const source = "echo '<b>hello</b>' | grep '**literal**'\n## 原样保留";
  const answer = [
    "## 实验与结果", "", "| 方案 | 平均值 | 标准差 | 校准 | 备注 |",
    "| --- | ---: | :---: | :--- | --- |",
    "| x\\|y | 123.4 | 0.5 | **是** | `a|b` |", "",
    "> <img src=/never> [说明](https://example.invalid/)", "",
    "1. 步骤一", "2. 步骤二", "", "- 子项", "", "```sh", source, "```",
  ].join("\n");
  await connect(page, "codex", route => stream(route, [
    accepted, { method: "item/completed", params: { threadId: "A", item: reply(answer) } }, completed,
  ]));
  await page.locator("#message").fill("检查 Markdown");
  await button(page, "发送消息").click();
  const body = page.locator("#log .answer .content").last();
  await body.getByRole("heading", { name: "实验与结果" }).waitFor();
  assert.deepEqual(await body.locator("td").allTextContents(), ["x|y", "123.4", "0.5", "是", "a|b"]);
  assert.equal(await body.locator("td code").textContent(), "a|b");
  assert.equal(await body.locator("td strong").textContent(), "是");
  assert.equal(await body.locator("td").nth(1).evaluate(e => getComputedStyle(e).textAlign), "right");
  assert.match(await body.locator("blockquote").innerText(), /<img src=\/never> \[说明\]/);
  assert.equal(await body.locator("img, a, b").count(), 0);
  assert.deepEqual(await body.locator("li").allTextContents(), ["步骤一", "步骤二", "子项"]);
  assert.ok(await body.locator("table").evaluate(table => table.parentElement.scrollWidth > table.parentElement.clientWidth));
  assert.ok(await page.locator("#scroll").evaluate(el => el.scrollWidth === el.clientWidth));
  assert.equal(await body.locator("pre").textContent(), source);
  await page.evaluate(() => {
    document.execCommand = () => { window.copied = document.activeElement.value; return true; };
  });
  await button(page, "复制代码").click();
  assert.equal(await page.evaluate(() => window.copied), source);
  await button(page, "复制回复").last().click();
  assert.equal(await page.evaluate(() => window.copied), answer);
});

test("Markdown renders local MathML but preserves currency, code, unsupported input and the original reply", async t => {
  const page = await open(t, 375, true);
  const answer = [
    "价格 $10.99、$12，各加 $1 或 $2。行内 $x^2$ 和 \\(a+b\\)。",
    "", "$$", "\\frac{a}{b}+\\sqrt{c}", "$$", "", "\\[y=\\sum_{i=1}^{n} i\\]", "",
    "`$x^3$`", "```tex", "$notMath$", "```", "",
    "$\\doesnotexist{q}$ 与 $\\href{https://example.invalid/}{x}$",
  ].join("\n");
  await connect(page, "codex", route => stream(route, [
    accepted, { method: "item/completed", params: { threadId: "A", item: reply(answer) } }, completed,
  ]));
  await page.locator("#message").fill("检查公式");
  await button(page, "发送消息").click();
  const body = page.locator("#log .answer .content").last();
  await body.locator("pre").waitFor();
  assert.equal(await body.locator("math").count(), 4);
  assert.equal(await body.locator("math msup").count(), 1);
  assert.equal(await body.locator('math[display="block"]').count(), 2);
  assert.equal(await body.locator("math mfrac").count(), 1);
  assert.equal(await body.locator("math msqrt").count(), 1);
  assert.equal(await body.locator("a, img, [style]").count(), 0);
  assert.equal(await body.locator("code").textContent(), "$x^3$");
  assert.equal(await body.locator("pre").textContent(), "$notMath$");
  assert.ok((await body.textContent()).includes("价格 $10.99、$12，各加 $1 或 $2。"));
  assert.ok((await body.textContent()).includes("$\\doesnotexist{q}$ 与 $\\href{https://example.invalid/}{x}$"));
  await page.evaluate(() => {
    document.execCommand = () => { window.copied = document.activeElement.value; return true; };
  });
  await button(page, "复制回复").last().click();
  assert.equal(await page.evaluate(() => window.copied), answer);
});

test("live sync keeps a local answer during writeback and fills intervening desktop turns", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex", route => stream(route, [
    { type: "turn.accepted", sessionId: "A", turnId: "t3" },
    { method: "item/completed", params: { threadId: "A", turnId: "t3", item: reply("网页回复") } },
    { method: "turn/completed", params: { threadId: "A", turn: { id: "t3", status: "completed" } } },
  ]));
  const turns = [
    { id: "t2", status: "completed", items: [user("桌面提问"), reply("桌面回复")] },
    { id: "t1", status: "completed", items: [user("问题 A"), reply("回复 A <b>原文</b>")] },
  ];
  await page.route("**/A/history*", route => route.fulfill({ json: { sessionId: "A", turns } }));
  await page.locator("#message").fill("网页提问");
  await button(page, "发送消息").click();
  await page.getByText("网页回复", { exact: true }).waitFor();
  const first = page.waitForResponse("**/A/history*");
  await page.clock.fastForward(9000);
  await first;
  assert.ok(await page.getByText("网页回复", { exact: true }).isVisible());
  turns.unshift({ id: "t3", status: "completed", items: [user("网页提问"), reply("网页回复")] });
  await page.clock.fastForward(9000);
  await page.getByText("桌面回复", { exact: true }).waitFor();
  assert.deepEqual(await page.locator("#log .message .content").allTextContents(), [
    "问题 A", "回复 A <b>原文</b>", "桌面提问", "桌面回复", "网页提问", "网页回复",
  ]);
});

test("automatic DSH history reconciles only the completed request and preserves edits", async t => {
  const page = await open(t);
  await page.clock.install();
  const sent = [];
  await connect(page, "dsh", route => {
    const body = route.request().postDataJSON();
    sent.push(body);
    return stream(route, [{ type: "turn.accepted", sessionId: "A", requestId: body.requestId }]);
  });
  const turns = [{ id: "t1", status: "completed", items: [user("问题 A"), reply("回复 A <b>原文</b>")] }];
  await page.route("**/A/history*", route => route.fulfill({ json: { sessionId: "A", turns } }));
  const input = page.locator("#message");
  for (const [i, edit] of ["", "正在写下一条", "重复原文"].entries()) {
    await input.fill("重复原文");
    await input.press("Enter");
    await page.getByRole("alert").filter({ hasText: "中断" }).waitFor();
    if (edit) {
      await input.fill("");
      await input.fill(edit);
    }
    const answer = "已确认 " + i;
    turns.unshift({ id: "dsh-" + i, status: "completed", items: [
      { ...user("重复原文"), requestId: sent[i].requestId }, reply(answer),
    ] });
    await page.clock.fastForward(9000);
    await page.getByText(answer, { exact: true }).waitFor();
    assert.equal(await input.inputValue(), edit);
    assert.ok(await page.locator("#notice").isHidden());
  }
  assert.equal(sent.length, 3);
  assert.equal(new Set(sent.map(body => body.requestId)).size, 3);
});

test("replaying a DSH turn shown as running does not strand later turns", async t => {
  const page = await open(t);
  await page.clock.install();
  const sent = [];
  await connect(page, "dsh", route => {
    const { requestId } = route.request().postDataJSON();
    sent.push(requestId);
    const events = [{ type: "turn.accepted", requestId, sessionId: "A" }];
    if (sent.length > 1) events.push(
      { method: "item/completed", params: { threadId: "A", item: reply("重放回复") } },
      { method: "turn/completed", params: { threadId: "A", turn: { id: "dsh-2", status: "completed" } } },
    );
    return stream(route, events);
  });
  const input = page.locator("#message");
  await input.fill("断线提问");
  await input.press("Enter");
  await page.getByRole("alert").filter({ hasText: "中断" }).waitFor();
  const current = { id: "dsh-2", status: "inProgress", items: [
    user("同轮原问题"), reply("同轮原回复"), { ...user("断线提问"), requestId: sent[0] },
  ] };
  const turns = [current, { id: "t1", status: "completed", items: [user("问题 A"), reply("回复 A <b>原文</b>")] }];
  await page.route("**/A/history*", route => route.fulfill({ json: { sessionId: "A", turns } }));
  await page.clock.fastForward(9000);
  await page.getByText("本轮尚未结束").waitFor();
  await input.press("Enter");
  await page.getByText("重放回复").waitFor();
  const done = page.locator("#log .answer").filter({ has: page.getByText("已完成", { exact: true }) });
  assert.equal(await done.count(), 1);
  assert.match(await done.innerText(), /重放回复/);
  assert.equal(sent[0], sent[1]);
  for (const text of ["同轮原问题", "同轮原回复", "断线提问"]) {
    assert.equal(await page.getByText(text, { exact: true }).count(), 1, text);
  }
  current.status = "completed";
  current.items.push(reply("重放回复"));
  turns.unshift({ id: "dsh-3", status: "completed", items: [reply("下一轮桌面回答")] });
  await page.clock.fastForward(9000);
  await page.getByText("下一轮桌面回答").waitFor();
  assert.equal(await page.getByText("重放回复", { exact: true }).count(), 1);
  assert.equal(await page.getByText("断线提问", { exact: true }).count(), 1);
});

test("an unavailable session list does not block automatic history updates", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex");
  await page.route("**/api/v1/sessions", route => route.fulfill({ status: 502, json: { error: "list unavailable" } }));
  await page.route("**/A/history*", route => route.fulfill({ json: { sessionId: "A", turns: [
    { id: "t2", status: "completed", items: [reply("列表失败仍然同步")] },
    { id: "t1", status: "completed", items: [user("问题 A"), reply("回复 A <b>原文</b>")] },
  ] } }));
  await page.clock.fastForward(26000);
  await page.getByText("列表失败仍然同步").waitFor();
  await page.getByText("同步重试中").waitFor();
  assert.ok(await page.locator("#message").isEnabled());
});

test("a failed later page cannot trap login or erase the saved selection", async t => {
  const page = await open(t);
  await connect(page, "codex");
  await button(page, "加载更多会话").click();
  await page.getByRole("button", { name: /测试会话 B/ }).click();
  await page.getByText("问题 B", { exact: true }).waitFor();
  await page.route("**/api/v1/sessions?*", route => route.fulfill({ status: 502, json: { error: "page failed" } }), { times: 1 });
  await page.reload();
  await page.getByText("问题 A", { exact: true }).waitFor();
  await page.getByText(/无法定位上次会话/).waitFor();
  assert.deepEqual(await page.evaluate(() => Object.values(localStorage)), ["B"]);
  await page.reload();
  await page.getByText("问题 B", { exact: true }).waitFor();
});

test("reauthentication never carries unsent input to a different assistant on the same port", async t => {
  const page = await open(t);
  await connect(page, "codex");
  await page.locator("#message").fill("上一代理的临时输入");
  await page.route("**/api/v1/sessions", route => route.fulfill({ status: 401, json: {} }), { times: 1 });
  await button(page, "刷新会话列表").click();
  await button(page, "连接本机").waitFor();
  await page.route("**/api/v1/sessions", route => route.fulfill({ json: { sessions: [topic("A", "dsh")] } }));
  await login(page);
  await page.locator("#agent").getByText("DSH", { exact: true }).waitFor();
  assert.equal(await page.locator("#message").inputValue(), "");
});

test("a delayed assistant change after an empty login clears the old input and reloads history", async t => {
  const page = await open(t);
  await page.route("**/api/v1/projects", r => r.fulfill({ json: { projects: [] } }));
  await connect(page, "codex");
  await page.locator("#message").fill("旧助手的临时输入");
  await page.route("**/api/v1/sessions", r => r.fulfill({ status: 401, json: {} }), { times: 1 });
  await button(page, "刷新会话列表").click();
  await button(page, "连接本机").waitFor();
  const sessions = [];
  await page.route("**/api/v1/sessions", r => r.fulfill({ json: { sessions, nextCursor: null } }));
  await login(page);
  await page.locator("#unavailable").waitFor();
  sessions.push(topic("A", "dsh"));
  await page.route("**/A/history*", r => r.fulfill({ json: {
    sessionId: "A", turns: [{ id: "dsh-1", status: "completed", items: [user("新助手消息")] }],
  } }));
  await button(page, "刷新会话列表").click();
  await page.locator("#agent").getByText("DSH", { exact: true }).waitFor();
  assert.equal(await page.locator("#message").inputValue(), "");
  await page.getByText("新助手消息", { exact: true }).waitFor();
  assert.equal(await page.getByText("问题 A", { exact: true }).count(), 0);
  assert.ok(await page.locator("#send").isDisabled());
});

test("when the list order changes live paging must fill gaps before a previously loaded cursor", async t => {
  const page = await open(t);
  await page.clock.install();
  let ids = ["A", "B", "C", "D", "E"];
  await page.route("**/api/v1/sessions*", route => {
    const after = new URL(route.request().url()).searchParams.get("cursor");
    const offset = after ? ids.indexOf(after) + 1 : 0;
    const rows = ids.slice(offset, offset + 2);
    return route.fulfill({ json: {
      sessions: rows.map(id => topic(id, "dsh")), nextCursor: offset + 2 < ids.length ? rows.at(-1) : null,
    } });
  });
  await page.route("**/A/history*", route => route.fulfill({ json: { sessionId: "A", turns: [] } }));
  await login(page);
  await page.getByText("暂无文字消息").waitFor();
  await button(page, "加载更多会话").click();
  await page.getByText("测试会话 D", { exact: true }).waitFor();
  ids = ["X", "C", "Y", "Z", "A", "B", "D", "E"];
  await page.clock.fastForward(26000);
  await page.getByText("测试会话 X", { exact: true }).waitFor();
  const more = button(page, "加载更多会话");
  for (let i = 0; i < 4 && await more.isVisible(); i++) {
    await more.click();
    await page.waitForFunction(() => !document.querySelector("#moreSessions").disabled);
  }
  assert.deepEqual(await page.locator("#projects .row span").allTextContents(), ids.map(id => "测试会话 " + id));
  assert.ok(await more.isHidden());
});

test("a desktop rollback cannot permanently freeze the visible conversation", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex");
  await page.route("**/A/history*", route => route.fulfill({ json: {
    sessionId: "A", turns: [{ id: "other", status: "completed", items: [user("回退后的新消息")] }], nextCursor: null,
  } }));
  await page.locator("#message").fill("继续编辑");
  await page.clock.fastForward(9000);
  await page.getByText("回退后的新消息", { exact: true }).waitFor();
  assert.equal(await page.getByText("问题 A", { exact: true }).count(), 0);
  assert.equal(await page.locator("#message").inputValue(), "继续编辑");
});

test("a stalled passive list read leaves time for healthy history", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex");
  await page.route("**/api/v1/sessions", () => {});
  await page.route("**/A/history*", route => route.fulfill({ json: { sessionId: "A", turns: [
    { id: "t2", status: "completed", items: [reply("后台列表超时后继续同步")] },
    { id: "t1", status: "completed", items: [user("问题 A")] },
  ] } }));
  const started = page.waitForRequest("**/api/v1/sessions");
  await page.clock.fastForward(26000);
  await started;
  await page.clock.fastForward(12000);
  await page.getByText("后台列表超时后继续同步").waitFor({ timeout: 1800 });
  assert.ok(await page.locator("#message").isEditable());
});

test("a stalled optional restore page cannot block opening the first page", async t => {
  const page = await open(t);
  await page.clock.install();
  await page.evaluate(() => localStorage.setItem("sessionhub.last.codex", "old"));
  await page.route("**/api/v1/sessions", r => r.fulfill({ json: { sessions: [topic("A", "codex")], nextCursor: "later" } }));
  await page.route("**/api/v1/sessions?*", () => {});
  await page.route("**/A/history*", r => r.fulfill({ json: { sessionId: "A", turns: [] } }));
  const started = page.waitForRequest("**/api/v1/sessions?*");
  await login(page);
  await started;
  await page.clock.fastForward(16000);
  await page.getByText("暂无文字消息").waitFor({ timeout: 1800 });
  assert.deepEqual(await page.evaluate(() => Object.values(localStorage)), ["old"]);
  assert.ok(await page.locator("#message").isEditable());
});

test("after reauthentication a complete multi-page list can disallow writes to a missing chat", async t => {
  const page = await open(t);
  await connect(page, "codex");
  await page.locator("#message").fill("留在原会话");
  await page.route("**/api/v1/sessions", r => r.fulfill({ status: 401, json: {} }), { times: 1 });
  await button(page, "刷新会话列表").click();
  await button(page, "连接本机").waitFor();
  await page.route("**/api/v1/sessions*", route => {
    const more = new URL(route.request().url()).searchParams.has("cursor");
    return route.fulfill({ json: { sessions: [topic(more ? "C" : "B", "codex")], nextCursor: more ? null : "later" } });
  });
  await login(page);
  await page.getByText("问题 A", { exact: true }).waitFor();
  assert.equal(await page.locator("#message").inputValue(), "留在原会话");
  assert.ok(await page.locator("#send").isDisabled());
  assert.ok(await page.locator("#unavailable").isVisible());
  assert.ok(await button(page, "加载更多会话").isHidden());
});

test("a complete rollback to empty clears history and its old cursor", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex");
  await page.route("**/A/history*", route => route.fulfill({ json: { sessionId: "A", turns: [], nextCursor: null } }));
  await page.clock.fastForward(9000);
  await page.getByText("暂无文字消息").waitFor({ timeout: 1800 });
  assert.ok(await page.locator("#older").isHidden());
  assert.equal(await page.getByText("问题 A", { exact: true }).count(), 0);
});

test("a list fetched before sending cannot override the confirmed model", async t => {
  const page = await open(t);
  await connect(page, "codex", r => stream(r, [
    { ...accepted, model: "confirmed-model", reasoningEffort: "high" },
    { method: "item/completed", params: { threadId: "A", item: reply("发送成功") } }, completed,
  ]));
  let release;
  const delayed = new Promise(resolve => { release = resolve; });
  await page.route("**/api/v1/sessions", route => release(route));
  await button(page, "刷新会话列表").click();
  const route = await delayed;
  await page.locator("#message").fill("hi");
  await page.locator("#message").press("Enter");
  await page.getByText("发送成功", { exact: true }).waitFor();
  await route.fulfill({ json: { sessions: [{ ...topic("A", "codex"), model: "old", reasoningEffort: "low" }] } });
  await page.waitForFunction(() => !document.querySelector("#reloadList").disabled);
  assert.match(await page.locator(".toolbar").innerText(), /confirmed-model[^]*High/);
});

test("open session details reflect the same model and effort as live updates", async t => {
  const page = await open(t, 320);
  await page.clock.install();
  await connect(page, "codex");
  await page.route("**/api/v1/sessions", route => route.fulfill({ json: {
    sessions: [{ ...topic("A", "codex"), model: "live-model", reasoningEffort: "xhigh" }],
  } }));
  await button(page, "会话详情").click();
  await page.clock.fastForward(26000);
  await page.waitForFunction(() => document.querySelector("#model").textContent === "live-model");
  assert.match(await page.getByRole("dialog").innerText(), /live-model[^]*xhigh/);
});

test("Markdown keeps multiline TeX signs out of lists and adjacent prices out of inline math", async t => {
  const page = await open(t, 320);
  const answer = [
    "月费 $10，公式为$x+1$。", "", "$$", "- x + y = 0", "$$", "",
    "\\[", "+ x^2", "\\]", "", "- 仅这一项", "", "```tex", "$$", "- x", "$$", "```",
  ].join("\n");
  await connect(page, "codex", route => stream(route, [
    accepted, { method: "item/completed", params: { threadId: "A", item: reply(answer) } }, completed,
  ]));
  await page.locator("#message").fill("显示公式");
  await button(page, "发送消息").click();
  const body = page.locator("#log .answer .content").last();
  await body.locator("pre").waitFor();
  assert.deepEqual(await body.locator("li").allTextContents(), ["仅这一项"]);
  assert.equal(await body.locator("math[display=block]").count(), 2);
  assert.equal(await body.locator(".md-math math").count(), 1);
  assert.ok((await body.textContent()).includes("月费 $10，公式为"));
  assert.equal(await body.locator("pre").textContent(), "$$\n- x\n$$");
});

test("overlapping history pages do not repeat turns when loading older or syncing newer messages", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex");
  const first = { id: "t1", status: "completed", items: [user("问题 A"), reply("回复 A <b>原文</b>")] };
  const turn = id => ({ id: "t" + id, status: "completed", items: [user("问题 " + id)] });
  await page.route("**/A/history*", route => {
    const cursor = new URL(route.request().url()).searchParams.get("cursor");
    let turns, nextCursor;
    if (cursor === "older+") turns = [first, turn(0)];
    else if (cursor === "gap") turns = [turn(3), turn(2), first];
    else {
      turns = [turn(5), turn(4), turn(3)];
      nextCursor = "gap";
    }
    return route.fulfill({ json: { sessionId: "A", turns, nextCursor } });
  });
  await button(page, "加载更早的消息").click();
  await page.getByText("问题 0").waitFor();
  await page.clock.fastForward(9000);
  await page.getByText("问题 5").waitFor();
  assert.deepEqual(await page.locator("#log .user .content").allTextContents(), [
    "问题 0", "问题 A", "问题 2", "问题 3", "问题 4", "问题 5",
  ]);
});

test("a rollback followed by a confirmed local turn cannot freeze subsequent desktop messages", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex", r => stream(r, [
    accepted, { method: "item/completed", params: { threadId: "A", item: reply("新回复") } }, completed,
  ]));
  const local = { id: "t2", status: "completed", items: [user("新的问题"), reply("新回复")] };
  await page.locator("#message").fill("新的问题");
  await button(page, "发送消息").click();
  await page.getByText("新回复", { exact: true }).waitFor();
  await page.route("**/A/history*", r => r.fulfill({ json: { sessionId: "A", turns: [
    { id: "t3", status: "completed", items: [user("新的桌面消息")] }, local,
  ] } }));
  await page.clock.fastForward(9000);
  await page.getByText("新的桌面消息").waitFor({ timeout: 1800 });
  assert.deepEqual(await page.locator("#log .user .content").allTextContents(), ["新的问题", "新的桌面消息"]);
  assert.equal(await page.getByText("新回复", { exact: true }).count(), 1);
});

test("manual refresh keeps a local reply while Codex still reports the older snapshot", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex", r => stream(r, [
    accepted, { method: "item/completed", params: { threadId: "A", item: reply("尚未写回") } }, completed,
  ]));
  await page.locator("#message").fill("本地提问");
  await button(page, "发送消息").click();
  await page.getByText("尚未写回").waitFor();
  await page.locator("#message").fill("编辑中");
  const read = page.waitForResponse("**/A/history*");
  await button(page, "刷新对话").click();
  await read;
  await page.waitForFunction(() => !document.querySelector("#reload").disabled);
  assert.ok(await page.getByText("尚未写回").isVisible());
  assert.equal(await page.locator("#message").inputValue(), "编辑中");
});

test("Codex can revert a just-sent turn before the first automatic read", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex", r => stream(r, [
    accepted, { method: "item/completed", params: { threadId: "A", item: reply("刚发送的回答") } }, completed,
  ]));
  await page.locator("#message").fill("本地提问");
  await button(page, "发送消息").click();
  await page.getByText("刚发送的回答").waitFor();
  await page.route("**/A/history*", r => r.fulfill({ json: { sessionId: "A", turns: [
    { id: "t3", status: "completed", items: [user("原生撤回后的新问题")] },
    { id: "t1", status: "completed", items: [user("问题 A"), reply("回复 A <b>原文</b>")] },
  ] } }));
  const read = page.waitForResponse("**/A/history*");
  await page.clock.fastForward(9000);
  await read;
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(resolve)));
  assert.ok(await page.getByText("刚发送的回答").isVisible());
  await page.clock.fastForward(9000);
  await page.getByText("原生撤回后的新问题").waitFor({ timeout: 2000 });
  assert.deepEqual(await page.locator("#log .user .content").allTextContents(), ["问题 A", "原生撤回后的新问题"]);
});

test("a queue check displays the verified reply without losing older pages or reloading twice", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex", activeWriter);
  await page.route("**/A/history?cursor=*", r => r.fulfill({ json: {
    sessionId: "A", turns: Array.from({ length: 16 }, (_, i) => ({
      id: "old" + i, status: "completed", items: [user("很早的记录 " + i)],
    })),
  } }));
  await button(page, "加载更早的消息").click();
  await page.getByText("很早的记录 15").waitFor();
  await page.route("**/A/queue", r => r.fulfill({
    status: 202, json: { sessionId: "A", requestId: "draft-a", queueId: "q" },
  }));
  await page.locator("#message").fill("继续");
  await button(page, "发送消息").click();
  await button(page, "加入队列").click();
  await page.getByText(/已加入.*队列/).waitFor();
  await page.locator("#message").fill("下一条");
  await page.locator("#scroll").evaluate(e => { e.scrollTop = 17; });
  let reads = 0;
  await page.route("**/A/history*", r => {
    if (++reads > 1) return r.fulfill({ status: 502, json: { error: "多余的刷新" } });
    return r.fulfill({ json: { sessionId: "A", turns: [
      { id: "t2", status: "completed", items: [{ ...user("继续"), clientId: "draft-a" }, reply("排队已完成")] },
      { id: "t1", status: "completed", items: [user("问题 A"), reply("回复 A <b>原文</b>")] },
    ] } });
  });
  await page.clock.fastForward(3200);
  await page.getByText("排队已完成").waitFor({ timeout: 2000 });
  assert.equal(reads, 1);
  assert.ok(await page.getByText("很早的记录 15").isVisible());
  assert.equal(await page.locator("#scroll").evaluate(e => e.scrollTop), 17);
  assert.equal(await page.locator("#message").inputValue(), "下一条");
  assert.ok(await button(page, "发送消息").isEnabled());
});

test("a failed gap read never discards an unrendered DSH reply or its retry", async t => {
  const page = await open(t);
  await page.clock.install();
  let requestId;
  await connect(page, "dsh", r => {
    requestId = r.request().postDataJSON().requestId;
    return stream(r, [{ type: "turn.accepted", sessionId: "A", requestId }]);
  });
  await page.locator("#message").fill("未核对的问题");
  await button(page, "发送消息").click();
  await page.getByText(/回复中断/).waitFor();
  await page.route("**/A/history*", r => {
    if (r.request().url().includes("cursor")) return r.fulfill({ status: 502, json: { error: "分页失败" } });
    return r.fulfill({ json: { sessionId: "A", nextCursor: "gap", turns: [
      { id: "dsh-2", status: "completed", items: [{ ...user("未核对的问题"), requestId }, reply("已完成但尚未显示")] },
    ] } });
  });
  await page.clock.fastForward(9000);
  await page.getByText("同步重试中").waitFor();
  assert.equal(await page.locator("#message").inputValue(), "未核对的问题");
  assert.ok(await page.locator("#notice").isVisible());
});

test("an older DSH replay is shown once and cannot strand later native updates", async t => {
  const page = await open(t);
  await page.clock.install();
  const requests = [];
  await connect(page, "dsh", r => {
    const { requestId } = r.request().postDataJSON();
    requests.push(requestId);
    const events = [{ type: "turn.accepted", requestId, sessionId: "A" }];
    if (requests.length > 1) events.push(
      { method: "item/completed", params: { threadId: "A", item: reply("旧回复") } },
      { method: "turn/completed", params: { threadId: "A", turn: { id: "dsh-2", status: "completed" } } },
    );
    return stream(r, events);
  });
  await button(page, "加载更多会话").click();
  await page.locator("#message").fill("很早的提问");
  await button(page, "发送消息").click();
  await page.getByText(/回复中断/).waitFor();
  await page.getByRole("button", { name: /测试会话 B/ }).click();
  await page.getByText("问题 B").waitFor();
  const recent = [{ id: "dsh-20", status: "completed", items: [user("最近提问")] }];
  await page.route("**/A/history*", r => {
    const older = new URL(r.request().url()).searchParams.has("cursor");
    return r.fulfill({ json: { sessionId: "A", turns: older ? [
      { id: "dsh-2", status: "completed", items: [{ ...user("很早的提问"), requestId: requests[0] }, reply("旧回复")] },
    ] : recent, nextCursor: older ? null : "20" } });
  });
  await page.getByRole("button", { name: /测试会话 A/ }).click();
  await page.getByText("最近提问").waitFor();
  await button(page, "发送消息").click();
  await page.getByText("旧回复").waitFor();
  assert.deepEqual(requests, [requests[0], requests[0]]);
  recent.unshift({ id: "dsh-30", status: "completed", items: [user("桌面再次发言")] });
  await page.clock.fastForward(9000);
  await page.getByText("桌面再次发言").waitFor({ timeout: 2000 });
  await button(page, "加载更早的消息").click();
  await page.locator("#older").waitFor({ state: "hidden" });
  assert.deepEqual(await page.locator("#log .user .content").allTextContents(), ["很早的提问", "最近提问", "桌面再次发言"]);
  assert.equal(await page.getByText("旧回复").count(), 1);
});

test("queue tracking can find its receipt behind newer desktop messages", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex", activeWriter);
  await page.route("**/A/queue", r => r.fulfill({
    status: 202, json: { sessionId: "A", requestId: "draft-a", queueId: "q" },
  }));
  await page.locator("#message").fill("继续");
  await button(page, "发送消息").click();
  await button(page, "加入队列").click();
  await page.getByText(/已加入.*队列/).waitFor();
  await page.locator("#message").fill("等我编辑好");
  await page.route("**/A/history*", r => {
    const older = new URL(r.request().url()).searchParams.has("cursor");
    return r.fulfill({ json: { sessionId: "A", turns: older ? [
      { id: "t2", status: "completed", items: [{ ...user("继续"), clientId: "draft-a" }, reply("已确认队列回复")] },
      { id: "t1", status: "completed", items: [user("问题 A"), reply("回复 A <b>原文</b>")] },
    ] : [5, 4, 3].map(n => ({ id: "t" + n, status: "completed", items: [user("新消息 " + n)] })), nextCursor: older ? null : "gap" } });
  });
  await page.clock.fastForward(3200);
  await page.getByText("已确认队列回复").waitFor({ timeout: 2000 });
  assert.deepEqual(await page.locator("#log .user .content").allTextContents(), ["问题 A", "继续", "新消息 3", "新消息 4", "新消息 5"]);
  assert.equal(await page.locator("#message").inputValue(), "等我编辑好");
  assert.ok(await button(page, "发送消息").isEnabled());
});

test("keyboard navigation can skip the sidebar and return to search", async t => {
  const page = await open(t);
  await button(page, "浏览示例").click();
  await page.keyboard.press("Tab");
  assert.equal(await page.getByRole("link", { name: "跳到对话" }).evaluate(link => link === document.activeElement), true);
  await page.keyboard.press("Enter");
  assert.equal(await page.evaluate(() => document.activeElement.tagName), "MAIN");
  await page.keyboard.press("Control+k");
  await page.keyboard.type("atlas-web");
  assert.equal(await page.getByRole("searchbox").inputValue(), "atlas-web");
  await button(page, "折叠全部项目").click();
  assert.equal(await page.getByRole("navigation").getByRole("button").count(), 1);
  await button(page, "展开全部项目").click();
  assert.ok(await page.getByRole("navigation").getByRole("button").count() > 1);
});

test("paging and switching preserve order and isolate drafts", async t => {
  const page = await open(t);
  await connect(page, "codex");
  await button(page, "加载更早的消息").click();
  await page.getByText("最早的问题").waitFor();
  assert.match(await page.getByRole("log").innerText(), /最早的问题[^]*问题 A[^]*回复 A/);
  const input = page.getByRole("textbox", { name: "消息" });
  await input.fill("A 的草稿");
  await button(page, "加载更多会话").click();
  await page.getByRole("button", { name: /测试会话 B/ }).click();
  await page.getByText("问题 B", { exact: true }).waitFor();
  assert.equal(await input.inputValue(), "");
  await page.getByRole("button", { name: /测试会话 A/ }).click();
  await page.getByText("问题 A", { exact: true }).waitFor();
  assert.equal(await input.inputValue(), "A 的草稿");
  await button(page, "会话详情").click();
  await page.getByText("/tmp/中文项目", { exact: true }).waitFor();
  await button(page, "关闭").click();
  await button(page, "断开连接").click();
  await button(page, "连接本机").waitFor();
  assert.equal(await page.getByText("问题 A", { exact: true }).count(), 0);
  assert.equal(await page.getByText("/tmp/中文项目", { exact: true }).count(), 0);
});

test("refresh reflects a changed working directory without discarding the current draft", async t => {
  const page = await open(t);
  await connect(page, "dsh");
  const input = page.getByRole("textbox", { name: "消息" });
  await input.fill("保留这份草稿");
  const moved = { ...topic("A", "dsh"), cwd: "/tmp/新的工作区", originalCwd: "/tmp/中文项目" };
  await page.route("**/api/v1/sessions", route => route.fulfill({ json: { sessions: [moved], nextCursor: null } }));
  await button(page, "刷新会话列表").click();
  await page.getByRole("navigation").getByText("新的工作区").waitFor();
  await button(page, "会话详情").click();
  assert.match(await page.getByRole("dialog").innerText(), /新的工作区[^]*中文项目/);
  await page.keyboard.press("Escape");
  assert.equal(await input.inputValue(), "保留这份草稿");
});

test("a refresh blocks writes only after the open session disappears from the complete list", async t => {
  const page = await open(t);
  let sends = 0;
  await connect(page, "codex", route => { sends++; return activeWriter(route); });
  const input = page.getByRole("textbox", { name: "消息" });
  await input.fill("保留这条追问");
  await input.press("Enter");
  await button(page, "加入队列").waitFor();
  let restored = false;
  await page.route("**/api/v1/sessions*", route => {
    const cursor = new URL(route.request().url()).searchParams.get("cursor");
    if (cursor) return route.fulfill({ json: { sessions: [topic("C", "codex")], nextCursor: null } });
    return route.fulfill({ json: restored
      ? { sessions: [topic("A", "codex")], nextCursor: null }
      : { sessions: [topic("B", "codex")], nextCursor: "more" } });
  });
  await button(page, "刷新会话列表").click();
  await page.getByRole("navigation").getByText("测试会话 B").waitFor();
  assert.ok(await button(page, "发送消息").isEnabled());
  await button(page, "加载更多会话").click();
  await page.getByRole("navigation").getByText("测试会话 C").waitFor();
  assert.ok(await button(page, "发送消息").isDisabled());
  await page.getByRole("alert").filter({ hasText: "已不在会话列表" }).waitFor();
  assert.ok(await button(page, "加入队列").isHidden());
  assert.equal(await input.inputValue(), "保留这条追问");
  await input.press("Enter");
  await button(page, "刷新对话").click();
  await page.waitForFunction(() => !document.getElementById("reload").disabled);
  assert.ok(await button(page, "发送消息").isDisabled());
  restored = true;
  await button(page, "刷新会话列表").click();
  await page.getByRole("navigation").getByText("测试会话 A").waitFor();
  assert.equal(await input.inputValue(), "保留这条追问");
  assert.ok(await button(page, "发送消息").isEnabled());
  assert.equal(sends, 1);
});

test("loading text from an older history page removes the empty transcript hint", async t => {
  const page = await open(t);
  await connect(page, "dsh");
  await page.route("**/A/history?view=messages&model=1", route => route.fulfill({ json: {
    sessionId: "A", nextCursor: "older+", turns: [{ id: "t1", status: "completed", items: [] }],
  } }));
  await button(page, "刷新对话").click();
  await page.getByText("暂无文字消息").waitFor();
  await button(page, "加载更早的消息").click();
  await page.getByText("最早的问题").waitFor();
  assert.equal(await page.getByText("暂无文字消息").count(), 0);
});

test("a stalled manual refresh keeps the transcript and draft and allows another refresh", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex");
  const input = page.getByRole("textbox", { name: "消息" });
  await input.fill("保留草稿");
  await page.route("**/A/history?view=messages", () => {}, { times: 1 });
  const request = page.waitForRequest("**/A/history?view=messages");
  await button(page, "刷新对话").click();
  await request;
  await page.clock.fastForward(70000);
  await page.getByRole("alert").filter({ hasText: "超时" }).waitFor();
  assert.ok(await page.getByText("问题 A", { exact: true }).isVisible());
  assert.equal(await input.inputValue(), "保留草稿");
  assert.ok(await input.isEditable());
  await button(page, "刷新对话").click();
  await page.getByRole("alert").waitFor({ state: "hidden" });
  await button(page, "加载更早的消息").click();
  await page.getByText("最早的问题").waitFor();
  assert.equal(await input.inputValue(), "保留草稿");
});

function stream(route, events) {
  return route.fulfill({ contentType: "application/x-ndjson", body: events.map(e => JSON.stringify(e)).join("\n") });
}
const accepted = { type: "turn.accepted", sessionId: "A", turnId: "t2" };
const completed = { type: "codex.event", method: "turn/completed", params: { threadId: "A", turn: { id: "t2", status: "completed" } } };

const activeWriter = route => route.fulfill({
  status: 409, json: { code: "active_writer", requestId: "draft-a", error: "thread A already has an active writer" },
});

function queuedHistory(route, clientId, status = "completed") {
  return route.fulfill({ json: {
    sessionId: "A", nextCursor: null,
    turns: [{ id: "queued", status, items: [{ ...user("继续"), clientId }, reply("原会话已回复")] }],
  } });
}

test("Codex queues only after confirmation and follows the original reply on LAN", async t => {
  const page = await open(t, 375, true);
  await connect(page, "codex", activeWriter);
  const queued = [];
  await page.route("**/A/queue", route => {
    queued.push(route.request().postDataJSON());
    return route.fulfill({ status: 202, json: { sessionId: "A", requestId: "draft-a", queueId: "native-q" } });
  });
  const input = page.getByRole("textbox", { name: "消息" });
  await input.fill("继续");
  await input.press("Enter");
  await button(page, "加入队列").waitFor();
  assert.equal(await input.inputValue(), "继续");
  assert.equal(queued.length, 0);
  assert.equal(await page.evaluate(() => document.body.scrollWidth), 375);
  await page.route("**/A/history*", route => queuedHistory(route, "draft-a"));
  await button(page, "加入队列").click();
  await page.getByText(/已加入.*队列/).waitFor();
  assert.equal(await input.inputValue(), "");
  await input.fill("下一条草稿");
  await page.getByRole("log").getByText("原会话已回复").waitFor({ timeout: 8000 });
  assert.equal(await input.inputValue(), "下一条草稿");
  assert.equal(await button(page, "发送消息").isEnabled(), true);
  assert.deepEqual(queued, [{ text: "继续", requestId: "draft-a" }]);
});

test("Codex keeps a queue offer with its draft and discards it on edits", async t => {
  const page = await open(t);
  await connect(page, "codex", activeWriter);
  const input = page.getByRole("textbox", { name: "消息" });
  await input.fill("继续");
  await input.press("Enter");
  await button(page, "加入队列").waitFor();
  await button(page, "加载更多会话").click();
  await page.getByRole("button", { name: /测试会话 B/ }).click();
  await page.getByText("问题 B", { exact: true }).waitFor();
  assert.equal(await button(page, "加入队列").count(), 0);
  await page.getByRole("button", { name: /测试会话 A/ }).click();
  await button(page, "加入队列").waitFor();
  assert.equal(await input.inputValue(), "继续");
  await input.fill("换个问题");
  assert.equal(await button(page, "加入队列").count(), 0);
});

test("lost queue receipt never resends or treats equal text as proof of delivery", async t => {
  const page = await open(t);
  let sends = 0, queues = 0;
  await connect(page, "codex", route => { sends++; return activeWriter(route); });
  await page.route("**/A/queue", route => { queues++; return route.abort(); });
  const input = page.getByRole("textbox", { name: "消息" });
  await input.fill("继续");
  await input.press("Enter");
  await button(page, "加入队列").click();
  await page.getByText(/未确认.*入队/).waitFor();
  assert.equal(await input.inputValue(), "继续");
  await input.press("Enter");
  await page.route("**/A/history*", route => queuedHistory(route, "different-id"));
  await button(page, "刷新对话").click();
  await page.getByRole("log").getByText("原会话已回复").waitFor();
  assert.equal(await input.inputValue(), "继续");
  assert.ok(await button(page, "发送消息").isDisabled());
  await page.route("**/A/history*", route => queuedHistory(route, "draft-a"));
  await button(page, "刷新对话").click();
  await page.waitForFunction(() => document.querySelector("textarea").value === "");
  assert.equal(sends, 1);
  assert.equal(queues, 1);
});

test("a rejected queue request keeps the draft usable and reports the actual problem", async t => {
  const page = await open(t);
  await connect(page, "codex", activeWriter);
  const input = page.getByRole("textbox", { name: "消息" });
  for (const [status, reason] of [[401, "登录已失效"], [501, "不支持排队"], [409, "失效"]]) {
    await page.route("**/A/queue", route => route.fulfill({ status, json: { error: "rejected" } }));
    await input.fill("继续");
    await input.press("Enter");
    await button(page, "加入队列").click();
    await page.getByRole("alert").filter({ hasText: reason }).waitFor();
    if (status === 401) {
      assert.ok(await input.isHidden());
      await login(page);
      await input.waitFor();
      await page.waitForFunction(() => !document.querySelector("textarea").disabled);
    }
    assert.equal(await input.inputValue(), "继续");
    assert.ok(await button(page, "发送消息").isEnabled());
  }
});

test("tracking timeout allows a manual check without another submission", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex", activeWriter);
  let writes = 0;
  await page.route("**/A/queue", route => {
    writes++;
    return route.fulfill({ status: 202, json: { sessionId: "A", requestId: "draft-a", queueId: "native-q" } });
  });
  const input = page.getByRole("textbox", { name: "消息" });
  await input.fill("继续");
  await input.press("Enter");
  await button(page, "加入队列").click();
  await page.getByText(/已加入.*队列/).waitFor();
  await input.fill("下一条草稿");
  await page.clock.fastForward(125000);
  await button(page, "停止跟踪").click();
  assert.equal(await input.inputValue(), "下一条草稿");
  assert.ok(await button(page, "发送消息").isEnabled());
  assert.equal(writes, 1);
});

test("a live Codex turn may look interrupted to a separate history reader", async t => {
  const page = await open(t);
  await connect(page, "codex", activeWriter);
  await page.route("**/A/queue", route => route.fulfill({
    status: 202, json: { sessionId: "A", requestId: "draft-a", queueId: "native-q" },
  }));
  const input = page.getByRole("textbox", { name: "消息" });
  await input.fill("继续");
  await input.press("Enter");
  await button(page, "加入队列").click();
  await page.getByText(/已加入.*队列/).waitFor();
  await page.route("**/A/history*", route => route.fulfill({ json: {
    sessionId: "A", nextCursor: null, turns: [{
      id: "queued", status: "interrupted", completedAt: null, error: null,
      items: [{ ...user("继续"), clientId: "draft-a" }],
    }],
  } }));
  await button(page, "刷新对话").click();
  await page.getByRole("log").getByText("继续", { exact: true }).waitFor();
  await input.fill("下一轮");
  assert.ok(await button(page, "发送消息").isDisabled());
  assert.doesNotMatch(await page.getByRole("log").innerText(), /本轮未完成/);
  await page.route("**/A/history*", route => queuedHistory(route, "draft-a"));
  await page.getByText("原会话已回复").waitFor({ timeout: 8000 });
  assert.equal(await input.inputValue(), "下一轮");
  assert.ok(await button(page, "发送消息").isEnabled());
});

test("queue tracking after a failed switch back recovers without leaving an error or loading state", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex", activeWriter);
  await page.route("**/A/queue", route => route.fulfill({
    status: 202, json: { sessionId: "A", requestId: "draft-a", queueId: "native-q" },
  }));
  const input = page.locator("#message");
  await input.fill("继续");
  await input.press("Enter");
  await button(page, "加入队列").click();
  await page.getByText(/已加入.*队列/).waitFor();
  await input.fill("下一条消息");
  await button(page, "加载更多会话").click();
  await page.getByRole("button", { name: /测试会话 B/ }).click();
  await page.getByText("问题 B", { exact: true }).waitFor();
  await page.route("**/A/history*", r => queuedHistory(r, "draft-a"));
  await page.route("**/A/history*", r => r.fulfill({
    status: 503, json: { error: "历史读取暂时不可用" },
  }), { times: 2 });
  await page.getByRole("button", { name: /测试会话 A/ }).click();
  await page.getByText("历史读取暂时不可用").waitFor();
  const failed = page.waitForResponse("**/A/history*");
  await page.clock.fastForward(3100);
  assert.equal((await failed).status(), 503);
  await page.waitForFunction(() => !document.querySelector("#reload").disabled);
  assert.equal(await page.getByText("正在读取会话…").count(), 0);
  await page.clock.fastForward(3100);
  await page.getByText("原会话已回复").waitFor();
  assert.equal(await page.getByText("历史读取暂时不可用").count(), 0);
  assert.equal(await input.inputValue(), "下一条消息");
  assert.ok(await button(page, "发送消息").isEnabled());
});

test("a stalled history request cannot extend the queue tracking deadline", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex", activeWriter);
  await page.route("**/A/queue", route => route.fulfill({
    status: 202, json: { sessionId: "A", requestId: "draft-a", queueId: "native-q" },
  }));
  const input = page.getByRole("textbox", { name: "消息" });
  await input.fill("继续");
  await input.press("Enter");
  await button(page, "加入队列").click();
  await page.getByText(/已加入.*队列/).waitFor();
  await input.fill("保留这段文字");
  await page.route("**/A/history*", () => {});
  const poll = page.waitForRequest("**/A/history*");
  await page.clock.fastForward(3100);
  await poll;
  await page.clock.fastForward(120000);
  await button(page, "停止跟踪").click();
  assert.ok(await button(page, "刷新对话").isEnabled());
  assert.equal(await input.inputValue(), "保留这段文字");
  assert.ok(await button(page, "发送消息").isEnabled());
});

test("an expired login stops background checks and keeps the next draft", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex", activeWriter);
  await page.route("**/A/queue", route => route.fulfill({
    status: 202, json: { sessionId: "A", requestId: "draft-a", queueId: "native-q" },
  }));
  const input = page.getByRole("textbox", { name: "消息" });
  await input.fill("继续");
  await input.press("Enter");
  await button(page, "加入队列").click();
  await page.getByText(/已加入.*队列/).waitFor();
  await input.fill("下一条草稿");
  let reads = 0;
  await page.route("**/A/history*", route => {
    reads++;
    return route.fulfill({ status: 401, json: {} });
  }, { times: 1 });
  await page.clock.fastForward(3100);
  await page.getByRole("alert").filter({ hasText: "登录已失效" }).waitFor();
  await page.clock.fastForward(31000);
  assert.equal(reads, 1);
  assert.ok(await input.isHidden());
  await login(page);
  await button(page, "停止跟踪").waitFor();
  assert.equal(await input.inputValue(), "下一条草稿");
});

test("a stalled queue submission preserves the draft and stops waiting without resending", async t => {
  const page = await open(t);
  await page.clock.install();
  let writes = 0;
  await connect(page, "codex", activeWriter);
  await page.route("**/A/queue", () => { writes++; });
  const input = page.getByRole("textbox", { name: "消息" });
  await input.fill("继续");
  await input.press("Enter");
  const submission = page.waitForRequest("**/A/queue");
  await button(page, "加入队列").click();
  await submission;
  await page.clock.fastForward(125000);
  await button(page, "停止跟踪").waitFor();
  assert.equal(await input.inputValue(), "继续");
  assert.ok(await input.isEnabled());
  assert.ok(await button(page, "发送消息").isDisabled());
  await button(page, "停止跟踪").click();
  assert.equal(writes, 1);
});

test("DSH on LAN HTTP can send and retry without crypto.randomUUID", async t => {
  const page = await open(t, 390, true);
  assert.equal(await page.evaluate(() => isSecureContext), false);
  const sent = [];
  await connect(page, "dsh", route => {
    sent.push(route.request().postDataJSON());
    if (sent.length === 1) return route.fulfill({ status: 409, json: { error: "session/writer-held" } });
    return stream(route, [
      { method: "item/completed", params: { threadId: "A", item: reply("收到局域网消息") } },
      { ...completed, type: "dsh.event" },
    ]);
  });
  const input = page.getByRole("textbox", { name: "消息" });
  await input.fill("第一次");
  await input.press("Enter");
  await page.getByRole("alert").filter({ hasText: "占用" }).waitFor();
  await input.press("Enter");
  await page.getByText("收到局域网消息", { exact: true }).waitFor();
  await input.fill("第二次");
  await input.press("Enter");
  await page.getByText("收到局域网消息", { exact: true }).nth(1).waitFor();
  assert.ok(sent[0].requestId);
  assert.deepEqual(sent[0], sent[1]);
  assert.ok(sent[2].requestId);
  assert.notEqual(sent[1].requestId, sent[2].requestId);
});

test("Codex renders the final message once and reports an interrupted stream", async t => {
  const page = await open(t);
  const sent = [];
  await connect(page, "codex", route => {
    sent.push(route.request().postDataJSON());
    const params = { threadId: "A", turnId: "t2" };
    return stream(route, sent.length > 1 ? [accepted] : [
      accepted,
      { type: "codex.event", method: "item/agentMessage/delta", params: { ...params, itemId: "x", delta: "实际" } },
      { type: "codex.event", method: "item/completed", params: { ...params, item: { ...reply("实际回复"), id: "x" } } },
      completed,
    ]);
  });
  const input = page.getByRole("textbox", { name: "消息" });
  await input.fill("新提问");
  await input.press("Enter");
  await page.getByText("实际回复", { exact: true }).waitFor();
  assert.equal((await page.getByRole("log").innerText()).match(/实际/g).length, 1);
  assert.deepEqual(sent, [{ text: "新提问", approvals: true, activity: true, recovery: true }]);
  await input.fill("第二次提问");
  await button(page, "发送消息").click();
  await page.getByRole("alert").filter({ hasText: "中断" }).waitFor();
  assert.equal(sent.length, 2);
});

test("DSH conflict retains the draft and reuses its request ID on retry", async t => {
  const page = await open(t, 390);
  const sent = [];
  await connect(page, "dsh", route => {
    const data = route.request().postDataJSON();
    sent.push(data);
    if (sent.length === 1) return route.fulfill({ status: 409, json: { error: "session/writer-held" } });
    return stream(route, [
      { type: "turn.accepted", sessionId: "A", requestId: data.requestId },
      { type: "dsh.event", method: "item/completed", params: { threadId: "A", turnId: "t2", item: reply("重试成功") } },
      { ...completed, type: "dsh.event" },
    ]);
  });
  const input = page.getByRole("textbox", { name: "消息" });
  await input.fill("继续");
  await button(page, "发送消息").click();
  await page.getByRole("alert").filter({ hasText: "占用" }).waitFor();
  assert.equal(await input.inputValue(), "继续");
  await button(page, "发送消息").click();
  await page.getByText("重试成功", { exact: true }).waitFor();
  assert.ok(sent[0].requestId);
  assert.deepEqual(sent[0], sent[1]);
  assert.equal(sent.length, 2);
});

test("an unresponsive direct send eventually releases the composer without resubmitting", async t => {
  const page = await open(t);
  await page.clock.install();
  const sent = [];
  await connect(page, "dsh", route => {
    sent.push(route.request().postDataJSON());
    if (sent.length === 1) return;
    return stream(route, [{ ...completed, type: "dsh.event" }]);
  });
  const input = page.getByRole("textbox", { name: "消息" });
  await input.fill("超时的提问");
  const post = page.waitForRequest("**/A/messages");
  await input.press("Enter");
  await post;
  await page.clock.fastForward(300000);
  assert.ok(await input.isDisabled(), "allow the proxy its full five-minute turn");
  await page.clock.fastForward(60000);
  await page.getByRole("alert").filter({ hasText: "超时" }).waitFor();
  assert.equal(sent.length, 1);
  assert.ok(await input.isEditable());
  assert.equal(await input.inputValue(), "超时的提问");
  await input.press("Enter");
  await page.getByText("本轮没有文字回复").waitFor();
  assert.deepEqual(sent[0], sent[1]);
  assert.equal(sent.length, 2);
});

test("refresh after a dropped DSH stream clears only a confirmed draft", async t => {
  const page = await open(t);
  const input = page.getByRole("textbox", { name: "消息" });
  let requestId;
  await connect(page, "dsh", route => {
    requestId = route.request().postDataJSON().requestId;
    return stream(route, [{ type: "turn.accepted", sessionId: "A", requestId }]);
  });
  await input.fill("测试断线");
  await input.press("Enter");
  await page.getByRole("alert").filter({ hasText: "中断" }).waitFor();
  assert.equal(await input.inputValue(), "测试断线");
  await page.route("**/A/history*", route => route.fulfill({ json: {
    sessionId: "A", nextCursor: null, turns: [{
      id: "t2", status: "completed", items: [{ ...user("测试断线"), requestId }, reply("已写回")],
    }],
  } }));
  await button(page, "刷新对话").click();
  await page.getByText("已写回").waitFor();
  assert.equal(await input.inputValue(), "");
});

test("a deliberate resend after a terminal DSH model failure starts a fresh turn", async t => {
  const page = await open(t);
  const sent = [];
  await connect(page, "dsh", route => {
    const { requestId } = route.request().postDataJSON();
    sent.push(requestId);
    return stream(route, [
      { type: "turn.accepted", sessionId: "A", requestId },
      { type: "turn.error", sessionId: "A", requestId, turnId: "t2", errorCode: "AUTH", message: "DSH turn failed (AUTH)" },
    ]);
  });
  const input = page.getByRole("textbox", { name: "消息" });
  await input.fill("再试一次");
  await input.press("Enter");
  await page.getByRole("alert").filter({ hasText: "AUTH" }).waitFor();
  await input.press("Enter");
  await page.getByRole("alert").filter({ hasText: "AUTH" }).waitFor();
  assert.equal(sent.length, 2);
  assert.notEqual(sent[0], sent[1]);
});

test("DSH history does not clear a dropped draft based on an earlier answer", async t => {
  const page = await open(t);
  const sent = [];
  await connect(page, "dsh", route => {
    const { requestId } = route.request().postDataJSON();
    sent.push(requestId);
    return stream(route, [{ type: "turn.accepted", sessionId: "A", requestId }]);
  });
  const input = page.getByRole("textbox", { name: "消息" });
  await input.fill("追问内容");
  await input.press("Enter");
  await page.getByRole("alert").filter({ hasText: "中断" }).waitFor();
  await page.route("**/A/history*", route => route.fulfill({ json: {
    sessionId: "A", nextCursor: null, turns: [{
      id: "t2", status: "completed", items: [reply("之前的回答"), { ...user("追问内容"), requestId: sent[0] }],
    }],
  } }));
  await button(page, "刷新对话").click();
  await page.getByText("之前的回答").waitFor();
  assert.equal(await input.inputValue(), "追问内容");
  await page.getByRole("alert").filter({ hasText: "没有文字回复" }).waitFor();
  await input.press("Enter");
  await page.getByRole("alert").filter({ hasText: "中断" }).waitFor();
  assert.equal(sent.length, 2);
  assert.notEqual(sent[0], sent[1]);
});

test("DSH preserves an uncertain ID and retires it on confirmed interruption without an error code", async t => {
  const page = await open(t);
  const sent = [];
  await connect(page, "dsh", route => {
    const { requestId } = route.request().postDataJSON();
    sent.push(requestId);
    const end = sent.length === 1 ? { message: "上游断开" } : { turnId: "t2", message: "本轮中止" };
    return stream(route, [
      { type: "turn.accepted", sessionId: "A", requestId },
      { type: "turn.error", sessionId: "A", requestId, ...end },
    ]);
  });
  const input = page.getByRole("textbox", { name: "消息" });
  await input.fill("重新开始");
  for (const reason of ["上游断开", "本轮中止", "本轮中止"]) {
    await input.press("Enter");
    await page.getByRole("alert").filter({ hasText: reason }).waitFor();
    assert.equal(await input.inputValue(), "重新开始");
  }
  assert.equal(sent.length, 3);
  assert.equal(sent[0], sent[1]);
  assert.notEqual(sent[1], sent[2]);
});

test("split UTF-8 renders before the response closes and the composer waits for EOF", async t => {
  const page = await open(t);
  await connect(page, "codex");
  // A fulfilled Playwright route delivers the whole body at once. Keep this
  // response open after its final event, as a CLI can still be shutting down.
  await page.evaluate(({ accepted, completed }) => {
    const fetch = window.fetch;
    window.fetch = (url, init) => {
      if (init?.method !== "POST") return fetch(url, init);
      return new Response(new ReadableStream({
        start(controller) {
          const delta = { method: "item/agentMessage/delta", params: { threadId: "A", turnId: "t2", delta: "分段回答" } };
          const data = new TextEncoder().encode([delta, completed].map(e => JSON.stringify(e) + "\n").join(""));
          const cut = data.findIndex(b => b > 127) + 1;
          window.acceptMessage = () => controller.enqueue(new TextEncoder().encode(JSON.stringify(accepted) + "\n"));
          window.sendAnswer = () => {
            controller.enqueue(data.slice(0, cut));
            controller.enqueue(data.slice(cut));
          };
          window.finishResponse = () => controller.close();
        },
      }));
    };
  }, { accepted, completed });
  const input = page.getByRole("textbox", { name: "消息" });
  await input.fill("分段提问");
  await input.press("Enter");
  await page.getByText("发送中", { exact: true }).waitFor();
  await page.evaluate(() => window.acceptMessage());
  await page.getByText("已接受", { exact: true }).waitFor();
  await page.evaluate(() => window.sendAnswer());
  await page.getByText("分段回答", { exact: true }).waitFor();
  await page.getByText("生成中", { exact: true }).waitFor();
  assert.equal(await input.inputValue(), "", "avoid showing the sent question in both the transcript and draft");
  assert.ok(await input.isDisabled(), "prematurely abandoned the streaming response");
  await page.evaluate(() => window.finishResponse());
  await page.waitForFunction(() => !document.querySelector("textarea").disabled);
  await page.getByText("已完成", { exact: true }).waitFor();
  assert.equal(await input.inputValue(), "");
});

test("a disconnect after turn completion keeps the answer and never restores a sent prompt", async t => {
  const page = await open(t);
  await connect(page, "codex");
  await page.evaluate(({ accepted, completed }) => {
    const fetch = window.fetch;
    window.fetch = (url, init) => {
      if (init?.method !== "POST") return fetch(url, init);
      return new Response(new ReadableStream({
        start(controller) {
          const item = { method: "item/completed", params: {
            threadId: "A", turnId: "t2", item: { type: "agentMessage", text: "已完成的回复" },
          } };
          controller.enqueue(new TextEncoder().encode([accepted, item, completed].map(e => JSON.stringify(e) + "\n").join("")));
          window.dropConnection = () => controller.error(new TypeError("network disconnected"));
        },
      }));
    };
  }, { accepted, completed });
  const input = page.getByRole("textbox", { name: "消息" });
  await input.fill("已经提交的问题");
  await input.press("Enter");
  await page.getByText("已完成的回复", { exact: true }).waitFor();
  await page.evaluate(() => window.dropConnection());
  await page.waitForFunction(() => !document.querySelector("textarea").disabled);
  assert.equal(await input.inputValue(), "");
  assert.match(await page.getByRole("log").innerText(), /已经提交的问题[^]*已完成的回复/);
  assert.ok(await button(page, "发送消息").isDisabled());
});

test("an example can be reopened through its own route without loading private history", async t => {
  const page = await open(t);
  const reads = [];
  page.on("request", request => {
    if (new URL(request.url()).pathname.startsWith("/api/v1/")) reads.push(request.method());
  });
  await button(page, "浏览示例").click();
  await page.getByRole("log").locator("pre").first().waitFor();
  assert.equal(new URL(page.url()).hash, "#/examples");
  await page.reload();
  await page.getByRole("log").locator("pre").first().waitFor();
  assert.deepEqual(reads, []);
  await button(page, "返回登录").click();
  await button(page, "连接本机").waitFor();
});

test("mobile drawer dims the conversation and can be dismissed outside", async t => {
  const page = await open(t, 375);
  await button(page, "浏览示例").click();
  await button(page, "打开会话列表").click();
  assert.ok(await page.locator("main").evaluate(node => node.inert));
  assert.equal(await page.getByRole("link", { name: "跳到对话" }).count(), 0);
  assert.equal(await page.locator("#scrim").isVisible(), true);
  await page.mouse.click(365, 200);
  await button(page, "打开会话列表").waitFor();
  assert.equal(await page.locator("main").evaluate(node => node.inert), false);
  assert.equal(await page.getByRole("link", { name: "跳到对话" }).count(), 1);
});

test("a single line Markdown quote has no extra blank lines from the renderer", async t => {
  const page = await open(t);
  await connect(page, "codex", route => stream(route, [
    accepted, { method: "item/completed", params: { threadId: "A", item: reply("> 只有一行") } }, completed,
  ]));
  await page.locator("#message").fill("引用");
  await button(page, "发送消息").click();
  const quote = page.locator("blockquote");
  await quote.waitFor();
  assert.ok(await quote.evaluate(node => node.offsetHeight < parseFloat(getComputedStyle(node).lineHeight) * 2));
});

test("one cookie check per page load even when React remounts effects", async t => {
  const page = await open(t);
  let checks = 0;
  page.on("request", request => {
    if (request.method() === "GET" && request.url().endsWith("/browser-session")) checks++;
  });
  await page.reload();
  await button(page, "连接本机").waitFor();
  assert.equal(checks, 1);
});

test("switching back during writeback keeps the completed reply until native history catches up", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex", route => stream(route, [
    accepted, { method: "item/completed", params: { threadId: "A", item: reply("正在写回的回复") } }, completed,
  ]));
  await page.locator("#message").fill("原文");
  await button(page, "发送消息").click();
  await page.getByText("正在写回的回复").waitFor();
  await button(page, "加载更多会话").click();
  await page.getByRole("button", { name: /测试会话 B/ }).click();
  await page.getByText("问题 B", { exact: true }).waitFor();
  assert.equal(await page.getByText("正在写回的回复").count(), 0);
  await page.getByRole("button", { name: /测试会话 A/ }).click();
  await page.getByText("问题 A", { exact: true }).waitFor();
  assert.equal(await page.getByText("正在写回的回复").count(), 1);
  await page.route("**/A/history*", route => route.fulfill({ json: { sessionId: "A", turns: [
    { id: "t2", status: "completed", items: [user("原文"), reply("原生确认的回复")] },
    { id: "t1", status: "completed", items: [user("问题 A")] },
  ] } }));
  await page.clock.fastForward(9000);
  await page.getByText("原生确认的回复").waitFor();
  assert.equal(await page.getByText("正在写回的回复").count(), 0);
  assert.equal(await page.getByText("原文", { exact: true }).count(), 1);
});

test("loading an older page respects scrolling while that page is in flight", async t => {
  const page = await open(t);
  await connect(page, "codex");
  const older = Promise.withResolvers();
  await page.route("**/A/history*", r => {
    if (new URL(r.request().url()).searchParams.has("cursor"))
      return older.promise.then(json => r.fulfill({ json }));
    return r.fulfill({ json: { sessionId: "A", nextCursor: "older", turns: [
      { id: "t1", status: "completed", items: [reply("原有记录\n".repeat(75))] },
    ] } });
  });
  await button(page, "刷新对话").click();
  await page.getByText(/原有记录/).waitFor();
  const scroll = page.locator("#scroll");
  await scroll.evaluate(el => { el.scrollTop = 0; });
  const requested = page.waitForRequest("**/A/history?cursor=older&view=messages");
  await button(page, "加载更早的消息").click();
  await requested;
  const before = await scroll.evaluate(el => {
    el.scrollTop = 137;
    return el.scrollHeight - el.scrollTop;
  });
  older.resolve({ sessionId: "A", turns: [
    { id: "t0", status: "completed", items: [reply("更早的记录\n".repeat(35))] },
  ] });
  await page.getByText(/更早的记录/).waitFor();
  const after = await scroll.evaluate(el => el.scrollHeight - el.scrollTop);
  assert.ok(Math.abs(after - before) < 2, `distance from bottom changed from ${before} to ${after}`);
});

test("a failed older page does not move the reader when a newer message arrives", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex");
  const first = { id: "t1", status: "completed", items: [user("问题 A"), reply("原有内容\n".repeat(75))] };
  let next = false;
  await page.route("**/A/history*", route => {
    if (new URL(route.request().url()).searchParams.has("cursor"))
      return route.fulfill({ status: 500, json: { error: "暂时无法读取旧页" } });
    const added = { id: "t2", status: "completed", items: [user("新问题"), reply("新消息\n".repeat(55))] };
    return route.fulfill({ json: { sessionId: "A", nextCursor: "older", turns: next ? [added, first] : [first] } });
  });
  await button(page, "刷新对话").click();
  await page.getByText(/原有内容/).waitFor();
  await button(page, "加载更早的消息").click();
  await page.getByText("暂时无法读取旧页").waitFor();
  await page.locator("#scroll").evaluate(el => { el.scrollTop = 41; el.dispatchEvent(new Event("scroll")); });
  next = true;
  await page.clock.fastForward(9000);
  await page.getByText("新问题").waitFor();
  assert.equal(await page.locator("#scroll").evaluate(el => el.scrollTop), 41);
});

test("the independent UI can preview examples while its proxy is offline", async t => {
  const page = await open(t);
  await page.route("**/api/v1/browser-session", route => route.abort());
  await page.reload();
  await button(page, "重试加载").waitFor();
  assert.ok(await button(page, "浏览示例").isVisible());
  await button(page, "浏览示例").click();
  await page.getByRole("log").locator("pre").first().waitFor();
  await page.unroute("**/api/v1/browser-session");
  await button(page, "返回登录").click();
  await button(page, "连接本机").waitFor();
});

test("a missing conversation bundle offers a reload instead of a blank page", async t => {
  const page = await open(t);
  // The preloader and dynamic import may fetch the same retired hash separately.
  const chunk = "**/web/assets/Chat-*.js";
  await page.route(chunk, route => route.fulfill({ status: 404, body: "" }));
  await button(page, "浏览示例").click();
  await button(page, "重新加载网页").waitFor();
  await page.unroute(chunk);
  await button(page, "重新加载网页").click();
  await page.getByRole("log").locator("pre").first().waitFor();
  await button(page, "返回登录").click();
  await button(page, "连接本机").waitFor();
});

test("DSH keeps the draft and request ID when a response belongs to another request", async t => {
  const page = await open(t);
  const posts = [];
  await connect(page, "dsh", route => {
    const data = route.request().postDataJSON();
    posts.push(data);
    const requestId = posts.length === 1 ? "different" : data.requestId;
    const text = posts.length === 1 ? "别的回复" : "确认本次回复";
    return stream(route, [
      { type: "turn.accepted", sessionId: "A", requestId },
      { method: "item/completed", requestId, params: { threadId: "A", turnId: "t2", item: reply(text) } },
      { ...completed, type: "dsh.event", requestId },
    ]);
  });
  const input = page.locator("#message");
  await input.fill("需要核对的消息");
  await input.press("Enter");
  await page.waitForFunction(() => !document.querySelector("#message").disabled);
  assert.equal(await input.inputValue(), "需要核对的消息");
  assert.equal(await page.getByText("别的回复").count(), 0);
  assert.match(await page.getByRole("alert").innerText(), /请求/);
  await input.press("Enter");
  await page.getByText("确认本次回复", { exact: true }).waitFor();
  assert.ok(posts[0].requestId);
  assert.deepEqual(posts, [posts[0], posts[0]]);
});

test("DSH displays the working directory confirmed at acceptance without waiting for a list refresh", async t => {
  const page = await open(t);
  await connect(page, "dsh", route => {
    const { requestId } = route.request().postDataJSON();
    return stream(route, [
      { type: "turn.accepted", sessionId: "A", cwd: "/tmp/新目录", requestId },
      { method: "item/completed", requestId, params: { threadId: "A", item: reply("已在新目录完成") } },
      { ...completed, type: "dsh.event", requestId },
    ]);
  });
  await page.locator("#message").fill("继续工作");
  await page.locator("#message").press("Enter");
  await page.getByText("已在新目录完成", { exact: true }).waitFor();
  assert.match(await page.locator("header").innerText(), /新目录/);
  assert.match(await page.getByRole("navigation").innerText(), /新目录/);
  await button(page, "会话详情").click();
  assert.match(await page.getByRole("dialog").innerText(), /新目录[^]*中文项目/);
});

for (const preview of [false, true]) {
  test("DSH keeps the retry ID on re-login" + (preview ? " via examples" : " without examples"), async t => {
    const page = await open(t);
    const seen = [];
    await connect(page, "dsh", r => {
      const { requestId } = r.request().postDataJSON();
      seen.push(requestId);
      return stream(r, [{ type: "turn.accepted", sessionId: "A", requestId }]);
    });
    const input = page.locator("#message");
    await input.fill("待核对的原文");
    await input.press("Enter");
    await page.getByText(/回复中断/).waitFor();
    await page.route("**/api/v1/sessions", r => r.fulfill({ status: 401, json: {} }), { times: 1 });
    await button(page, "刷新会话列表").click();
    await page.getByText(/草稿已保留/).waitFor();
    await page.context().clearCookies();
    if (preview) {
      await button(page, "浏览示例").click();
      await button(page, "返回登录").click();
    }
    await button(page, "连接本机").waitFor();
    await login(page);
    await page.getByText("问题 A", { exact: true }).waitFor();
    const restored = await input.inputValue();
    assert.equal(restored, "待核对的原文");
    await input.press("Enter");
    await page.getByText(/回复中断/).waitFor();
    assert.equal(seen.length, 2);
    assert.ok(seen[0]);
    assert.equal(seen[0], seen[1]);
  });
}

test("logout from another tab while browsing examples clears the private draft", async t => {
  const page = await open(t);
  await connect(page, "dsh");
  await page.locator("#message").fill("其他登录不可见");
  await page.evaluate(() => { location.hash = "/examples"; });
  await button(page, "返回登录").waitFor();
  assert.equal(await page.getByText("问题 A", { exact: true }).count(), 0);
  const other = await page.context().newPage();
  other.setDefaultTimeout(3500);
  await other.route("**/api/v1/sessions", r => r.fulfill({ json: { sessions: [] } }));
  await other.goto(url);
  await button(other, "断开连接").click();
  await button(other, "连接本机").waitFor();
  await button(page, "返回登录").click();
  await button(page, "连接本机").waitFor();
  await login(page);
  await page.getByText("问题 A", { exact: true }).waitFor();
  assert.equal(await page.locator("#message").inputValue(), "");
});

test("an incomplete native status cannot prevent syncing newer desktop turns", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex", r => stream(r, [
    accepted, { method: "item/completed", params: { threadId: "A", item: reply("网页已收全") } }, completed,
  ]));
  await page.locator("#message").fill("网页提问");
  await button(page, "发送消息").click();
  await page.getByText("网页已收全", { exact: true }).waitFor();
  let reads = 0;
  await page.route("**/A/history*", r => {
    reads++;
    return r.fulfill({ json: { sessionId: "A", turns: [
      { id: "t3", status: "completed", items: [user("新的追问"), reply("新桌面回复")] },
      { id: "t2", status: "interrupted", completedAt: null, error: null, items: [user("网页提问")] },
      { id: "t1", status: "completed", items: [user("问题 A")] },
    ] } });
  });
  const polled = page.waitForResponse("**/A/history*");
  await page.clock.fastForward(9000);
  await polled;
  await page.getByText("新桌面回复", { exact: true }).waitFor();
  for (let i = 0; i < 3; i++) {
    await page.clock.fastForward(9000);
    await button(page, "刷新对话").click();
    await page.waitForFunction(() => !document.querySelector("#reload").disabled);
  }
  assert.ok(reads >= 4);
  await page.getByText("新桌面回复", { exact: true }).waitFor({ timeout: 1500 });
  assert.equal(await page.getByText("网页已收全", { exact: true }).count(), 1);
  assert.equal(await page.getByText("网页提问", { exact: true }).count(), 1);
});

test("raw HTML and reference links preserve literal content and destination", async t => {
  const page = await open(t);
  const raw = "<div>价格和公式 $x$</div>\n\n<pre>\n  a\n  b\n</pre>\n\n[详情][doc]\n\n[doc]: https://example.invalid/doc";
  await connect(page, "codex", r => stream(r, [
    accepted, { method: "item/completed", params: { threadId: "A", item: reply(raw) } }, completed,
  ]));
  await page.locator("#message").fill("查看原文");
  await button(page, "发送消息").click();
  const body = page.locator("#log .answer .content").nth(1);
  await body.and(page.locator(".markdown")).waitFor();
  const text = await body.innerText();
  assert.match(text, /<\/div>\n+<pre>/);
  assert.ok(text.includes("<pre>\n  a\n  b\n</pre>"));
  assert.equal(await body.locator("a, img").count(), 0);
  assert.deepEqual({
    marker: text.includes("\uE000"),
    source: text.includes("<div>价格和公式 $x$</div>"),
    destination: text.includes("https://example.invalid/doc"),
  }, { marker: false, source: true, destination: true });
});

for (const item of [
  { name: "matching turn", id: "t2", expected: "" },
  { name: "same prompt on a different turn", id: "t3", expected: "待核对的原文" },
  { name: "edited draft", id: "t2", edit: "我后来编辑过", expected: "我后来编辑过" },
  { name: "edited draft and confirmed failure", id: "t2", failed: true, edit: "新的问题", expected: "新的问题" },
  { name: "draft edited back to the same text", id: "t2", edit: "待核对的原文", expected: "待核对的原文" },
  { name: "different text on the accepted turn", id: "t2", native: "另一条消息", expected: "待核对的原文" },
]) {
  test("Codex reconciles a dropped response with " + item.name, async t => {
    const page = await open(t);
    let sends = 0;
    await connect(page, "codex", r => { sends++; return stream(r, [accepted]); });
    const input = page.locator("#message");
    await input.fill("待核对的原文");
    await input.press("Enter");
    await page.getByText(/回复中断/).waitFor();
    assert.ok(await button(page, "发送消息").isDisabled());
    if (item.edit) {
      await input.fill("编辑中");
      await input.fill(item.edit);
      assert.ok(await button(page, "发送消息").isDisabled());
    }
    const outcome = item.failed ? { status: "failed", error: { message: "原生确认失败" } } : { status: "completed" };
    const items = [user(item.native || "待核对的原文")];
    if (!item.failed) items.push(reply("历史已确认完成"));
    await page.route("**/A/history*", r => r.fulfill({ json: { sessionId: "A", turns: [
      { id: item.id, items, ...outcome },
      { id: "t1", status: "completed", items: [user("问题 A")] },
    ] } }));
    await button(page, "刷新对话").click();
    await page.getByText(item.failed ? /原生确认失败/ : "历史已确认完成").waitFor();
    assert.equal(sends, 1);
    assert.equal(await input.inputValue(), item.expected);
    assert.equal(await button(page, "发送消息").isEnabled(), !!item.edit);
    if (item.expected && !item.edit) {
      await button(page, "允许重新发送").click();
      assert.ok(await button(page, "发送消息").isEnabled());
      assert.equal(sends, 1);
    }
  });
}

test("automatic sync follows a dropped direct turn behind newer desktop messages", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex", r => stream(r, [accepted]));
  const input = page.locator("#message");
  await input.fill("等待历史写回");
  await input.press("Enter");
  await page.getByText(/回复中断/).waitFor();
  const question = user("等待历史写回");
  const before = { id: "t1", status: "completed", items: [user("问题 A")] };
  const desktop = n => ({ id: "t" + n, status: "completed", items: [reply("桌面回复 " + n)] });
  await page.route("**/A/history*", r => r.fulfill({ json: { sessionId: "A", turns: [
    desktop(3), { id: "t2", status: "interrupted", completedAt: null, items: [question] }, before,
  ] } }), { times: 1 });
  await page.clock.fastForward(9000);
  await page.getByText("桌面回复 3", { exact: true }).waitFor();
  assert.equal(await input.inputValue(), "等待历史写回");
  assert.ok(await button(page, "发送消息").isDisabled());
  await page.route("**/A/history*", r => {
    const cursor = new URL(r.request().url()).searchParams.get("cursor");
    const result = cursor === "gap"
      ? { turns: [{ id: "t2", status: "completed", items: [question, reply("写回完成")] }, before] }
      : { turns: [5, 4, 3].map(desktop), nextCursor: "gap" };
    return r.fulfill({ json: { sessionId: "A", ...result } });
  });
  await page.clock.fastForward(9000);
  await page.getByText("写回完成", { exact: true }).waitFor();
  assert.equal(await page.getByText("等待历史写回", { exact: true }).count(), 1);
  assert.equal(await input.inputValue(), "");
  assert.ok(await button(page, "允许重新发送").isHidden());
});

async function queueWithNextDraft(page) {
  await page.route("**/A/queue", r => r.fulfill({
    status: 202, json: { sessionId: "A", requestId: "draft-a", queueId: "q" },
  }));
  await page.locator("#message").fill("继续");
  await button(page, "发送消息").click();
  await button(page, "加入队列").click();
  await page.getByText(/已加入.*队列/).waitFor();
  await page.locator("#message").fill("我的下一条");
}

test("a late completion behind a newer turn updates both the queue and transcript", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex", activeWriter);
  await queueWithNextDraft(page);
  const question = { ...user("继续"), clientId: "draft-a" };
  const turns = [
    { id: "t3", status: "completed", items: [reply("新一轮桌面消息")] },
    { id: "t2", status: "interrupted", completedAt: null, error: null, items: [question] },
    { id: "t1", status: "completed", items: [user("问题 A")] },
  ];
  await page.route("**/A/history*", r => r.fulfill({ json: { sessionId: "A", turns } }));
  await page.clock.fastForward(3200);
  await page.getByText("新一轮桌面消息", { exact: true }).waitFor();
  await page.getByText(/正在等待结果/).waitFor();
  turns[1] = { id: "t2", status: "completed", items: [question, reply("补写的排队回复")] };
  await page.clock.fastForward(3200);
  await page.locator("#queuePanel").waitFor({ state: "hidden" });
  assert.equal(await page.locator("#message").inputValue(), "我的下一条");
  assert.ok(await button(page, "发送消息").isEnabled());
  await page.getByText("补写的排队回复", { exact: true }).waitFor({ timeout: 1500 });
  assert.equal(await page.getByText("补写的排队回复", { exact: true }).count(), 1);
  assert.equal(await page.getByText("尚未收到本轮的结束记录").count(), 0);
});

test("queue receipt beyond a three-turn page is found even when the chat was empty", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex", activeWriter);
  await page.route("**/A/history*", r => r.fulfill({ json: { sessionId: "A", turns: [] } }), { times: 1 });
  await button(page, "刷新对话").click();
  await page.getByText("暂无文字消息").waitFor();
  await queueWithNextDraft(page);
  const reads = [];
  await page.route("**/A/history*", r => {
    const params = new URL(r.request().url()).searchParams;
    const cursor = params.get("cursor");
    const limit = Number(params.get("limit") || "25");
    reads.push([cursor, limit]);
    const turns = [
      ...[5, 4, 3].map(n => ({ id: "t" + n, status: "completed", items: [user("新消息 " + n)] })),
      { id: "t2", status: "completed", items: [{ ...user("继续"), clientId: "draft-a" }, reply("首轮排队结果")] },
    ];
    const start = cursor ? Number(cursor) : 0;
    const nextCursor = start + limit < turns.length ? String(start + limit) : null;
    return r.fulfill({ json: { sessionId: "A", turns: turns.slice(start, start + limit), nextCursor } });
  });
  await page.clock.fastForward(3200);
  await page.getByText("新消息 5", { exact: true }).waitFor();
  if (await page.locator("#queuePanel").count()) {
    const read = page.waitForResponse("**/A/history*");
    await page.clock.fastForward(3200);
    await read;
    await page.waitForFunction(() => !document.querySelector("#reload").disabled);
  }
  assert.equal(await page.locator("#queuePanel").count(), 0, "history reads [cursor, limit] = " + JSON.stringify(reads));
  assert.equal(await page.getByText("首轮排队结果", { exact: true }).count(), 1);
  assert.equal(await page.locator("#message").inputValue(), "我的下一条");
});

test("an uncertain creation remains marked when the reader checks another chat", async t => {
  const page = await open(t);
  const project = { id: "p", name: "中文项目", cwd: "/tmp/中文项目", agent: "codex" };
  await page.route("**/api/v1/projects", r => r.fulfill({ json: { projects: [project] } }));
  await connect(page, "codex");
  let creates = 0;
  await page.route("**/projects/p/sessions", r => { creates++; return r.abort(); });
  await button(page, "在 中文项目 新建会话").click();
  const input = page.locator("#message");
  await input.fill("尚未核对的首条消息");
  await input.press("Enter");
  await page.getByText(/未能确认新会话/).waitFor();
  await page.getByRole("button", { name: /测试会话 A/ }).click();
  await page.getByText("问题 A", { exact: true }).waitFor();
  await button(page, "在 中文项目 新建会话").click();
  assert.equal(await input.inputValue(), "尚未核对的首条消息");
  assert.equal(creates, 1);
  assert.ok(await page.getByText(/未能确认新会话/).isVisible());
  await input.fill("");
  await input.fill("尚未核对的首条消息");
  assert.ok(await button(page, "发送消息").isDisabled());
  await input.press("Enter");
  await page.locator("#composer").evaluate(form => form.requestSubmit());
  await button(page, "允许重新创建").click();
  assert.ok(await button(page, "发送消息").isEnabled());
  assert.equal(creates, 1);
});

test("a Codex queue offer expires in the UI after five minutes", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex", activeWriter);
  const input = page.locator("#message");
  await input.fill("过期的确认");
  await input.press("Enter");
  await button(page, "加入队列").waitFor();
  await page.clock.fastForward(301000);
  assert.equal(await input.inputValue(), "过期的确认");
  const enqueue = button(page, "加入队列");
  assert.ok((await enqueue.isHidden()) || (await enqueue.isDisabled()));
});

async function anotherCodexTab(page, offered) {
  const other = await page.context().newPage();
  other.setDefaultTimeout(3500);
  await other.route("**/api/v1/sessions", r => r.fulfill({ json: { sessions: [topic("A", "codex")] } }));
  await other.route("**/A/history*", r => r.fulfill({ json: {
    sessionId: "A", turns: [{ id: "t1", status: "completed", items: [user("问题 A")] }],
  } }));
  await other.route("**/A/messages", r => r.fulfill(offered ? {
    status: 409, json: { code: "active_writer", requestId: "offer-b", error: "thread A already has an active writer" },
  } : { status: 502, json: { error: "发送失败" } }));
  await other.goto(url);
  await other.getByText("问题 A", { exact: true }).waitFor();
  return other;
}

for (const offered of [true, false]) {
  test("another tab retires the previous queue offer on " + (offered ? "a new offer" : "a failed direct send"), async t => {
    const page = await open(t);
    await connect(page, "codex", activeWriter);
    const input = page.locator("#message");
    await input.fill("第一个标签页的消息");
    await input.press("Enter");
    await button(page, "加入队列").waitFor();
    const other = await anotherCodexTab(page, offered);
    await other.locator("#message").fill("新标签页的消息");
    await other.locator("#message").press("Enter");
    if (offered) await button(other, "加入队列").waitFor();
    else await other.getByText("发送失败").waitFor();
    await page.bringToFront();
    assert.equal(await input.inputValue(), "第一个标签页的消息");
    await page.waitForFunction(() => !document.querySelector("#enqueue:enabled"), null, { timeout: 1000 });
  });
}

test("a definitive Codex failure releases the prompt without a second confirmation", async t => {
  const page = await open(t);
  await connect(page, "codex", r => stream(r, [
    accepted, { method: "turn/completed", params: { threadId: "A", turn: {
      id: "t2", status: "failed", error: { message: "本轮明确失败" },
    } } },
  ]));
  const input = page.locator("#message");
  await input.fill("允许再次发送");
  await input.press("Enter");
  await page.getByRole("alert").filter({ hasText: "本轮明确失败" }).waitFor();
  assert.equal(await input.inputValue(), "允许再次发送");
  assert.ok(await button(page, "发送消息").isEnabled());
  assert.ok(await button(page, "允许重新发送").isHidden());
});

for (const kind of ["create", "queue", "send"]) {
  test("leaving for examples with an in-flight " + kind + " never enables a blind retry", async t => {
    const page = await open(t);
    const project = { id: "p", name: "示例项目", cwd: "/tmp/demo", agent: "codex" };
    await page.route("**/api/v1/projects", r => r.fulfill({ json: { projects: [project] } }));
    await connect(page, "codex", activeWriter);
    const path = { create: "**/projects/p/sessions", queue: "**/A/queue", send: "**/A/messages" }[kind];
    let posts = 0;
    await page.route(path, () => { posts++; });
    if (kind === "create") await button(page, "在 示例项目 新建会话").click();
    const input = page.locator("#message");
    const request = page.waitForRequest(path);
    await input.fill("等待回执");
    await input.press("Enter");
    if (kind === "queue") await button(page, "加入队列").click();
    await request;
    await page.evaluate(() => { location.hash = "/examples"; });
    await button(page, "返回登录").click();
    await page.waitForFunction(() => document.querySelector("textarea")?.disabled === false);
    assert.equal(await input.inputValue(), "等待回执");
    assert.ok(await button(page, "发送消息").isDisabled());
    await input.press("Enter");
    assert.equal(posts, 1);
    if (kind === "queue") {
      await page.route("**/A/history*", r => r.fulfill({ json: {
        sessionId: "A", turns: [
          { id: "q", status: "completed", items: [{ ...user("等待回执"), clientId: "draft-a" }, reply("排队完成")] },
          { id: "t1", status: "completed", items: [user("问题 A")] },
        ],
      } }));
      await button(page, "刷新对话").click();
      await page.getByText("排队完成", { exact: true }).waitFor();
      assert.equal(await input.inputValue(), "");
    }
  });
}

for (const status of [502, 504]) {
  test("Codex requires confirmation after an inconclusive HTTP " + status, async t => {
    const page = await open(t);
    let sends = 0;
    await connect(page, "codex", r => {
      sends++;
      return r.fulfill({ status, json: { error: "无法取得启动回执" } });
    });
    const input = page.locator("#message");
    await input.fill("不要重复发送");
    await input.press("Enter");
    await page.getByRole("alert").filter({ hasText: "无法取得启动回执" }).waitFor();
    assert.equal(await input.inputValue(), "不要重复发送");
    assert.ok(await button(page, "发送消息").isDisabled());
    await input.fill("");
    await input.fill("不要重复发送");
    assert.ok(await button(page, "发送消息").isDisabled());
    await input.press("Enter");
    await button(page, "允许重新发送").click();
    assert.ok(await button(page, "发送消息").isEnabled());
    assert.equal(sends, 1);
  });
}

test("first Codex message with a new native ID and no turn receipt stays on the new session", async t => {
  const page = await open(t);
  const project = { id: "p", name: "首条项目", cwd: "/tmp/首条项目", agent: "codex" };
  await page.route("**/api/v1/projects", r => r.fulfill({ json: { projects: [project] } }));
  await connect(page, "codex");
  let creates = 0;
  await page.route("**/projects/p/sessions", r => {
    creates++;
    return stream(r, [
      { type: "session.created", sessionId: "N", cwd: project.cwd },
      { type: "turn.error", sessionId: "N", message: "首轮回执超时" },
    ]);
  });
  await button(page, "在 首条项目 新建会话").click();
  const input = page.locator("#message");
  await input.fill("首次提交");
  await input.press("Enter");
  await page.getByRole("alert").filter({ hasText: "首轮回执超时" }).waitFor();
  await input.fill("");
  await input.fill("首次提交");
  assert.ok(await button(page, "发送消息").isDisabled());
  await button(page, "允许重新发送").click();
  await page.route("**/N/messages", r => stream(r, [
    { type: "turn.accepted", sessionId: "N", turnId: "n-1" },
    { method: "turn/completed", params: { threadId: "N", turn: { id: "n-1", status: "completed" } } },
  ]));
  await input.press("Enter");
  await page.getByText("本轮没有文字回复", { exact: true }).waitFor();
  assert.equal(creates, 1);
});

test("an edited next prompt matching an uncertain queue submission survives its late receipt", async t => {
  const page = await open(t);
  await connect(page, "codex", activeWriter);
  await page.route("**/A/queue", r => r.abort());
  const input = page.locator("#message");
  await input.fill("继续");
  await input.press("Enter");
  await button(page, "加入队列").click();
  await page.getByText(/未确认.*入队/).waitFor();
  await input.fill("");
  await input.fill("继续");
  await page.route("**/A/history*", r => queuedHistory(r, "draft-a"));
  await button(page, "刷新对话").click();
  await page.getByText("原会话已回复", { exact: true }).waitFor();
  await page.locator("#queuePanel").waitFor({ state: "hidden" });
  assert.equal(await input.inputValue(), "继续");
  assert.ok(await button(page, "发送消息").isEnabled());
});

for (const [queued, rollback] of [[false, false], [true, false], [false, true], [true, true]]) {
  const condition = rollback ? "after a rollback" : "past the new anchor";
  test("a late " + (queued ? "queued" : "direct") + " message not present on the first sync is found " + condition, async t => {
    const page = await open(t);
    await page.clock.install();
    await connect(page, "codex", queued ? activeWriter : r => stream(r, [accepted]));
    if (queued) await queueWithNextDraft(page);
    else {
      await page.locator("#message").fill("继续");
      await button(page, "发送消息").click();
      await page.getByText(/回复中断/).waitFor();
    }
    const desktop = [5, 4, 3].map(n => ({ id: "t" + n, status: "completed", items: [reply("桌面 " + n)] }));
    const prior = { id: rollback ? "t0" : "t1", status: "completed", items: [user(rollback ? "更早的问题" : "问题 A")] };
    const receipt = { id: "t2", status: "completed", items: [
      { ...user("继续"), clientId: queued ? "draft-a" : undefined }, reply("迟到的结果"),
    ] };
    let gapReads = 0;
    await page.route("**/A/history*", r => {
      const cursor = new URL(r.request().url()).searchParams.get("cursor");
      const result = cursor === "gap"
        ? { turns: ++gapReads === 1 ? [prior] : [receipt, prior] }
        : { turns: desktop, nextCursor: "gap" };
      return r.fulfill({ json: { sessionId: "A", ...result } });
    });
    const tick = queued ? 3200 : 9000;
    await page.clock.fastForward(tick);
    await page.getByText("桌面 5", { exact: true }).waitFor();
    assert.equal(gapReads, 1);
    const read = page.waitForResponse("**/A/history*");
    await page.clock.fastForward(tick);
    await read;
    await page.getByText("迟到的结果", { exact: true }).waitFor({ timeout: 1500 });
    assert.equal(gapReads, 2);
    assert.equal(await page.locator("#message").inputValue(), queued ? "我的下一条" : "");
  });
}

test("returning to an interrupted queue after offer expiry still reconciles its client ID", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex", activeWriter);
  await page.route("**/A/queue", () => {});
  const input = page.locator("#message");
  await input.fill("继续");
  await input.press("Enter");
  await button(page, "加入队列").waitFor();
  await page.clock.fastForward(299000);
  const submitted = page.waitForRequest("**/A/queue");
  await button(page, "加入队列").click();
  await submitted;
  await page.clock.fastForward(2000);
  await page.evaluate(() => { location.hash = "/examples"; });
  await page.route("**/A/history*", r => queuedHistory(r, "draft-a"));
  await button(page, "返回登录").click();
  await page.getByText("原会话已回复", { exact: true }).waitFor();
  assert.equal(await input.inputValue(), "");
  assert.ok(await button(page, "允许重新发送").isHidden());
});

test("returning to a pending queue does not scan older history after clearing the cache", async t => {
  const page = await open(t);
  await connect(page, "codex", activeWriter);
  await queueWithNextDraft(page);
  await page.evaluate(() => { location.hash = "/examples"; });
  await button(page, "返回登录").waitFor();
  let older = 0;
  await page.route("**/A/history*", r => {
    if (new URL(r.request().url()).searchParams.has("cursor")) {
      older++;
      return r.fulfill({ status: 502, json: { error: "旧页不可用" } });
    }
    return r.fulfill({ json: { sessionId: "A", nextCursor: "older", turns: [
      { id: "t1", status: "completed", items: [user("问题 A")] },
    ] } });
  });
  await button(page, "返回登录").click();
  await button(page, "停止跟踪").waitFor();
  await page.waitForFunction(() => !document.querySelector("#reload").disabled);
  assert.equal(older, 0);
  assert.ok(await page.getByText("问题 A", { exact: true }).isVisible());
  assert.equal(await page.locator("#message").inputValue(), "我的下一条");
});

test("a phone shows the full retry action without scrolling the delivery notice", async t => {
  const page = await open(t, 320, true);
  await page.setViewportSize({ width: 320, height: 568 });
  await connect(page, "codex", r => stream(r, [accepted]));
  await page.locator("#message").fill("第一次");
  await button(page, "发送消息").click();
  const retry = button(page, "允许重新发送");
  await retry.waitFor();
  assert.ok(await retry.evaluate(el => el.getBoundingClientRect().bottom <= el.closest("#notice").getBoundingClientRect().bottom));
  assert.equal(await page.evaluate(() => document.body.scrollWidth), 320);
});


test("older delayed queue response cannot replace another tab's newer confirmation", { timeout: 15000 }, async t => {
  const page = await open(t);
  const delayed = Promise.withResolvers();
  await connect(page, "codex", r => delayed.resolve(r));
  const other = await anotherCodexTab(page, true);
  await page.locator("#message").fill("旧消息");
  await page.locator("#message").press("Enter");
  const route = await delayed.promise;
  await other.locator("#message").fill("新消息");
  await other.locator("#message").press("Enter");
  await button(other, "加入队列").waitFor();
  await activeWriter(route);
  await page.waitForFunction(() => !document.querySelector("#message").disabled);
  assert.equal(await page.locator("#message").inputValue(), "旧消息");
  assert.ok(await button(page, "加入队列").isHidden());
  assert.ok(await button(other, "加入队列").isEnabled());
});

test("a later native failure behind three newer desktop turns supersedes a provisional Codex answer", async t => {
  const page = await open(t);
  await page.clock.install();
  await connect(page, "codex", r => stream(r, [
    accepted, { method: "item/completed", params: { threadId: "A", item: reply("网页已完成") } }, completed,
  ]));
  await page.locator("#message").fill("原问题");
  await button(page, "发送消息").click();
  await page.getByText("网页已完成", { exact: true }).waitFor();
  const desktop = n => ({ id: "t" + n, status: "completed", items: [reply("桌面 " + n)] });
  const prior = { id: "t1", status: "completed", items: [user("问题 A")] };
  const provisional = { id: "t2", status: "interrupted", completedAt: null, items: [user("原问题")] };
  await page.route("**/A/history*", r => r.fulfill({ json: { sessionId: "A", turns: [
    desktop(3), provisional, prior,
  ] } }), { times: 1 });
  await page.clock.fastForward(9000);
  await page.getByText("桌面 3", { exact: true }).waitFor();
  assert.equal(await page.getByText("网页已完成", { exact: true }).count(), 1);
  await page.route("**/A/history*", r => {
    const cursor = new URL(r.request().url()).searchParams.get("cursor");
    const result = cursor
      ? { turns: [{ ...provisional, status: "failed", error: { message: "原生确认失败" } }, prior] }
      : { turns: [5, 4, 3].map(desktop), nextCursor: "gap" };
    return r.fulfill({ json: { sessionId: "A", ...result } });
  });
  await page.clock.fastForward(9000);
  await page.getByText("桌面 5", { exact: true }).waitFor();
  await page.getByText(/原生确认失败/).waitFor({ timeout: 1500 });
  assert.equal(await page.getByText("网页已完成", { exact: true }).count(), 0);
  assert.equal(await page.getByText("原问题", { exact: true }).count(), 1);
});

// All three machines have the same native project, session and turn IDs.
// The browser receives opaque route IDs only from the unified backend.
async function unified(page) {
  const proxies = [
    { proxyId: "a", name: "工作站", agent: "codex", online: true },
    { proxyId: "b", name: "笔记本", agent: "codex", online: true },
    { proxyId: "c", name: "实验机", agent: "dsh", online: true },
  ];
  const source = ({ proxyId, name, agent }) => ({ proxyId, proxyName: name, agent });
  const data = {
    proxies,
    projects: proxies.map((p, i) => ({
      ...source(p), id: "project-" + i, nativeId: "root", name: "中文项目", cwd: "/tmp/中文项目",
    })),
    sessions: proxies.map((p, i) => ({
      ...topic("global-" + i, p.agent), ...source(p), nativeId: "native-777", title: "会话 " + i,
    })),
    more: [],
  };
  await page.route("**/api/v1/projects", r => r.fulfill({ json: {
    projects: data.projects, assistants: data.assistants, proxies: data.proxies,
  } }));
  await page.route("**/api/v1/sessions*", r => {
    const more = new URL(r.request().url()).searchParams.has("cursor");
    return r.fulfill({ json: { proxies: data.proxies, sessions: more ? data.more : data.sessions,
      nextCursor: !more && data.more.length ? "next" : null } });
  });
  await page.route("**/api/v1/sessions/*/history*", r => {
    const sessionId = new URL(r.request().url()).pathname.split("/")[4];
    return r.fulfill({ json: { sessionId, turns: [
      { id: "same-turn", status: "completed", items: [reply("历史 " + sessionId)] },
    ] } });
  });
  return data;
}

const independentCwd = "/home/example/.sessionhub/codex/20261213-1234567890abcdef12345678";

async function independentSources(page) {
  const data = await unified(page);
  data.assistants = data.projects.map((p, i) => ({
    ...p, id: "assistant-" + i, nativeId: "independent", independent: true,
    cwd: "", name: p.agent === "codex" ? "Codex" : "DSH",
  }));
  data.projects = [];
  data.sessions.forEach((s, i) => { s.historyProjectId = "history-" + i; });
  return data;
}

test("official assistant logos follow the selected source in light and dark mode", async t => {
  const page = await open(t);
  await independentSources(page);
  await login(page);
  await page.getByText("历史 global-0").waitFor();
  const logo = async (parent, agent) => {
    const img = parent.locator("img");
    assert.equal(await img.count(), 1);
    const src = await img.evaluate(async element => {
      await element.decode();
      return element.currentSrc;
    });
    assert.equal(new URL(src).origin, new URL(page.url()).origin);
    assert.match(new URL(src).pathname, new RegExp("/" + agent + "(-[\\w-]+)?\\.(png|svg)$"));
    assert.equal(await img.getAttribute("alt"), "");
    return src;
  };
  for (const [agent, name] of [["codex", "Codex"], ["dsh", "DSH"]]) {
    if (agent === "dsh") {
      await button(page, "切换深色模式").click();
      await page.getByText("会话 2", { exact: true }).click();
      await page.getByText("历史 global-2").waitFor();
    }
    const src = await logo(button(page, name), agent);
    assert.equal(await logo(page.locator(".avatar").last(), agent), src);
    assert.equal(await logo(page.locator(".toolbar"), agent), src);
  }
  await button(page, "新建会话").click();
  const dialog = page.getByRole("dialog");
  await logo(button(dialog, "工作站 · Codex"), "codex");
  await logo(button(dialog, "实验机 · DSH"), "dsh");
  await button(dialog, "实验机 · DSH").click();
  await page.getByRole("heading", { name: "新建独立会话" }).waitFor();
  await logo(page.locator(".welcome"), "dsh");
  await logo(page.locator("#independent .row"), "dsh");
  await page.setViewportSize({ width: 320, height: 640 });
  await logo(page.locator(".toolbar"), "dsh");
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 320);
});

test("independent creation uses the chosen assistant, hides generated paths and keeps historical shortcuts", async t => {
  const page = await open(t);
  const data = await independentSources(page);
  data.proxies[2].online = false;
  const posts = [];
  await page.route("**/api/v1/projects/*/sessions", route => {
    posts.push([new URL(route.request().url()).pathname, route.request().postDataJSON()]);
    const fresh = {
      ...data.sessions[1], id: "fresh", nativeId: "native-fresh", title: "独立问题",
      independent: true, cwd: independentCwd, historyProjectId: undefined,
    };
    data.sessions.unshift(fresh);
    return stream(route, [
      { type: "session.created", sessionId: fresh.id, cwd: fresh.cwd, independent: true,
        proxyId: fresh.proxyId, proxyName: fresh.proxyName, nativeId: fresh.nativeId },
      { type: "turn.accepted", sessionId: fresh.id },
      { method: "item/completed", params: { threadId: fresh.id, item: reply("独立回复") } },
      { method: "turn/completed", params: { threadId: fresh.id, turn: { status: "completed" } } },
    ]);
  });
  await login(page);
  await page.getByText("历史 global-0").waitFor();
  await button(page, "新建会话").click();
  const dialog = page.getByRole("dialog");
  assert.doesNotMatch(await dialog.innerText(), /中文项目|\/tmp\//);
  assert.equal(await dialog.locator("input,textarea").count(), 0);
  assert.ok(await button(dialog, "实验机 · DSH").isDisabled());
  await button(dialog, "笔记本 · Codex").click();
  const input = page.locator("#message");
  await input.fill("独立问题");
  await button(page, "在 中文项目 新建会话 · 工作站 · Codex").click();
  assert.equal(await input.inputValue(), "");
  await input.fill("项目草稿");
  await button(page, "新建会话").click();
  await button(dialog, "笔记本 · Codex").click();
  assert.equal(await input.inputValue(), "独立问题");
  assert.deepEqual(posts, []);
  await input.press("Enter");
  await page.getByText("独立回复", { exact: true }).waitFor();
  assert.deepEqual(posts, [["/api/v1/projects/assistant-1/sessions", { text: "独立问题" }]]);
  await page.locator("#independent .row").filter({ hasText: "独立问题" }).waitFor();
  assert.doesNotMatch(await page.locator("body").innerText(), /1234567890abcdef/);
  await button(page, "会话详情").click();
  assert.ok((await dialog.innerText()).includes(independentCwd));
  await button(page, "关闭").click();
  await page.reload();
  await page.getByText("历史 fresh").waitFor();
  assert.equal(await page.locator("#independent .row").count(), 1);
  assert.equal(await page.locator("#projects .row").count(), 3);
  assert.doesNotMatch(await page.locator("body").innerText(), /1234567890abcdef/);
});

test("a filtered assistant opens directly and the project plus uses its own verified historical route", async t => {
  const page = await open(t);
  const data = await independentSources(page);
  delete data.sessions[0].historyProjectId;
  await login(page);
  await page.getByText("历史 global-0").waitFor();
  assert.ok(await button(page, "在 中文项目 新建会话 · 工作站 · Codex").isDisabled());
  await button(page, "DSH").click();
  await button(page, "新建会话").click();
  assert.equal(await page.getByRole("dialog").count(), 0);
  const composer = await page.locator("#composer").innerText();
  assert.match(composer, /实验机/);
  assert.match(composer, /DSH/);
  const input = page.locator("#message");
  await input.fill("独立草稿");
  await button(page, "在 中文项目 新建会话 · 实验机 · DSH").click();
  assert.equal(await input.inputValue(), "");
  await input.fill("同目录问题");
  const refresh = page.waitForResponse("**/api/v1/sessions");
  await button(page, "刷新会话列表").click();
  await refresh;
  await button(page, "刷新会话列表").click({ trial: true });
  assert.equal(await input.inputValue(), "同目录问题");
  const sent = page.waitForRequest("**/api/v1/projects/*/sessions");
  await page.route("**/api/v1/projects/*/sessions", r => r.fulfill({ status: 409, json: {} }));
  await input.press("Enter");
  const req = await sent;
  assert.equal(new URL(req.url()).pathname, "/api/v1/projects/history-2/sessions");
  assert.deepEqual(req.postDataJSON(), { text: "同目录问题" });
  await page.getByRole("alert").first().waitFor();
  assert.equal(await input.inputValue(), "同目录问题");
});

test("independent first send on a phone stays blocked after a lost response, even across assistant changes", async t => {
  const page = await open(t, 320);
  const data = await independentSources(page);
  // One machine serves two assistants. An uncertain send must only affect its own assistant.
  for (const row of [data.proxies[2], data.assistants[2], data.sessions[2]]) {
    row.proxyId = "a";
    if (row === data.proxies[2]) row.name = "工作站";
    else row.proxyName = "工作站";
  }
  const posts = [];
  await page.route("**/api/v1/projects/*/sessions", route => {
    posts.push(new URL(route.request().url()).pathname);
    return route.abort();
  });
  await login(page);
  await page.getByText("历史 global-0").waitFor();
  const create = async agent => {
    await button(page, "新建会话").click();
    const dialog = page.getByRole("dialog");
    assert.deepEqual(await dialog.locator("h3").allTextContents(), ["工作站", "笔记本"]);
    await button(dialog, "工作站 · " + agent).click();
    await page.getByRole("heading", { name: "新建独立会话" }).waitFor();
  };
  await create("DSH");
  const input = page.locator("#message");
  await input.fill("首次发送待核对");
  await button(page, "发送消息").click();
  await button(page, "允许重新创建").waitFor();
  await create("Codex");
  assert.equal(await input.inputValue(), "");
  await input.fill("另一份独立草稿");
  assert.ok(await button(page, "发送消息").isEnabled());
  await create("DSH");
  assert.equal(await input.inputValue(), "首次发送待核对");
  assert.ok(await button(page, "发送消息").isDisabled());
  await input.press("Enter");
  await button(page, "允许重新创建").click();
  assert.ok(await button(page, "发送消息").isEnabled());
  assert.deepEqual(posts, ["/api/v1/projects/assistant-2/sessions"]);
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 320);
});

test("a project keeps its uncertain send across configured and historical routes", async t => {
  const page = await open(t);
  const data = await independentSources(page);
  const preset = {
    proxyId: "a", proxyName: "工作站", agent: "codex", id: "preset", name: "中文项目", cwd: "/tmp/中文项目",
  };
  data.projects.push(preset);
  const posts = [];
  await page.route("**/api/v1/projects/*/sessions", route => {
    posts.push(new URL(route.request().url()).pathname);
    if (posts.length === 1) return route.abort();
    return route.fulfill({ status: 502, json: posts.length === 2 ? { code: "history_check_failed" } : {} });
  });
  await login(page);
  await page.getByText("历史 global-0").waitFor();
  const input = page.locator("#message");
  const create = button(page, "在 中文项目 新建会话 · 工作站 · Codex");
  await create.click();
  await input.fill("核对这一条");
  await input.press("Enter");
  await button(page, "允许重新创建").waitFor();
  for (const projects of [[], [preset], []]) {
    const search = page.getByRole("searchbox");
    await search.fill("会话 1");
    data.projects = projects;
    await button(page, "刷新会话列表").click();
    await page.waitForFunction(() => !document.querySelector("#reloadList").disabled);
    assert.equal(await search.inputValue(), "会话 1");
    await search.clear();
    await button(page, "在 中文项目 新建会话 · 笔记本 · Codex").click();
    assert.equal(await input.inputValue(), "");
    await create.click();
    assert.equal(await input.inputValue(), "核对这一条");
    assert.ok(await button(page, "发送消息").isDisabled());
    await input.press("Enter");
  }
  assert.deepEqual(posts, ["/api/v1/projects/preset/sessions"]);
  await button(page, "允许重新创建").click();
  await input.press("Enter");
  await page.getByText(/暂时无法核对历史项目/).waitFor();
  assert.equal(await input.inputValue(), "核对这一条");
  assert.ok(await button(page, "发送消息").isEnabled());
  await input.press("Enter");
  await button(page, "允许重新创建").waitFor();
  assert.ok(await button(page, "发送消息").isDisabled());
  assert.deepEqual(posts.slice(1), Array(2).fill("/api/v1/projects/history-0/sessions"));
});

test("a later page history shortcut rechecks its project on refresh and stops when it disappears", async t => {
  const page = await open(t);
  const data = await independentSources(page);
  data.more = [data.sessions.pop()];
  await login(page);
  await page.getByText("历史 global-0").waitFor();
  await button(page, "加载更多会话").click();
  await button(page, "在 中文项目 新建会话 · 实验机 · DSH").click();
  const input = page.locator("#message");
  await input.fill("历史项目第二页");
  const later = page.waitForResponse(/\/api\/v1\/sessions\?.*cursor=next/);
  await button(page, "刷新会话列表").click();
  await later;
  await page.waitForFunction(() => !document.querySelector("#reloadList").disabled);
  assert.equal(await input.inputValue(), "历史项目第二页");
  assert.ok(await button(page, "发送消息").isEnabled());
  delete data.more[0].historyProjectId;
  await button(page, "刷新会话列表").click();
  await page.locator("#unavailable").waitFor();
  assert.equal(await input.inputValue(), "历史项目第二页");
  assert.ok(await button(page, "发送消息").isDisabled());
  assert.ok(await button(page, "在 中文项目 新建会话 · 实验机 · DSH").isDisabled());
});

test("unified sidebar separates identical folders, filters sources and searches native IDs", async t => {
  const page = await open(t);
  await unified(page);
  await login(page);
  await page.getByText("历史 global-0").waitFor();
  const folders = page.locator("#projects section");
  assert.equal(await folders.count(), 3);
  for (const [i, name] of ["工作站", "笔记本", "实验机"].entries()) {
    assert.match(await folders.nth(i).innerText(), new RegExp(name));
    assert.deepEqual(await folders.nth(i).locator(".row span").allTextContents(), ["会话 " + i]);
  }
  await folders.first().locator(".project").click();
  assert.equal(await page.locator(".row").count(), 2);
  await page.getByRole("searchbox").fill("NATIVE-777");
  assert.equal(await page.locator(".row").count(), 3);
  await button(page, "Codex").click();
  assert.equal(await page.locator(".row").count(), 2);
  await page.getByRole("button", { name: /笔记本.*在线/ }).click();
  assert.deepEqual(await page.locator(".row span").allTextContents(), ["会话 1"]);
  await button(page, "DSH").click();
  await page.locator(".row").click();
  await page.getByText("历史 global-2").waitFor();
  for (const selector of ["header", "#composer"]) {
    const label = await page.locator(selector).innerText();
    assert.match(label, /实验机/);
    assert.match(label, /DSH/);
  }
  assert.match(await page.title(), /实验机/);
  await button(page, "会话详情").click();
  const details = await page.getByRole("dialog").innerText();
  assert.match(details, /native-777/);
  assert.match(details, /实验机/);
  assert.match(details, /DSH/);
});

test("unified refresh, reauthentication and paging preserve the selected source and isolate queues", async t => {
  const page = await open(t);
  const data = await unified(page);
  await page.route("**/global-0/messages", activeWriter);
  await login(page);
  await page.getByText("历史 global-0").waitFor();
  const input = page.locator("#message");
  await input.fill("工作站队列");
  await input.press("Enter");
  await button(page, "加入队列").waitFor();
  await page.getByText("会话 1", { exact: true }).click();
  await page.getByText("历史 global-1").waitFor();
  assert.equal(await input.inputValue(), "");
  assert.ok(await button(page, "加入队列").isHidden());
  await input.fill("笔记本草稿");
  data.sessions.reverse();
  await button(page, "刷新会话列表").click();
  await page.waitForFunction(() => !document.querySelector("#reloadList").disabled);
  assert.equal(await input.inputValue(), "笔记本草稿");
  await page.getByText("会话 0", { exact: true }).click();
  await page.getByText("历史 global-0").waitFor();
  await page.route("**/global-0/queue", r => r.fulfill({
    status: 202, json: { sessionId: "global-0", requestId: "draft-a", queueId: "q" },
  }));
  await button(page, "加入队列").click();
  await page.getByText(/已加入.*队列/).waitFor();
  await page.getByText("会话 2", { exact: true }).click();
  await page.getByText("历史 global-2").waitFor();
  assert.ok(await page.locator("#queuePanel").isHidden());
  await input.fill("实验机草稿");
  data.more = [data.sessions.shift()];
  await page.route("**/api/v1/sessions", r => r.fulfill({ status: 401, json: {} }), { times: 1 });
  await button(page, "刷新会话列表").click();
  await login(page);
  await page.getByText("历史 global-2").waitFor();
  assert.equal(await input.inputValue(), "实验机草稿");
  await page.reload();
  await page.getByText("历史 global-2").waitFor();
  assert.equal(await input.inputValue(), "");
  assert.deepEqual(await page.evaluate(() => Object.values(localStorage)), ["global-2"]);
  await button(page, "断开连接").click();
  await button(page, "连接本机").waitFor();
  assert.deepEqual(await page.evaluate(() => Object.values(localStorage)), []);
});

test("unified phone creates on the chosen source and keeps its native ID from session.created", async t => {
  const page = await open(t, 320);
  const data = await unified(page);
  Object.assign(data.sessions[0], { model: "native-model-" + "x".repeat(90), reasoningEffort: "medium" });
  await login(page);
  await page.getByText("历史 global-0").waitFor();
  assert.ok(await page.locator("#proxyName").evaluate(el => el.scrollWidth <= el.clientWidth));
  assert.ok(await page.locator("#model").evaluate(el => el.clientWidth > 40));
  await button(page, "新建会话").click();
  const choices = page.locator("#choices button");
  assert.match(await choices.first().innerText(), /工作站/);
  await choices.first().click();
  const input = page.locator("#message");
  await input.fill("第一份草稿");
  await button(page, "打开会话列表").click();
  await page.locator("#projects section").filter({ hasText: "笔记本" }).locator("button.icon").click();
  assert.equal(await input.inputValue(), "");
  assert.match(await page.locator("#composer").innerText(), /笔记本/);
  await page.route("**/api/v1/projects/project-1/sessions", r => stream(r, [
    { type: "session.created", sessionId: "fresh", cwd: "/tmp/中文项目", proxyId: "b", proxyName: "笔记本", nativeId: "native-new" },
    { type: "turn.accepted", sessionId: "fresh" },
    { method: "item/completed", params: { threadId: "fresh", item: reply("来自笔记本") } },
    { method: "turn/completed", params: { threadId: "fresh", turn: { status: "completed" } } },
  ]));
  await input.fill("新对话");
  await button(page, "发送消息").click();
  await page.getByText("来自笔记本").waitFor();
  assert.match(await page.locator("header").innerText(), /笔记本/);
  assert.equal(await page.evaluate(() => document.body.scrollWidth), 320);
  await button(page, "会话详情").click();
  await page.getByRole("dialog").getByText("native-new").waitFor();
  await button(page, "关闭").click();
  await button(page, "打开会话列表").click();
  await page.locator("#projects section").filter({ hasText: "工作站" }).getByText("草稿").click();
  assert.equal(await input.inputValue(), "第一份草稿");
});

test("unified sync recovers a single offline proxy's project and conversation without switching", async t => {
  const page = await open(t);
  await page.clock.install();
  const data = await unified(page);
  await login(page);
  await page.getByText("历史 global-0").waitFor();
  const input = page.locator("#message");
  await input.fill("留给工作站");
  const proxy = data.proxies[0];
  const project = data.projects.shift();
  const session = data.sessions.shift();
  proxy.online = false;
  proxy.error = "设备未连接";
  await button(page, "刷新会话列表").click();
  await page.locator("#unavailable").waitFor();
  assert.match(await page.locator("aside").innerText(), /设备未连接/);
  assert.equal(await page.locator("#projects section").count(), 2);
  assert.ok(await button(page, "发送消息").isDisabled());
  proxy.online = true;
  delete proxy.error;
  data.projects.unshift(project);
  data.more = [session];
  await page.clock.fastForward(26000);
  await page.locator("#projects section button.icon").nth(2).waitFor();
  await page.locator("#unavailable").waitFor({ state: "hidden", timeout: 2500 });
  await page.getByText("历史 global-0").waitFor();
  assert.equal(await page.locator("#projects section button.icon").count(), 3);
  assert.equal(await input.inputValue(), "留给工作站");
  assert.ok(await button(page, "发送消息").isEnabled());
  assert.match(await page.locator("#log").innerText(), /历史 global-0/);
});

test("unified assistants sharing a proxy ID keep independent status and project availability", async t => {
  const page = await open(t);
  const data = await unified(page);
  Object.assign(data.proxies[2], { proxyId: "a", name: "工作站" });
  Object.assign(data.projects[2], { proxyId: "a", proxyName: "工作站" });
  Object.assign(data.sessions[2], { proxyId: "a", proxyName: "工作站" });
  await login(page);
  await page.getByText("历史 global-0").waitFor();
  await page.locator("#message").fill("只发往 Codex");
  Object.assign(data.proxies[2], { online: false, error: "DSH 未连接" });
  data.projects.pop();
  data.sessions.pop();
  await button(page, "刷新会话列表").click();
  await page.waitForFunction(() => !document.querySelector("#reloadList").disabled);
  assert.match(await page.locator("aside").innerText(), /DSH 未连接/);
  await page.getByRole("button", { name: /工作站.*DSH.*离线/ }).click();
  assert.equal(await page.locator("#projects section").count(), 0);
  await page.getByRole("button", { name: /工作站.*Codex.*在线/ }).click();
  assert.deepEqual(await page.locator(".row span").allTextContents(), ["会话 0"]);
  assert.equal(await page.locator("#projects section button.icon").count(), 1);
  assert.ok(await button(page, "发送消息").isEnabled());
  await button(page, "会话详情").click();
  assert.match(await page.getByRole("dialog").innerText(), /工作站[^]*Codex/);
});

test("unified proxy_offline rejects a first send without implying that a session was created", async t => {
  const page = await open(t);
  const data = await unified(page);
  await page.route("**/api/v1/projects/project-1/sessions", r => r.fulfill({
    status: 503, json: { code: "proxy_offline", error: "offline" },
  }));
  await login(page);
  await button(page, "新建会话").click();
  await page.locator("#choices button").nth(1).click();
  await page.locator("#message").fill("保持这份草稿");
  await button(page, "发送消息").click();
  await page.locator("#notice").waitFor();
  assert.match(await page.locator("#notice").innerText(), /离线/);
  assert.ok(await button(page, "允许重新创建").isHidden());
  const project = data.projects.splice(1, 1)[0];
  data.proxies[1].online = false;
  await button(page, "刷新会话列表").click();
  await page.locator("#unavailable").waitFor();
  assert.ok(await button(page, "发送消息").isDisabled());
  data.proxies[1].online = true;
  data.projects.push(project);
  await button(page, "刷新会话列表").click();
  await page.locator("#unavailable").waitFor({ state: "hidden" });
  assert.equal(await page.locator("#message").inputValue(), "保持这份草稿");
  assert.ok(await button(page, "发送消息").isEnabled());
});

test("unified empty registry discovers new projects and tolerates a slow source's partial result", async t => {
  const page = await open(t);
  await page.clock.install();
  const data = await unified(page);
  const { proxies, projects } = data;
  data.sessions = [];
  data.projects = [];
  data.proxies = [];
  await login(page);
  await page.locator("main").getByText("尚未配置代理").waitFor();
  data.proxies = proxies;
  data.projects = projects;
  data.proxies[2].error = "代理读取超时";
  const delayed = Promise.withResolvers();
  await page.route("**/api/v1/sessions", r => delayed.resolve(r), { times: 1 });
  await page.clock.fastForward(26000);
  const route = await delayed.promise;
  await page.clock.fastForward(8200);
  await route.fulfill({ json: { proxies, sessions: [], nextCursor: null } });
  await page.locator("aside").getByText("代理读取超时").waitFor({ timeout: 2500 });
  assert.equal(await page.locator("#projects section").count(), 3);
  await button(page, "选择项目").click();
  assert.match(await page.getByRole("dialog").innerText(), /工作站/);
});

for (const failure of ["offline", "unavailable"]) {
  test("unified deep recovery survives a different source's cursor after " + failure, async t => {
    const page = await open(t);
    const data = await unified(page);
    const first = data.sessions.shift();
    const other = data.sessions.pop();
    data.more = [first];
    await login(page);
    await button(page, "加载更多会话").click();
    await page.getByText("会话 0", { exact: true }).click();
    await page.getByText("历史 global-0").waitFor();
    const input = page.locator("#message");
    await input.fill("保留深页草稿");
    data.more = [other];
    if (failure === "offline") data.proxies[0].online = false;
    else data.proxies[0].error = "会话读取失败";
    await button(page, "刷新会话列表").click();
    await page.locator("#unavailable").waitFor({ timeout: 2500 });
    if (failure === "unavailable") assert.match(await page.locator("#unavailable").innerText(), /读取失败/);
    const source = data.proxies[0];
    source.online = true;
    delete source.error;
    await button(page, "加载更多会话").click();
    await page.getByText("会话 2", { exact: true }).waitFor();
    data.more = [first];
    await button(page, "刷新会话列表").click();
    await page.locator("#unavailable").waitFor({ state: "hidden", timeout: 2500 });
    await page.getByText("历史 global-0").waitFor();
    assert.equal(await input.inputValue(), "保留深页草稿");
    assert.ok(await button(page, "发送消息").isEnabled());
  });
}

test("unified short outage recovers a rejected history read and keeps rejected writes retryable", async t => {
  const page = await open(t);
  await unified(page);
  const offline = r => r.fulfill({ status: 503, json: { code: "proxy_offline", error: "offline" } });
  await page.route("**/global-0/history*", offline, { times: 1 });
  await login(page);
  await page.locator("#notice").getByText(/离线/).waitFor();
  await button(page, "刷新会话列表").click();
  await page.getByText("历史 global-0").waitFor({ timeout: 2500 });
  const input = page.locator("#message");
  await input.fill("继续");
  await page.route("**/global-0/messages", offline, { times: 1 });
  await button(page, "发送消息").click();
  await page.locator("#notice").getByText(/离线/).waitFor();
  assert.ok(await button(page, "允许重新发送").isHidden());
  assert.equal(await input.inputValue(), "继续");
  await page.route("**/global-0/messages", activeWriter);
  await page.route("**/global-0/queue", offline);
  await button(page, "发送消息").click();
  await button(page, "加入队列").click();
  await page.locator("#notice").getByText(/离线/).waitFor();
  assert.ok(await page.locator("#queuePanel").isHidden());
  assert.equal(await input.inputValue(), "继续");
  assert.ok(await button(page, "发送消息").isEnabled());
});

test("unified fallback while a source is offline keeps the last explicit selection", async t => {
  const page = await open(t);
  const data = await unified(page);
  await login(page);
  await page.getByText("历史 global-0").waitFor();
  const selected = data.sessions.shift();
  data.proxies[0].online = false;
  await page.reload();
  await page.getByText("历史 global-1").waitFor();
  assert.equal(await page.evaluate(() => localStorage.getItem("sessionhub.last.unified")), selected.id);
  data.proxies[0].online = true;
  data.sessions.push(selected);
  await page.reload();
  await page.getByText("历史 global-0").waitFor();
});

test("unified queue during reauthentication keeps monitoring the missing source", async t => {
  const page = await open(t);
  await page.clock.install();
  const data = await unified(page);
  await page.route("**/global-0/messages", activeWriter);
  await page.route("**/global-0/queue", r => r.fulfill({
    status: 202, json: { sessionId: "global-0", requestId: "draft-a", queueId: "queued" },
  }));
  await login(page);
  await page.getByText("历史 global-0").waitFor();
  const input = page.locator("#message");
  await input.fill("已排队");
  await input.press("Enter");
  await button(page, "加入队列").click();
  await page.getByText(/已加入.*队列/).waitFor();
  await input.fill("未提交");
  await page.route("**/global-0/history*", r => r.fulfill({ status: 401, json: {} }), { times: 1 });
  await page.clock.fastForward(3100);
  await page.getByRole("alert").filter({ hasText: "登录已失效" }).waitFor();
  data.proxies[0].online = false;
  const selected = data.sessions.shift();
  await login(page);
  await page.locator("#unavailable").waitFor();
  data.proxies[0].online = true;
  data.sessions.unshift(selected);
  await page.clock.fastForward(25000);
  await page.getByText("历史 global-0").waitFor({ timeout: 3000 });
  assert.equal(await input.inputValue(), "未提交");
});

require("./image-chat.cjs")({ open, connect, stream, accepted, completed, reply, button });
require("./stop-chat.cjs")({ open, connect, button });
require("./sidebar-status.cjs")({ open, connect, topic, button });
require("./activity-chat.cjs")({ open, connect, button });
require("./recovery-chat.cjs")({ open, connect, button });
require("./approval-chat.cjs")({ open, connect, button });
