import { historyActivities } from "@/api/activity"
import type { Cursor, HistoryPage, SendInput, Session, Turn } from "@/api/types"
import { outputMetadata, sameFile } from "@/api/outputFiles"

// Native history is newest first. Locally completed turns stay separate
// until a contiguous page from the native reader confirms their position.
interface LocalTurn {
  turn: Turn
  missingSince?: number
}

const rollbackDelay = 8000
const historyPageSize = 25

export interface Timeline {
  turns: Turn[]
  nextCursor?: Cursor
  local: LocalTurn[]
  // These replies already have a position in turns but no native outcome.
  provisional?: LocalTurn[]
  // A rollback can remove the original pre-send turn before a receipt arrives.
  receiptFallback?: { afterTurnId: string; id: string | null }
  replays: Turn[]
  replacingLatest?: boolean
}

export const emptyTimeline: Timeline = { turns: [], local: [], replays: [] }

export function missingOutcome(session: Session, turn: Turn) {
  return (
    session.agent === "codex" &&
    turn.status === "interrupted" &&
    !turn.localStop &&
    turn.completedAt == null &&
    !turn.error
  )
}

export function running(session: Session, timeline: Timeline) {
  const first = timeline.turns[0]
  return !!first && (first.status === "inProgress" || missingOutcome(session, first))
}

// A null boundary means the chat was empty when the message was sent.
export type Receipt = (Required<SendInput> | { turnId: string; text: string }) & {
  afterTurnId?: string | null
}

export function matchesReceipt(turn: Turn, receipt: Receipt) {
  return !!turn.items?.some(
    (item) =>
      item.type === "userMessage" &&
      item.content?.[0]?.text === receipt.text &&
      ("turnId" in receipt ? turn.id === receipt.turnId : item.clientId === receipt.requestId),
  )
}

function provisionalOutcome(session: Session, turn: Turn) {
  return !turn.status || turn.status === "inProgress" || missingOutcome(session, turn)
}

// A separate Codex reader can know a turn's position before its outcome.
// Keep the completed answer in that position until the reader catches up.
export function keepCompleted(session: Session, previous: Timeline, turns: Turn[]) {
  if (
    session.agent !== "codex" ||
    !turns.some((t) => t.status === "interrupted" || provisionalOutcome(session, t))
  )
    return turns
  const known = new Map(previous.turns.map((turn) => [turn.id, turn]))
  for (const { turn } of previous.local) known.set(turn.id, turn)
  return turns.map((turn) => {
    const prior = turn.id && known.get(turn.id)
    // Some interrupted Codex turns have no persisted assistant item.
    // Keep the streamed fragment in this tab only until native text arrives.
    if (
      prior &&
      prior.localStop &&
      (turn.status === "interrupted" || turn.status === "inProgress") &&
      !turn.items?.some((item) => item.type === "agentMessage" && item.text)
    )
      return prior
    if (prior && prior.status === "completed" && provisionalOutcome(session, turn)) {
      // Native history can already confirm the output files even when its
      // completion marker lags behind the streamed reply.
      return turn.files || prior.files ? { ...prior, files: outputMetadata(turn.files) } : prior
    }
    return turn
  })
}

// Strip tool output and external URLs before putting history in the cache.
function messages(turn: Turn): Turn {
  const { id, status, completedAt, errorCode, error } = turn
  const items = (turn.items ?? [])
    .filter((i) => i.type === "agentMessage" || i.type === "userMessage")
    .map(({ type, text, clientId, requestId, content }) => ({
      type,
      text,
      clientId,
      requestId,
      content: content
        ?.filter((b) => b.type === "text" || b.type === "image")
        .map((b) =>
          b.type === "text"
            ? { type: b.type, text: b.text }
            : {
                type: "image",
                url: typeof b.url === "string" && b.url.startsWith("data:image/") ? b.url : undefined,
              },
        ),
    }))
  return {
    id,
    status,
    completedAt,
    errorCode,
    error,
    items,
    activities: historyActivities(turn.activities, status),
    imagePage: turn.imagePage,
    files: outputMetadata(turn.files),
  }
}

function unseen(turns: Turn[], ids: Set<string>) {
  return turns
    .filter((turn) => {
      if (!turn.id) return true
      if (ids.has(turn.id)) return false
      ids.add(turn.id)
      return true
    })
    .map(messages)
}

