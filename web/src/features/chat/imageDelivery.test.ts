import { expect, it, vi } from "vitest"
import { Repository } from "@/features/sessions/repository"
import { Outbox } from "./outbox"
import { sendMessage } from "./delivery"
import type { Session } from "@/api/types"

const session: Session = { agent: "codex", id: "a", cwd: "/work", title: "" }
const url = "data:image/png;base64,AAAA"
it("reads only compact pages and leaves image loading to visible turns", async () => {
  const repo = new Repository()
  const history = vi
    .spyOn(repo.api, "history")
    .mockImplementation(async (_, __, ___, ____, compact) => ({
      sessionId: "a",
      turns: [
        {
          id: "turn",
          status: "completed",
          items: [{ type: "userMessage", content: [{ type: "image", url: compact ? undefined : url }] }],
        },
      ],
    }))
  for (const mode of ["initial", "sync", "reload"] as const) {
    await repo.history(session, new AbortController().signal, mode)
    expect(repo.timeline(session).turns[0].items?.[0].content?.[0].url).toBeUndefined()
  }
  expect(history).toHaveBeenCalledTimes(3)
  expect(history.mock.calls.every((call) => call[4] === true)).toBe(true)
})
it("does not submit a partial upload or lose the original draft", async () => {
  const repo = new Repository()
  const outbox = new Outbox()
  outbox.edit("a", "hi")
  outbox.editImages("a", [url])
  const send = vi.spyOn(repo.api, "send")
  vi.spyOn(repo.api, "uploadImages").mockRejectedValue(new Error("failed"))
  const notice = await sendMessage(
    { repo, outbox, session, text: "hi", signal: new AbortController().signal },
    vi.fn(),
    vi.fn(),
  )
  expect(notice).toContain("尚未发送")
  expect(send).not.toHaveBeenCalled()
  expect(outbox.draft("a")).toMatchObject({ text: "hi", images: [url] })
  expect(outbox.draft("a")?.uncertain).toBeUndefined()
})
it("keeps the DSH request id until an image changes", () => {
  const box = new Outbox()
  const dsh: Session = { ...session, agent: "dsh" }
  box.editImages("a", [url])
  const original = box.prepare(dsh, "hi")
  expect(box.prepare(dsh, "hi").requestId).toBe(original.requestId)
  box.editImages("a", [])
  expect(box.prepare(dsh, "hi").requestId).not.toBe(original.requestId)
})

it.each(["projects", "sessions"])(
  "recovers rejected %s chunks without replaying accepted bytes",
  async (kind) => {
    const repo = new Repository()
    const target = kind === "projects" ? { ...session, projectId: "new" } : session
    const photos = [url.padEnd(1100000, "a"), url]
    const ids = ["a".repeat(32), "b".repeat(32)]
    const received = ["", ""]
    let rejected = false
    let i = 0
    const mock = vi.spyOn(globalThis, "fetch").mockImplementation(async (path, init) => {
      expect(String(path)).toContain("/" + kind + "/")
      const part = await new Response(init?.body).json()
      expect(part.offset).toBe(received[i].length)
      expect(part.imageId).toBe(part.offset ? ids[i] : undefined)
      if (part.offset && !rejected) {
        rejected = true
        return Response.json(
          { code: "invalid_body", error: "provide a JSON object up to 1 MiB" },
          { status: 400 },
        )
      }
      if (rejected) expect(part.data.length).toBeLessThanOrEqual(64 * 1024)
      const imageId = ids[i]
      received[i] += part.data
      const offset = received[i].length
      if (offset === photos[i].length) i++
      return Response.json({ imageId, offset })
    })
    try {
      expect(await repo.api.uploadImages(target, photos, new AbortController().signal)).toEqual(ids)
      expect(rejected).toBe(true)
      expect(received).toEqual(photos)
    } finally {
      mock.mockRestore()
    }
  },
)

it.each([
  [400, "invalid_body"],
  [400, "upload_interrupted"],
  [408, "upload_timeout"],
  [413, "upload_too_large"],
] as const)("retries %s %s only once using a byte body even for a tiny image", async (status, code) => {
  const repo = new Repository()
  const mock = vi
    .spyOn(globalThis, "fetch")
    .mockImplementation(async () => Response.json({ code }, { status }))
  try {
    await expect(
      repo.api.uploadImages(session, [url], new AbortController().signal),
    ).rejects.toMatchObject({ code })
    expect(mock).toHaveBeenCalledTimes(2)
    const body = mock.mock.calls[1][1]?.body
    expect(ArrayBuffer.isView(body)).toBe(true)
    expect(await new Response(body).json()).toEqual({ offset: 0, data: url })
  } finally {
    mock.mockRestore()
  }
})

it.each([
  ["an ambiguous server failure", () => Response.json({ code: "invalid_body" }, { status: 502 })],
  [
    "a lost response",
    () => {
      throw new TypeError("network")
    },
  ],
  ["a truncated receipt", () => new Response("{")],
  ["a null receipt", () => Response.json(null)],
] as const)("does not repeat an upload or send a message after %s", async (_, response) => {
  const repo = new Repository()
  const outbox = new Outbox()
  outbox.edit("a", "hi")
  outbox.editImages("a", [url])
  const mock = vi.spyOn(globalThis, "fetch").mockImplementation(async () => response())
  try {
    const notice = await sendMessage(
      { repo, outbox, session, text: "hi", signal: new AbortController().signal },
      vi.fn(),
      vi.fn(),
    )
    expect(mock).toHaveBeenCalledTimes(1)
    expect(notice).toContain("尚未发送")
    expect(notice).not.toMatch(/刷新对话核对发送结果|Cannot read/)
    expect(outbox.draft("a")?.images).toEqual([url])
  } finally {
    mock.mockRestore()
  }
})
