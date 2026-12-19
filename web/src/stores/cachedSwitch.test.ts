import { afterEach, expect, it, onTestFinished, vi } from "vitest"
import { ApiError } from "@/api/client"
import type { HistoryPage, Session } from "@/api/types"
import { historyPage } from "@/features/chat/timeline"
import { Workspace } from "./workspace"

const a: Session = { id: "a", title: "A", agent: "codex", cwd: "/work" }
const b: Session = { ...a, id: "b", title: "B" }

function page(id: string, turnId: string): HistoryPage {
  return { sessionId: id, turns: [{ id: turnId, items: [{ type: "agentMessage", text: turnId }] }] }
}

function pending() {
  let resolve!: (value: HistoryPage) => void
  const promise = new Promise<HistoryPage>((done) => {
    resolve = done
  })
  return { promise, resolve }
}

function setup() {
  const w = new Workspace()
  const { api } = w.repo
  onTestFinished(() => {
    w.store.setState({ connected: false })
    w.select()
    api.cache.clear()
  })
  w.store.setState({ connected: true })
  api.cache.setQueryData(api.historyKey(a), historyPage(page(a.id, "cached")))
  const history = vi.spyOn(api, "history").mockRejectedValue(new Error("offline"))
  const send = vi.spyOn(api, "send").mockRejectedValue(new Error("unexpected send"))
  const idle = () => vi.waitFor(() => expect(w.store.getState().reading).toBe(false))
  return { w, api, history, send, idle }
}

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  localStorage.clear()
})

it("shows cached history while updating, without any sendable intermediate selection", async () => {
  const { w, history, send, idle } = setup()
  const next = pending()
  history.mockReturnValueOnce(next.promise)
  w.outbox.edit(a.id, "draft")
  const changes: string[] = []
  const unsubscribe = w.store.subscribe((s) => {
    if (s.current?.id === a.id) changes.push(s.reading ? s.history : "idle")
  })
  w.select(a)
  unsubscribe()
  expect(w.store.getState()).toMatchObject({ current: a, history: "ready", reading: true })
  expect(changes).toEqual(["ready"])
  expect(w.repo.timeline(a).turns[0].id).toBe("cached")
  await w.submit(() => {})
  expect(send).not.toHaveBeenCalled()
  next.resolve(page(a.id, "new"))
  await idle()
  expect(w.repo.timeline(a).turns[0].id).toBe("new")
  expect(w.outbox.draft(a.id)?.text).toBe("draft")
})

it("keeps cached content and the draft on failure, even after a cold read failed", async () => {
  const { w, history, idle } = setup()
  w.select(b)
  expect(w.store.getState().history).toBe("loading")
  await idle()
  expect(w.store.getState().history).toBe("failed")
  w.outbox.edit(a.id, "draft")
  w.select(a)
  expect(w.store.getState().history).toBe("ready")
  await idle()
  expect(w.store.getState()).toMatchObject({ history: "ready", notice: "offline" })
  expect(w.repo.timeline(a).turns[0].id).toBe("cached")
  expect(w.outbox.draft(a.id)?.text).toBe("draft")
  history.mockResolvedValueOnce(page(a.id, "retry"))
  await w.loadHistory()
  expect(w.store.getState().notice).toBe("")
  expect(w.repo.timeline(a).turns[0].id).toBe("retry")
})

it("distinguishes an empty cached page from a miss, including the proxy and agent", async () => {
  const { w, api, idle } = setup()
  api.cache.setQueryData(api.sessionsKey, {
    ...w.repo.listing,
    proxies: [{ proxyId: "other", agent: "codex", online: true, name: "Other" }],
  })
  api.cache.setQueryData(api.historyKey(a), historyPage({ sessionId: a.id, turns: [] }))
  w.select(a)
  expect(w.store.getState().history).toBe("ready")
  for (const session of [
    { ...a, proxyId: "other" },
    { ...a, agent: "dsh" as const },
  ]) {
    w.select(session)
    expect(w.store.getState().history).toBe("loading")
    await idle()
    expect(w.store.getState().history).toBe("failed")
  }
})

it("clears a cached refresh error when queue polling succeeds", async () => {
  const { w, history, idle } = setup()
  w.select(a)
  await idle()
  expect(w.store.getState().notice).toBe("offline")
  history.mockResolvedValueOnce(page(a.id, "cached"))
  await w.loadHistory("queue")
  expect(w.store.getState().notice).toBe("")
})

it("keeps an offline proxy's cached page visible but blocks sending to it", async () => {
  const { w, api, history, send, idle } = setup()
  const session = { ...a, proxyId: "station" }
  api.cache.setQueryData(api.sessionsKey, {
    ...w.repo.listing,
    proxies: [{ proxyId: "station", agent: "codex", online: true, name: "A" }],
  })
  api.cache.setQueryData(api.historyKey(session), historyPage(page(a.id, "private")))
  history.mockRejectedValueOnce(Object.assign(new ApiError("offline"), { proxyOffline: true }))
  w.outbox.edit(session.id, "draft")
  w.select(session)
  await idle()
  expect(w.store.getState()).toMatchObject({ history: "ready", missing: true })
  expect(w.repo.timeline(session).turns[0].id).toBe("private")
  await w.submit(() => {})
  expect(send).not.toHaveBeenCalled()
})

it("discards superseded A and B responses during a rapid A to B to A switch", async () => {
  const { w, history, idle } = setup()
  const stale = pending()
  const other = pending()
  const latest = pending()
  history
    .mockReturnValueOnce(stale.promise)
    .mockReturnValueOnce(other.promise)
    .mockReturnValueOnce(latest.promise)
  w.select(a)
  w.select(b)
  expect(w.store.getState()).toMatchObject({ current: b, history: "loading" })
  w.select(a)
  expect(w.store.getState()).toMatchObject({ current: a, history: "ready", reading: true })
  expect(history.mock.calls.slice(0, 2).every(([, signal]) => signal.aborted)).toBe(true)
  latest.resolve(page(a.id, "latest"))
  await idle()
  stale.resolve(page(a.id, "stale"))
  other.resolve(page(b.id, "other"))
  await new Promise((done) => setTimeout(done, 0))
  expect(w.repo.timeline(a).turns[0].id).toBe("latest")
  expect(w.repo.timeline(b).turns).toEqual([])
  expect(w.store.getState()).toMatchObject({ current: a, notice: "", reading: false })
})

it("clears cached pages on logout and prevents a late response from restoring them", async () => {
  const { w, api, history } = setup()
  const late = pending()
  history.mockReturnValueOnce(late.promise)
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(null, { status: 204 })))
  w.select(a)
  await w.login.connect("logout")
  late.resolve(page(a.id, "private"))
  await new Promise((done) => setTimeout(done, 0))
  expect(w.store.getState()).toMatchObject({ connected: false, current: undefined })
  expect(api.cache.getQueryData(api.historyKey(a))).toBeUndefined()
  w.store.setState({ connected: true })
  w.select(a)
  expect(w.store.getState().history).toBe("loading")
})