// Never serialize megabytes of unchanged image bytes on each compact poll.
function sameTurn(a: Turn, b: Turn) {
  if (a === b) return true
  if (
    a.id !== b.id ||
    a.status !== b.status ||
    a.completedAt !== b.completedAt ||
    a.errorCode !== b.errorCode ||
    a.error?.message !== b.error?.message ||
    a.activities?.length !== b.activities?.length ||
    a.activities?.some((a, i) => {
      const bItem = b.activities![i]
      return (
        a.id !== bItem.id ||
        a.status !== bItem.status ||
        a.label !== bItem.label ||
        a.kind !== bItem.kind ||
        a.durationMs !== bItem.durationMs
      )
    }) ||
    a.files?.length !== b.files?.length ||
    a.files?.some((file, i) => {
      const other = b.files![i]
      return (
        !sameFile(file, other) ||
        file.targets?.length !== other.targets?.length ||
        file.targets?.some((target, index) => target !== other.targets?.[index])
      )
    }) ||
    a.items?.length !== b.items?.length
  )
    return false
  return (a.items ?? []).every((item, index) => {
    const other = b.items![index]
    return (
      item.type === other.type &&
      item.text === other.text &&
      item.clientId === other.clientId &&
      item.requestId === other.requestId &&
      item.content?.length === other.content?.length &&
      (item.content ?? []).every((part, i) => {
        const next = other.content![i]
        return part.type === next.type && part.text === next.text && part.url === next.url
      })
    )
  })
}

// Update the whole overlap. A turn that first appears behind a known one
// belongs immediately after it, even when the newest turn didn't change.
function mergeTurns(loaded: Turn[], turns: Turn[], older = false) {
  if (!loaded.length) return turns
  const known = new Set(loaded.map((turn) => turn.id))
  const updates = new Map<string, { turn: Turn; after: Turn[] }>()
  const fresh: Turn[] = []
  let insert = fresh
  for (const turn of turns) {
    if (turn.id && known.has(turn.id)) {
      insert = []
      updates.set(turn.id, { turn, after: insert })
    } else if (turn.id || older || insert === fresh) insert.push(turn)
  }
  const merged: Turn[] = older ? [] : fresh
  let changed = false
  for (const turn of loaded) {
    const update = turn.id && updates.get(turn.id)
    if (update && !sameTurn(update.turn, turn)) {
      merged.push(update.turn)
      changed = true
    } else merged.push(turn)
    if (update) merged.push(...update.after)
  }
  if (older) merged.push(...fresh)
  return changed || merged.length !== loaded.length ? merged : loaded
}

export function historyPage(page: HistoryPage, prior?: Timeline): Timeline {
  const old = prior ?? emptyTimeline
  // Only a contiguous refresh can place a locally appended reply.
  const ids = new Set(old.local.map(({ turn }) => turn.id || ""))
  const turns = unseen(page.turns, ids)
  return {
    ...old,
    nextCursor: page.nextCursor,
    turns: mergeTurns(old.turns, turns, true),
    replays: old.replays.filter((t) => !t.id || !ids.has(t.id)),
  }
}

