import { expect, it, vi } from "vitest"
import type { Session } from "@/api/types"
import { ProxyClient } from "@/api/client"
import { outputMetadata } from "@/api/outputFiles"
import { historyPage, mergeRecent, submitted, visibleTurn } from "./timeline"

const session: Session = { agent: "codex", cwd: "/", id: "one", title: "one" }
const file = { id: "a".repeat(64), name: "记录.md", kind: "markdown" as const, size: 3 }
const page = { sessionId: "one", turns: [{ id: "t1", status: "completed", files: [file] }] }

it("keeps only valid file metadata and surfaces a turn containing only documents", () => {
  const files = [
    { ...file, data: "must not be cached" },
    file,
    { ...file, id: "../path" },
    { ...file, id: "b".repeat(64), name: "../file" },
    { ...file, id: "c".repeat(64), size: 10485761 },
    { ...file, id: "d".repeat(64), kind: "html" },
  ]
  expect(outputMetadata(files)).toEqual([file])
  const { turns } = historyPage(page)
  expect(turns[0].files).toEqual([file])
  expect(visibleTurn(turns[0])).toBeTruthy()
})

it("keeps file metadata from a provisional Codex turn without replacing the completed stream", async () => {
  const local = submitted(
    historyPage({ sessionId: session.id, turns: [] }),
    "t1",
    { text: "do" },
    "done",
  )
  const snapshot = { ...page, turns: [{ ...page.turns[0], status: "inProgress" }] }
  const { timeline } = await mergeRecent(session, local, snapshot, vi.fn())
  expect(timeline.turns[0].items?.at(-1)?.text).toBe("done")
  expect(timeline.turns[0].files).toEqual([file])
})

it("updates metadata-only changes and removes stale cards on the next history sync", async () => {
  const next = { ...file, name: "new.md" }
  const initial = historyPage(page)
  const changed = await mergeRecent(
    session,
    initial,
    {
      ...page,
      turns: [{ ...page.turns[0], files: [next] }],
    },
    vi.fn(),
  )
  expect(changed.changed).toBe(true)
  expect(changed.timeline.turns[0].files).toEqual([next])
  const removed = await mergeRecent(
    session,
    changed.timeline,
    {
      ...page,
      turns: [{ id: "t1", status: "completed" }],
    },
    vi.fn(),
  )
  expect(removed.timeline.turns[0].files).toBeUndefined()
})

it.each(["codex", "dsh"] as const)("only attaches %s files after native writeback", async (agent) => {
  const previous = submitted(
    historyPage({ sessionId: session.id, turns: [] }),
    "t1",
    { text: "do" },
    "记录.md",
  )
  expect(previous.local[0].turn.files).toBeUndefined()
  const result = await mergeRecent({ ...session, agent }, previous, page, vi.fn())
  expect(result.timeline.turns[0].files).toEqual([file])
  expect(result.timeline.local).toEqual([])
})

it("fetches from the selected session and rejects mismatched or malformed file data", async () => {
  const api = new ProxyClient()
  const data = { ...file, sessionId: session.id, data: "YWJj" }
  const request = vi.spyOn(globalThis, "fetch")
  try {
    const read = () => api.outputFile(session.id, file, new AbortController().signal)
    request.mockResolvedValueOnce(Response.json(data))
    expect(Array.from(await read())).toEqual([97, 98, 99])
    expect(request.mock.calls[0][0]).toBe("/api/v1/sessions/one/files?id=" + file.id)
    for (const change of [
      { id: "0".repeat(64) },
      { sessionId: "two" },
      { name: "b" },
      { size: 2 },
      { kind: "pdf" },
      { data: "YQ==" },
      { data: "!!!!" },
    ]) {
      request.mockResolvedValueOnce(Response.json({ ...data, ...change }))
      await expect(read()).rejects.toThrow()
    }
  } finally {
    request.mockRestore()
  }
})

it("drops unverifiable aliases and updates links even if the file ID stays the same", async () => {
  const valid = "docs/记录.md"
  const targets = [valid, "../记录.md", "https://host/记录.md", "//host/记录.md", "/x/其他.md"]
  expect(outputMetadata([{ ...file, targets: [null] }])).toEqual([file])
  const next = { ...page, turns: [{ ...page.turns[0], files: [{ ...file, targets }] }] }
  const update = await mergeRecent(session, historyPage(page), next, vi.fn())
  expect(update.changed).toBe(true)
  expect(update.timeline.turns[0].files).toEqual([{ ...file, targets: [valid] }])
  const removed = await mergeRecent(session, update.timeline, page, vi.fn())
  expect(removed.changed).toBe(true)
  expect(removed.timeline.turns[0].files).toEqual([file])
})
