import { createStore } from "zustand/vanilla"
import { ApiError, failure } from "@/api/client"
import type {
  ApprovalRequest,
  ApprovalDecision,
  Cursor,
  Project,
  RecordedModel,
  Session,
  StopInput,
} from "@/api/types"
import { createLogin, type LockReason } from "@/features/auth/login"
import { sendDeadline } from "@/features/chat/sendDeadline"
import { enqueue, sendMessage, type LiveEvent } from "@/features/chat/delivery"
import { Outbox } from "@/features/chat/outbox"
import { running } from "@/features/chat/timeline"
import { examples } from "@/features/projects/examples"
import {
  creationProjects,
  offline,
  projectDraft,
  projectKey,
  rememberSession,
  statusFor,
  supportsFeature,
  type Listing,
} from "@/features/sessions/catalog"
import { Repository } from "@/features/sessions/repository"
import { foregroundSync } from "@/features/sessions/sync"
import { readDeadline, withReadBudget } from "@/lib/deadlines"

type ReadMode = "initial" | "older" | "reload" | "queue"

interface View {
  connected: boolean
  status: string
  current?: Session
  missing: boolean
  listing: boolean
  reading: boolean
  history: "loading" | "failed" | "ready"
  recoveredAt?: number
  acceptedAt?: number
  sending?: "send" | "queue"
  approval?: { request: ApprovalRequest; status?: string }
  stop?: { id: string; data: StopInput; pending: boolean }
  listError: string
  notice: string
}

const initial: View = {
  connected: false,
  status: "未连接",
  missing: false,
  listing: false,
  reading: false,
  history: "ready",
  listError: "",
  notice: "",
}

// Keep the route and its optional effort together, even when a newer
// snapshot omits the effort. Never copy history items onto a session.
function withModel(
  session: Session,
  { model, modelProvider, reasoningEffort, modelSeq }: RecordedModel,
) {
  return { ...session, model, modelProvider, reasoningEffort, modelSeq }
}

// Owns the lifetime of requests for one workspace. React observes the UI
// state in Zustand and the authoritative pages in the query cache.
export class Workspace {
  readonly repo = new Repository()
  readonly outbox = new Outbox()
  readonly store = createStore<View>(() => initial)
  readonly login = createLogin({
    enter: (signal, deadline) => this.enter(signal, deadline),
    lock: (reason) => this.lock(reason),
  })
  readonly preview: boolean
  private readonly set = this.store.setState
  private get view() {
    return this.store.getState()
  }
  private listTask?: AbortController
  private readTask?: AbortController
  private cachedReadError?: string
  private sendTask?: AbortController
  private queueTimer?: ReturnType<typeof setTimeout>
  private lastListRead = 0
  // Only a healthy first-page refresh can finish a missing session lookup.
  // Other sources' cursors can report the proxy online before including it.
  private pendingRestore?: Session

  private readonly sync = foregroundSync({
    enabled: () =>
      this.view.connected &&
      !this.readTask &&
      !this.listTask &&
      !this.sendTask &&
      // A missing source cannot be polled for a queue receipt. Keep
      // refreshing its availability after a login interruption instead.
      (this.view.missing || !this.view.current || !this.outbox.pending(this.view.current.id)),
    interval: () => {
      const { current } = this.view
      if (!current || current.projectId) return 24000
      return this.view.recoveredAt != null || running(current, this.repo.timeline(current)) ? 3000 : 8000
    },
    refresh: (signal, immediate) => this.refreshVisible(signal, immediate),
    status: (status) => this.set({ status }),
  })

  constructor(preview = false) {
    this.preview = preview
    this.repo.api.onExpired = this.login.expire
    if (preview) {
      this.repo.api.cache.setQueryData<Listing>(this.repo.api.sessionsKey, {
        projects: [],
        sessions: examples,
        confirmed: examples.length,
      })
      this.set({ current: examples[0] })
    }
  }

  mount() {
    if (this.preview) return
    const lifetime = new AbortController()
    this.sync.bind(lifetime.signal)
    this.outbox.bind(lifetime.signal)
    this.login.mount(lifetime.signal)
    document.addEventListener("visibilitychange", () => this.scheduleQueue(), {
      signal: lifetime.signal,
    })
    return () => {
      lifetime.abort()
      this.lock("logout")
    }
  }