export function submitted(
  timeline: Timeline,
  id: string | undefined,
  { text, requestId, images }: SendInput & { images?: readonly string[] },
  answer: string,
  stopped = false,
  activities?: Turn["activities"],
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
    activities: historyActivities(activities, stopped ? "interrupted" : "completed"),
    status: stopped ? "interrupted" : "completed",
    ...(stopped ? { localStop: true } : {}),
    items: [
      ...(requestId && match < 0 ? items : items.slice(0, match + 1)),
      ...(match < 0
        ? [
            {
              type: "userMessage",
              requestId,
              content: [
                { type: "text", text },
                ...(images ?? []).map((url) => ({ type: "image", url })),
              ],
            },
          ]
        : []),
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
  receipt?: Receipt,
): Promise<Merge> {
  const unchanged = { timeline: previous, received: [], changed: false }
  const { turns: loaded, local, replacingLatest } = previous
  const latest = loaded[0]
  const anchor = latest ? latest.id : local[0]?.turn.id
  const fetched = new Set<string>()
  const received: Turn[] = []
  const seen = new Set<string>()
  // Desktop messages can appear before the first snapshot containing our
  // receipt. Keep the pre-send boundary across polls and cache resets.
  const boundary = receipt?.afterTurnId
  const fallback = previous.receiptFallback
  const target = boundary && fallback?.afterTurnId === boundary ? fallback.id : boundary
  let index = receipt ? loaded.findIndex((t) => matchesReceipt(t, receipt)) : -1
  if (index < 0 && target) index = loaded.findIndex((t) => t.id === target)
  const older = index >= 0 ? new Set(loaded.slice(index).map((t) => t.id)) : undefined
  let seeking = !!receipt && (!latest || index >= 0 || target === null)
  for (;;) {
    const batch = unseen(page.turns, fetched)
    received.push(...batch)
    if (
      seeking &&
      receipt &&
      batch.some((t) => matchesReceipt(t, receipt) || (t.id && (t.id === boundary || older?.has(t.id))))
    )
      seeking = false
    const bridged = anchor ? fetched.has(anchor) : !latest
    if ((bridged && !seeking) || !page.nextCursor || seen.has(page.nextCursor)) break
    seen.add(page.nextCursor)
    page = await readPage(page.nextCursor)
  }
  if (!received.length && !anchor && !latest) return unchanged
  const overlap = anchor ? received.findIndex((t) => t.id === anchor) : latest ? -1 : received.length
  if (overlap < 0 && page.nextCursor) return unchanged
  const coveredThrough = () =>
    page.nextCursor ? loaded.findLastIndex((t) => t.id && fetched.has(t.id)) : loaded.length
  // A placed reply no longer has an outbox receipt. Check at most one more
  // page for its outcome, without loading unrelated history into the chat.
  if (previous.provisional?.length && page.nextCursor && !seen.has(page.nextCursor)) {
    const start = coveredThrough() + 1
    const pending = new Set(previous.provisional.map(({ turn }) => turn.id))
    if (loaded.slice(start, start + historyPageSize).some((t) => pending.has(t.id))) {
      const followUp = await readPage(page.nextCursor).catch((error) => {
        // A failed optional read must not hide the newer desktop messages.
        if (error?.name === "AbortError" || error?.name === "TimeoutError" || error?.status === 401)
          throw error
      })
      if (followUp) {
        page = followUp
        const known = new Set(loaded.map((t) => t.id))
        const existing = page.turns.filter((t) => t.id && known.has(t.id))
        received.push(...unseen(existing, fetched))
      }
    }
  }
  const turns = keepCompleted(session, previous, received)
  const newest = !latest || overlap < 0 ? turns : turns.slice(0, overlap)
  if (local.length) {
    const confirmed = new Set(
      newest.filter((t) => session.agent === "codex" || t.status === "completed").map((t) => t.id),
    )
    let waiting = false
    const pending = local.map((entry) => {
      const id = entry.turn.id
      if (!id || confirmed.has(id)) return entry
      if (session.agent !== "codex" || fetched.has(id)) {
        waiting = true
        return { turn: entry.turn }
      }
      // A disappearing Codex turn can mean writeback lag or a rollback.
      // Require two missing snapshots at least one idle interval apart.
      const missingSince = entry.missingSince ?? Date.now()
      if (Date.now() - missingSince < rollbackDelay) waiting = true
      return { ...entry, missingSince }
    })
    if (waiting) return { ...unchanged, timeline: { ...previous, local: pending } }
  }
  if (replacingLatest && (overlap < 0 || turns[overlap]?.status !== "completed")) return unchanged
  let base = overlap < 0 ? [] : loaded
  const provisional: LocalTurn[] = []
  if (session.agent === "codex" && (local.length || previous.provisional?.length)) {
    const tracking = new Map(
      [...local, ...(previous.provisional ?? [])].map((entry) => [entry.turn.id, entry]),
    )
    for (const current of received) {
      const entry = current.id && tracking.get(current.id)
      if (entry && provisionalOutcome(session, current)) provisional.push({ turn: entry.turn })
    }
    // A short page that ends before this turn says nothing about a rollback.
    const through = coveredThrough()
    const retained = loaded.filter((turn, index) => {
      if (turn.id && fetched.has(turn.id)) return true
      const entry = turn.id && tracking.get(turn.id)
      if (!entry) return overlap >= 0
      if (index > through) {
        provisional.push(entry)
        return true
      }
      const missingSince = entry.missingSince ?? Date.now()
      if (Date.now() - missingSince >= rollbackDelay) return false
      provisional.push({ turn, missingSince })
      return true
    })
    base = retained.length === loaded.length ? loaded : retained
  }
  const merged = mergeTurns(base, turns)
  const changed = merged !== loaded || !!local.length || !!replacingLatest
  if (!changed && !previous.provisional?.length) return { ...unchanged, received }
  const timeline: Timeline = {
    turns: merged,
    nextCursor: latest && overlap >= 0 ? previous.nextCursor : page.nextCursor,
    replays: overlap < 0 ? [] : previous.replays.filter((t) => !t.id || !fetched.has(t.id)),
    local: [],
    provisional,
    receiptFallback:
      boundary && !fetched.has(boundary)
        ? { afterTurnId: boundary, id: received.find((t) => t.id && older?.has(t.id))?.id ?? null }
        : undefined,
  }
  return { timeline, received, changed }
}

export function visibleTurn(turn: Turn) {
  return (
    !!turn.activities?.length ||
    !!turn.files?.length ||
    (turn.status && turn.status !== "completed") ||
    turn.items?.some(
      (item) => item.type === "userMessage" || (item.type === "agentMessage" && item.text),
    )
  )
}
