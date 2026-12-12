import { Fragment } from "react"
import { Dialog } from "@/components/ui/dialog"
import { useView } from "@/app/context"
import { agentName } from "./catalog"

export function Details({ close }: { close: () => void }) {
  const current = useView((s) => s.current)
  const connected = useView((s) => s.connected)
  if (!current) return null
  const codex = current.agent === "codex" && !current.projectId
  const fields = [
    ["会话", current.title],
    ["助手", agentName(current)],
    ["工作目录", current.cwd],
    ["模型", codex && (current.model || "未知")],
    ["推理强度", codex && (current.reasoningEffort || "未知")],
    ["模型供应商", current.modelProvider],
    ["创建目录", current.originalCwd],
    ["会话 ID", connected && !current.projectId && current.id],
    ["最近更新", current.updatedAt ? new Date(current.updatedAt * 1000).toLocaleString("zh-CN") : null],
  ] as const
  return (
    <Dialog title={connected ? "会话详情" : "示例会话详情"} onDismiss={close}>
      <dl>
        {fields.map(([label, value]) =>
          value ? (
            <Fragment key={label}>
              <dt>{label}</dt>
              <dd>{value}</dd>
            </Fragment>
          ) : null,
        )}
      </dl>
    </Dialog>
  )
}
