import { expect, it } from "vitest"
import type { ProxyStatus, Session } from "@/api/types"
import {
  assistantChoices,
  creationProjects,
  folder,
  mergeListing,
  offline,
  projectDraft,
  restoreSession,
  sourceKey,
  supportsApprovals,
  withProjects,
} from "./catalog"

const codex: ProxyStatus = { proxyId: "shared", name: "工作站", agent: "codex", online: true }
const dsh: ProxyStatus = { ...codex, agent: "dsh" }

it("keeps offline choices visible without falling through to a different assistant", () => {
  const proxies = [codex, { ...dsh, online: false }]
  const assistants = proxies.map((p) => ({ ...p, id: p.agent, cwd: "", independent: true }))
  const config = withProjects({ sessions: [], proxies }, { projects: [], assistants })
  expect(assistantChoices(config, "").map((a) => a.project?.id)).toEqual(["codex", undefined])
  expect(assistantChoices(config, "dsh").map((a) => a.project)).toEqual([undefined])
  expect(assistantChoices(config, sourceKey(codex)).map((a) => a.project?.id)).toEqual(["codex"])
})

it("preserves a direct assistant across pagination, distinct from an old project-only server", () => {
  const target = { id: "new", name: "Codex", agent: "codex" as const, cwd: "", independent: true }
  const page = { sessions: [], projects: [], confirmed: 0 }
  expect(withProjects(page, page).assistants).toBeUndefined()
  const listing = mergeListing(page, page, true, false, { projects: [], assistants: [target] })
  expect(assistantChoices(listing, "")[0].project).toEqual(target)
  const draft = projectDraft(target)
  expect(draft.independent).toBe(true)
  expect(folder({ ...draft, cwd: "/.sessionhub/codex/20261213-random" })).toBe("独立会话")
})

it("enables historical projects only from a matching route and keeps configured projects authoritative", () => {
  const s = { ...codex, id: "one", title: "first", cwd: "/same" }
  const sessions = [
    s,
    { ...s, id: "two", historyProjectId: "a" },
    { ...s, ...dsh, id: "three", historyProjectId: "b" },
    { ...s, id: "four", independent: true, cwd: "/random", historyProjectId: "never" },
    { ...s, id: "five", cwd: "/missing" },
  ]
  const list = { sessions, projects: [], proxies: [codex, dsh], confirmed: sessions.length }
  expect(creationProjects(list).map((p) => p.id)).toEqual(["a", "b"])
  expect(creationProjects({ ...list, projects: [{ ...s, id: "configured" }] }).map((p) => p.id)).toEqual(
    ["configured", "b"],
  )
})

it("does not treat an offline assistant as online because its sibling is available", () => {
  const proxies = [codex, { ...dsh, online: false }]
  expect(offline(dsh, proxies)).toBe(true)
  expect(offline(codex, proxies)).toBe(false)
})

it("reports a project failure only on the affected assistant when the proxy ID is shared", () => {
  const page = { sessions: [], proxies: [codex, dsh] }
  const config = { projects: [], proxies: [{ ...dsh, error: "无法读取项目" }, codex] }
  const { proxies } = withProjects(page, config)
  expect(proxies?.[0].projectError).toBeUndefined()
  expect(proxies?.[1].projectError).toContain("无法读取项目")
})

it("drops offline confirmed rows and cached projects when loading the next page", () => {
  const session = { ...codex, id: "one", title: "first", cwd: "/same" }
  const next = { ...dsh, id: "two", title: "second", cwd: "/same" }
  const old = {
    sessions: [session],
    confirmed: 1,
    nextCursor: "more",
    proxies: [codex, dsh],
    projects: [session, next],
  }
  const page = { sessions: [next], proxies: [{ ...codex, online: false }, dsh] }
  const listing = mergeListing(old, page, true, false, old)
  expect(listing.sessions.map((s) => s.id)).toEqual(["two"])
  expect(listing.projects.map((p) => p.id)).toEqual(["two"])
  expect(listing.confirmed).toBe(1)
})

it("removes stale history actions from cached pages when a directory disappears on refresh", () => {
  const row = { ...codex, id: "one", title: "first", cwd: "/work", historyProjectId: "old" }
  const list = {
    projects: [],
    confirmed: 3,
    nextCursor: "later",
    sessions: [
      row,
      { ...row, id: "two" },
      { ...row, id: "three", proxyId: "other", historyProjectId: "other" },
    ],
  }
  const refresh = (first: Session) =>
    creationProjects(
      mergeListing(
        list,
        {
          sessions: [first],
          nextCursor: "next",
          proxies: [codex, { ...codex, proxyId: "other" }],
        },
        false,
        true,
        list,
      ),
    ).map((p) => p.id)
  const missing = { ...row, historyProjectId: undefined }
  expect(refresh(missing)).toEqual(["other"])
  expect(refresh({ ...missing, readOnly: true })).toEqual(["old", "other"])
})

