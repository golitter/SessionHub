import { ApiError } from "./client"
import { approvalStream } from "./approval"
import { activitySummary } from "./activity"
import type { Activity, ApprovalRequest, ReplyEvent, Session } from "./types"

interface Observer {
  heartbeat?(): void
  activity?(value: Activity): void
  approval?(request?: ApprovalRequest): void
  created(event: ReplyEvent): Session
  accepted(event: ReplyEvent): void
  update(text: string): void
}

// A chunk can end inside a JSON line or a UTF-8 character. A completed
// Codex item replaces its deltas. DSH sends only completed items.
export async function readReply(
  response: Response,
  session: Session,
  observer: Observer,
  requestId?: string,
) {
  if (!response.body) throw new Error("回复中断，请刷新对话核对发送结果")
  const reader = response.body.pipeThrough(new TextDecoderStream()).getReader()
  const approvals = approvalStream(observer.approval)
  let submitted = requestId
  let buffer = "",
    partial = "",
    final = ""
  let turnId: string | undefined, terminal: ReplyEvent | undefined
  try {
    for (;;) {
      let chunk
      try {
        chunk = await reader.read()
      } catch (error) {
        // A complete terminal line is authoritative even if EOF is lost.
        if (terminal) break
        throw error
      }
      const { value, done } = chunk
      buffer += value || ""
      const lines = buffer.split("\n")
      buffer = done ? "" : lines.pop()!
      for (const line of lines) {
        if (!line.trim() || terminal) continue
        const event: ReplyEvent = JSON.parse(line)
        if (event.type === "turn.heartbeat") {
          if (approvals.owns(event, session)) observer.heartbeat?.()
          continue
        }
        if (event.type === "turn.activity") {
          if (approvals.owns(event, session)) {
            const summary = activitySummary(event.activity)
            if (summary) observer.activity?.(summary)
          }
          continue
        }
        // DSH supplies a request ID at submission, or at session.created for
        // the first message. Its native turn ID arrives with the result.
        if (event.requestId) {
          if (requestId && requestId !== event.requestId)
            throw new Error("收到其他请求的回复，已停止读取，请刷新对话核对。")
          requestId = event.requestId
        }
        if (session.projectId) {
          if (event.type !== "session.created") throw new Error("未收到新会话 ID，请刷新列表核对。")
          session = observer.created(event)
          submitted = event.requestId
          continue
        }
        if (event.type === "session.created") throw new Error("收到重复的新会话 ID，请刷新列表核对。")
        const params = event.params || {}
        if (
          (event.sessionId && event.sessionId !== session.id) ||
          (params.threadId && params.threadId !== session.id)
        )
          throw new Error("收到其他会话的回复，已停止读取")
        for (const id of [event.turnId, params.turnId, params.turn?.id]) {
          if (!id) continue
          if (turnId && turnId !== id) throw new Error("收到其他轮次的回复，已停止读取")
          turnId = id
        }
        if (event.type === "turn.accepted") {
          approvals.accept(event, session, submitted)
          observer.accepted(event)
          if (approvals.owns(event, session)) observer.heartbeat?.()
        }
        if (event.type === "approval.requested" || event.type === "approval.resolved") {
          approvals.receive(event, session)
          continue
        }
        if (event.type === "turn.error" || event.method === "turn/completed") {
          approvals.clear()
          terminal = event
        }
        if (event.method === "item/agentMessage/delta") {
          partial += params.delta || ""
          observer.update(final + partial)
        }
        if (event.method === "item/completed" && params.item?.type === "agentMessage") {
          final += (params.item.text || partial) + "\n\n"
          partial = ""
          observer.update(final.trimEnd())
        }
      }
      if (done) break
    }
  } finally {
    approvals.clear()
    void reader.cancel().catch(() => {})
    reader.releaseLock()
  }
  if (!terminal) throw new Error("回复中断，请刷新对话核对发送结果")
  if (terminal.type === "turn.error") {
    if (terminal.message?.includes("input-required")) throw new Error("请先在 DSH 中完成回答或审批")
    const failure = new ApiError(terminal.message || terminal.errorCode || "本轮回复失败")
    if (session.agent === "dsh" && terminal.turnId) failure.finishedRequest = terminal.requestId
    throw failure
  }
  const turn = terminal.params?.turn
  if (turn?.status !== "completed") {
    const stopped = session.agent === "codex" && turnId && turn?.status === "interrupted"
    const failure = new ApiError(
      stopped ? "已停止生成" : turn?.error?.message || "本轮未完成，请刷新对话确认",
    )
    if (stopped) failure.interruptedText = (final + partial).trimEnd()
    if (session.agent === "codex" && (turn?.status === "failed" || turn?.status === "interrupted"))
      failure.finishedTurn = turnId
    throw failure
  }
  return { text: (final + partial).trimEnd(), turnId }
}
