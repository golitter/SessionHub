import { expect, it } from "vitest"
import { historyPage, mergeRecent, submitted } from "./timeline"
import type { HistoryPage, Session } from "@/api/types"

const session: Session = { agent: "codex", id: "a", cwd: "/work", title: "" }
const page = (ids: string[], nextCursor?: string): HistoryPage => ({
  sessionId: "a",
  nextCursor,
  turns: ids.map((id) => ({ id, status: "completed", items: [{ type: "agentMessage", text: id }] })),
})
const unexpected = async (): Promise<HistoryPage> => {
  throw new Error("unexpected extra page")
}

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

it("keeps attachments and tool output out of the transcript cache", () => {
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
    { type: "userMessage", content: [{ type: "text", text: "提问" }] },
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
