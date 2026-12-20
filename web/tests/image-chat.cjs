// Registered by test-web.cjs so image checks run on both Vite and embedded assets.
const assert = require("node:assert/strict");
const { test } = require("node:test");

const imageId = "a".repeat(32);
const screenshot = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=";
const bytes = Buffer.from(screenshot.split(",")[1], "base64");

async function transfer(page, type) {
  await page.locator("#message").evaluate((target, { data, type }) => {
    const clipboard = new DataTransfer();
    clipboard.items.add(new File([Uint8Array.from(data)], "截图.png", { type: "image/png" }));
    const options = { bubbles: true, cancelable: true };
    target.dispatchEvent(type === "paste"
      ? new ClipboardEvent(type, { ...options, clipboardData: clipboard })
      : new DragEvent(type, { ...options, dataTransfer: clipboard }));
  }, { data: [...bytes], type });
}

module.exports = function imageChat({ open, connect, stream, accepted, completed, reply, button }) {
  test("image chat renders text before delayed pictures and shares a page across visible turns", async t => {
    const page = await open(t, 375);
    await connect(page, "codex");
    const gate = Promise.withResolvers();
    t.after(() => gate.resolve());
    let images = 0;
    await page.route("**/A/history*", async route => {
      const params = new URL(route.request().url()).searchParams;
      const media = params.get("images") === "only";
      if (media) {
        images++;
        await gate.promise;
      } else if (params.get("view") !== "messages") return route.abort();
      return route.fulfill({ json: { sessionId: "A", turns: ["t2","t1"].map(id => ({
        id, status: "completed", items: [
          { type: "userMessage", content: [{ type: "image", ...(media && {url:screenshot}) }] },
          reply(media ? "不能覆盖文字" : "文字 " + id),
        ],
      })) } });
    });
    await button(page,"刷新对话").click();
    await page.getByText("文字 t2", {exact:true}).waitFor();
    await page.getByText("图片加载中…").first().waitFor();
    assert.equal(await page.locator("#log img[alt='图片 1']").count(), 0);
    gate.resolve();
    await page.locator("#log .image-strip img").nth(1).waitFor();
    assert.equal(images, 1);
    assert.equal(await page.getByText("不能覆盖文字").count(), 0);
  });

  test("image chat rejects a picture belonging to a different request in the same turn", async t => {
    const page = await open(t);
    await connect(page, "dsh");
    let requests = 0;
    await page.route("**/A/history*", route => {
      const media = new URL(route.request().url()).searchParams.get("images") === "only";
      const requestId = media && ++requests === 1 ? "other" : "active";
      return route.fulfill({ json: { sessionId: "A", turns: [{ id: "t", status: "completed", items: [
        { type:"userMessage", requestId, content:[{type:"image", ...(media && { url:screenshot })}] },
        reply("保留文字"),
      ] }] } });
    });
    await button(page, "刷新对话").click();
    await page.getByText("保留文字").waitFor();
    await button(page, "重新加载图片").waitFor();
    assert.equal(await page.locator("#log .image-strip").count(), 0);
    await button(page, "重新加载图片").click();
    await page.locator("#log .image-strip img").waitFor();
    assert.equal(requests, 2);
  });

  test("image chat on mobile sends pasted and dropped screenshots as handles and reopens native history", async t => {
    const page = await open(t, 320);
    const posts = [], uploads = [];
    const upload = Promise.withResolvers();
    t.after(() => upload.resolve());
    const delivery = Promise.withResolvers();
    t.after(() => delivery.resolve());
    await connect(page, "codex", async route => {
      posts.push(route.request().postDataJSON());
      await delivery.promise;
      return stream(route, [
        accepted, { method: "item/completed", params: { threadId: "A", item: reply("已看图") } }, completed,
      ]);
    });
    await page.route("**/sessions/A/images", async route => {
      await upload.promise;
      const part = route.request().postDataJSON();
      uploads.push(part);
      return route.fulfill({ json: { imageId, offset: part.offset + part.data.length } });
    });
    await transfer(page, "paste");
    await button(page, "移除图片 1").waitFor();
    assert.ok(await button(page, "发送消息").isEnabled());
    await transfer(page, "drop");
    await button(page, "移除图片 2").click();
    await button(page, "放大图片 1").click();
    const preview = page.locator("dialog img");
    await preview.evaluate(img => img.decode());
    assert.equal(await preview.getAttribute("src"), screenshot);
    await button(page, "关闭").click();
    assert.equal(await page.evaluate(() => document.body.scrollWidth), 320);
    assert.equal(uploads.length, 0);
    await page.locator("#message").fill("看看截图");
    await button(page, "发送消息").click();
    await page.locator("#log .image-strip img").waitFor();
    await page.getByRole("progressbar", {name:"图片上传总进度"}).waitFor();
    assert.equal(await page.evaluate(() => document.body.scrollWidth), 320);
    upload.resolve();
    await page.getByText("图片上传完成，正在提交…", {exact:true}).waitFor();
    delivery.resolve();
    await page.getByText("已看图", { exact: true }).waitFor();
    assert.deepEqual(uploads, [{ offset: 0, data: screenshot }]);
    assert.deepEqual(posts, [{ text: "看看截图", imageIds: [imageId], approvals: true, activity: true, recovery: true }]);
    assert.equal(await page.locator("#composer .image-strip").count(), 0);
    await page.route("**/A/history*", route => route.fulfill({ json: {
      sessionId: "A", turns: [{ id: "t2", status: "completed", items: [
        { type: "userMessage", content: [{ type: "image", url: screenshot }] },
        reply("原生历史已加载"),
      ] }],
    } }));
    await page.reload();
    await page.getByText("原生历史已加载", { exact: true }).waitFor();
    await button(page, "放大图片 1").click();
    await preview.evaluate(img => img.decode());
    assert.equal(await preview.getAttribute("src"), screenshot);
  });

  test("image chat recovers a rejected mobile upload before creating one Codex session with two images", async t => {
    const page = await open(t, 360);
    const project = { id: "p", agent: "codex", name: "SessionHub", cwd: "/work" };
    await page.route("**/api/v1/projects", r => r.fulfill({ json: { projects: [project] } }));
    const ids = [imageId, "b".repeat(32)];
    const posts = [], uploads = [];
    await page.route("**/projects/p/images", r => {
      uploads.push(r.request().postDataJSON());
      if (uploads.length === 1) return r.fulfill({ status: 400,
        json: { code: "invalid_body", error: "provide a JSON object up to 1 MiB" } });
      return r.fulfill({ json: { imageId: ids[uploads.length - 2], offset: screenshot.length } });
    });
    await page.route("**/projects/p/sessions", r => {
      posts.push(r.request().postDataJSON());
      return stream(r, [
        { type: "session.created", sessionId: "C", cwd: project.cwd },
        { type: "turn.accepted", sessionId: "C" },
        { method: "item/completed", params: { threadId: "C", item: reply("收到两张图") } },
        { method: "turn/completed", params: { threadId: "C", turn: { status: "completed" } } },
      ]);
    });
    await connect(page, "codex");
    await button(page, "新建会话").first().click();
    await page.getByRole("dialog").getByRole("button", { name: /SessionHub/ }).click();
    await transfer(page, "paste");
    await button(page, "移除图片 1").waitFor();
    await transfer(page, "paste");
    await button(page, "移除图片 2").waitFor();
    await page.locator("#message").fill("可以看到这个吗");
    await button(page, "发送消息").click();
    await page.getByText("收到两张图", { exact: true }).waitFor();
    assert.deepEqual(uploads, Array(3).fill({ offset: 0, data: screenshot }));
    assert.deepEqual(posts, [{ text: "可以看到这个吗", imageIds: ids }]);
  });

  test("image chat failure leaves DSH draft editable and never submits an incomplete image", async t => {
    const page = await open(t);
    let sends = 0;
    await connect(page, "dsh", route => { sends++; return route.abort(); });
    await page.route("**/A/images", route => route.fulfill({ json: { imageId, offset: 1 } }));
    await button(page, "添加图片").click();
    const chooser = page.waitForEvent("filechooser");
    await button(page, "选择图片").click();
    await (await chooser).setFiles({ name: "image.png", mimeType: "image/png", buffer: bytes });
    await button(page, "移除图片 1").waitFor();
    await page.locator("#message").fill("原始草稿");
    await button(page, "发送消息").click();
    await page.getByRole("alert").filter({ hasText: "图片上传失败" }).waitFor();
    assert.equal(sends, 0);
    assert.equal(await page.locator("#message").inputValue(), "原始草稿");
    await button(page, "移除图片 1").click();
    assert.equal(await page.locator("#composer .image-strip img").count(), 0);
  });

  test("image chat compresses a large photo and checks multi-part offsets before sending", async t => {
    const page = await open(t);
    const uploads = [], posts = [];
    await connect(page, "codex", route => {
      posts.push(route.request().postDataJSON());
      return stream(route, [
        accepted, { method: "item/completed", params: { threadId: "A", item: reply("已压缩") } }, completed,
      ]);
    });
    await page.route("**/A/images", route => {
      const part = route.request().postDataJSON();
      uploads.push(part);
      return route.fulfill({ json: { imageId, offset: part.offset + part.data.length } });
    });
    const sourceSize = await page.locator("#message").evaluate(async target => {
      // A noisy 1024px PNG exceeds the original-byte threshold and its JPEG spans chunks.
      const canvas = document.createElement("canvas");
      canvas.width = canvas.height = 1024;
      const ctx = canvas.getContext("2d");
      const pixels = ctx.createImageData(1024, 1024);
      let seed = 123456;
      for (let i = 0; i < pixels.data.length; i += 4) {
        seed = (Math.imul(seed, 1664525) + 1013904223) >>> 0;
        pixels.data.set([seed >>> 24, seed >>> 16 & 255, seed >>> 8 & 255, 255], i);
      }
      ctx.putImageData(pixels, 0, 0);
      const blob = await new Promise(resolve => canvas.toBlob(resolve, "image/png"));
      const data = new DataTransfer();
      data.items.add(new File([blob], "photo.png", { type: blob.type }));
      target.dispatchEvent(new DragEvent("drop", { dataTransfer: data, bubbles: true }));
      return blob.size;
    });
    assert.ok(sourceSize > 2 * 1024 * 1024);
    await button(page, "移除图片 1").waitFor();
    await button(page, "发送消息").click();
    await page.getByText("已压缩", { exact: true }).waitFor();
    assert.ok(uploads.length > 1);
    let offset = 0;
    for (const part of uploads) {
      assert.equal(part.imageId, offset ? imageId : undefined);
      assert.equal(part.offset, offset);
      assert.ok(part.data.length <= 768 * 1024);
      offset += part.data.length;
    }
    assert.ok(uploads[0].data.startsWith("data:image/jpeg;base64,"));
    assert.equal(posts.length, 1);
    assert.deepEqual(posts[0].imageIds, [imageId]);
  });
};