  private lock(reason: LockReason) {
    const clear = reason === "logout"
    // A route change can interrupt a POST after it reached the proxy. A 401,
    // in contrast, already tells us the operation was rejected.
    if (reason === "leave" && this.sendTask && this.view.current)
      this.outbox.interrupted(this.view.current)
    this.sync.stop()
    clearTimeout(this.queueTimer)
    this.listTask?.abort()
    this.readTask?.abort()
    this.sendTask?.abort()
    this.listTask = this.readTask = this.sendTask = undefined
    this.cachedReadError = undefined
    this.pendingRestore = undefined
    this.outbox.lock(clear)
    this.repo.api.cache.clear()
    this.set({ ...initial, current: clear ? undefined : this.view.current }, true)
  }

  private async enter(signal: AbortSignal, deadline: number) {
    const { preferred, selected, changed, restoreFailed } = await this.repo.open(
      signal,
      deadline,
      this.view.current,
    )
    signal.throwIfAborted()
    if (changed) this.outbox.lock(true)
    this.lastListRead = Date.now()
    this.set({
      connected: true,
      status: "已连接",
      listError: restoreFailed ? "暂时无法定位上次会话，请稍后刷新页面或从列表选择。" : "",
    })
    const { sessions, nextCursor, proxies } = this.repo.listing
    if (preferred?.projectId) {
      const project = this.creationTarget(preferred)
      this.select(project ? projectDraft(project) : preferred, !project)
      return
    }
    const previous = sessions.find((s) => s.id === preferred?.id)
    if (preferred && !previous) {
      this.select(preferred, !nextCursor || offline(preferred, proxies))
      return
    }
    // A fallback while the remembered source is unavailable is temporary.
    // Only an explicit selection should replace that location.
    const fallback = !previous && !selected && proxies?.some((p) => !p.online || p.error)
    this.select(previous || selected || this.firstSession(sessions), false, !restoreFailed && !fallback)
  }

  private creationTarget(draft: Session) {
    const list = this.repo.listing
    const choices = draft.independent ? list.assistants : creationProjects(list)
    return choices?.find(
      (p) =>
        projectKey(p) === projectKey(draft) &&
        (p.id === draft.projectId || !!p.fromHistory !== !!draft.fromHistory),
    )
  }

  private firstSession(sessions: Session[]) {
    return (
      sessions.find((s) => !s.blank && !s.readOnly && !s.requiresMigration) ??
      sessions.find((s) => !s.blank && !s.readOnly) ??
      sessions[0]
    )
  }

  create(project: Project) {
    if (!this.view.connected || this.sendTask) return
    // A source may disappear between rendering the picker and the click.
    // Never focus the previous conversation as if the choice had succeeded.
    const draft = projectDraft(project)
    const target = this.creationTarget(draft)
    this.select(target ? projectDraft(target) : draft, !target)
  }

  select(current?: Session, missing = false, remember = true) {
    if (this.sendTask) return
    if (current && offline(current, this.repo.listing.proxies)) missing = true
    this.pendingRestore = missing && current?.proxyId && !current.projectId ? current : undefined
    clearTimeout(this.queueTimer)
    this.sync.stop()
    this.readTask?.abort()
    this.readTask = undefined
    this.cachedReadError = undefined
    if (this.view.connected && !missing && remember) rememberSession(current)
    const selection = {
      current,
      recoveredAt: undefined,
      missing,
      status: this.view.connected ? "已连接" : "未连接",
    }
    if (this.view.connected && current && !current.projectId && !(missing && current.proxyId))
      return void this.readHistory(current, "initial", selection)
    this.set({ ...selection, reading: false, history: "ready", notice: "" })
    this.sync.schedule()
  }

