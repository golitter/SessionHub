import { createStore } from "zustand/vanilla"
import { noReply } from "@/api/client"
import type { SendInput, Session, Turn } from "@/api/types"
import { matchesReceipt, missingOutcome, type Receipt } from "./timeline"

interface Draft {
  images?: readonly string[]
  text: string
  retry?: Required<SendInput>
  edited?: boolean
  awaitingOffer?: boolean
  offer?: { requestId: string; until: number; timer: ReturnType<typeof setTimeout> }
  queue?: { requestId: string; afterTurnId: string | null }
  uncertain?:
    { kind: "creation" } | { kind: "codex"; text: string; turnId?: string; afterTurnId?: string | null }
}

// The proxy keeps only the latest offer per thread for five minutes.
const offerLifetime = 5 * 60 * 1000

export interface Pending extends Required<SendInput> {
  afterTurnId: string | null
  until: number
  uncertain?: boolean
  started?: boolean
}

interface State {
  drafts: Map<string, Draft>
  queued: Map<string, Pending>
}

function newRequestId() {
  if (crypto.randomUUID) return crypto.randomUUID()
  // Plain HTTP on a LAN may have getRandomValues but no randomUUID.
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) =>
    b.toString(16).padStart(2, "0"),
  ).join("")
}

function replace<T>(prev: Map<string, T>, id: string, value?: T) {
  const next = new Map(prev)
  if (value) next.set(id, value)
  else next.delete(id)
  return next
}

// All drafts and receipts belong to this page only. A text match without a
// native request/client ID is never sufficient evidence of delivery.
export class Outbox {
  readonly store = createStore<State>(() => ({ drafts: new Map(), queued: new Map() }))
  private tabs?: BroadcastChannel

  bind(signal: AbortSignal) {
    if (typeof BroadcastChannel === "function") {
      const tabs = new BroadcastChannel("sessionhub-queue-offers")
      this.tabs = tabs
      tabs.onmessage = ({ data }) => this.retireOffer(data)
      signal.addEventListener(
        "abort",
        () => {
          tabs.close()
          this.tabs = undefined
        },
        { once: true },
      )
    }
    const expire = () => {
      for (const [id, draft] of this.store.getState().drafts)
        if (draft.offer && draft.offer.until <= Date.now()) this.retireOffer(id)
    }
    document.addEventListener("visibilitychange", expire, { signal })
    window.addEventListener("pageshow", expire, { signal })
  }
  draft(id: string) {
    return this.store.getState().drafts.get(id)
  }
  pending(id: string) {
    return this.store.getState().queued.get(id)
  }
  receipt(id: string): Receipt | undefined {
    const draft = this.draft(id)
    if (draft?.uncertain?.kind === "codex" && draft.uncertain.turnId)
      return {
        text: draft.uncertain.text,
        turnId: draft.uncertain.turnId,
        afterTurnId: draft.uncertain.afterTurnId,
      }
    return this.pending(id)
  }
  set(id: string, draft?: Draft) {
    clearTimeout(this.draft(id)?.offer?.timer)
    this.store.setState(({ drafts }) => ({ drafts: replace(drafts, id, draft) }))
  }
  track(id: string, pending?: Pending) {
    this.store.setState(({ queued }) => ({ queued: replace(queued, id, pending) }))
  }
  editImages(id: string, images: string[]) {
    const draft = this.draft(id)
    // The native DSH id covers the entire prompt, including image order.
    this.set(id, {
      text: draft?.text ?? "",
      images: images.length ? images : undefined,
      edited: true,
      uncertain: draft?.uncertain,
    })
  }
  edit(id: string, text: string) {
    const draft = this.draft(id)
    this.set(id, {
      text,
      images: draft?.images,
      retry: draft?.retry,
      edited: true,
      uncertain: draft?.uncertain,
    })
  }
  private retireOffer(id: string) {
    const draft = this.draft(id)
    if (draft?.offer || draft?.awaitingOffer) this.set(id, { text: draft.text, images: draft.images })
  }
  offer(id: string, text: string, requestId: string) {
    // Another tab may have started a newer send while this 409 was in flight.
    // Only announce direct sends, never the order their responses arrive in.
    if (!this.draft(id)?.awaitingOffer) return false
    const until = Date.now() + offerLifetime
    const timer = setTimeout(() => this.retireOffer(id), offerLifetime)
    this.set(id, { text, offer: { requestId, until, timer } })
    return true
  }
  confirmation(id: string) {
    const offer = this.draft(id)?.offer
    if (!offer) return
    if (Date.now() < offer.until) return offer.requestId
    this.retireOffer(id)
  }
  interrupted(session: Session) {
    const { id } = session
    const draft = this.draft(id)
    if (!draft || draft.uncertain || draft.retry) return
    const { text, queue, images } = draft
    if (queue) this.track(id, { text, ...queue, uncertain: true, until: 0 })
    else if (session.projectId) this.set(id, { text, images, uncertain: { kind: "creation" } })
    else if (session.agent === "codex")
      this.set(id, { text, images, uncertain: { kind: "codex", text } })
  }
  lock(clear: boolean) {
    const { drafts, queued } = this.store.getState()
    for (const draft of drafts.values()) clearTimeout(draft.offer?.timer)
    if (clear) return this.store.setState({ drafts: new Map(), queued: new Map() })
    this.store.setState({
      drafts: new Map(
        [...drafts].map(([id, draft]) => [id, { ...draft, offer: undefined, awaitingOffer: undefined }]),
      ),
      queued: new Map([...queued].map(([id, pending]) => [id, { ...pending, until: 0 }])),
    })
  }
  prepare(session: Session, text: string): SendInput {
    const images = this.draft(session.id)?.images
    if (!session.projectId && session.agent === "dsh") {
      const prior = this.draft(session.id)?.retry
      const retry = { text, requestId: prior?.text === text ? prior.requestId : newRequestId() }
      this.set(session.id, { text, images, retry })
      return retry
    }
    // A fresh direct send supersedes a prior offer even if the adapter fails
    // before turn.accepted. Broadcast only the session ID.
    const awaitingOffer = !images?.length && !session.projectId && session.agent === "codex"
    if (awaitingOffer) this.tabs?.postMessage(session.id)
    this.set(session.id, { text, images, awaitingOffer })
    return { text }
  }

