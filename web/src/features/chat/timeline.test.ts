import { expect, it, vi } from "vitest"
import { historyPage, matchesReceipt, mergeRecent, submitted } from "./timeline"
import { Repository } from "@/features/sessions/repository"
import type { HistoryPage, Session, Turn } from "@/api/types"

const session: Session = { agent: "codex", id: "a", cwd: "/work", title: "" }
const page = (ids: string[], nextCursor?: string): HistoryPage => ({
  sessionId: "a",
  nextCursor,
  turns: ids.map((id) => ({ id, status: "completed", items: [{ type: "agentMessage", text: id }] })),
})
const unexpected = async (): Promise<HistoryPage> => {
  throw new Error("unexpected extra page")
}

const pending = { text: "继续", requestId: "draft-a" }
const queued = {
  id: "t2",
  status: "interrupted",
  completedAt: null,
  error: null,
  items: [{ type: "userMessage", clientId: "draft-a", content: [{ type: "text", text: "继续" }] }],
} satisfies Turn
const finished: Turn = {
  ...queued,
  status: "completed",
  items: [...queued.items, { type: "agentMessage", text: "补写回复" }],
}

it("places a completed local turn before newer replies while native history lacks its outcome", async () => {
  const repo = new Repository()
  const signal = new AbortController().signal
  const snapshot = page(["t3", "t2", "t1"])
  snapshot.turns[1] = queued
  const history = vi
    .spyOn(repo.api, "history")
    .mockResolvedValueOnce(page(["t1"]))
    .mockResolvedValue(snapshot)
  await repo.history(session, signal, "initial")
  repo.submitted(session, "t2", { text: "继续" }, "本地回复")
  for (const mode of ["sync", "sync", "reload"] as const) {
    await repo.history(session, signal, mode)
    const timeline = repo.timeline(session)
    expect(timeline.turns.map((t) => t.id)).toEqual(["t3", "t2", "t1"])
    expect(timeline.local).toEqual([])
    expect(timeline.turns[1].items?.[1].text).toBe("本地回复")
  }
  history.mockResolvedValueOnce({ ...snapshot, turns: [snapshot.turns[0], finished, snapshot.turns[2]] })
  await repo.history(session, signal, "sync")
  expect(repo.timeline(session).turns[1].items?.[1].text).toBe("补写回复")
})

it.each([
  { status: "failed", error: { message: "写入失败" } },
  { status: "interrupted", completedAt: 42 },
])("honors a definitive native $status outcome without blocking later turns", async (outcome) => {
  const prior = submitted(historyPage(page(["t1"])), "t2", { text: "继续" }, "本地回复")
  const snapshot = page(["t3", "t2", "t1"])
  snapshot.turns[1] = { ...queued, ...outcome }
  const { timeline } = await mergeRecent(session, prior, snapshot, unexpected)
  expect(timeline.turns.map((t) => t.id)).toEqual(["t3", "t2", "t1"])
  expect(timeline.turns[1]).toMatchObject(outcome)
  expect(timeline.local).toEqual([])
})

it("updates a non-latest receipt in place and keeps older turns and their cursor", async () => {
  const previous = page(["t3", "t2", "t1"], "older")
  previous.turns[1] = queued
  const snapshot = page(["t3", "t2"], "more")
  snapshot.turns[1] = finished
  const update = await mergeRecent(session, historyPage(previous), snapshot, unexpected, pending)
  expect(update.changed).toBe(true)
  expect(update.timeline.turns.map((t) => t.id)).toEqual(["t3", "t2", "t1"])
  expect(update.timeline.turns[1]).toMatchObject({ status: "completed", items: finished.items })
  expect(update.timeline.nextCursor).toBe("older")
  const next = await mergeRecent(session, update.timeline, snapshot, unexpected)
  expect(next.changed).toBe(false)
})

it("shows a receipt that first appears between two loaded turns", async () => {
  const previous = historyPage(page(["t3", "t1"], "older"))
  const snapshot = page(["t3", "t2", "t1"])
  snapshot.turns[1] = finished
  const update = await mergeRecent(session, previous, snapshot, unexpected, pending)
  expect(update.timeline.turns.map((t) => t.id)).toEqual(["t3", "t2", "t1"])
  expect(update.timeline.turns[1].items?.[1]?.text).toBe("补写回复")
  expect(update.timeline.nextCursor).toBe("older")
})

it("checks the user prompt as well as the direct turn ID or queue client ID", () => {
  const direct = { turnId: "t2", text: "继续" }
  expect(matchesReceipt(finished, direct)).toBe(true)
  expect(matchesReceipt(finished, { ...direct, turnId: "t3" })).toBe(false)
  expect(matchesReceipt(finished, { ...direct, text: "另一条" })).toBe(false)
  expect(matchesReceipt(finished, { ...pending, text: "另一条" })).toBe(false)
})

