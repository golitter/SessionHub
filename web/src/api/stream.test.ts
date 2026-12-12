// @vitest-environment node
import { expect, it } from "vitest"
import type { ReplyEvent, Session } from "./types"
import { readReply } from "./stream"

const session: Session = { agent: "codex", id: "a", cwd: "/work", title: "" }
const event = (id: string) => ({
  method: "turn/completed",
  params: { threadId: "a", turn: { id, status: "completed" } },
})
function stream(...lines: ReplyEvent[]) {
  const encoded = new TextEncoder().encode(lines.map((l) => JSON.stringify(l)).join("\n"))
  return new Response(
    new ReadableStream({
      start(controller) {
        for (const byte of encoded) controller.enqueue(new Uint8Array([byte]))
        controller.close()
      },
    }),
  )
}

it("does not commit a completion for a different turn on the same thread", async () => {
  await expect(
    readReply(stream({ type: "turn.accepted", sessionId: "a", turnId: "t1" }, event("t2")), session, {
      created: () => session,
      accepted: () => {},
      update: () => {},
    }),
  ).rejects.toThrow(/轮次/)
})

it("keeps split UTF-8 intact and replaces the partial item with its final text", async () => {
  const updates: string[] = []
  const result = await readReply(
    stream(
      { method: "item/agentMessage/delta", params: { delta: "你好" } },
      { method: "item/completed", params: { item: { type: "agentMessage", text: "你好！" } } },
      event("t1"),
    ),
    session,
    { created: () => session, accepted: () => {}, update: (text) => updates.push(text) },
  )
  expect(updates).toEqual(["你好", "你好！"])
  expect(result).toEqual({ turnId: "t1", text: "你好！" })
})

const dsh: Session = { ...session, agent: "dsh" }
const observer = { created: () => dsh, accepted: () => {}, update: () => {} }

it("checks the DSH request ID against the send before accepting a reply", async () => {
  const response = stream(
    { type: "turn.accepted", sessionId: "a", requestId: "other" },
    { ...event("dsh-10"), requestId: "other" },
  )
  await expect(readReply(response, dsh, observer, "mine")).rejects.toThrow(/请求/)
})

it("binds a newly created DSH session to its first request", async () => {
  const response = stream(
    { type: "session.created", sessionId: "a", requestId: "first" },
    { type: "turn.accepted", sessionId: "a", requestId: "first" },
    { ...event("dsh-10"), requestId: "later" },
  )
  await expect(readReply(response, { ...dsh, projectId: "new" }, observer)).rejects.toThrow(/请求/)
})

it("rejects a DSH completion for a different turn when acceptance has only a request ID", async () => {
  const response = stream(
    { type: "turn.accepted", sessionId: "a", requestId: "first" },
    {
      method: "item/completed",
      turnId: "dsh-10",
      params: { item: { type: "agentMessage", text: "OK" } },
    },
    event("dsh-11"),
  )
  await expect(readReply(response, dsh, observer)).rejects.toThrow(/轮次/)
})
