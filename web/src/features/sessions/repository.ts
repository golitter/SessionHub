import { ApiError, ProxyClient } from "@/api/client"
import type {
  Cursor,
  ProjectPage,
  RecordedModel,
  SendInput,
  Session,
  SessionPage,
  Turn,
} from "@/api/types"
import { withReadBudget } from "@/lib/deadlines"
import {
  emptyListing,
  mergeListing,
  projectKey,
  restoreSession,
  statusFor,
  withProjects,
  type Listing,
} from "./catalog"
import {
  emptyTimeline,
  historyPage,
  keepCompleted,
  mergeRecent,
  submitted,
  type Receipt,
  type Timeline,
} from "@/features/chat/timeline"

function userImages(turn: Turn) {
  return (turn.items ?? []).flatMap((item) =>
    item.type === "userMessage" ? (item.content?.filter((part) => part.type === "image") ?? []) : [],
  )
}

function imageLayout(turn: Turn) {
  return (turn.items ?? [])
    .filter((item) => item.type === "userMessage")
    .map((item) => [
      item.requestId,
      item.clientId,
      item.content?.filter((part) => part.type === "image").length ?? 0,
    ])
}

function needsLookup(session: Session | undefined, config: ProjectPage) {
  return (
    !session?.projectId ||
    (!session.independent && !config.projects.some((p) => projectKey(p) === projectKey(session)))
  )
}

export class Repository {
  readonly api = new ProxyClient()
  get listing() {
    return this.api.cache.getQueryData<Listing>(this.api.sessionsKey) ?? emptyListing
  }

  timeline(session: Session) {
    return this.api.cache.getQueryData<Timeline>(this.api.historyKey(session)) ?? emptyTimeline
  }

  async open(signal: AbortSignal, deadline: number, previous?: Session) {
    const [config, first] = await Promise.all([this.api.projects(signal), this.api.sessions(signal)])
    signal.throwIfAborted()
    const agent = first.sessions[0]?.agent || config.assistants?.[0]?.agent || config.projects[0]?.agent
    const changed =
      !!previous &&
      (first.proxies ? !previous.proxyId : !!previous.proxyId || (!!agent && previous.agent !== agent))
    const preferred = changed ? undefined : previous
    const budget = Math.min(12000, deadline - Date.now() - 1000)
    let page: SessionPage & { selected?: Session } = first
    let restoreFailed = false
    if (needsLookup(preferred, config)) {
      try {
        page = await withReadBudget(signal, budget, (child) =>
          restoreSession(first, (cursor) => this.api.sessions(child, cursor, 100), preferred),
        )
      } catch (error) {
        if (signal.aborted || (error instanceof ApiError && error.status === 401)) throw error
        restoreFailed = true
      }
    }
    signal.throwIfAborted()
    const { sessions, nextCursor, selected } = page
    this.api.cache.setQueryData<Listing>(this.api.sessionsKey, {
      ...withProjects(page, config),
      sessions,
      nextCursor,
      confirmed: sessions.length,
    })
    return { changed, preferred, selected, restoreFailed }
  }

  async list(signal: AbortSignal, cursor?: Cursor, passive = false, restore?: Session) {
    const previous = this.listing
    return this.api.read(this.api.sessionsKey, signal, async () => {
      // Direct proxies can also withdraw moved or replaced directories.
      const [page, config] = await Promise.all([
        this.api.sessions(signal, cursor),
        this.api.projects(signal),
      ])
      // A reconnect changes how the server divides the page among sources.
      // The active conversation may now be on a later page.
      const source = restore && statusFor(restore, page.proxies)
      const result =
        !cursor &&
        restore &&
        needsLookup(restore, config) &&
        (!page.proxies || (source?.online && !source.error))
          ? await restoreSession(page, (next) => this.api.sessions(signal, next, 100), restore)
          : page
      return mergeListing(previous, result, !!cursor, passive, config)
    })
  }

