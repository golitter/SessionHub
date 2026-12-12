import { ApiError, ProxyClient } from "@/api/client"
import type { Cursor, Project, RecordedModel, SendInput, Session, SessionPage, Turn } from "@/api/types"
import { withReadBudget } from "@/lib/deadlines"
import { emptyListing, mergeListing, restoreSession, type Listing } from "./catalog"
import {
  emptyTimeline,
  historyPage,
  keepCompleted,
  mergeRecent,
  submitted,
  type Receipt,
  type Timeline,
} from "@/features/chat/timeline"

export class Repository {
  readonly api = new ProxyClient()
  get listing() {
    return this.api.cache.getQueryData<Listing>(this.api.sessionsKey) ?? emptyListing
  }

  get projects() {
    return this.api.cache.getQueryData<Project[]>(this.api.projectsKey) ?? []
  }

  timeline(session: Session) {
    return this.api.cache.getQueryData<Timeline>(this.api.historyKey(session)) ?? emptyTimeline
  }

  async open(signal: AbortSignal, deadline: number, previous?: Session) {
    const [projects, first] = await Promise.all([this.api.projects(signal), this.api.sessions(signal)])
    signal.throwIfAborted()
    const agent = first.sessions[0]?.agent || projects[0]?.agent
    const changed = !!(previous && agent && previous.agent !== agent)
    const preferred = changed ? undefined : previous
    const budget = Math.min(12000, deadline - Date.now() - 1000)
    let page: SessionPage & { selected?: Session } = first
    let restoreFailed = false
    if (!preferred?.projectId) {
      try {
        page = await withReadBudget(signal, budget, (child) =>
          restoreSession(first, (cursor) => this.api.sessions(child, cursor, 100), preferred?.id),
        )
      } catch (error) {
        if (signal.aborted || (error instanceof ApiError && error.status === 401)) throw error
        restoreFailed = true
      }
    }
    signal.throwIfAborted()
    const { sessions, nextCursor, selected } = page
    this.api.cache.setQueryData<Listing>(this.api.sessionsKey, {
      sessions,
      nextCursor,
      confirmed: sessions.length,
    })
    return { changed, preferred, selected, restoreFailed }
  }

  async list(signal: AbortSignal, cursor?: Cursor, passive = false) {
    const previous = this.listing
    return this.api.read(this.api.sessionsKey, signal, async () => {
      const page = await this.api.sessions(signal, cursor)
      return mergeListing(previous, page, !!cursor, passive)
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
    let received: Turn[] = []
    let changed = false
    let selection: RecordedModel | undefined
    await this.api.read(this.api.historyKey(session), signal, async () => {
      const limit = sync || mode === "queue" ? 3 : undefined
      const page = await this.api.history(session.id, signal, cursor, limit, sync)
      if (session.agent === "dsh" && !cursor && page.model) selection = page
      // A cached chat may still be waiting for native writeback when we
      // switch back to it. Reconcile it just like a manual refresh.
      const awaitingWriteback =
        pending || previous.local.length > 0 || previous.provisional?.length || previous.replacingLatest
      if (sync || mode === "queue" || (mode !== "older" && awaitingWriteback)) {
        const result = await mergeRecent(
          session,
          previous,
          page,
          (next) => this.api.history(session.id, signal, next, undefined, true),
          pending,
        )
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
    return { received, changed, selection }
  }

  updateSession(session: Session, created = false) {
    const { sessions, confirmed, nextCursor } = this.listing
    this.api.cache.setQueryData<Listing>(this.api.sessionsKey, {
      sessions: created
        ? [session, ...sessions]
        : sessions.map((s) => (s.id === session.id ? session : s)),
      confirmed: created ? confirmed + 1 : confirmed,
      nextCursor,
    })
    if (created) this.api.cache.setQueryData(this.api.historyKey(session), emptyTimeline)
  }

  submitted(session: Session, id: string | undefined, prompt: SendInput, text: string) {
    this.api.cache.setQueryData(
      this.api.historyKey(session),
      submitted(this.timeline(session), id, prompt, text),
    )
  }
}
