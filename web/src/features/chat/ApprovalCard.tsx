import { useEffect, useState } from "react"
import type { ApprovalRequest } from "@/api/types"
import { useWorkspace, useView } from "@/app/context"
import { Button } from "@/components/ui/button"
import "./approval.css"

const risks = {
  command: "执行命令可能修改系统或传输数据。",
  file: "文件更改可能覆盖或删除内容。",
  permissions: "授予额外权限会扩大助手的访问范围。",
}

// Keep untrusted command text literal, including invisible direction changes.
function literal(text: string) {
  return text.replace(/[\p{Cc}\p{Cf}]/gu, (char) =>
    char === "\n" || char === "\t" ? char : "\\u{" + char.codePointAt(0)!.toString(16) + "}",
  )
}

function Countdown({ expiresAt, expire }: { expiresAt: number; expire: () => void }) {
  const [seconds, setSeconds] = useState(() => Math.ceil((expiresAt - Date.now()) / 1000))
  useEffect(() => {
    const timer = setInterval(() => {
      const remaining = Math.ceil((expiresAt - Date.now()) / 1000)
      if (remaining <= 0) expire()
      else setSeconds(remaining)
    }, 500)
    return () => clearInterval(timer)
  }, [expiresAt, expire])
  return <span className="tabular-nums">{Math.max(0, seconds)} 秒后自动拒绝</span>
}

export function ApprovalCard({ request, status }: { request: ApprovalRequest; status?: string }) {
  const workspace = useWorkspace()
  const stopping = useView((s) => s.stop?.pending)
  const { approval, expiresAt } = request
  const [expired, setExpired] = useState(false)
  const [ready, setReady] = useState(false)
  // A quick second tap on the previous card must not grant the next prompt.
  useEffect(() => {
    const timer = setTimeout(() => setReady(true), 350)
    return () => clearTimeout(timer)
  }, [])
  const state = stopping ? "正在停止生成" : status || (expired ? "审批已超时" : "")
  return (
    <section className="column" id="approval" aria-label="操作审批">
      <div className="approval-heading">
        <strong role="alert">需要审批</strong>
        {state ? (
          <span role="status">{state}</span>
        ) : (
          <Countdown expiresAt={expiresAt} expire={() => setExpired(true)} />
        )}
      </div>
      <div className="approval-details" tabIndex={0} role="region" aria-label="审批详情">
        <strong>{literal(approval.title)}</strong>
        {approval.cwd && <p>工作目录 {literal(approval.cwd)}</p>}
        {approval.reason && <p>申请原因 {literal(approval.reason)}</p>}
        <pre dir="ltr">{literal(approval.detail)}</pre>
      </div>
      <p className="approval-risk">
        {risks[approval.kind]}
        {approval.allowTurn && "选择本轮允许后，授权持续到本轮结束。"}
      </p>
      <div className="approval-actions">
        <Button
          variant="ghost"
          disabled={!!state}
          onClick={() => void workspace.decide(request, "decline")}
        >
          拒绝
        </Button>
        {approval.allowTurn && (
          <Button
            variant="ghost"
            disabled={!!state || !ready}
            onClick={() => void workspace.decide(request, "turn")}
          >
            本轮允许
          </Button>
        )}
        {request.allowOnce && (
          <Button disabled={!!state || !ready} onClick={() => void workspace.decide(request, "accept")}>
            允许一次
          </Button>
        )}
      </div>
    </section>
  )
}