it("does not create from a stale page of a source whose list failed", () => {
  const row = { ...codex, id: "one", title: "first", cwd: "/work", historyProjectId: "old" }
  const list = { projects: [], confirmed: 1, sessions: [row], proxies: [codex, dsh] }
  const updated = mergeListing(
    list,
    {
      sessions: [{ ...row, id: "two", agent: "dsh", historyProjectId: "dsh-history" }],
      proxies: [{ ...codex, error: "timeout" }, dsh],
      nextCursor: "more",
    },
    false,
    true,
    list,
  )
  expect(updated.sessions).toHaveLength(2)
  expect(creationProjects(updated).map((p) => p.id)).toEqual(["dsh-history"])
})

it("honors disconnections reported on later pages while looking up the last conversation", async () => {
  const row = { ...codex, id: "one", title: "first", cwd: "/work" }
  const first = { sessions: [row], proxies: [codex, dsh], nextCursor: "next" }
  const second = {
    sessions: [{ ...row, agent: dsh.agent, id: "two" }],
    proxies: [{ ...codex, online: false }, dsh],
  }
  const restored = await restoreSession(first, async () => second, {
    ...row,
    agent: dsh.agent,
    id: "two",
  })
  expect(restored.proxies).toEqual(second.proxies)
  expect(restored.sessions.map((s) => s.id)).toEqual(["two"])
})

it("keeps a failed source visible until a later page actually reads it", async () => {
  const row = { ...codex, id: "one", title: "first", cwd: "/work" }
  const first = { sessions: [], proxies: [{ ...codex, error: "timeout" }, dsh], nextCursor: "next" }
  for (const source of [codex, dsh]) {
    const page = { sessions: [{ ...row, ...source }], proxies: [codex, dsh] }
    const restored = await restoreSession(first, async () => page, row)
    expect(restored.proxies?.[0].error).toBe(source === codex ? undefined : "timeout")
  }
})

it("does not revive withdrawn configured directories from an old second page", () => {
  const first = { ...codex, id: "one", title: "first", cwd: "/work", historyProjectId: "first" }
  const last = { ...first, id: "two", cwd: "/moved", historyProjectId: "old" }
  const list = {
    sessions: [first, last],
    confirmed: 2,
    projects: [{ ...last, id: "configured" }],
    proxies: [codex],
  }
  const page = { sessions: [first], nextCursor: "next", proxies: [codex] }
  const refreshed = mergeListing(list, page, false, true, { projects: [], proxies: [codex] })
  expect(refreshed.sessions).toHaveLength(2)
  expect(creationProjects(refreshed).map((p) => p.id)).toEqual(["first"])
  const current = mergeListing(list, { ...page, sessions: [first, last] }, false, true, { projects: [] })
  expect(creationProjects(current).map((p) => p.id)).toEqual(["first", "old"])
})

it("requires /projects approval support on both the gateway and the matching source", () => {
  const session = { ...codex, id: "one", title: "first", cwd: "/work" }
  const page = { sessions: [session], proxies: [codex, { ...dsh, approvals: true }] }
  const config = { projects: [], approvals: true, proxies: [dsh, { ...codex, approvals: true }] }
  const list = { ...page, confirmed: 1, ...withProjects(page, config) }
  expect(supportsApprovals(list, session)).toBe(true)
  expect(supportsApprovals(list, { ...session, agent: "dsh" })).toBe(false)
  expect(supportsApprovals({ ...list, approvals: false }, session)).toBe(false)
  const direct = { ...session, proxyId: undefined }
  expect(supportsApprovals(list, direct)).toBe(false)
  expect(supportsApprovals({ ...list, proxies: undefined }, direct)).toBe(true)
  expect(supportsApprovals({ ...list, proxies: undefined }, session)).toBe(false)
})

it("drops stale activity on retained pages without changing other rows", () => {
  const first = { ...codex, id: "one", title: "first", cwd: "/work" }
  const last = { ...first, id: "two", runStatus: "running" as const }
  const list = {
    sessions: [first, last],
    confirmed: 2,
    projects: [],
    proxies: [codex],
    nextCursor: "old",
  }
  const refreshed = mergeListing(
    list,
    { sessions: [first], proxies: [codex], nextCursor: "more" },
    false,
    true,
    { projects: [] },
  )
  expect(refreshed.sessions[1].runStatus).toBeUndefined()
  expect(refreshed.sessions[0]).toBe(first)
})
