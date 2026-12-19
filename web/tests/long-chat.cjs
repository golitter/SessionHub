// Run with node web/tests/long-chat.cjs. All API requests stay inside Playwright.
const { after, before, test } = require("node:test");
const assert = require("node:assert/strict");
const path = require("node:path");
const { chromium } = require("playwright");

let browser, vite;
before(async () => {
  const { createServer } = await import("vite");
  vite = await createServer({
    root: path.dirname(__dirname),
    server: { port: 0, host: "127.0.0.1", strictPort: true, hmr: false, watch: { usePolling: true } },
    logLevel: "warn",
  });
  await vite.listen();
  browser = await chromium.launch();
});
after(async () => {
  await browser?.close();
  await vite?.close();
});

function turns(start, count) {
  return Array.from({ length: count }, (_, i) => {
    const number = start + count - i - 1;
    return {
      id: "t" + number, status: "completed", items: [
        { type: "userMessage", content: [{ type: "text", text: "问题 " + number }] },
        { type: "agentMessage", text: "回答 " + number + "\n\n" + "正文段落 ".repeat(1 + number % 36) },
      ],
    };
  });
}

async function open(t, history, width = 1120) {
  const page = await browser.newPage({ viewport: { width, height: 780 } });
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  page.setDefaultTimeout(5000);
  t.after(async () => {
    await page.close();
    assert.deepEqual(errors, []);
  });
  await page.route("**/api/v1/**", async route => {
    const { pathname, searchParams } = new URL(route.request().url());
    if (pathname.endsWith("/browser-session")) return route.fulfill({ json: { connected: true } });
    if (pathname.endsWith("/projects")) return route.fulfill({ json: { projects: [] } });
    if (pathname.endsWith("/sessions")) return route.fulfill({ json: { sessions: ["A", "B"].map(id => ({
      id, agent: "codex", cwd: "/fixture", title: "会话 " + id,
    })) } });
    if (pathname.endsWith("/B/history"))
      return route.fulfill({ json: { sessionId: "B", turns: turns(2000, 1) } });
    if (!pathname.endsWith("/A/history")) return route.abort();
    const result = await history(searchParams.get("cursor"));
    return result.error
      ? route.fulfill({ status: 502, json: result })
      : route.fulfill({ json: { sessionId: "A", ...result } });
  });
  await page.goto(vite.resolvedUrls.local[0], { timeout: 30000 });
  await page.locator("#log .user").last().waitFor();
  return page;
}

const jump = page => page.getByRole("button", { name: "回到底部" });
const bottom = page => page.waitForFunction(() => {
  const box = document.querySelector("#scroll");
  return box.scrollHeight - box.clientHeight - box.scrollTop < 2;
});
const settle = page => page.evaluate(() => new Promise(resolve =>
  requestAnimationFrame(() => requestAnimationFrame(() => requestAnimationFrame(() => resolve())))));

async function anchor(page) {
  await settle(page);
  return page.locator("#scroll").evaluate(box => {
    const viewport = box.getBoundingClientRect();
    const item = [...box.querySelectorAll(".user .content")].find(el => {
      const rect = el.getBoundingClientRect();
      return rect.top >= viewport.top && rect.bottom < viewport.bottom;
    });
    if (!item) throw new Error("Visible history is blank");
    return { text: item.innerText, y: item.getBoundingClientRect().top - viewport.top };
  });
}
async function checkAnchor(page, mark) {
  const after = await anchor(page);
  assert.equal(after.text, mark.text);
  assert.ok(Math.abs(after.y - mark.y) < 2, JSON.stringify({ mark, after }));
}

