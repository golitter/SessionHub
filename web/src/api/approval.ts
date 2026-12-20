import type { ApprovalRequest, ReplyEvent, Session } from "./types"

type Listener = (request?: ApprovalRequest) => void

// One stream owns one accepted turn. Never infer authority from a prompt,
// history, or a request ID first supplied by an approval event.
export function approvalStream(listener?: Listener) {
  const seen = new Set<string>()
  let owner: ReplyEvent | undefined
  let pending: string | undefined

  function clear() {
    if (pending) listener?.()
    pending = undefined
  }

  function accept(event: ReplyEvent, session: Session, submitted?: string) {
    if (owner) throw new Error("收到重复的发送确认，已停止读取")
    const { turnId, requestId } = event
    const valid =
      session.agent === "codex"
        ? typeof turnId === "string" && turnId.trim() && requestId === undefined
        : typeof requestId === "string" &&
          requestId.trim() &&
          requestId === submitted &&
          turnId === undefined
    if (
      valid &&
      event.sessionId === session.id &&
      (event.proxyId === undefined || event.proxyId === session.proxyId)
    )
      owner = event
  }

  function receive(event: ReplyEvent, session: Session) {
    const { approvalToken, approval, sessionId, turnId, requestId } = event
    if (
      !listener ||
      !sessionId ||
      !owns(event, session) ||
      typeof approvalToken !== "string" ||
      !/^[a-f0-9]{64}$/.test(approvalToken)
    )
      throw new Error("审批请求与当前发送不匹配，已停止读取")
    if (event.type === "approval.resolved") {
      seen.add(approvalToken)
      if (pending === approvalToken) clear()
      return
    }
    if (seen.has(approvalToken)) return
    if (
      pending ||
      !approval ||
      !["file", "command", "permissions"].includes(approval.kind) ||
      typeof approval.title !== "string" ||
      !approval.title.trim() ||
      typeof approval.detail !== "string" ||
      !approval.detail.trim() ||
      typeof approval.cwd !== "string" ||
      typeof approval.reason !== "string" ||
      approval.allowTurn !== (approval.kind === "permissions") ||
      (approval.allowTurn && session.agent !== "codex") ||
      !Number.isInteger(approval.timeoutSeconds) ||
      approval.timeoutSeconds < 1 ||
      approval.timeoutSeconds > 90
    )
      throw new Error("审批请求无效，已停止读取")
    seen.add(approvalToken)
    pending = approvalToken
    listener({
      sessionId,
      turnId,
      requestId,
      approvalToken,
      approval,
      // Codex permission grants last for this turn, never for a single action.
      allowOnce: !approval.allowTurn,
      expiresAt: Date.now() + approval.timeoutSeconds * 1000,
    })
  }

  function owns(event: ReplyEvent, session: Session) {
    return (
      !!owner &&
      event.sessionId === session.id &&
      event.turnId === owner.turnId &&
      event.requestId === owner.requestId &&
      (event.proxyId === undefined || event.proxyId === session.proxyId)
    )
  }
  return { accept, receive, clear, owns }
}
