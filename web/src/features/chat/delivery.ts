import { ApiError, failure, type ImageUploadProgress } from "@/api/client"
import { readReply } from "@/api/stream"
import { addActivity } from "@/api/activity"
import type { Activity, ApprovalRequest, Session, StopInput } from "@/api/types"
import type { Repository } from "@/features/sessions/repository"
import { rememberSession, supportsApprovals, supportsFeature } from "@/features/sessions/catalog"
import type { Outbox } from "./outbox"

export type LiveEvent =
  | { type: "start"; prompt: string; images?: readonly string[] }
  | { type: "upload"; progress: ImageUploadProgress }
  | { type: "accepted"; at: number }
  | { type: "activity"; activities: Activity[] }
  | { type: "delta"; answer: string }
  | { type: "end" }

interface Delivery {
  heartbeat?: () => void
  approval?: (request?: ApprovalRequest) => void
  allowStop?: (id: string, data: StopInput) => void
  session: Session
  text: string
  outbox: Outbox
  repo: Repository
  signal: AbortSignal
}

// Submit once. A created native ID is authoritative even if the first turn
// fails later. Switch the retry target before reading any subsequent events.
export async function sendMessage(
  { session, text, outbox, repo, signal, allowStop, approval, heartbeat }: Delivery,
  live: (event: LiveEvent) => void,
  select: (current: Session) => void,
): Promise<string> {
  const projectId = session.projectId
  const images = outbox.draft(session.id)?.images
  const data = outbox.prepare(session, text)
  let activities: Activity[] = []
  live({ type: "start", prompt: text, images })
  try {
    let imageIds: string[] | undefined
    if (images?.length) {
      try {
        imageIds = await repo.api.uploadImages(session, images, signal, (progress) => {
          if (!signal.aborted) live({ type: "upload", progress })
        })
        signal.throwIfAborted()
      } catch (error) {
        return "图片上传失败，消息尚未发送。" + failure(error)
      }
    }
    const recovery = supportsFeature(repo.listing, session, "recovery")
    const progress = supportsFeature(repo.listing, session, "activity")
    const enabled = approval && supportsApprovals(repo.listing, session)
    const response = await repo.api.send(
      session,
      {
        ...data,
        ...(imageIds && { imageIds }),
        ...(recovery && { recovery: true }),
        ...(progress && { activity: true }),
        ...(enabled && { approvals: true }),
      },
      signal,
    )
    signal.throwIfAborted()
    const result = await readReply(
      response,
      session,
      {
        heartbeat: recovery ? heartbeat : undefined,
        activity(value) {
          if (!progress || signal.aborted) return
          activities = addActivity(activities, value)
          live({ type: "activity", activities })
        },
        approval: enabled ? approval : undefined,
        update(answer) {
          if (!signal.aborted) live({ type: "delta", answer })
        },
        created(event) {
          signal.throwIfAborted()
          if (
            !session.projectId ||
            !event.sessionId ||
            event.proxyId !== session.proxyId ||
            (session.proxyId && !event.nativeId) ||
            !event.cwd ||
            !!event.independent !== !!session.independent ||
            (!session.independent && event.cwd !== session.cwd) ||
            repo.listing.sessions.some((s) => s.id === event.sessionId)
          )
            throw new Error("新会话信息不匹配，请刷新列表核对。")
          outbox.set(session.id)
          session = {
            id: event.sessionId,
            proxyId: event.proxyId,
            proxyName: event.proxyName || session.proxyName,
            nativeId: event.nativeId,
            title: text.trim().split("\n")[0].slice(0, 80),
            agent: session.agent,
            cwd: event.cwd,
            independent: event.independent,
            historyProjectId: session.fromHistory ? projectId : undefined,
            updatedAt: Math.floor(Date.now() / 1000),
            model: event.model,
            reasoningEffort: event.reasoningEffort,
          }
          if (session.agent === "dsh" && event.requestId) data.requestId = event.requestId
          outbox.set(session.id, {
            text,
            images,
            retry: data.requestId ? { text, requestId: data.requestId } : undefined,
          })
          repo.updateSession(session, true)
          rememberSession(session)
          select(session)
          return session
        },
        accepted(event) {
          signal.throwIfAborted()
          const { stopToken, turnId, requestId } = event
          if (event.sessionId === session.id && typeof stopToken === "string" && stopToken) {
            if (session.agent === "codex" && turnId && !requestId)
              allowStop?.(session.id, { stopToken, turnId })
            if (session.agent === "dsh" && !turnId && requestId && requestId === data.requestId)
              allowStop?.(session.id, { stopToken, requestId })
          }
          if (session.agent === "codex") {
            const afterTurnId = repo.timeline(session).turns[0]?.id ?? null
            outbox.set(session.id, {
              text,
              images,
              uncertain: { kind: "codex", text, turnId: event.turnId, afterTurnId },
            })
          }
          live({ type: "accepted", at: Date.now() })
          const cwd = event.cwd || session.cwd
          const model = session.agent === "codex" && event.model
          if (cwd === session.cwd && !model) return
          // DSH omits originalCwd in the list when it equals the current cwd.
          const original = session.originalCwd || session.cwd
          session = {
            ...session,
            cwd,
            historyProjectId: cwd === session.cwd ? session.historyProjectId : undefined,
          }
          if (session.agent === "dsh") session.originalCwd = original === cwd ? undefined : original
          if (model) {
            session.model = model
            session.reasoningEffort = event.reasoningEffort
          }
          repo.updateSession(session)
          select(session)
        },
      },
      data.requestId,
    )
    if (signal.aborted && signal.reason?.name !== "TimeoutError") return ""
    repo.submitted(
      session,
      result.turnId,
      images ? { ...data, images } : data,
      result.text,
      false,
      activities,
    )
    outbox.set(session.id)
    return ""
  } catch (error) {
    if (signal.aborted && signal.reason?.name !== "TimeoutError") return ""
    if (error instanceof ApiError) {
      if (error.finishedTurn || (data.requestId && data.requestId === error.finishedRequest)) {
        if (error.finishedTurn && error.interruptedText)
          repo.submitted(
            session,
            error.finishedTurn,
            { ...data, images },
            error.interruptedText,
            true,
            activities,
          )
        outbox.set(session.id, { text, images })
        return failure(error)
      }
      if (!projectId && session.agent === "codex" && !images?.length && error.offer) {
        return outbox.offer(session.id, text, error.offer)
          ? ""
          : "另一标签页已提交新请求，本次排队确认已失效。请先核对原会话。"
      }
      if (error.rejected) return failure(error)
    }
    // A gateway error can follow a successful turn/start with a lost reply.
    // Before turn.accepted we have no native ID to reconcile automatically.
    outbox.interrupted(session)
    return session.projectId ? "" : failure(signal.reason || error)
  } finally {
    live({ type: "end" })
  }
}

export async function enqueue({ session, text, outbox, repo, signal }: Delivery, requestId: string) {
  const { id } = session
  const queue = { requestId, afterTurnId: repo.timeline(session).turns[0]?.id ?? null }
  const pending = { text, ...queue, until: Date.now() + 120000 }
  // Consume the expiring offer before the POST. Its timer and other tabs
  // must not invalidate the submitted request or a later user's next draft.
  outbox.set(id, { text, queue })
  try {
    await repo.api.enqueue(id, { text, requestId }, signal)
    outbox.set(id)
    outbox.track(id, pending)
  } catch (error) {
    if (signal.aborted && signal.reason?.name !== "TimeoutError") return ""
    if (error instanceof ApiError && error.rejected) {
      outbox.set(id, { text })
      if (error.status === 409) return "排队确认已失效或已使用，请先在原会话核对。"
      if (error.status === 501) return "此版本的 Codex 不支持排队，请在原客户端继续。"
      return failure(error)
    }
    outbox.track(id, { ...pending, uncertain: true })
  }
  return ""
}