  private async updateList(signal: AbortSignal, cursor?: Cursor, passive = false) {
    const draft = this.view.current
    const restoreDraft = draft?.projectId && !draft.independent && (!passive || this.view.missing)
    const { sessions, confirmed, nextCursor, proxies } = await this.repo.list(
      signal,
      cursor,
      passive,
      restoreDraft ? draft : this.pendingRestore,
    )
    signal.throwIfAborted()
    if (!cursor) this.lastListRead = Date.now()
    const { current } = this.view
    // Only a direct connection has a single assistant. The first row on a
    // unified backend can change sources on any refresh.
    if (sessions.length && (!current || (!proxies && current.agent !== sessions[0].agent))) {
      if (current) this.outbox.lock(true)
      return this.select(this.firstSession(sessions), false, !proxies?.some((p) => !p.online || p.error))
    }
    if (!current) return
    if (current.projectId) {
      const project = this.creationTarget(current)
      this.set({
        current: project ? projectDraft(project) : current,
        missing: !project || offline(current, proxies),
        notice: this.view.missing && project ? "" : this.view.notice,
      })
      return
    }
    const listed = sessions.slice(0, confirmed).find((s) => s.id === current.id)
    const unavailable = offline(current, proxies) || statusFor(current, proxies)?.error
    const recovered = current.proxyId && (this.view.missing || this.pendingRestore?.id === current.id)
    if (unavailable || (current.proxyId && !listed && !nextCursor && !recovered))
      this.pendingRestore = current
    else if (!cursor || listed) this.pendingRestore = undefined
    if (listed && !unavailable) {
      // A cached DSH row can omit the model or still describe a prior turn.
      const keepModel =
        current.agent === "dsh" &&
        current.model &&
        (current.modelSeq !== undefined
          ? current.modelSeq > (listed.modelSeq ?? -1)
          : !listed.model && current.updatedAt === listed.updatedAt)
      this.set({
        current: keepModel ? withModel(listed, current) : listed,
        missing: false,
      })
      if (
        recovered ||
        (current.requiresMigration && !listed.requiresMigration && this.view.history !== "ready")
      )
        this.select(this.view.current, false, false)
    } else if (!nextCursor || unavailable) {
      this.set({ missing: true })
      const draft = this.outbox.draft(current.id)
      if (draft?.offer) this.outbox.edit(current.id, draft.text)
    }
  }

  async loadList(cursor?: Cursor) {
    if (!this.view.connected || this.listTask || this.sendTask) return
    const task = new AbortController()
    const timer = readDeadline(task)
    this.sync.stop()
    this.listTask = task
    this.set({ listing: true, listError: "" })
    try {
      await this.updateList(task.signal, cursor)
    } catch (error) {
      if (this.listTask === task && task.signal.reason?.name !== "AbortError")
        this.set({ listError: failure(task.signal.reason || error) })
    } finally {
      clearTimeout(timer)
      if (this.listTask === task) {
        this.listTask = undefined
        this.set({ listing: false })
        this.sync.schedule()
      }
    }
  }

  private async refreshVisible(signal: AbortSignal, immediate: boolean) {
    const { current } = this.view
    const due = immediate || Date.now() - this.lastListRead >= 24000
    let listFailure: unknown
    const refresh = async () => {
      try {
        // Allow time for partial results and a possible follow-up page when
        // restoring a conversation on a reconnected source.
        const budget = this.repo.listing.proxies ? 12000 : 8000
        await withReadBudget(signal, budget, (child) => this.updateList(child, undefined, true))
      } catch (error) {
        signal.throwIfAborted()
        listFailure = error
      }
    }
    if (due) await refresh()
    if (
      current &&
      !current.projectId &&
      !this.view.missing &&
      this.view.history === "failed" &&
      (immediate ||
        current.runStatus === "running" ||
        supportsFeature(this.repo.listing, current, "recovery"))
    ) {
      await this.refreshHistory(current, signal, "initial")
      this.set({ history: "ready", notice: "" })
    } else if (current && !current.projectId && !this.view.missing && this.view.history === "ready") {
      const changed = await this.refreshHistory(current, signal, "sync")
      if (changed && !due) await refresh()
      // A compact poll and a cached list may both lack the new turn's
      // model. Look it up once on completion, outside message reconciliation.
      const selected = this.view.current
      if (
        changed &&
        current.agent === "dsh" &&
        !this.view.missing &&
        selected?.id === current.id &&
        selected.modelSeq === current.modelSeq &&
        !running(current, this.repo.timeline(current))
      ) {
        const page = await withReadBudget(signal, 3000, (child) =>
          this.repo.api.history(current.id, child, undefined, 1, true, "model"),
        ).catch(() => undefined)
        signal.throwIfAborted()
        if (page?.model) this.applyModel(selected, page)
      }
    }
    if (listFailure) throw listFailure
  }

  private applyModel(session: Session, selection: RecordedModel) {
    const current = this.view.current
    if (!current || current.id !== session.id || current.agent !== session.agent) return
    if ((selection.modelSeq ?? -1) < (current.modelSeq ?? -1)) return
    if (selection.modelSeq === undefined && current.updatedAt !== session.updatedAt) return
    this.set({ current: withModel(current, selection) })
  }

