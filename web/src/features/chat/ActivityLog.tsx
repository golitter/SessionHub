import { memo, useState, useEffect } from "react"
import { ChevronRight, FileText, Search, Terminal, Wrench } from "lucide-react"
import type { Activity } from "@/api/types"

const icons = { file: FileText, search: Search, command: Terminal, tool: Wrench }
const labels = { running: "执行中", completed: "完成", failed: "失败", stopped: "已停止" }

export function Elapsed({ start }: { start: number }) {
  const [seconds, setSeconds] = useState(() => Math.max(0, Math.floor((Date.now() - start) / 1000)))
  useEffect(() => {
    const timer = setInterval(
      () => setSeconds(Math.max(0, Math.floor((Date.now() - start) / 1000))),
      1000,
    )
    return () => clearInterval(timer)
  }, [start])
  return (
    <small aria-live="off" className="tabular-nums">
      已用 {seconds} 秒
    </small>
  )
}

export const ActivityLog = memo(function ActivityLog({ items }: { items?: Activity[] }) {
  if (!items?.length) return null
  const active = items.findLast((a) => a.status === "running")
  const failures = items.filter((a) => a.status === "failed").length
  return (
    <details className="group text-sm text-(--muted) min-w-0" data-activity="">
      <summary className="flex items-center gap-2 cursor-pointer list-none min-h-9 hover:text-(--accent)">
        <ChevronRight size={16} className="shrink-0 group-open:rotate-90" aria-hidden />
        <span className="shrink-0">操作记录 · {items.length}</span>
        {active && <span className="truncate text-(--accent)">执行中 · {active.label}</span>}
        {!!failures && <span className="shrink-0 text-(--error)">{failures} 项失败</span>}
      </summary>
      <ol className="ml-2 border-l border-(--border) pl-4">
        {items.map((a) => {
          const Icon = icons[a.kind]
          return (
            <li key={a.id} className="flex gap-2 items-center py-1.5">
              <Icon size={15} className="shrink-0" aria-hidden />
              <span className="flex-1 min-w-0 text-(--text)">{a.label}</span>
              {a.durationMs && (
                <span className="tabular-nums">
                  {a.durationMs < 1000 ? a.durationMs + " ms" : (a.durationMs / 1000).toFixed(1) + " s"}
                </span>
              )}
              <span className={a.status === "failed" ? "text-(--error)" : undefined}>
                {labels[a.status]}
              </span>
            </li>
          )
        })}
      </ol>
    </details>
  )
})
