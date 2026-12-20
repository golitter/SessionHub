import type { ProxyStatus, RunStatus, Session } from "@/api/types"
import type { Pending } from "@/features/chat/outbox"
import { missingOutcome, type Timeline } from "@/features/chat/timeline"
import { statusFor } from "@/features/sessions/catalog"

type Badge = Exclude<RunStatus, "idle"> | "sending" | "stopping" | "unconfirmed"

export const badgeLabels: Record<Badge, string> = {
  running: "运行中",
  approval: "等待审批",
  waiting: "待回答",
  queued: "排队中",
  failed: "执行失败",
  stopped: "已停止",
  sending: "提交中",
  stopping: "停止中",
  unconfirmed: "待核对",
}

interface View {
  current?: Session
  connected: boolean
  missing: boolean
  listError: string
  sending?: "send" | "queue"
  recoveredAt?: number
  acceptedAt?: number
  stop?: { pending: boolean }
  approval?: { status?: string }
  history: "ready" | "loading" | "failed"
}

export function rowStatus(
  session: Session,
  view: View,
  proxies: ProxyStatus[] | undefined,
  queued: Pick<Pending, "started" | "uncertain" | "until"> | undefined,
  timeline: Timeline,
): Badge | undefined {
  const selected = view.current?.id === session.id
  if (!view.connected || (selected && view.missing)) return
  const proxy = statusFor(session, proxies)
  if (session.proxyId && (!proxy?.online || proxy.error)) return

  if (selected && view.sending) {
    if (view.stop?.pending) return "stopping"
    if (view.approval && !view.approval.status) return "approval"
    return view.acceptedAt != null || view.stop || view.approval ? "running" : "sending"
  }
  if (session.projectId || view.listError) return

  const native = session.runStatus
  // Local completion may arrive while the last polled approval is still cached.
  const history = selected && view.history === "ready"
  const local = history ? timeline.local.at(-1)?.turn : undefined
  if (!local && (native === "approval" || native === "waiting")) return native
  if (selected && view.recoveredAt != null) return "running"
  if (queued) {
    if (queued.until <= Date.now() || queued.uncertain) return "unconfirmed"
    return queued.started ? "running" : "queued"
  }
  if (!local && native) {
    if (native !== "idle" && Object.hasOwn(badgeLabels, native)) return native
    return
  }
  if (!history) return
  const turn = local ?? timeline.turns[0]
  if (turn?.status === "inProgress") return "running"
  if (turn?.status === "failed" || turn?.status === "error") return "failed"
  if (turn?.status === "aborted" || (turn?.status === "interrupted" && !missingOutcome(session, turn)))
    return "stopped"
}
