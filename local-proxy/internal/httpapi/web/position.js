// Only the selected native ID survives a page reload. Never save a title,
// a project placeholder, message text, a retry receipt or a credential here.
const key = agent => "sessionhub.last." + agent;

export function rememberSession(session) {
  if (!session?.id || session.projectId) return;
  try {
    localStorage.setItem(key(session.agent), session.id);
  } catch {
    // Browsers can block storage. Selection still works on this page.
  }
}

export function forgetSessions() {
  try {
    for (const agent of ["codex", "dsh"]) localStorage.removeItem(key(agent));
  } catch {
    // Storage may also be unavailable at sign-out.
  }
}

export async function restoreSession(first, loadPage, preferred) {
  const agent = first.sessions[0]?.agent;
  if (!agent) return first;
  let id = preferred;
  if (!id) {
    try {
      id = localStorage.getItem(key(agent));
    } catch {
      return first;
    }
  }
  if (!id) return first;

  // Only open a server-listed session. Resolve old selections with larger
  // pages under the login deadline, deduplicating sessions moved by new turns.
  const items = new Map(first.sessions.map(s => [s.id, s]));
  const seen = new Set();
  let { nextCursor } = first;
  while (!items.has(id) && nextCursor && !seen.has(nextCursor)) {
    seen.add(nextCursor);
    const page = await loadPage(nextCursor);
    for (const session of page.sessions) items.set(session.id, session);
    nextCursor = page.nextCursor;
  }
  const selected = items.get(id);
  if (!selected && preferred && !nextCursor) return { sessions: [...items.values()], nextCursor };
  if (selected?.agent !== agent) return first;
  return { sessions: [...items.values()], nextCursor, selected };
}