it("revisits a provisional direct reply after newer messages push it beyond the first page", async () => {
  const prior = page(["t3", "t2", "t1"], "older")
  prior.turns[1] = queued
  const direct = { turnId: "t2", text: "继续" }
  const snapshot = page(["t5", "t4", "t3"], "gap")
  const update = await mergeRecent(
    session,
    historyPage(prior),
    snapshot,
    async (cursor) => {
      if (cursor !== "gap") return unexpected()
      return { sessionId: "a", turns: [finished], nextCursor: "more" }
    },
    direct,
  )
  expect(update.received.at(-1)).toMatchObject({ id: "t2", status: "completed" })
  expect(update.timeline.turns.map((t) => t.id)).toEqual(["t5", "t4", "t3", "t2", "t1"])
  expect(update.timeline.turns[3].items?.[1]?.text).toBe("补写回复")
})

async function placedLocalReply() {
  const prior = submitted(historyPage(page(["t1"], "older")), "t2", { text: "继续" }, "本地回复")
  const snapshot = page(["t3", "t2", "t1"], "older")
  snapshot.turns[1] = queued
  return (await mergeRecent(session, prior, snapshot, unexpected)).timeline
}

it("follows a placed local reply to its final failure without blocking newer turns on a page error", async () => {
  const prior = await placedLocalReply()
  const recent = page(["t5", "t4", "t3"], "gap")
  const partial = await mergeRecent(session, prior, recent, async () => {
    throw new Error("旧页读取失败")
  })
  expect(partial.timeline.turns.map((t) => t.id)).toEqual(["t5", "t4", "t3", "t2", "t1"])
  expect(partial.timeline.turns[3].items?.[1]?.text).toBe("本地回复")
  const older = page(["t2", "t1", "t0"], "more")
  older.turns[0] = { ...queued, status: "failed", error: { message: "写入失败" } }
  const result = await mergeRecent(session, partial.timeline, recent, async () => older)
  expect(result.timeline.turns[3]).toMatchObject({ id: "t2", status: "failed" })
  expect(result.timeline.turns.at(-1)?.id).toBe("t1")
  expect(result.timeline.nextCursor).toBe("older")
  const idle = await mergeRecent(session, result.timeline, recent, async () => page(["t2", "t1"]))
  expect(idle.changed).toBe(false)
})

it("keeps a distant provisional reply without scanning unrelated history on every poll", async () => {
  const prior = await placedLocalReply()
  const ids = Array.from({ length: 30 }, (_, i) => "t" + (32 - i))
  const advanced = await mergeRecent(session, prior, page(ids, "gap"), async () => ({
    sessionId: "a",
    turns: [queued],
    nextCursor: "older",
  }))
  const read = vi.fn(async () => ({ sessionId: "a", turns: [finished], nextCursor: "older" }))
  const poll = await mergeRecent(session, advanced.timeline, page(ids.slice(0, 3), "gap"), read)
  expect(read).not.toHaveBeenCalled()
  expect(poll.timeline.turns.at(-2)?.items?.[1]?.text).toBe("本地回复")
  const manual = await mergeRecent(session, poll.timeline, page(ids.slice(0, 25), "gap"), read)
  expect(read).toHaveBeenCalledExactlyOnceWith("gap")
  expect(manual.timeline.turns.at(-2)?.items?.[1]?.text).toBe("补写回复")
  expect(manual.timeline.provisional).toEqual([])
})

it.each([
  new DOMException("取消读取", "AbortError"),
  Object.assign(new Error("登录已失效"), { status: 401 }),
])("propagates $message during a follow-up check on a placed reply", async (error) => {
  const prior = await placedLocalReply()
  const recent = page(["t5", "t4", "t3"], "gap")
  await expect(
    mergeRecent(session, prior, recent, async () => {
      throw error
    }),
  ).rejects.toBe(error)
})

it("counts only snapshots reaching the placed reply when checking for a rollback", async () => {
  const prior = await placedLocalReply()
  const recent = page(["t5", "t4", "t3"], "gap")
  const missing = async () => page(["t1", "t0"], "more")
  const now = vi.spyOn(Date, "now").mockReturnValue(1000)
  try {
    const first = await mergeRecent(session, prior, recent, missing)
    expect(first.timeline.turns[3].items?.[1]?.text).toBe("本地回复")
    now.mockReturnValue(9000)
    const partial = await mergeRecent(session, first.timeline, recent, async () => {
      throw new Error("旧页读取失败")
    })
    expect(partial.timeline.turns[3].items?.[1]?.text).toBe("本地回复")
    const last = await mergeRecent(session, partial.timeline, recent, missing)
    expect(last.timeline.turns.map((t) => t.id)).toEqual(["t5", "t4", "t3", "t1"])
  } finally {
    now.mockRestore()
  }
})

