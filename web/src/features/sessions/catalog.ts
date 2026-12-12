import type { Agent, Project, Session, SessionPage } from "@/api/types"

export interface Listing extends SessionPage {
  // A refresh may keep older rows visible while their new position is unknown.
  confirmed: number
}

export const emptyListing: Listing = { sessions: [], confirmed: 0 }
export const agentName = (s: Session) => (s.agent === "dsh" ? "DSH" : "Codex")
export const folder = (s: Session) =>
  s.cwd?.split(/[\\/]/).filter(Boolean).pop() || s.cwd || "未指定目录"

export function projectDraft(project: Project): Session {
  return {
    id: "draft:" + project.id,
    projectId: project.id,
    title: "新会话",
    agent: project.agent,
    cwd: project.cwd,
  }
}

// Only a native session ID survives a reload. Never store credentials, text,
// queue receipts, or a placeholder for an uncreated project session.
const positionKey = (agent: Agent) => "sessionhub.last." + agent

export function rememberSession(session?: Session) {
  if (!session?.id || session.projectId) return
  try {
    localStorage.setItem(positionKey(session.agent), session.id)
  } catch {
    /* Storage can be unavailable in private browsing. */
  }
}

export function forgetSessions() {
  try {
    for (const agent of ["codex", "dsh"] as const) localStorage.removeItem(positionKey(agent))
  } catch {
    /* Signing out does not depend on storage. */
  }
}

export async function restoreSession(
  first: SessionPage,
  loadPage: (cursor: string) => Promise<SessionPage>,
  preferred?: string,
): Promise<SessionPage & { selected?: Session }> {
  const agent = first.sessions[0]?.agent
  if (!agent) return first
  let id = preferred
  if (!id) {
    try {
      id = localStorage.getItem(positionKey(agent)) ?? undefined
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
  if (!selected && preferred && !nextCursor) return { sessions: [...items.values()], nextCursor }
  if (selected?.agent !== agent) return first
  return { sessions: [...items.values()], nextCursor, selected }
}

export function mergeListing(
  list: Listing,
  page: SessionPage,
  more: boolean,
  passive: boolean,
): Listing {
  const { sessions, confirmed } = list
  const sameStart =
    passive &&
    page.nextCursor &&
    page.sessions.length <= confirmed &&
    page.sessions.every((s, i) => s.id === sessions[i]?.id)
  const extend = more || (sameStart && confirmed > page.sessions.length && list.nextCursor)
  const items = new Map((extend ? sessions.slice(0, confirmed) : []).map((s) => [s.id, s]))
  for (const s of page.sessions) items.set(s.id, s)
  const count = items.size
  const nextCursor = passive && extend ? list.nextCursor : page.nextCursor
  if ((more || passive) && nextCursor) {
    for (const s of sessions) if (!items.has(s.id)) items.set(s.id, s)
  }
  return { sessions: [...items.values()], confirmed: count, nextCursor }
}
