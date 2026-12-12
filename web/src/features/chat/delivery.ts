import { ApiError, failure } from "@/api/client"
import { readReply } from "@/api/stream"
import type { Session } from "@/api/types"
import type { Repository } from "@/features/sessions/repository"
import { rememberSession } from "@/features/sessions/catalog"
import type { Outbox } from "./outbox"

export type LiveEvent =
  { type: "start"; prompt: string } | { type: "delta"; answer: string } | { type: "end" }

interface Delivery {
  session: Session
  text: string
  outbox: Outbox
  repo: Repository
  signal: AbortSignal
}

// Submit once. A created native ID is authoritative even if the first turn
// fails later. Switch the retry target before reading any subsequent events.
export async function sendMessage(
  { session, text, outbox, repo, signal }: Delivery,
  live: (event: LiveEvent) => void,
  select: (current: Session) => void,
): Promise<string> {
  const projectId = session.projectId
  const data = outbox.prepare(session, text)
  live({ type: "start", prompt: text })
  try {
    const response = await repo.api.send(session, data, signal)
    signal.throwIfAborted()
    const result = await readReply(
      response,
      session,
      {
        update(answer) {
          if (!signal.aborted) live({ type: "delta", answer })
        },
        created(event) {
          signal.throwIfAborted()
          if (
            !session.projectId ||
            !event.sessionId ||
            event.cwd !== session.cwd ||
            repo.listing.sessions.some((s) => s.id === event.sessionId)
          )
            throw new Error("新会话信息不匹配，请刷新列表核对。")
          outbox.set(session.id)
          session = {
            id: event.sessionId,
            title: text.trim().split("\n")[0].slice(0, 80),
            agent: session.agent,
            cwd: event.cwd,
            updatedAt: Math.floor(Date.now() / 1000),
            model: event.model,
            reasoningEffort: event.reasoningEffort,
          }
          if (session.agent === "dsh" && event.requestId) data.requestId = event.requestId
          outbox.set(session.id, {
            text,
            retry: data.requestId ? { text, requestId: data.requestId } : undefined,
          })
          repo.updateSession(session, true)
          rememberSession(session)
          select(session)
          return session
        },
        accepted(event) {
          signal.throwIfAborted()
          const cwd = event.cwd || session.cwd
          const model = session.agent === "codex" && event.model
          if (cwd === session.cwd && !model) return
          // DSH omits originalCwd in the list when it equals the current cwd.
          const original = session.originalCwd || session.cwd
          session = { ...session, cwd }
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
    repo.submitted(session, result.turnId, data, result.text)
    outbox.set(session.id)
    return ""
  } catch (error) {
    if (signal.aborted && signal.reason?.name !== "TimeoutError") return ""
    if (error instanceof ApiError && data.requestId && data.requestId === error.finishedRequest)
      outbox.set(session.id, { text })
    if (session.projectId && !(error instanceof ApiError && error.status && error.status < 500))
      return "未能确认新会话是否已创建，请先刷新会话列表核对，避免重复创建。"
    if (!projectId && session.agent === "codex" && error instanceof ApiError && error.offer) {
      outbox.set(session.id, { text, offer: error.offer })
      return ""
    }
    return failure(signal.reason || error)
  } finally {
    live({ type: "end" })
  }
}

export async function enqueue({ session, text, outbox, repo, signal }: Delivery, requestId: string) {
  const { id } = session
  const pending = { text, requestId, until: Date.now() + 120000 }
  try {
    await repo.api.enqueue(id, { text, requestId }, signal)
    outbox.set(id)
    outbox.track(id, pending)
  } catch (error) {
    if (signal.aborted && signal.reason?.name !== "TimeoutError") return ""
    outbox.set(id, { text })
    if (error instanceof ApiError) {
      if (error.status === 409) return "排队确认已失效或已使用，请先在原会话核对。"
      if (error.status === 501) return "此版本的 Codex 不支持排队，请在原客户端继续。"
      if (error.status && error.status < 500) return failure(error)
    }
    outbox.track(id, { ...pending, uncertain: true })
  }
  return ""
}
