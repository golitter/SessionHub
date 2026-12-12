import { createStore } from "zustand/vanilla"
import { noReply } from "@/api/client"
import type { SendInput, Session, Turn } from "@/api/types"
import { missingOutcome } from "./timeline"

interface Draft {
  text: string
  retry?: Required<SendInput>
  offer?: string
}

export interface Pending extends Required<SendInput> {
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
  draft(id: string) {
    return this.store.getState().drafts.get(id)
  }
  pending(id: string) {
    return this.store.getState().queued.get(id)
  }
  set(id: string, draft?: Draft) {
    this.store.setState(({ drafts }) => ({ drafts: replace(drafts, id, draft) }))
  }
  track(id: string, pending?: Pending) {
    this.store.setState(({ queued }) => ({ queued: replace(queued, id, pending) }))
  }
  edit(id: string, text: string) {
    this.set(id, { text, retry: this.draft(id)?.retry })
  }
  lock(clear: boolean) {
    if (clear) return this.store.setState({ drafts: new Map(), queued: new Map() })
    const { drafts, queued } = this.store.getState()
    this.store.setState({
      drafts: new Map([...drafts].map(([id, draft]) => [id, { ...draft, offer: undefined }])),
      queued: new Map([...queued].map(([id, pending]) => [id, { ...pending, until: 0 }])),
    })
  }
  prepare(session: Session, text: string): SendInput {
    if (!session.projectId && session.agent === "dsh") {
      const prior = this.draft(session.id)?.retry
      const retry = { text, requestId: prior?.text === text ? prior.requestId : newRequestId() }
      this.set(session.id, { text, retry })
      return retry
    }
    this.set(session.id, { text })
    return { text }
  }

  reconcile(session: Session, turns: Turn[]): string | undefined {
    const { id } = session
    const pending = this.pending(id)
    if (pending) {
      const match = turns.find((t) =>
        t.items?.some(
          (i) =>
            i.type === "userMessage" &&
            i.clientId === pending.requestId &&
            i.content?.[0]?.text === pending.text,
        ),
      )
      if (match) {
        if (pending.uncertain && this.draft(id)?.text === pending.text) this.set(id)
        const finished = match.status && match.status !== "inProgress" && !missingOutcome(session, match)
        this.track(id, finished ? undefined : { ...pending, uncertain: false, started: true })
      }
    }
    const draft = this.draft(id)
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
      this.set(id, done && answered && draft.text === retry.text ? undefined : { text: draft.text })
      return done ? (answered ? "" : noReply) : undefined
    }
  }
}