  private async refreshHistory(session: Session, signal: AbortSignal, mode: ReadMode | "sync") {
    const { received, changed, selection, recoveredAt } = await this.repo.history(
      session,
      signal,
      mode,
      this.outbox.receipt(session.id),
    )
    signal.throwIfAborted()
    if (
      mode !== "older" &&
      session.id === this.view.current?.id &&
      (recoveredAt == null || this.view.recoveredAt == null
        ? recoveredAt !== this.view.recoveredAt
        : Math.abs(recoveredAt - this.view.recoveredAt) > 3000)
    )
      this.set({ recoveredAt })
    if (selection) this.applyModel(session, selection)
    const notice = this.outbox.reconcile(session, received)
    // Queue and foreground reads can recover a failed cached return. Don't
    // clear a newer notice about a send or a receipt in the meantime.
    if (notice !== undefined || this.view.notice === this.cachedReadError)
      this.set({ notice: notice ?? "" })
    this.cachedReadError = undefined
    return changed
  }

  async loadHistory(mode: ReadMode = "reload") {
    const { connected, current } = this.view
    if (!connected || !current || current.projectId || this.sendTask || this.readTask) return
    return this.readHistory(current, mode)
  }

  private async readHistory(
    current: Session,
    mode: ReadMode,
    selection?: Pick<View, "current" | "missing" | "status">,
  ) {
    this.sync.stop()
    clearTimeout(this.queueTimer)
    const task = new AbortController()
    const background = mode === "queue"
    const timer = readDeadline(task, background ? this.outbox.pending(current.id)?.until : undefined)
    this.readTask = task
    // Publish the selection and send lock together. A cached empty page is
    // also valid. Never borrow the previous selection's loading/error state.
    const { api } = this.repo
    const history = mode === "initial" ? "ready" : this.view.history
    // Keep initial reconciliation for cached returns, but only replace the
    // transcript with a loading/error screen when there is no usable page.
    const blocking =
      mode === "initial"
        ? api.cache.getQueryData(api.historyKey(current)) === undefined
        : !background && history === "failed"
    this.set({
      ...selection,
      reading: true,
      history: blocking ? "loading" : history,
      notice: background ? this.view.notice : "",
    })
    try {
      await this.refreshHistory(current, task.signal, blocking ? "initial" : mode)
      if (this.readTask === task) {
        this.set({
          history: "ready",
          notice: background && history === "failed" ? "" : this.view.notice,
        })
      }
      return true
    } catch (error) {
      if (this.readTask !== task || background || task.signal.reason?.name === "AbortError") return
      const offline = !!current.proxyId && error instanceof ApiError && !!error.proxyOffline
      if (offline) this.pendingRestore = current
      const notice = failure(task.signal.reason || error)
      if (mode === "initial" && !blocking) this.cachedReadError = notice
      this.set({ history: blocking ? "failed" : history, missing: offline || this.view.missing, notice })
    } finally {
      clearTimeout(timer)
      if (this.readTask === task) {
        this.readTask = undefined
        this.set({ reading: false })
        this.scheduleQueue()
        this.sync.schedule()
      }
    }
  }

  private scheduleQueue() {
    clearTimeout(this.queueTimer)
    const { current, connected } = this.view
    if (!connected || !current || document.hidden || this.readTask) return
    const pending = this.outbox.pending(current.id)
    if (!pending || !pending.until) return
    const remaining = pending.until - Date.now()
    if (remaining <= 0) return this.outbox.track(current.id, { ...pending, until: 0 })
    this.queueTimer = setTimeout(
      () => {
        if (Date.now() >= pending.until) this.outbox.track(current.id, { ...pending, until: 0 })
        else void this.loadHistory("queue")
      },
      Math.min(3000, remaining),
    )
  }

  stopTracking() {
    const { current } = this.view
    if (!current) return
    this.outbox.track(current.id)
    clearTimeout(this.queueTimer)
    this.sync.schedule()
  }

  allowRetry() {
    const { current, connected, missing } = this.view
    if (!current || !connected || missing || this.sendTask || this.readTask) return
    const draft = this.outbox.draft(current.id)
    if (!draft?.uncertain) return
    this.outbox.set(current.id, { text: draft.text, images: draft.images })
    this.set({ notice: "" })
  }

