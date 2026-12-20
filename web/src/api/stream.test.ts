// @vitest-environment node
import { expect, it, vi } from "vitest"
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

const accepted = { type: "turn.accepted", sessionId: "a", turnId: "t1" }
const approval = {
  kind: "file" as const,
  title: "写入文件",
  detail: "report.md",
  cwd: "",
  reason: "",
  allowTurn: false,
  timeoutSeconds: 90,
}
const prompt = { ...accepted, type: "approval.requested", approvalToken: "a".repeat(64), approval }

it("requires opt-in and binds each approval to the accepted stream", async () => {
  const listener = vi.fn()
  await expect(readReply(stream(accepted, prompt), session, observer)).rejects.toThrow(/审批/)
  for (const events of [
    [prompt],
    [accepted, { ...prompt, sessionId: "b" }],
    [accepted, { ...prompt, proxyId: "other" }],
    [accepted, { ...prompt, turnId: "t2" }],
    [accepted, { ...prompt, turnId: undefined }],
    [accepted, { ...prompt, requestId: "another" }],
    [accepted, { ...prompt, approvalToken: "bad" }],
    [accepted, { ...prompt, approval: { ...approval, timeoutSeconds: 0 } }],
    [accepted, { ...prompt, approval: { ...approval, allowTurn: true } }],
    [accepted, { ...prompt, approval: { ...approval, kind: "permissions" as const } }],
    [accepted, { ...prompt, approval: { ...approval, detail: "" } }],
  ]) {
    await expect(
      readReply(stream(...events), session, { ...observer, approval: listener }),
    ).rejects.toThrow(/审批|会话|轮次/)
  }
  expect(listener).not.toHaveBeenCalled()
})

it("only authorizes a first DSH request identified by session.created", async () => {
  const listener = vi.fn()
  const options = { ...observer, approval: listener }
  const events = [accepted, prompt].map((e) => ({ ...e, turnId: undefined, requestId: "r" }))
  await expect(readReply(stream(...events), dsh, options)).rejects.toThrow(/审批/)
  expect(listener).not.toHaveBeenCalled()
  const created = { type: "session.created", sessionId: "a", requestId: "r" }
  await readReply(stream(created, ...events, event("dsh-1")), { ...dsh, projectId: "p" }, options)
  expect(listener).toHaveBeenCalledTimes(2)
  expect(listener).toHaveBeenNthCalledWith(
    1,
    expect.objectContaining({ approval, sessionId: "a", requestId: "r" }),
  )
  expect(listener).toHaveBeenLastCalledWith()
})

it("does not replay an approval, even after resolution, and clears it on disconnect", async () => {
  const listener = vi.fn()
  const resolved = { ...prompt, type: "approval.resolved", approval: undefined }
  const next = { ...prompt, approvalToken: "b".repeat(64) }
  await expect(
    readReply(stream(accepted, prompt, prompt, resolved, prompt, next, resolved), session, {
      ...observer,
      approval: listener,
    }),
  ).rejects.toThrow(/中断/)
  expect(listener.mock.calls.map(([r]) => r?.approvalToken)).toEqual([
    prompt.approvalToken,
    undefined,
    next.approvalToken,
    undefined,
  ])
})

it.each(["codex", "dsh"] as const)(
  "scopes %s progress to the accepted request without changing the answer",
  async (agent) => {
    const target = agent === "codex" ? { turnId: "t1" } : { requestId: "r" }
    const owner = { sessionId: "a", proxyId: "p", ...target }
    const activity = { id: "a1", kind: "command", label: "运行 git", status: "running" } as const
    const item = { type: "turn.activity", ...owner, activity }
    const receive = vi.fn()
    await readReply(
      stream(
        item,
        { type: "turn.accepted", ...owner },
        { ...item, sessionId: "b" },
        { ...item, proxyId: "other" },
        { ...item, turnId: "t9" },
        { ...item, requestId: "wrong" },
        { ...item, activity: { ...activity, label: "\u202eBAD" } },
        item,
        event("t1"),
        item,
      ),
      { ...session, agent, proxyId: "p" },
      { created: () => session, accepted: vi.fn(), update: vi.fn(), activity: receive },
      agent === "dsh" ? "r" : undefined,
    )
    expect(receive.mock.calls).toEqual([[activity]])
  },
)