test("long mobile history mounts a bounded window and returns to the newest reply", async t => {
  const page = await open(t, () => ({ turns: turns(1, 500) }), 375);
  await bottom(page);
  assert.ok(await page.locator("#log .message").count() < 60);
  assert.equal(await page.locator(".user .content").last().innerText(), "问题 500");
  assert.ok(await jump(page).isHidden());
  const scroll = page.locator("#scroll");
  for (const fraction of [0.1, 0.73, 0.22, 0.95]) {
    await scroll.evaluate((el, f) => { el.scrollTop = f * el.scrollHeight; }, fraction);
    const mark = await anchor(page);
    assert.ok(Math.abs(+mark.text.split(" ")[1] - fraction * 500) < 30);
    assert.ok(await page.locator("#log .message").count() < 60);
  }
  await jump(page).click();
  await bottom(page);
  assert.equal(await page.locator(".user .content").last().innerText(), "问题 500");
  assert.ok(await jump(page).isHidden());
  assert.ok(await scroll.evaluate(el => el.scrollWidth === el.clientWidth));
  await scroll.press("Home");
  await page.getByText("问题 1", { exact: true }).waitFor();
  await jump(page).press("Enter");
  await bottom(page);
  assert.ok(await scroll.evaluate(el => el === document.activeElement));
});

test("scrolling up loads one older page and preserves movement while waiting, including overlap", async t => {
  const older = Promise.withResolvers();
  let reads = 0;
  const page = await open(t, cursor => {
    if (!cursor) return { turns: turns(51, 25), nextCursor: "previous" };
    reads++;
    return older.promise;
  });
  assert.equal(reads, 0);
  const scroll = page.locator("#scroll");
  const request = page.waitForRequest("**/A/history?cursor=previous&view=messages", { timeout: 1800 });
  await scroll.evaluate(el => { el.scrollTop = 30; });
  await request;
  await scroll.evaluate(el => { el.scrollTop = 700; });
  const mark = await anchor(page);
  older.resolve({ turns: turns(26, 26) });
  await page.locator("#older").waitFor({ state: "hidden" });
  await checkAnchor(page, mark);
  assert.equal(reads, 1);
  await scroll.evaluate(el => { el.scrollTop = 0; });
  await page.getByText("问题 26", { exact: true }).waitFor();
  await jump(page).click();
  await bottom(page);
  assert.equal(await page.locator(".user .content").last().innerText(), "问题 75");
});

test("delayed media above the reader preserves position and growth at the bottom follows the tail", async t => {
  const page = await open(t, () => ({ turns: turns(1, 100) }));
  const scroll = page.locator("#scroll");
  await scroll.evaluate(el => { el.scrollTop = el.scrollHeight / 2; });
  const mark = await anchor(page);
  await scroll.evaluate(el => {
    const above = [...el.querySelectorAll(".answer .content")].findLast(node =>
      node.getBoundingClientRect().bottom < el.getBoundingClientRect().top);
    above.style.paddingBottom = "317px";
  });
  await checkAnchor(page, mark);
  await jump(page).click();
  await bottom(page);
  await page.locator(".answer .content").last().evaluate(el => { el.style.paddingBottom = "315px"; });
  await settle(page);
  await bottom(page);
  await page.setViewportSize({ width: 320, height: 580 });
  await settle(page);
  await bottom(page);
});

test("failed automatic pagination waits for a retry, then switching cancels a delayed page", async t => {
  let reads = 0;
  const delayed = Promise.withResolvers();
  const page = await open(t, cursor => {
    if (!cursor) return { turns: turns(50, 25), nextCursor: "retry" };
    return ++reads === 1 ? { error: "旧页暂时不可用" } : delayed.promise;
  });
  await page.locator("#scroll").evaluate(el => { el.scrollTop = 0; });
  await page.getByText("旧页暂时不可用").waitFor({ timeout: 1800 });
  assert.equal(reads, 1);
  const request = page.waitForRequest("**/A/history?cursor=retry&view=messages");
  await page.getByRole("button", { name: "加载更早的消息" }).click();
  await request;
  await page.getByText("会话 B", { exact: true }).click();
  await page.getByText("问题 2000", { exact: true }).waitFor();
  delayed.resolve({ turns: turns(1, 25) });
  await settle(page);
  assert.equal(reads, 2);
  assert.ok(await jump(page).isHidden());
  assert.deepEqual(await page.locator("#log .user .content").allInnerTexts(), ["问题 2000"]);
});

