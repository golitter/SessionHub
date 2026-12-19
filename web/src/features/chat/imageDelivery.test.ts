import { expect, it, vi } from "vitest"
import { Repository } from "@/features/sessions/repository"
import { Outbox } from "./outbox"
import { sendMessage } from "./delivery"
import type { Session } from "@/api/types"

const session: Session = { agent: "codex", id: "a", cwd: "/work", title: "" }
const url = "data:image/png;base64,AAAA"
it("restores image markers after compact polls without fetching the full page again", async () => {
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
  for (let i = 0; i < 2; i++) {
    await repo.history(session, new AbortController().signal, "sync")
    expect(repo.timeline(session).turns[0].items?.[0].content?.[0].url).toBe(url)
  }
  expect(history).toHaveBeenCalledTimes(3)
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
