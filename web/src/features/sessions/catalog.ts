import type { Agent, Project, ProjectPage, ProxyStatus, Session, SessionPage, Source } from "@/api/types"

export interface Listing extends SessionPage {
  recovery?: boolean
  activity?: boolean
  approvals?: boolean
  projects: Project[]
  assistants?: Project[]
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
export const matchesSource = (s: Assistant, filter: string) =>
  !filter || filter === s.agent || filter === sourceKey(s)
export const projectKey = (s: Session | Project) =>
  JSON.stringify([s.proxyId, s.agent, !!s.independent, s.cwd])
export const statusFor = <T extends ProxyStatus>(s: Assistant, proxies?: T[]) =>
  proxies?.find((p) => p.proxyId === s.proxyId && p.agent === s.agent)
export const offline = (s: Assistant, proxies?: ProxyStatus[]) =>
  !!s.proxyId && !statusFor(s, proxies)?.online
export const folder = (s: Session) =>
  s.independent ? "独立会话" : s.cwd?.split(/[\\/]/).filter(Boolean).pop() || s.cwd || "未指定目录"

interface Choice extends Assistant {
  project?: Project
  offline?: boolean
}

// A source can still be visible when it cannot accept a new session.
export function assistantChoices({ assistants = [], proxies }: ProjectPage, filter: string): Choice[] {
  if (!proxies) return assistants.map((project) => ({ ...project, project }))
  const available = new Map(assistants.map((p) => [sourceKey(p), p]))
  return proxies
    .filter((s) => matchesSource(s, filter))
    .map((s) => ({
      agent: s.agent,
      proxyId: s.proxyId,
      proxyName: s.name,
      project: s.online ? available.get(sourceKey(s)) : undefined,
      offline: !s.online,
    }))
}

// Never infer permission to create from a path. Use a configured route or
// an explicit history route advertised for this particular source and cwd.
export function creationProjects({ projects, sessions, proxies }: Listing) {
  const targets = new Map(projects.map((p) => [projectKey(p), p]))
  for (const s of sessions) {
    if (
      !s.historyProjectId ||
      s.independent ||
      !s.cwd ||
      offline(s, proxies) ||
      statusFor(s, proxies)?.error
    )
      continue
    const key = projectKey(s)
    if (targets.has(key)) continue
    targets.set(key, {
      id: s.historyProjectId,
      name: folder(s),
      agent: s.agent,
      cwd: s.cwd,
      proxyId: s.proxyId,
      proxyName: s.proxyName,
      fromHistory: true,
    })
  }
  return [...targets.values()]
}

export function projectDraft(project: Project): Session {
  return {
    // Configuration and history may advertise different routes to the same
    // folder. A route change must not bypass an uncertain first submission.
    id: "draft:" + projectKey(project),
    projectId: project.id,
    proxyId: project.proxyId,
    proxyName: project.proxyName,
    nativeId: project.nativeId,
    independent: project.independent,
    fromHistory: project.fromHistory,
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

// Every page lists the whole fleet, but its cursor only queries a subset.
// A retry can clear a read failure once the source contributes rows again.
function pageSources(previous: ProxyStatus[] | undefined, page: SessionPage) {
  if (!previous || !page.proxies) return page.proxies ?? previous
  const read = new Set(page.sessions.map(sourceKey))
  return page.proxies.map((p) => {
    if (!p.online || p.error || read.has(sourceKey(p))) return p
    const prior = statusFor(p, previous)
    if (prior?.error) return { ...p, error: prior.error }
    if (prior && !prior.online) return { ...p, error: "代理已重新连接，请刷新列表" }
    return p
  })
}

export async function restoreSession(
  first: SessionPage,
  loadPage: (cursor: string) => Promise<SessionPage>,
  preferred?: Session,
): Promise<SessionPage & { selected?: Session }> {
  const scope = first.proxies ? "unified" : (first.sessions[0]?.agent ?? preferred?.agent)
  if (!scope) return first
  let id = preferred?.id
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
  // A DSH session can move. A draft follows the folder, while a saved
  // conversation follows its native ID regardless of the current folder.
  const folderKey = preferred?.projectId && projectKey(preferred)
  const matches = (s: Session) =>
    folderKey ? !!s.historyProjectId && projectKey(s) === folderKey : s.id === id
  const items = new Map(first.sessions.map((s) => [s.id, s]))
  const seen = new Set<string>()
  let { nextCursor, proxies } = first
  let selected = first.sessions.find(matches)
  while (!selected && nextCursor && !seen.has(nextCursor)) {
    seen.add(nextCursor)
    const page = await loadPage(nextCursor)
    for (const session of page.sessions) items.set(session.id, session)
    proxies = pageSources(proxies, page)
    selected = page.sessions.find(matches)
    nextCursor = page.nextCursor
  }
  if (!seen.size) return { ...first, selected }
  const fallback = !selected && !preferred
  const rows = fallback ? first.sessions : [...items.values()]
  return {
    proxies,
    sessions: rows.filter((s) => !offline(s, proxies)),
    nextCursor: fallback ? first.nextCursor : nextCursor,
    selected: selected && (scope === "unified" || selected.agent === scope) ? selected : undefined,
  }
}

// A project read can fail for one source while its sessions remain readable.
export function withProjects(page: SessionPage, config: ProjectPage) {
  const proxies = page.proxies?.map((proxy) => ({
    ...proxy,
    recovery: statusFor(proxy, config.proxies)?.recovery === true,
    activity: statusFor(proxy, config.proxies)?.activity === true,
    approvals: statusFor(proxy, config.proxies)?.approvals === true,
    projectError: statusFor(proxy, config.proxies)?.error,
  }))
  const projects = config.projects.filter((p) => !offline(p, proxies))
  const assistants = config.assistants?.filter((p) => p.independent && p.id && !offline(p, proxies))
  return {
    proxies,
    projects,
    assistants,
    recovery: config.recovery === true,
    activity: config.activity === true,
    approvals: config.approvals === true,
  }
}

// Both the gateway and the selected adapter must advertise support in /projects.
export function supportsApprovals(list: Listing, session: Session) {
  return supportsFeature(list, session, "approvals")
}

export function supportsFeature(
  list: Listing,
  session: Session,
  key: "activity" | "approvals" | "recovery",
) {
  if (!list[key]) return false
  if (!session.proxyId) return !list.proxies
  const source = statusFor(session, list.proxies)
  return source?.[key] === true && source.online && !source.projectError
}

export function mergeListing(
  list: Listing,
  page: SessionPage,
  more: boolean,
  passive: boolean,
  config: ProjectPage,
): Listing {
  const { sessions, confirmed } = list
  if (more) page = { ...page, proxies: pageSources(list.proxies, page) }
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
  // Keep older rows visible, but do not revive a withdrawn directory via
  // their cached history route. A fresh route may still replace a preset.
  const unavailable = new Set(list.projects.map(projectKey))
  for (const p of config.projects) unavailable.delete(projectKey(p))
  const fresh = new Set(page.sessions)
  for (const s of page.sessions) {
    if (!s.historyProjectId && !s.independent && !s.readOnly && !s.requiresMigration)
      unavailable.add(projectKey(s))
  }
  const rows = [...items.values()].map((s) => {
    if (fresh.has(s)) return s
    if (!more && s.runStatus) s = { ...s, runStatus: undefined }
    if (s.historyProjectId && (unavailable.has(projectKey(s)) || statusFor(s, page.proxies)?.error))
      return { ...s, historyProjectId: undefined }
    return s
  })
  return { ...withProjects(page, config), sessions: rows, confirmed: count, nextCursor }
}
