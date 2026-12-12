import type { Cursor, HistoryPage, SendInput, Session, Turn } from "@/api/types"

// Native history is newest first. Locally completed turns stay separate
// until a contiguous page from the native reader confirms their position.
interface LocalTurn {
  turn: Turn
  missingSince?: number
}

export interface Timeline {
  turns: Turn[]
  nextCursor?: Cursor
  local: LocalTurn[]
  replays: Turn[]
  replacingLatest?: boolean
}

export const emptyTimeline: Timeline = { turns: [], local: [], replays: [] }

export function missingOutcome(session: Session, turn: Turn) {
  return (
    session.agent === "codex" && turn.status === "interrupted" && turn.completedAt == null && !turn.error
  )
}

export function running(session: Session, timeline: Timeline) {
  const first = timeline.turns[0]
  return !!first && (first.status === "inProgress" || missingOutcome(session, first))
}

// Strip tool output and attachment data before putting history in the cache.
function messages(turn: Turn): Turn {
  const { id, status, completedAt, errorCode, error } = turn
  const items = (turn.items ?? [])
    .filter((i) => i.type === "agentMessage" || i.type === "userMessage")
    .map(({ type, text, clientId, requestId, content }) => ({
      type,
      text,
      clientId,
      requestId,
      content: content?.filter((b) => b.type === "text").map((b) => ({ type: b.type, text: b.text })),
    }))
  return { id, status, completedAt, errorCode, error, items }
}

function unseen(turns: Turn[], ids = new Set<string>()) {
  return turns
    .filter((turn) => {
      if (!turn.id) return true
      if (ids.has(turn.id)) return false
      ids.add(turn.id)
      return true
    })
    .map(messages)
}

export function historyPage(page: HistoryPage, prior?: Timeline): Timeline {
  const old = prior ?? emptyTimeline
  const ids = new Set(old.turns.map((t) => t.id || ""))
  const turns = unseen(page.turns, ids)
  return {
    ...old,
    nextCursor: page.nextCursor,
    turns: [...old.turns, ...turns],
    replays: old.replays.filter((t) => !t.id || !ids.has(t.id)),
  }
}

export function submitted(
  timeline: Timeline,
  id: string | undefined,
  { text, requestId }: SendInput,
  answer: string,
): Timeline {
  const latest = timeline.turns[0]?.id
  // A DSH replay can complete just one request from a multi-message turn.
  // Keep the messages before it and replace only its partial response.
  const items = id && latest === id ? (timeline.turns[0].items ?? []) : []
  const match = requestId
    ? items.findIndex((item) => item.type === "userMessage" && item.requestId === requestId)
    : -1
  const turn: Turn = {
    id,
    status: "completed",
    items: [
      ...items.slice(0, match + 1),
      ...(match < 0 ? [{ type: "userMessage", requestId, content: [{ type: "text", text }] }] : []),
      { type: "agentMessage", text: answer || "本轮没有文字回复" },
    ],
  }
  if (id && latest === id) {
    return { ...timeline, turns: [turn, ...timeline.turns.slice(1)], replacingLatest: true }
  }
  // DSH retries may replay an old turn, even one outside the loaded pages.
  if (
    id &&
    latest &&
    /^dsh-\d+$/.test(id) &&
    /^dsh-\d+$/.test(latest) &&
    BigInt(id.slice(4)) < BigInt(latest.slice(4))
  ) {
    if (timeline.turns.some((t) => t.id === id) || timeline.replays.some((t) => t.id === id))
      return timeline
    return { ...timeline, replays: [turn, ...timeline.replays] }
  }
  return { ...timeline, local: [...timeline.local, { turn }] }
}

export interface Merge {
  timeline: Timeline
  received: Turn[]
  changed: boolean
}

export async function mergeRecent(
  session: Session,
  previous: Timeline,
  page: HistoryPage,
  readPage: (cursor: string) => Promise<HistoryPage>,
): Promise<Merge> {
  const unchanged = { timeline: previous, received: [], changed: false }
  const { turns: loaded, local, replacingLatest } = previous
  const latest = loaded[0]
  const anchor = latest ? latest.id : local[0]?.turn.id
  const fetched = new Set<string>()
  const turns = unseen(page.turns, fetched)
  if (!turns.length && !anchor && !latest) return unchanged
  const seen = new Set<string>()
  let overlap = anchor ? turns.findIndex((t) => t.id === anchor) : latest ? -1 : turns.length
  // Bridge the entire gap before acknowledging a queue receipt or a retry.
  while (overlap < 0 && page.nextCursor && !seen.has(page.nextCursor)) {
    seen.add(page.nextCursor)
    page = await readPage(page.nextCursor)
    turns.push(...unseen(page.turns, fetched))
    if (anchor && fetched.has(anchor)) overlap = turns.findIndex((t) => t.id === anchor)
  }
  if (overlap < 0 && page.nextCursor) return unchanged
  const newest = !latest || overlap < 0 ? turns : turns.slice(0, overlap)
  if (local.length) {
    const completed = new Set(newest.filter((t) => t.status === "completed").map((t) => t.id))
    let waiting = false
    const pending = local.map((entry) => {
      const id = entry.turn.id
      if (!id || completed.has(id)) return entry
      if (session.agent !== "codex" || fetched.has(id)) {
        waiting = true
        return { turn: entry.turn }
      }
      // A disappearing Codex turn can mean writeback lag or a rollback.
      // Require two missing snapshots at least one idle interval apart.
      const missingSince = entry.missingSince ?? Date.now()
      if (Date.now() - missingSince < 8000) waiting = true
      return { ...entry, missingSince }
    })
    if (waiting) return { ...unchanged, timeline: { ...previous, local: pending } }
  }
  if (overlap < 0) {
    if (replacingLatest) return unchanged
    return { timeline: { ...emptyTimeline, turns }, received: turns, changed: true }
  }
  if (replacingLatest && turns[overlap]?.status !== "completed") return unchanged
  const changed = latest && JSON.stringify(turns[overlap]) !== JSON.stringify(latest)
  if (!changed && !newest.length && !local.length && !replacingLatest)
    return { ...unchanged, received: turns }
  const tail = changed ? loaded.slice(1) : loaded
  const keep = new Set(tail.map((t) => t.id))
  const incoming = changed ? [...newest, turns[overlap]] : newest
  const timeline: Timeline = {
    turns: [...incoming.filter((t) => !t.id || !keep.has(t.id)), ...tail],
    nextCursor: latest ? previous.nextCursor : page.nextCursor,
    replays: previous.replays.filter((t) => !t.id || !fetched.has(t.id)),
    local: [],
  }
  return { timeline, received: turns, changed: true }
}

export function visibleTurn(turn: Turn) {
  return (
    (turn.status && turn.status !== "completed") ||
    turn.items?.some(
      (item) => item.type === "userMessage" || (item.type === "agentMessage" && item.text),
    )
  )
}
