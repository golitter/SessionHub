import { memo } from "react"
import { UserRound } from "lucide-react"
import type { Session, Turn } from "@/api/types"
import { AgentLogo } from "@/components/AgentLogo"
import { agentName } from "@/features/sessions/catalog"
import { missingOutcome } from "./timeline"
import { CopyButton } from "./CopyButton"
import { Markdown } from "./Markdown"
import { ImageStrip } from "./ImageAttachments"
import { MAX_IMAGE_BYTES } from "./images"

function canPreview(url: string | undefined): url is string {
  // History may contain references to files or remote images. Never load those URLs.
  return (
    !!url &&
    url.length <= Math.ceil(MAX_IMAGE_BYTES / 3) * 4 + 24 &&
    /^data:image\/(?:png|jpeg|webp);base64,[a-zA-Z0-9+/]+={0,2}$/.test(url)
  )
}

export const Question = memo(function Question({
  text,
  images = [],
}: {
  text: string
  images?: readonly (string | undefined)[]
}) {
  const previews = images.filter(canPreview)
  return (
    <div className="message user">
      <span className="avatar">
        <UserRound />
      </span>
      <div className="content">
        {previews.length > 0 && <ImageStrip images={previews} />}
        {previews.length !== images.length && (
          <div className="image-status">{previews.length ? "部分图片无法预览" : "图片无法预览"}</div>
        )}
        {text}
      </div>
    </div>
  )
})

export function Answer({
  session,
  text,
  streaming = false,
  progress,
  time,
}: {
  session: Session
  text: string
  streaming?: boolean
  progress?: string
  time?: string
}) {
  return (
    <div className={"message " + session.agent}>
      <span className="avatar">
        <AgentLogo agent={session.agent} className="size-full" />
      </span>
      <div className="answer">
        <div className="speaker">
          {agentName(session)}
          {time && <small>{time}</small>}
          {progress && <small role="status">{progress}</small>}
        </div>
        {streaming ? (
          <div className={text ? "content" : "content thinking"}>
            {text || (session.agent === "dsh" ? "等待 DSH 返回完整回复…" : "正在回复…")}
          </div>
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
  justSent,
}: {
  session: Session
  turn: Turn
  justSent: boolean
}) {
  const status =
    turn.status === "inProgress"
      ? "本轮尚未结束"
      : turn.status === "interrupted" || turn.status === "aborted"
        ? "本轮已停止"
        : "本轮未完成"
  return (
    <>
      {turn.items?.map((item, index) => {
        if (item.type === "userMessage") {
          const text = item.content
            ?.filter((b) => b.type === "text")
            .map((b) => b.text)
            .join("\n")
          const images = item.content?.filter((b) => b.type === "image").map((b) => b.url)
          return (
            <Question key={index} text={text || (images?.length ? "" : "非文本消息")} images={images} />
          )
        }
        return item.type === "agentMessage" && item.text ? (
          <Answer
            key={index}
            session={session}
            text={item.text}
            progress={
              justSent && turn.status === "completed" && item === turn.items?.at(-1)
                ? "已完成"
                : undefined
            }
          />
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