  async history(
    session: Session,
    signal: AbortSignal,
    mode: "initial" | "older" | "reload" | "sync" | "queue",
    pending?: Receipt,
  ) {
    const previous = this.timeline(session)
    const cursor = mode === "older" ? previous.nextCursor : undefined
    const sync = mode === "sync"
    let recoveredAt: number | undefined
    let received: Turn[] = []
    let changed = false
    let selection: RecordedModel | undefined
    await this.api.read(this.api.historyKey(session), signal, async () => {
      const limit = sync || mode === "queue" ? 3 : undefined
      // Text and delivery receipts never wait for image bytes. A mounted
      // message can request its source page, shared by all visible turns.
      const read = async (cursor: Cursor | undefined, limit?: number) => {
        const model = session.agent === "dsh" && !cursor && !sync
        const page = await this.api.history(
          session.id,
          signal,
          cursor,
          limit,
          true,
          model ? "model" : undefined,
        )
        const anchor = page.turns[0]?.id
        let source: Turn["imagePage"]
        for (const turn of page.turns) {
          delete turn.imagePage
          if (!turn.id || !anchor) continue
          const markers = userImages(turn)
          if (!markers.length || markers.every((m) => m.url)) continue
          const known =
            previous.turns.find((t) => t.id === turn.id) ??
            previous.local.find((t) => t.turn.id === turn.id)?.turn
          const cached = known ? userImages(known) : []
          if (
            known &&
            cached.length === markers.length &&
            cached.every((m) => m.url) &&
            JSON.stringify(imageLayout(known)) === JSON.stringify(imageLayout(turn))
          ) {
            markers.forEach((marker, i) => {
              marker.url = cached[i].url
            })
          } else {
            source ??= {
              cursor,
              limit,
              anchor,
              layout: JSON.stringify(
                page.turns.filter((t) => userImages(t).length).map((t) => [t.id, imageLayout(t)]),
              ),
            }
            turn.imagePage = source
          }
        }
        return page
      }
      const page = await read(cursor, limit)
      const ms = page.runningForMs
      if (typeof ms === "number" && Number.isSafeInteger(ms) && ms >= 0) recoveredAt = Date.now() - ms
      if (session.agent === "dsh" && !cursor && page.model) selection = page
      // A cached chat may still be waiting for native writeback when we
      // switch back to it. Reconcile it just like a manual refresh.
      const awaitingWriteback =
        pending || previous.local.length > 0 || previous.provisional?.length || previous.replacingLatest
      // Retain previously loaded pages only when the fresh head overlaps the
      // cached head. Never scan an unbounded gap just to restore a position.
      const returning =
        mode === "initial" &&
        previous.turns[0]?.id &&
        page.turns.some((t) => t.id === previous.turns[0].id)
      if (sync || returning || mode === "queue" || (mode !== "older" && awaitingWriteback)) {
        const result = await mergeRecent(session, previous, page, (next) => read(next), pending)
        received = result.received
        changed = result.changed
        return result.timeline
      }
      received = page.turns
      return historyPage(
        { ...page, turns: keepCompleted(session, previous, page.turns) },
        cursor ? previous : undefined,
      )
    })
    return { received, changed, selection, recoveredAt }
  }

  updateSession(session: Session, created = false) {
    const { sessions, confirmed } = this.listing
    this.api.cache.setQueryData<Listing>(this.api.sessionsKey, {
      ...this.listing,
      sessions: created
        ? [session, ...sessions]
        : sessions.map((s) => (s.id === session.id ? session : s)),
      confirmed: created ? confirmed + 1 : confirmed,
    })
    if (created) this.api.cache.setQueryData(this.api.historyKey(session), emptyTimeline)
  }

  submitted(
    session: Session,
    id: string | undefined,
    prompt: SendInput & { images?: readonly string[] },
    text: string,
    stopped = false,
    activities?: Turn["activities"],
  ) {
    this.api.cache.setQueryData(
      this.api.historyKey(session),
      submitted(this.timeline(session), id, prompt, text, stopped, activities),
    )
  }
}