it("uses updated messages from the overlap when loading an older page", () => {
  const before = historyPage({ sessionId: "a", turns: [queued], nextCursor: "older" })
  const older = historyPage({ sessionId: "a", turns: [finished, ...page(["t1"]).turns] }, before)
  expect(older.turns.map((t) => t.id)).toEqual(["t2", "t1"])
  expect(older.turns[0].items?.[1]?.text).toBe("补写回复")
})

it("follows an empty chat's queue receipt past the first page, then revisits that turn until it finishes", async () => {
  const first = page(["t5", "t4", "t3"], "gap")
  first.turns[1] = { ...queued, id: "t4", items: [{ ...queued.items[0], clientId: "another" }] }
  const read = (turn: Turn) => async (cursor: string) => {
    if (cursor !== "gap") return unexpected()
    return { sessionId: "a", turns: [first.turns[2], turn], nextCursor: "older" }
  }
  const started = await mergeRecent(session, historyPage(page([])), first, read(queued), pending)
  expect(started.timeline.turns.map((t) => t.id)).toEqual(["t5", "t4", "t3", "t2"])
  expect(started.timeline.nextCursor).toBe("older")
  const done = await mergeRecent(session, started.timeline, first, read(finished), pending)
  expect(done.received.at(-1)).toMatchObject({ id: "t2", status: "completed" })
  expect(done.timeline.turns.at(-1)?.items?.[1].text).toBe("补写回复")
  const idle = await mergeRecent(session, done.timeline, first, unexpected)
  expect(idle.changed).toBe(false)
})

it("stops at known history while a new queue request has no matching message yet", async () => {
  const prior = historyPage(page(["t3", "t2", "t1"], "older"))
  const update = await mergeRecent(session, prior, page(["t4", "t3"], "gap"), unexpected, pending)
  expect(update.timeline.turns.map((t) => t.id)).toEqual(["t4", "t3", "t2", "t1"])
  expect(update.timeline.nextCursor).toBe("older")
})

it("stops looking for a vanished receipt upon reaching already loaded older turns", async () => {
  const prior = page(["t3", "t2", "t1"], "older")
  prior.turns[1] = queued
  const snapshot = page(["t3", "t1"], "older")
  const result = await mergeRecent(session, historyPage(prior), snapshot, unexpected, pending)
  expect(result.received.map((t) => t.id)).toEqual(["t3", "t1"])
})

it.each([
  { text: "继续", turnId: "t4", afterTurnId: "t3" },
  { ...pending, afterTurnId: "t3" },
])("finds a late receipt after its pre-send turn was rolled back: %o", async (receipt) => {
  const prior = historyPage(page(["t3", "t2", "t1"], "older"))
  const recent = page(["t7", "t6", "t5"], "gap")
  const surviving = page(["t2", "t1"], "older")
  const rolledBack = await mergeRecent(
    session,
    prior,
    recent,
    async (cursor) => (cursor === "gap" ? surviving : page(["t0"])),
    receipt,
  )
  const waiting = await mergeRecent(
    session,
    rolledBack.timeline,
    recent,
    async (cursor) => (cursor === "gap" ? surviving : unexpected()),
    receipt,
  )
  const result = await mergeRecent(
    session,
    waiting.timeline,
    recent,
    async (cursor) => {
      if (cursor !== "gap") return unexpected()
      return { ...surviving, turns: [{ ...finished, id: "t4" }, ...surviving.turns] }
    },
    receipt,
  )
  expect(result.received.find((t) => t.id === "t4")).toMatchObject({ status: "completed" })
  expect(result.timeline.turns.map((t) => t.id)).toEqual(["t7", "t6", "t5", "t4", "t2", "t1", "t0"])
})

it("replaces a snapshot without a stable turn ID only after a complete refresh", async () => {
  const prior = historyPage({
    sessionId: "a",
    turns: [{ status: "inProgress", items: [{ type: "agentMessage", text: "未完成" }] }],
  })
  const update = await mergeRecent(session, prior, page(["t1"]), unexpected)
  expect(update.timeline.turns.map((t) => t.id)).toEqual(["t1"])
})

it("does not drop a local reply if reading across the gap fails", async () => {
  const prior = submitted(historyPage(page(["a"])), "b", { text: "提问" }, "本地回复")
  await expect(mergeRecent(session, prior, page(["d", "c"], "gap"), unexpected)).rejects.toThrow(
    "unexpected",
  )
  expect(prior.local[0].turn.items?.[1].text).toBe("本地回复")
  const result = await mergeRecent(session, prior, page(["d", "c"], "gap"), async () =>
    page(["c", "b", "a"]),
  )
  expect(result.timeline.turns.map((t) => t.id)).toEqual(["d", "c", "b", "a"])
  expect(result.timeline.local).toEqual([])
})

