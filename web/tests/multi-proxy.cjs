// Linux: node web/tests/multi-proxy.cjs SERVER_BIN PROXY_BIN
// Use the built React bundle and three real proxy processes. Only the two
// external assistant protocols are simulated. All responses come from real services.
const { test } = require("node:test");
const assert = require("node:assert/strict");
const { spawn } = require("node:child_process");
const { randomBytes } = require("node:crypto");
const { once } = require("node:events");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { setTimeout: sleep } = require("node:timers/promises");
const { chromium } = require("playwright");

const [serverBin, proxyBin] = process.argv.slice(2).map((file) => path.resolve(file));
if (!proxyBin) throw new Error("Usage: node web/tests/multi-proxy.cjs SERVER_BIN PROXY_BIN");
const fixture = path.join(__dirname, "fixtures", "multi-proxy.py");
for (const file of [serverBin, proxyBin, fixture]) fs.accessSync(file, fs.constants.X_OK);
const token = () => randomBytes(24).toString("base64url");

async function until(check, label) {
  const end = Date.now() + 15000;
  do {
    const value = await check();
    if (value) return value;
    await sleep(100);
  } while (Date.now() < end);
  throw new Error("Timed out waiting for " + label);
}

async function stop(child) {
  if (child.exitCode !== null || child.signalCode !== null || !child.pid) return;
  const done = once(child, "exit");
  child.kill("SIGTERM");
  const timer = setTimeout(() => child.kill("SIGKILL"), 7000);
  await done;
  clearTimeout(timer);
}

