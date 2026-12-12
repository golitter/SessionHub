import { Fragment } from "react"
import { Dialog } from "@/components/ui/dialog"
import { useView } from "@/app/context"
import { agentName } from "./catalog"

export function Details({ close }: { close: () => void }) {
  const current = useView((s) => s.current)
  const connected = useView((s) => s.connected)
  if (!current) return null
  const codex = current.agent === "codex"
  const unknown = codex ? "未知" : undefined
  const fields = [
    ["会话", current.title],
    ["代理", current.proxyName],
    ["代理 ID", current.proxyId],
    ["助手", agentName(current)],
    ["工作目录", current.cwd],
    [codex ? "模型" : "上次使用的模型", !current.projectId && (current.model || unknown)],
    [codex ? "推理强度" : "上次推理强度", !current.projectId && (current.reasoningEffort || unknown)],
    ["模型供应商", current.modelProvider],
    ["创建目录", current.originalCwd],
    ["项目 ID", !current.independent && current.projectId && current.nativeId],
    ["会话 ID", connected && !current.projectId && (current.nativeId || current.id)],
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
