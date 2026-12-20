import type { Activity } from "./types"

export function activitySummary(value?: Activity): Activity | undefined {
  if (!value) return
  const { id, label, status, kind, durationMs } = value
  if (
    typeof id !== "string" ||
    !/^[a-zA-Z0-9_-]{1,128}$/.test(id) ||
    typeof label !== "string" ||
    !label.trim() ||
    label.length > 160 ||
    /[\p{Cc}\p{Cf}]/u.test(label) ||
    !["command", "file", "tool", "search"].includes(kind) ||
    !["running", "completed", "failed", "stopped"].includes(status)
  )
    return
  return {
    id,
    label,
    status,
    kind,
    ...(durationMs && Number.isSafeInteger(durationMs) && durationMs > 0 ? { durationMs } : {}),
  }
}

export function addActivity(previous: Activity[], next: Activity) {
  const index = previous.findIndex((a) => a.id === next.id)
  if (index < 0) return [...previous.slice(-31), next]
  if (previous[index].status !== "running" && next.status === "running") return previous
  return previous.map((a, i) => (i === index ? next : a))
}

export function historyActivities(values?: Activity[], status?: string) {
  if (!Array.isArray(values)) return
  let result: Activity[] = []
  for (const value of values.slice(-32)) {
    const a = activitySummary(value)
    if (!a) continue
    if (a.status === "running") {
      if (status === "completed") continue
      if (status === "interrupted" || status === "aborted") a.status = "stopped"
      if (status === "failed" || status === "error") a.status = "failed"
    }
    result = addActivity(result, a)
  }
  return result.length ? result : undefined
}