it("keeps only attachment markers and removes tool output and untrusted fields", () => {
  const prior = historyPage({
    sessionId: "a",
    turns: [
      {
        id: "a",
        items: [
          {
            type: "userMessage",
            content: [
              { type: "text", text: "提问" },
              { type: "image", text: "attachment" },
            ],
          },
          { type: "tool", text: "output" },
        ],
      },
    ],
  })
  expect(prior.turns[0].items).toEqual([
    { type: "userMessage", content: [{ type: "text", text: "提问" }, { type: "image" }] },
  ])
})

it("keeps earlier DSH messages when the last snapshot predates the retried request", () => {
  const before = historyPage({
    sessionId: "a",
    turns: [
      {
        id: "dsh-2",
        status: "inProgress",
        items: [
          { type: "userMessage", requestId: "first", content: [{ type: "text", text: "原问题" }] },
          { type: "agentMessage", text: "原回复" },
        ],
      },
    ],
  })
  const retry = submitted(before, "dsh-2", { text: "补充问题", requestId: "next" }, "新回复")
  expect(retry.turns[0].items).toEqual([
    ...before.turns[0].items!,
    { type: "userMessage", requestId: "next", content: [{ type: "text", text: "补充问题" }] },
    { type: "agentMessage", text: "新回复" },
  ])
})

it("releases a retried turn once native history confirms the identical result", async () => {
  const dsh = { ...session, agent: "dsh" as const }
  const prior = submitted(historyPage(page(["dsh-2"])), "dsh-2", { text: "提问" }, "回复")
  const { timeline } = await mergeRecent(dsh, prior, { sessionId: "a", turns: prior.turns }, unexpected)
  expect(timeline.replacingLatest).toBeFalsy()
  const next = await mergeRecent(dsh, timeline, page(["dsh-3"]), unexpected)
  expect(next.timeline.turns.map((t) => t.id)).toEqual(["dsh-3"])
})

it("waits for two missing snapshots after Codex first reports a provisional turn", async () => {
  const now = vi.spyOn(Date, "now").mockReturnValue(1000)
  try {
    const repo = new Repository()
    const signal = new AbortController().signal
    vi.spyOn(repo.api, "history")
      .mockResolvedValueOnce(page(["t1"]))
      .mockResolvedValueOnce({ sessionId: "a", turns: [queued, ...page(["t1"]).turns] })
      .mockResolvedValue(page(["t3", "t1"]))
    await repo.history(session, signal, "initial")
    repo.submitted(session, "t2", { text: "继续" }, "本地回复")
    await repo.history(session, signal, "sync")
    await repo.history(session, signal, "reload")
    expect(repo.timeline(session).turns.map((t) => t.id)).toEqual(["t3", "t2", "t1"])
    now.mockReturnValue(8999)
    await repo.history(session, signal, "sync")
    expect(repo.timeline(session).turns[1].items?.[1]?.text).toBe("本地回复")
    now.mockReturnValue(9000)
    await repo.history(session, signal, "sync")
    expect(repo.timeline(session).turns.map((t) => t.id)).toEqual(["t3", "t1"])
  } finally {
    now.mockRestore()
  }
})

it("does not duplicate a local reply when an older page overlaps it", async () => {
  const prior = submitted(historyPage(page(["t1"], "older")), "t2", { text: "继续" }, "本地回复")
  const older = historyPage({ sessionId: "a", turns: [queued, ...page(["t1", "t0"]).turns] }, prior)
  expect(older.turns.map((t) => t.id)).toEqual(["t1", "t0"])
  expect(older.local[0].turn.items?.[1]?.text).toBe("本地回复")
  const recent = await mergeRecent(session, older, page(["t3", "t2", "t1"]), unexpected)
  expect(recent.timeline.turns.map((t) => t.id)).toEqual(["t3", "t2", "t1", "t0"])
  expect(recent.timeline.local).toEqual([])
})

it("refreshes activity without a text change, bounds the history, and drops extra fields", async () => {
  const snapshot = page(["t1"])
  const turn = snapshot.turns[0]
  turn.status = "inProgress"
  turn.activities = Array.from({ length: 35 }, (_, i) => ({
    id: "item" + i,
    kind: "file",
    status: "running",
    label: "读取文件",
    args: "secret",
  }))
  const before = historyPage(snapshot)
  expect(before.turns[0].activities).toHaveLength(32)
  expect(JSON.stringify(before)).not.toContain("secret")
  turn.activities[34] = { ...turn.activities[34], status: "completed", durationMs: 454 }
  const result = await mergeRecent(session, before, snapshot, unexpected)
  expect(result.timeline.turns[0].activities?.at(-1)).toMatchObject({
    durationMs: 454,
    status: "completed",
  })
  turn.status = "completed"
  expect(historyPage(snapshot).turns[0].activities).toHaveLength(1)
})
