import type { Agent, Project, ProjectPage, ProxyStatus, Session, SessionPage, Source } from "@/api/types"

export interface Listing extends SessionPage {
  projects: Project[]
  proxies?: SourceStatus[]
  // A refresh may keep older rows visible while their new position is unknown.
  confirmed: number
}

export interface SourceStatus extends ProxyStatus {
  projectError?: string
}

export const emptyListing: Listing = { sessions: [], projects: [], confirmed: 0 }
type Assistant = Source & { agent: Agent }
export const agentName = (s: { agent: Agent }) => (s.agent === "dsh" ? "DSH" : "Codex")
export const sourceName = (s: Assistant) => [s.proxyName, agentName(s)].filter(Boolean).join(" · ")
export const sourceKey = (s: Assistant) => JSON.stringify([s.proxyId, s.agent])
export const projectKey = (s: Session | Project) =>
  s.proxyId ? JSON.stringify([s.proxyId, s.agent, s.cwd]) : s.cwd
export const statusFor = <T extends ProxyStatus>(s: Assistant, proxies?: T[]) =>
  proxies?.find((p) => p.proxyId === s.proxyId && p.agent === s.agent)
export const offline = (s: Assistant, proxies?: ProxyStatus[]) =>
  !!s.proxyId && !statusFor(s, proxies)?.online
export const folder = (s: Session) =>
  s.cwd?.split(/[\\/]/).filter(Boolean).pop() || s.cwd || "未指定目录"

export function projectDraft(project: Project): Session {
  return {
    id: "draft:" + project.id,
    projectId: project.id,
    proxyId: project.proxyId,
    proxyName: project.proxyName,
    nativeId: project.nativeId,
    title: "新会话",
    agent: project.agent,
    cwd: project.cwd,
  }
}

// Only a route ID survives a reload. Never store credentials, text,
// queue receipts, or a placeholder for an uncreated project session.
const positionKey = (scope: Agent | "unified") => "sessionhub.last." + scope

export function rememberSession(session?: Session) {
  if (!session?.id || session.projectId) return
  try {
    localStorage.setItem(positionKey(session.proxyId ? "unified" : session.agent), session.id)
  } catch {
    /* Storage can be unavailable in private browsing. */
  }
}

export function forgetSessions() {
  try {
    for (const scope of ["codex", "dsh", "unified"] as const) localStorage.removeItem(positionKey(scope))
  } catch {
    /* Signing out does not depend on storage. */
  }
}

export async function restoreSession(
  first: SessionPage,
  loadPage: (cursor: string) => Promise<SessionPage>,
  preferred?: string,
): Promise<SessionPage & { selected?: Session }> {
  const scope = first.proxies ? "unified" : first.sessions[0]?.agent
  if (!scope) return first
  let id = preferred
  if (!id) {
    try {
      id = localStorage.getItem(positionKey(scope)) ?? undefined
    } catch {
      return first
    }
  }
  if (!id) return first
  // Resolve positions through the authoritative list, never a direct request
  // to a URL derived from local storage.
  const items = new Map(first.sessions.map((s) => [s.id, s]))
  const seen = new Set<string>()
  let { nextCursor } = first
  while (!items.has(id) && nextCursor && !seen.has(nextCursor)) {
    seen.add(nextCursor)
    const page = await loadPage(nextCursor)
    for (const session of page.sessions) items.set(session.id, session)
    nextCursor = page.nextCursor
  }
  const selected = items.get(id)
  if (!selected && preferred && !nextCursor)
    return { ...first, sessions: [...items.values()], nextCursor }
  if (!selected || (scope !== "unified" && selected.agent !== scope)) return first
  return { ...first, sessions: [...items.values()], nextCursor, selected }
}

// A project read can fail for one source while its sessions remain readable.
export function withProjects(page: SessionPage, config: ProjectPage) {
  const proxies = page.proxies?.map((proxy) => ({
    ...proxy,
    projectError: statusFor(proxy, config.proxies)?.error,
  }))
  const projects = config.projects.filter((p) => !offline(p, proxies))
  return { proxies, projects }
}

export function mergeListing(
  list: Listing,
  page: SessionPage,
  more: boolean,
  passive: boolean,
  config: ProjectPage,
): Listing {
  const { sessions, confirmed } = list
  const sameStart =
    passive &&
    page.nextCursor &&
    page.sessions.length <= confirmed &&
    page.sessions.every((s, i) => s.id === sessions[i]?.id)
  const extend = more || (sameStart && confirmed > page.sessions.length && list.nextCursor)
  const kept = extend ? sessions.slice(0, confirmed).filter((s) => !offline(s, page.proxies)) : []
  const items = new Map(kept.map((s) => [s.id, s]))
  for (const s of page.sessions) items.set(s.id, s)
  const count = items.size
  const nextCursor = passive && extend ? list.nextCursor : page.nextCursor
  if ((more || passive) && nextCursor) {
    for (const s of sessions) if (!items.has(s.id) && !offline(s, page.proxies)) items.set(s.id, s)
  }
  return { ...withProjects(page, config), sessions: [...items.values()], confirmed: count, nextCursor }
}