  // Keep the original stream alive. Only its terminal event tells us whether
  // generation stopped or finished normally while the interrupt was in flight.
  async stopGeneration() {
    const task = this.sendTask
    const { current, stop, sending, connected } = this.view
    if (!connected || !task || sending !== "send" || !stop || stop.pending || current?.id !== stop.id)
      return
    this.set({ stop: { ...stop, pending: true }, notice: "" })
    try {
      await withReadBudget(task.signal, 15000, (signal) =>
        this.repo.api.stop(stop.id, stop.data, signal),
      )
    } catch (error) {
      if (this.sendTask !== task) return
      if (error instanceof ApiError && error.status === 409) {
        this.set({ stop, notice: "无法确认当前任务属于本次发送，未请求停止。可稍后重试。" })
      } else {
        this.set({ stop: undefined, notice: "未能确认停止请求，请等待本轮结果。" })
      }
    }
  }

  async decide(request: ApprovalRequest, decision: ApprovalDecision) {
    const task = this.sendTask
    const { approval, current, connected, sending, stop } = this.view
    if (
      !task ||
      task.signal.aborted ||
      !connected ||
      sending !== "send" ||
      stop?.pending ||
      current?.id !== request.sessionId ||
      approval?.request !== request ||
      approval.status ||
      Date.now() >= request.expiresAt ||
      (decision === "accept" && !request.allowOnce) ||
      (decision === "turn" && !request.approval.allowTurn)
    )
      return

    // The stream can resolve this prompt and issue another before the POST
    // returns. A late receipt must never dismiss or alter the next prompt.
    this.set({ approval: { request, status: "正在提交…" } })
    let status = "已提交，等待助手继续…"
    try {
      await withReadBudget(task.signal, 15000, (signal) =>
        this.repo.api.approve(request, decision, signal),
      )
    } catch (error) {
      status =
        error instanceof ApiError && error.status === 409
          ? "审批已失效"
          : "审批结果未知，请等待本轮结果。"
    }
    if (this.sendTask === task && this.view.approval?.request === request)
      this.set({ approval: { request, status } })
  }

  async submit(live?: (event: LiveEvent) => void) {
    const { current, connected, missing, history } = this.view
    if (
      !current ||
      current.readOnly ||
      current.requiresMigration ||
      !connected ||
      missing ||
      history !== "ready" ||
      this.sendTask ||
      this.readTask ||
      this.view.recoveredAt != null ||
      this.outbox.pending(current.id)
    )
      return
    const { text: input, images, uncertain } = this.outbox.draft(current.id) ?? {}
    const text = input?.trim() ? input : images?.length ? "请查看图片。" : ""
    if (!text || uncertain) return
    const offer = live ? undefined : this.outbox.confirmation(current.id)
    if (!live && !offer) return
    this.sync.stop()
    this.listTask?.abort()
    this.listTask = undefined
    const task = new AbortController()
    this.sendTask = task
    this.cachedReadError = undefined
    this.set({ sending: live ? "send" : "queue", listing: false, notice: "" })
    const deadline = sendDeadline(task, !!live)
    const delivery = {
      heartbeat: deadline.heartbeat,
      approval: (request?: ApprovalRequest) => {
        if (this.sendTask === task && !task.signal.aborted)
          this.set({ approval: request ? { request } : undefined })
      },
      allowStop: (id: string, data: StopInput) => {
        if (this.sendTask === task && !this.view.stop && this.view.current?.id === id)
          this.set({ stop: { id, data, pending: false } })
      },
      session: current,
      text,
      signal: task.signal,
      repo: this.repo,
      outbox: this.outbox,
    }
    let wroteReply = false
    try {
      const notice = live
        ? await sendMessage(
            delivery,
            (event) => {
              if (this.sendTask !== task) return
              if (event.type === "accepted") this.set({ acceptedAt: event.at })
              live(event)
            },
            (session) => this.set({ current: session }),
          )
        : await enqueue(delivery, offer!)
      if (this.sendTask === task) {
        const selected = this.view.current
        wroteReply = !!live && !notice && !!selected && !this.outbox.draft(selected.id)
        this.set({ notice })
      }
    } catch (error) {
      if (this.sendTask === task) this.set({ notice: failure(error) })
    } finally {
      deadline.close()
      if (this.sendTask === task) {
        this.sendTask = undefined
        this.set({ sending: undefined, acceptedAt: undefined, stop: undefined, approval: undefined })
        this.scheduleQueue()
        // Only native history can attest to output files. Bring the next
        // cancellable compact poll forward once after a successful stream.
        this.sync.schedule(wroteReply || deadline.confirmed ? 500 : undefined)
      }
    }
  }
}