test("unified server isolates workspaces and native IDs, survives disconnects and never replays writes", async (t) => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "sessionhub-multi-"));
  const children = new Set();
  let browser;
  t.after(async () => {
    try {
      await browser?.close();
    } finally {
      await Promise.all(Array.from(children, stop));
      fs.rmSync(root, { recursive: true, force: true });
    }
  });
  const project = path.join(root, "shared");
  fs.mkdirSync(project);
  const env = { PATH: process.env.PATH, HOME: root, SESSIONHUB_MAIL_CONFIG: "off" };
  const serverEnv = { ...env, SESSIONHUB_TOKEN: token() };
  const proxies = [
    { proxyId: "alpha", name: "Alpha", agent: "codex", tokenEnv: "AC" },
    { proxyId: "alpha", name: "Alpha", agent: "dsh", tokenEnv: "AD" },
    { proxyId: "beta", name: "Beta", agent: "codex", tokenEnv: "BC" },
  ];
  const config = path.join(root, "proxies.json");
  fs.writeFileSync(config, JSON.stringify({ proxies }));
  const home = (p) => path.join(root, p.proxyId);
  for (const p of proxies) {
    const { tokenEnv } = p;
    serverEnv[tokenEnv] = token();
    fs.mkdirSync(path.join(root, tokenEnv));
    fs.mkdirSync(home(p), { recursive: true });
  }
  const [ac, ad, bc] = proxies;
  const local = (p, name) => path.join(root, p.tokenEnv, name);
  const saved = (p) => JSON.parse(fs.readFileSync(local(p, "sessions.json"), "utf8"));
  async function start(bin, args, environment) {
    const child = spawn(bin, args, { env: environment, cwd: root, stdio: ["ignore", "pipe", "pipe"] });
    children.add(child);
    let output = "",
      failure;
    child.once("error", (error) => {
      failure = error;
    });
    for (const channel of [child.stdout, child.stderr])
      channel.on("data", (line) => {
        output += line;
      });
    child.on("exit", () => children.delete(child));
    const url = await until(() => {
      if (failure) throw failure;
      assert.equal(child.exitCode, null, path.basename(bin) + " exited before listening");
      return output.match(/http:\/\/127\.0\.0\.1:\d+(?=[/\n])/)?.[0];
    }, path.basename(bin));
    return { child, url };
  }
  const launch = (address = "127.0.0.1:0") =>
    start(
      serverBin,
      ["-listen", address, "-config", config, "-db", path.join(root, "registry.db")],
      serverEnv,
    );
  const { child: server, url } = await launch();
  async function connect(p) {
    const { agent, proxyId, tokenEnv } = p;
    const localEnv = {
      ...env,
      HOME: home(p),
      FIXTURE_WORKER: tokenEnv,
      FIXTURE_HOME: path.join(root, tokenEnv),
      FIXTURE_PROJECT: project,
      SESSIONHUB_TOKEN: token(),
      SESSIONHUB_PROXY_TOKEN: serverEnv[tokenEnv],
    };
    const app = await start(
      proxyBin,
      [
        "serve",
        "-listen",
        "127.0.0.1:0",
        "-server",
        url.replace("http:", "ws:"),
        "-proxy-id",
        proxyId,
        "-agent",
        agent,
        "-" + agent,
        fixture,
        // Only one worker has configured projects. The others must get
        // their project actions from native history.
        ...(p === ac ? ["-project", project] : []),
      ],
      localEnv,
    );
    return { ...app, token: localEnv.SESSIONHUB_TOKEN };
  }
  async function request(route, data, app, expected = 200) {
    const response = await fetch((app?.url || url) + "/api/v1/" + route, {
      method: data ? "POST" : "GET",
      body: data && JSON.stringify(data),
      signal: AbortSignal.timeout(10000),
      headers: {
        Authorization: "Bearer " + (app?.token || serverEnv.SESSIONHUB_TOKEN),
        "Content-Type": "application/json",
      },
    });
    assert.equal(response.status, expected, route);
    return response;
  }
  const sessions = async (app) => (await request("sessions", undefined, app)).json();
  const online = (n) =>
    until(async () => {
      const { proxies } = await (await request("projects")).json();
      return proxies.filter((p) => p.online).length === n;
    }, n + " connected assistants");
  await online(0);
  let [alpha] = await Promise.all(proxies.map(connect));
  await online(3);
  const { assistants, projects, approvals, activity, proxies: sources } = await (await request("projects")).json();
  assert.equal(approvals, true);
  assert.equal(activity, true);
  assert.ok(sources.every((p) => p.activity && p.recovery));
  assert.ok(sources.every((p) => p.approvals));
  assert.equal(projects.length, 1);
  assert.equal(assistants?.length, 3);
  assert.equal(new Set(assistants.map((p) => p.id)).size, 3);
  assert.ok(assistants.every((p) => p.independent && p.cwd === "" && p.nativeId === "independent"));
  const list = (await sessions()).sessions;
  assert.equal(new Set(list.map((s) => s.id)).size, 3);
  assert.ok(list.every((s) => s.nativeId === "same"));
  const from = (items, p) => items.find((s) => s.proxyId === p.proxyId && s.agent === p.agent);
  const id = (p) => from(list, p).id;
  assert.equal((await sessions(alpha)).sessions[0].id, "same");

  browser = await chromium.launch();
  const page = await browser.newPage();
  page.setDefaultTimeout(8000);
  const errors = [];
  page.on("pageerror", (e) => errors.push(e.message));
  const button = (name) => page.getByRole("button", { name, exact: true });
  const input = page.locator("#message");
  const select = async (p) => {
    await page
      .locator(".row")
      .filter({ hasText: p.tokenEnv + " same" })
      .click();
    await page.getByText(p.tokenEnv + " replied to seed", { exact: true }).waitFor();
  };
  async function submit(p, text) {
    await input.fill(text);
    await button("发送消息").click();
    await page.getByText(p.tokenEnv + " replied to " + text, { exact: true }).waitFor();
  }
  async function refresh() {
    await button("刷新会话列表").click();
    await page.waitForFunction(() => !document.querySelector("#reloadList").disabled);
  }
  await page.goto(url);
  await page.locator("#token").waitFor();
  assert.doesNotMatch(await page.locator("#connect").innerText(), /邮件登录/);
  await button("查看指引").click();
  await page.getByRole("dialog").getByText(/SESSIONHUB_TOKEN/).waitFor();
  await page.keyboard.press("Escape");
  await page.locator("#token").fill(serverEnv.SESSIONHUB_TOKEN);
  await button("连接统一后端").click();
  await select(ac);
  await input.fill("alpha draft");
  await stop(alpha.child);
  await online(2);
  await refresh();
  await page.locator("#unavailable").waitFor();
  assert.ok(await button("发送消息").isDisabled());
  await select(ad);
  assert.equal(await input.inputValue(), "");
  await submit(ad, "same machine");
  await select(bc);
  // Exercise the packaged CSP, authenticated chunk uploads, WebSocket routing
  // and native image history with the same session ID on three proxies.
  const image = await page.evaluate(() => {
    const canvas = document.createElement("canvas");
    canvas.width = canvas.height = 600;
    const context = canvas.getContext("2d");
    const pixels = context.createImageData(600, 600);
    for (let i = 0; i < pixels.data.length; i += 65536)
      crypto.getRandomValues(pixels.data.subarray(i, i + 65536));
    context.putImageData(pixels, 0, 0);
    return canvas.toDataURL();
  });
  assert.ok(image.length > 1024 * 1024);
  await page.locator('#composer input[type="file"]').first().setInputFiles({
    name: "screenshot.png", mimeType: "image/png", buffer: Buffer.from(image.split(",")[1], "base64"),
  });
  await page.locator("#composer .image-strip img").waitFor();
  // Truncate the second JSON object without changing Content-Length.
  // The actual gateway must reject it before forwarding to the proxy.
  const parts = [];
  const upload = "**/sessions/*/images";
  await page.route(upload, route => {
    const request = route.request();
    const { imageId, offset, data } = request.postDataJSON();
    parts.push({ imageId, offset, size: data.length });
    if (parts.length === 2) return route.continue({ postData: request.postData().slice(0, -1) + " " });
    return route.continue();
  });
  const rejection = page.waitForResponse(r => r.url().endsWith("/images") && r.status() === 400);
  const [failed] = await Promise.all([rejection, submit(bc, "another machine")]);
  await page.unroute(upload);
  assert.equal((await failed.json()).code, "invalid_body");
  assert.ok(parts.length > 8);
  assert.equal(parts[2].offset, parts[0].size);
  assert.equal(parts[2].imageId, parts[1].imageId);
  assert.ok(parts.slice(2).every(p => p.size <= 64 * 1024));
  assert.equal(saved(bc).same.rows[1][1][0].url, image);
  assert.equal(fs.existsSync(local(ac, "sessions.json")), false);
  await Promise.all([page.waitForResponse("**/sessions/*/history?view=messages"), button("刷新对话").click()]);
  await page.waitForFunction(() => document.querySelector("#log .image-strip img")?.naturalWidth === 600);
  alpha = await connect(ac);
  await online(3);
  await refresh();
  await select(ac);
  assert.equal(await input.inputValue(), "alpha draft");
  await input.fill("stop here");
  await button("发送消息").click();
  await button("停止生成").click();
  await page.getByText("已停止生成", { exact: true }).first().waitFor();
  assert.equal(await input.inputValue(), "stop here");
  await submit(ac, "reconnected");
  await page.reload();
  await page.getByText("AC replied to reconnected").waitFor();
  // A real 409 issues one queue offer bound to this worker's in-memory lock.
  fs.writeFileSync(local(ac, "busy"), "");
  await input.fill("queued message");
  await button("发送消息").click();
  await button("加入队列").click();
  await page.getByText(/已加入.*队列/).waitFor();
  fs.unlinkSync(local(ac, "busy"));
  assert.equal(fs.readFileSync(local(ac, "queued"), "utf8"), "same queued message\n");

  // Alpha shares its HOME between agents. Beta has another Codex with
  // identical native session IDs, initial project path and project name.
  const outputIds = new Set();
  for (const p of proxies) {
    const source = p.name + " · " + (p.agent === "dsh" ? "DSH" : "Codex");
    const parent = path.join(home(p), ".sessionhub", p.agent);
    const folders = () => (fs.existsSync(parent) ? fs.readdirSync(parent).sort() : []);
    const route = "projects/" + from(assistants, p).id + "/sessions";
    await request(route, { text: "bad", cwd: project }, undefined, 400);
    const names = [];
    for (const n of [1, 2]) {
      await button("新建会话").click();
      await page.getByRole("dialog").getByRole("button", { name: source, exact: true }).click();
      await page.getByRole("heading", { name: "新建独立会话" }).waitFor();
      await input.fill("unsent draft");
      assert.deepEqual(folders(), names);
      if (n === 1) {
        // Chromium may discard a consumed NDJSON response. Capture a copy
        // in the page without intercepting or repeating the real request.
        await page.evaluate(route => {
          const original = window.fetch;
          window.fetch = async (input, init) => {
            const response = await original(input, init);
            if (response.url.endsWith(route)) {
              window.creationStream = response.clone().text();
              window.fetch = original;
            }
            return response;
          };
        }, route);
      }
      const [creation] = await Promise.all([
        page.waitForRequest(url + "/api/v1/" + route),
        submit(p, "first " + n),
      ]);
      assert.deepEqual(creation.postDataJSON(), { text: "first " + n, approvals: true, activity: true, recovery: true });
      const expected = p.agent === "codex" ? "运行 git" : "运行 go";
      const record = page.locator("[data-activity]");
      if (n === 1) {
        const raw = await page.evaluate(() => window.creationStream);
        assert.match(raw, /"turn\.activity"/);
        assert.doesNotMatch(raw, /PRIVATE/);
        assert.ok(raw.includes(expected));
      }
      await page.locator('#independent .row[aria-current="true"]').waitFor();
      await button("会话详情").click();
      const cwd = await page.getByRole("dialog").locator('dt:has-text("工作目录") + dd').innerText();
      await page.keyboard.press("Escape");
      await submit(p, "more " + n);
      const fresh = saved(p)["fresh" + n];
      assert.equal(cwd, fresh.cwd);
      assert.equal(path.dirname(fresh.cwd), parent);
      assert.match(path.basename(fresh.cwd), /^\d{8}-[a-f0-9]{24}$/);
      names.push(path.basename(fresh.cwd));
      assert.deepEqual(folders(), names.sort());
      assert.deepEqual(
        fresh.rows.map(([text]) => text),
        ["first " + n, "more " + n],
      );
      await page.reload();
      await page.getByText(p.tokenEnv + " replied to more " + n).waitFor();
      assert.equal(await record.count(), n === 1 ? 1 : 0);
      if (n === 1) {
        await record.locator("summary").click();
        await record.getByText(expected, { exact: true }).waitFor();
        assert.doesNotMatch(await record.innerText(), /PRIVATE/);
      }
      await page
        .locator("#independent .row")
        .filter({ hasText: p.tokenEnv + " fresh" + n })
        .waitFor();
      assert.doesNotMatch(await page.locator("aside").innerText(), new RegExp(path.basename(fresh.cwd)));
      if (n === 1) {
        // Same native session ID and output names on three distinct sources.
        const report = "# Report from " + p.tokenEnv;
        fs.writeFileSync(path.join(fresh.cwd, "report.md"), report);
        fs.writeFileSync(path.join(fresh.cwd, "summary.py"), "print(42)");
        const document = await browser.newPage();
        await document.setContent("<h1>Test output</h1><p style='break-before:page'>Second page</p>");
        await document.pdf({ path: path.join(fresh.cwd, "report.pdf") });
        await document.close();
        await input.fill("generate report");
        await button("发送消息").click();
        await button("预览 report.md").waitFor();
        await button("report").click();
        const drawer = page.locator(".output-drawer");
        const control = (name) => drawer.getByRole("button", { name, exact: true });
        await drawer.getByRole("heading", { name: report.slice(2), exact: true }).waitFor();
        await control("源码").click();
        await drawer.getByText(report, { exact: true }).waitFor();
        await page.keyboard.press("Escape");
        const [download] = await Promise.all([page.waitForEvent("download"), button("下载 report.md").click()]);
        assert.equal(download.suggestedFilename(), "report.md");
        assert.equal(fs.readFileSync(await download.path(), "utf8"), report);
        await button("预览 summary.py").click();
        await control("复制代码").waitFor();
        assert.match(await drawer.innerText(), /print\(42\)/);
        await page.keyboard.press("Escape");
        await button("预览 report.pdf").click();
        await drawer.locator("canvas").waitFor();
        await control("下一页").click();
        await drawer.getByText(/2\s*\/\s*2/).first().waitFor();
        await control("放大").click();
        await page.keyboard.press("Escape");
        await drawer.waitFor({ state: "hidden" });
        const current = (await sessions()).sessions.find(
          (s) => s.proxyId === p.proxyId && s.agent === p.agent && s.nativeId === "fresh1",
        );
        const route = "sessions/" + current.id;
        const history = await (await request(route + "/history?view=messages")).json();
        const files = history.turns.flatMap((t) => t.files || []);
        assert.deepEqual(files.map((f) => f.name).sort(), ["report.md", "report.pdf", "summary.py"]);
        const card = files.find((f) => f.name === "report.md");
        assert.equal(card.kind, "markdown");
        assert.deepEqual(card.targets, ["report.md"]);
        const response = await request(route + "/files?id=" + card.id);
        assert.equal(response.headers.get("cache-control"), "no-store");
        const output = await response.json();
        assert.equal(output.sessionId, current.id);
        assert.equal(output.id, card.id);
        assert.equal(Buffer.from(output.data, "base64").toString(), report);
        for (const previous of outputIds) {
          await request(route + "/files?id=" + previous, undefined, undefined, 404);
        }
        outputIds.add(card.id);
      }
    }
    // The project action must work with or without an explicit -project.
    assert.ok(from(list, p).historyProjectId);
    await button("在 shared 新建会话 · " + source).click();
    await submit(p, "in project");
    const inProject = saved(p).fresh3;
    assert.equal(inProject.cwd, project);
    assert.deepEqual(
      inProject.rows.map(([text]) => text),
      ["in project"],
    );
    assert.deepEqual(folders(), names);
    if (p.agent === "codex") {
      const self = (await sessions()).sessions.find(
        (s) => s.proxyId === p.proxyId && s.agent === p.agent && s.nativeId === "fresh3",
      );
      for (const [prompt, action] of [["approve once", "允许一次"], ["deny once", "拒绝"]]) {
        await input.fill(prompt);
        await button("发送消息").click();
        const card = page.locator("#approval");
        await card.getByText(/approval-fixture/).first().waitFor();
        const [response] = await Promise.all([
          page.waitForResponse(url + "/api/v1/sessions/" + self.id + "/approval"),
          card.getByRole("button", { name: action, exact: true }).click(),
        ]);
        assert.equal(response.status(), 202);
        const decision = response.request().postDataJSON();
        await card.waitFor({ state: "hidden" });
        await page.getByText(p.tokenEnv + " replied to " + prompt, { exact: true }).waitFor();
        await request("sessions/" + self.id + "/approval", decision, undefined, 409);
      }
      assert.equal(fs.readFileSync(local(p, "approvals"), "utf8"), "fresh3 accept\nfresh3 decline\n");
    }
    // Reload closes the actual gateway response. The native fixture can
    // only persist its reply if its original worker survives disconnection.
    await input.fill("recover");
    await button("发送消息").click();
    await page.getByText("已接受", { exact: true }).waitFor();
    await page.reload();
    const recovering = page.getByText("原任务运行中，正在同步记录", { exact: true });
    await recovering.waitFor();
    assert.equal(await input.inputValue(), "");
    await input.fill("next message");
    assert.ok(await button("发送消息").isDisabled());
    assert.equal(await button("停止生成").count(), 0);
    fs.writeFileSync(local(p, "release"), "");
    await page.getByText(p.tokenEnv + " replied to recover", { exact: true }).waitFor();
    await recovering.waitFor({ state: "hidden" });
    assert.equal(await input.inputValue(), "next message");
    assert.equal(saved(p).fresh3.rows.filter(([text]) => text === "recover").length, 1);
  }
  assert.deepEqual(errors, []);
  await page.close();

  // A historical project may disappear after the user opens the sidebar.
  fs.renameSync(project, project + ".moved");
  assert.deepEqual((await (await request("projects")).json()).projects, []);
  assert.ok((await sessions()).sessions.every((s) => !s.historyProjectId));
  await request("projects/" + projects[0].id + "/sessions", { text: "moved project" }, undefined, 409);
  for (const p of proxies) {
    const route = "projects/" + from(list, p).historyProjectId + "/sessions";
    await request(route, { text: "moved project" }, undefined, 409);
    assert.equal(fs.existsSync(project), false);
    assert.equal(Object.keys(saved(p)).length, 4);
  }
  fs.renameSync(project + ".moved", project);
  assert.deepEqual((await (await request("projects")).json()).projects, projects);

  await stop(server);
  await launch(new URL(url).host);
  await online(3);
  const restored = (await sessions()).sessions;
  for (const p of proxies) {
    const native = saved(p);
    const rows = restored.filter((s) => s.proxyId === p.proxyId && s.agent === p.agent);
    assert.equal(rows.length, 4);
    assert.ok(rows.some((s) => s.id === id(p)));
    assert.equal(rows.filter((s) => s.independent && !s.historyProjectId).length, 2);
    for (const s of rows) assert.equal(s.cwd, native[s.nativeId].cwd);
  }

  // Retry the completed DSH request across a server restart. Replaying a
  // response must not write a second turn.
  const [text, requestId] = saved(ad).same.rows[1];
  const replay = await request("sessions/" + id(ad) + "/messages", { text, requestId });
  assert.match(await replay.text(), /turn\/completed/);
  assert.deepEqual(
    saved(ad).same.rows.map((row) => row[0]),
    ["seed", "same machine"],
  );
  assert.deepEqual(
    saved(bc).same.rows.map((row) => row[0]),
    ["seed", "another machine"],
  );

  // The fixture persists a turn but waits for disconnection after acceptance.
  // The gateway must flush progress without manufacturing a terminal result.
  const route = "sessions/" + id(ac);
  const res = await request(route + "/messages", { text: "disconnect" });
  const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
  let stream = "";
  while (!stream.includes("\n")) {
    const chunk = await reader.read();
    assert.ok(!chunk.done, "stream ended before acceptance");
    stream += chunk.value;
  }
  const accepted = JSON.parse(stream.split("\n")[0]);
  assert.equal(accepted.type, "turn.accepted");
  assert.equal(accepted.sessionId, id(ac));
  await stop(alpha.child);
  for (;;) {
    const chunk = await reader.read().catch((e) => {
      if (!(e instanceof TypeError)) throw e;
      return { done: true };
    });
    if (chunk.done) break;
    stream += chunk.value;
  }
  assert.doesNotMatch(stream, /turn\/completed/);
  await online(2);
  await connect(ac);
  await online(3);
  const history = await (await request(route + "/history")).json();
  assert.equal(history.sessionId, id(ac));
  assert.equal(history.turns[0].items[1].text, "AC replied to disconnect");
  assert.deepEqual(
    saved(ac).same.rows.map((row) => row[0]),
    ["seed", "stop here", "reconnected", "disconnect"],
  );
});
