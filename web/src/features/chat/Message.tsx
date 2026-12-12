import { memo } from "react"
import { CodeXml, Terminal, UserRound } from "lucide-react"
import type { Session, Turn } from "@/api/types"
import { agentName } from "@/features/sessions/catalog"
import { missingOutcome } from "./timeline"
import { CopyButton } from "./CopyButton"
import { Markdown } from "./Markdown"

export function Question({ text }: { text: string }) {
  return (
    <div className="message user">
      <span className="avatar">
        <UserRound />
      </span>
      <div className="content">{text}</div>
    </div>
  )
}

export function Answer({
  session,
  text,
  streaming = false,
  time,
}: {
  session: Session
  text: string
  streaming?: boolean
  time?: string
}) {
  return (
    <div className={"message " + session.agent}>
      <span className="avatar">{session.agent === "dsh" ? <CodeXml /> : <Terminal />}</span>
      <div className="answer">
        <div className="speaker">
          {agentName(session)}
          {time && <small>{time}</small>}
        </div>
        {streaming ? (
          <div className={text ? "content" : "content thinking"}>{text || "正在回复…"}</div>
        ) : (
          <>
            <Markdown text={text} />
            <CopyButton text={text} />
          </>
        )}
      </div>
    </div>
  )
}

export const HistoryTurn = memo(function HistoryTurn({
  session,
  turn,
}: {
  session: Session
  turn: Turn
}) {
  const status = turn.status === "inProgress" ? "本轮尚未结束" : "本轮未完成"
  return (
    <>
      {turn.items?.map((item, index) => {
        if (item.type === "userMessage") {
          const text = item.content
            ?.filter((b) => b.type === "text")
            .map((b) => b.text)
            .join("\n")
          return <Question key={index} text={text || "非文本消息"} />
        }
        return item.type === "agentMessage" && item.text ? (
          <Answer key={index} session={session} text={item.text} />
        ) : null
      })}
      {missingOutcome(session, turn) ? (
        <div className="thinking">尚未收到本轮的结束记录</div>
      ) : (
        turn.status &&
        turn.status !== "completed" && (
          <div className="failed">
            {[status, turn.errorCode || turn.error?.message].filter(Boolean).join(" · ")}
          </div>
        )
      )}
    </>
  )
})