test("foreground history appends stay out of the reader's way and follow at the bottom", async t => {
  let newest = 100;
  const page = await open(t, () => ({ turns: turns(1, newest) }));
  const scroll = page.locator("#scroll");
  await scroll.evaluate(el => { el.scrollTop = el.scrollHeight / 3; });
  const mark = await anchor(page);
  const height = await scroll.evaluate(el => el.scrollHeight);
  const sync = async () => {
    const response = page.waitForResponse("**/A/history?*");
    newest++;
    await page.evaluate(() => window.dispatchEvent(new Event("online")));
    await response;
  };
  await sync();
  await page.waitForFunction(h => document.querySelector("#scroll").scrollHeight > h, height);
  await checkAnchor(page, mark);
  await jump(page).click();
  await page.getByText("问题 101", { exact: true }).waitFor();
  await bottom(page);
  await sync();
  await page.getByText("问题 102", { exact: true }).waitFor();
  await bottom(page);
});

test("sending returns to the end, but scrolling up during streaming stops following", async t => {
  const page = await open(t, () => ({ turns: turns(1, 100), nextCursor: "older" }));
  const scroll = page.locator("#scroll");
  await scroll.evaluate(el => { el.scrollTop = el.scrollHeight / 2; });
  await jump(page).waitFor();
  await page.evaluate(() => {
    const fetch = window.fetch;
    window.fetch = (url, init) => {
      if (!url.endsWith("/A/messages")) return fetch(url, init);
      return new Response(new ReadableStream({
        start(controller) {
          const emit = event => controller.enqueue(new TextEncoder().encode(JSON.stringify(event) + "\n"));
          emit({ type: "turn.accepted", sessionId: "A", turnId: "live" });
          window.append = delta => emit({
            method: "item/agentMessage/delta", params: { threadId: "A", turnId: "live", delta },
          });
          window.finish = () => {
            emit({ method: "turn/completed", params: {
              threadId: "A", turn: { id: "live", status: "completed" },
            } });
            controller.close();
          };
        },
      }));
    };
  });
  await page.locator("#message").fill("生成长回复");
  await page.getByRole("button", { name: "发送消息" }).click();
  await page.getByText("已接受", { exact: true }).waitFor();
  await bottom(page);
  await page.evaluate(() => window.append("正在生成内容\n".repeat(50)));
  await page.getByText(/正在生成内容/).waitFor();
  await bottom(page);
  await scroll.evaluate(el => { el.scrollTop = el.scrollHeight / 2; });
  const mark = await anchor(page);
  await page.evaluate(() => window.append("追加内容\n".repeat(50)));
  await page.getByText(/追加内容/).waitFor();
  await checkAnchor(page, mark);
  await page.evaluate(() => window.finish());
  await page.getByText("生成中", { exact: true }).waitFor({ state: "hidden" });
  await checkAnchor(page, mark);
  await jump(page).click();
  await page.getByText(/追加内容/).waitFor();
  await bottom(page);
  assert.equal(await page.getByText("生成长回复", { exact: true }).count(), 1);
});

test("the first cursor can load automatically again after refreshing back to the newest page", async t => {
  let reads = 0;
  const page = await open(t, cursor => {
    if (!cursor) return { turns: turns(51, 25), nextCursor: "first" };
    reads++;
    return { turns: turns(26, 25) };
  });
  const scroll = page.locator("#scroll");
  const goUp = async () => {
    await scroll.evaluate(el => { el.scrollTop = 0; });
    await page.locator("#older").waitFor({ state: "hidden", timeout: 2200 });
  };
  await goUp();
  await jump(page).click();
  await bottom(page);
  await page.getByRole("button", { name: "刷新对话" }).click();
  await page.locator("#older").waitFor();
  await bottom(page);
  await goUp();
  assert.equal(reads, 2);
});

test("returning to a long chat restores the reading anchor in this tab", async t => {
  const page = await open(t, () => ({ turns: turns(1, 1000) }));
  const scroll = page.locator("#scroll");
  await scroll.evaluate(el => { el.scrollTop = el.scrollHeight * 0.4; });
  const mark = await anchor(page);
  assert.ok(await page.locator("#log .message").count() < 60);
  await page.getByText("会话 B", { exact: true }).click();
  await page.getByText("问题 2000", { exact: true }).waitFor();
  await page.getByText("会话 A", { exact: true }).click();
  await page.getByText("问题 2000", { exact: true }).waitFor({state:"detached"});
  await page.locator("#log .user").last().waitFor();
  await checkAnchor(page, mark);
});
