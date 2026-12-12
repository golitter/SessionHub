import { expect, it, vi } from "vitest"
import type { Project } from "@/api/types"
import { creationProjects, emptyListing, projectDraft } from "@/features/sessions/catalog"
import { Workspace } from "./workspace"

const codex: Project = { agent: "codex", name: "Codex", id: "independent", independent: true, cwd: "" }

function workspace() {
  const w = new Workspace()
  const { api } = w.repo
  api.cache.setQueryData(api.sessionsKey, { ...emptyListing, assistants: [codex] })
  w.store.setState({ connected: true })
  vi.spyOn(api, "sessions").mockResolvedValue({ sessions: [] })
  vi.spyOn(api, "projects").mockResolvedValue({ projects: [], assistants: [codex] })
  return w
}

it("does not restore a draft after logging into a different direct assistant with an empty list", async () => {
  const w = workspace()
  const dsh: Project = { ...codex, agent: "dsh", name: "DSH" }
  w.create(codex)
  w.outbox.edit(projectDraft(codex).id, "Codex only")
  vi.mocked(w.repo.api.projects).mockResolvedValue({ projects: [], assistants: [dsh] })
  await w.login.connect("load")
  expect(w.repo.listing.assistants).toEqual([dsh])
  expect(w.store.getState().current).toBeUndefined()
  w.create(dsh)
  expect(w.outbox.draft(w.store.getState().current!.id)).toBeUndefined()
})

it("blocks sending to a stale assistant instead of leaving the previous composer active", () => {
  const w = workspace()
  w.create(codex)
  const stale = { ...codex, id: "unavailable", proxyId: "gone" }
  w.create(stale)
  expect(w.store.getState()).toMatchObject({ current: { projectId: stale.id }, missing: true })
})

it("rechecks the history shortcut beyond the first page on refresh", async () => {
  const w = workspace()
  const { api } = w.repo
  const row = {
    id: "one",
    agent: codex.agent,
    cwd: "/work",
    title: "title",
    historyProjectId: "history",
  }
  api.cache.setQueryData(api.sessionsKey, { ...w.repo.listing, sessions: [row], confirmed: 1 })
  w.create(creationProjects(w.repo.listing)[0])
  vi.mocked(api.sessions).mockImplementation(async (_signal, cursor) =>
    cursor
      ? { sessions: [row] }
      : {
          sessions: [{ ...row, id: "other", cwd: "/other", historyProjectId: "other" }],
          nextCursor: "next",
        },
  )
  await w.loadList()
  expect(w.store.getState()).toMatchObject({
    current: { projectId: row.historyProjectId },
    missing: false,
  })
  expect(api.sessions).toHaveBeenCalledTimes(2)
})

it("keeps one pending creation when a configured directory falls back to history and back", async () => {
  const w = workspace()
  const { api } = w.repo
  const proxy = { proxyId: "station", agent: codex.agent, name: "A", online: true }
  const configured = { ...proxy, id: "configured", cwd: "/work", name: "work" }
  const row = { ...configured, id: "one", title: "old", historyProjectId: "history" }
  const page = { proxies: [proxy], sessions: [row] }
  vi.mocked(api.sessions).mockResolvedValue(page)
  vi.mocked(api.projects).mockResolvedValue({ projects: [configured], proxies: [proxy] })
  api.cache.setQueryData(api.sessionsKey, { ...page, projects: [configured], confirmed: 1 })
  w.create(configured)
  const draft = w.store.getState().current!
  w.outbox.edit(draft.id, "first")
  const send = vi.spyOn(api, "send").mockRejectedValue(new Error("response lost"))
  await w.submit(() => {})
  vi.mocked(api.projects).mockResolvedValueOnce({
    projects: [],
    proxies: [{ ...proxy, error: "timeout" }],
  })
  for (const projectId of ["history", "configured"]) {
    await w.loadList()
    expect(w.store.getState()).toMatchObject({ current: { projectId, id: draft.id }, missing: false })
    w.create(creationProjects(w.repo.listing)[0])
    const current = w.store.getState().current!
    expect(w.outbox.draft(current.id)).toMatchObject({ text: "first", uncertain: { kind: "creation" } })
    w.outbox.edit(current.id, "first")
    await w.submit(() => {})
    expect(send).toHaveBeenCalledTimes(1)
  }
})

it("checks configured directories again on direct refresh and keeps the unavailable draft", async () => {
  const w = workspace()
  const { api } = w.repo
  const project = { agent: codex.agent, id: "configured", cwd: "/work", name: "work" }
  api.cache.setQueryData(api.sessionsKey, { ...w.repo.listing, projects: [project] })
  w.create(project)
  const id = w.store.getState().current!.id
  w.outbox.edit(id, "keep")
  await w.loadList()
  expect(w.store.getState().missing).toBe(true)
  expect(w.repo.listing.projects).toEqual([])
  vi.mocked(api.projects).mockResolvedValue({ projects: [project], assistants: [codex] })
  await w.loadList()
  expect(w.store.getState().missing).toBe(false)
  expect(w.outbox.draft(id)?.text).toBe("keep")
})

it("restores a history project after its original DSH session moved to another directory", async () => {
  const w = workspace()
  const { api } = w.repo
  const row = {
    id: "first",
    title: "first",
    agent: "dsh" as const,
    cwd: "/work",
    historyProjectId: "work",
  }
  const second = { ...row, id: "second" }
  api.cache.setQueryData(api.sessionsKey, { ...emptyListing, sessions: [row, second], confirmed: 2 })
  w.create(creationProjects(w.repo.listing)[0])
  vi.mocked(api.projects).mockResolvedValue({ projects: [] })
  vi.mocked(api.sessions).mockImplementation(async (_signal, cursor) =>
    cursor
      ? { sessions: [second] }
      : {
          sessions: [{ ...row, cwd: "/other", historyProjectId: "other" }],
          nextCursor: "next",
        },
  )
  await w.loadList()
  expect(w.store.getState()).toMatchObject({
    missing: false,
    current: { cwd: "/work", projectId: "work" },
  })
  expect(api.sessions).toHaveBeenCalledTimes(2)
})
