// Linux: node web/tests/multi-proxy.cjs SERVER_BIN PROXY_BIN
// Use the built React bundle and three real proxy processes. Only the two
// external assistant protocols are simulated. No browser routes are mocked.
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

test("unified server routes identical native IDs, survives disconnects and never replays writes", async (t) => {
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
  for (const { tokenEnv } of proxies) {
    serverEnv[tokenEnv] = token();
    fs.mkdirSync(path.join(root, tokenEnv));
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
        "-project",
        project,
      ],
      localEnv,
    );
    return { ...app, token: localEnv.SESSIONHUB_TOKEN };
  }
  async function request(route, data, app) {
    const response = await fetch((app?.url || url) + "/api/v1/" + route, {
      method: data ? "POST" : "GET",
      body: data && JSON.stringify(data),
      signal: AbortSignal.timeout(10000),
      headers: {
        Authorization: "Bearer " + (app?.token || serverEnv.SESSIONHUB_TOKEN),
        "Content-Type": "application/json",
      },
    });
    assert.equal(response.status, 200, route);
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
  const list = (await sessions()).sessions;
  assert.equal(new Set(list.map((s) => s.id)).size, 3);
  assert.ok(list.every((s) => s.nativeId === "same"));
  const id = (p) => list.find((s) => s.proxyId === p.proxyId && s.agent === p.agent).id;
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
  await submit(bc, "another machine");
  alpha = await connect(ac);
  await online(3);
  await refresh();
  await select(ac);
  assert.equal(await input.inputValue(), "alpha draft");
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

  for (const p of [bc, ad]) {
    await button("新建会话").click();
    await page
      .locator("#choices button")
      .filter({ hasText: p.name })
      .filter({ hasText: new RegExp(p.agent, "i") })
      .click();
    await submit(p, "first");
    await submit(p, "more");
    await page.reload();
    await page.getByText(p.tokenEnv + " replied to more").waitFor();
    assert.deepEqual(
      saved(p).fresh.map(([text]) => text),
      ["first", "more"],
    );
  }
  assert.deepEqual(errors, []);
  await page.close();
  await stop(server);
  await launch(new URL(url).host);
  await online(3);
  const restored = (await sessions()).sessions;
  assert.equal(restored.length, 5);
  for (const p of proxies) assert.ok(restored.some((s) => s.id === id(p)));

  // Retry the completed DSH request across a server restart. Replaying a
  // response must not write a second turn.
  const [text, requestId] = saved(ad).same[1];
  const replay = await request("sessions/" + id(ad) + "/messages", { text, requestId });
  assert.match(await replay.text(), /turn\/completed/);
  assert.deepEqual(
    saved(ad).same.map((row) => row[0]),
    ["seed", "same machine"],
  );
  assert.deepEqual(
    saved(bc).same.map((row) => row[0]),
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
    saved(ac).same.map((row) => row[0]),
    ["seed", "reconnected", "disconnect"],
  );
});