  reconcile(session: Session, turns: Turn[]): string | undefined {
    const { id } = session
    const draft = this.draft(id)
    const receipt = this.receipt(id)
    if (receipt) {
      const match = turns.find((turn) => matchesReceipt(turn, receipt))
      if (!match) return
      const pending = this.pending(id)
      if (pending) {
        if (pending.uncertain && this.draft(id)?.queue?.requestId === pending.requestId) this.set(id)
        const finished = match.status && match.status !== "inProgress" && !missingOutcome(session, match)
        this.track(id, finished ? undefined : { ...pending, uncertain: false, started: true })
        return
      }
      if (match.status === "completed") {
        this.set(id, draft?.edited ? { text: draft.text, images: draft.images } : undefined)
        return ""
      }
      if (
        match.status === "failed" ||
        (match.status === "interrupted" && !missingOutcome(session, match))
      ) {
        this.set(id, { text: draft?.text ?? receipt.text, images: draft?.images })
        return "原会话确认本轮未完成，已保留输入。"
      }
      return
    }
    const retry = draft?.retry
    if (!retry) return
    for (const turn of turns) {
      const items = turn.items ?? []
      const index = items.findIndex(
        (i) =>
          i.type === "userMessage" &&
          i.requestId === retry.requestId &&
          i.content?.[0]?.text === retry.text,
      )
      if (index < 0) continue
      if (!turn.status || turn.status === "inProgress") return
      const answered = items.slice(index + 1).some((i) => i.type === "agentMessage" && i.text)
      const done = turn.status === "completed"
      const clear = done && answered && !draft.edited && draft.text === retry.text
      this.set(id, clear ? undefined : { text: draft.text, images: draft.images })
      return done ? (answered ? "" : noReply) : undefined
    }
  }
}
