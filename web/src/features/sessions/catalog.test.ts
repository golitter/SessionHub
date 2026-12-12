import { expect, it } from "vitest"
import type { ProxyStatus } from "@/api/types"
import { mergeListing, offline, withProjects } from "./catalog"

const codex: ProxyStatus = { proxyId: "shared", name: "工作站", agent: "codex", online: true }
const dsh: ProxyStatus = { ...codex, agent: "dsh" }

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
