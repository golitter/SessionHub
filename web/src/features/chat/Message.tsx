import { useQuery } from "@tanstack/react-query"
import { useWorkspace } from "@/app/context"
import { withReadBudget } from "@/lib/deadlines"
import { ActivityLog, Elapsed } from "./ActivityLog"
import { memo, Fragment } from "react"
import { UserRound } from "lucide-react"
import type { ImagePage, Session, Turn } from "@/api/types"
import { AgentLogo } from "@/components/AgentLogo"
import { agentName } from "@/features/sessions/catalog"
import { missingOutcome } from "./timeline"
import { CopyButton } from "./CopyButton"
import { ImageStrip } from "./ImageAttachments"
import { MAX_IMAGE_BYTES } from "./images"
import { OutputCards, ReplyMarkdown } from "./OutputDocuments"

function canPreview(url: string | undefined): url is string {
  // History may contain references to files or remote images. Never load those URLs.
  return (
    !!url &&
    url.length <= Math.ceil(MAX_IMAGE_BYTES / 3) * 4 + 24 &&
    /^data:image\/(?:png|jpeg|webp);base64,[a-zA-Z0-9+/]+={0,2}$/.test(url)
  )
}

interface ImageSource {
  session: Session
  page: ImagePage
  turnId: string
  requestId?: string
  clientId?: string
  userIndex: number
  count: number
}

function DeferredImages({ session, page, turnId, requestId, clientId, userIndex, count }: ImageSource) {
  const { api } = useWorkspace().repo
  const result = useQuery({
    queryKey: [...api.historyKey(session), "images", page],
    staleTime: Infinity,
    queryFn: ({ signal }) =>
      withReadBudget(signal, 60000, async (child) => {
        const history = await api.history(session.id, child, page.cursor, page.limit, false, "images")
        // A desktop append can move a page boundary. Match by native turn ID,
        // then user message position, never by the turn's position in the page.
        return history.turns.map((t) => ({
          id: t.id,
          users: t.items
            ?.filter((item) => item.type === "userMessage")
            .map((item) => ({
              requestId: item.requestId,
              clientId: item.clientId,
              urls: item.content
                ?.filter((part) => part.type === "image")
                .map((part) => (canPreview(part.url) ? part.url : undefined)),
            })),
        }))
      }),
  })
  const user = result.data?.find((t) => t.id === turnId)?.users?.[userIndex]
  const images =
    user && user.clientId === clientId && user.requestId === requestId ? user.urls : undefined
  if (result.isFetching && !images)
    return (
      <div className="image-status flex min-h-[72px] items-center" role="status">
        图片加载中…
      </div>
    )
  if (!images || images.length !== count || !images.some(Boolean))
    return (
      <div className="image-status">
        图片无法预览{" "}
        <button type="button" className="underline" onClick={() => void result.refetch()}>
          重新加载图片
        </button>
      </div>
    )
  return <Previews images={images} />
}

function Previews({ images }: { images: readonly (string | undefined)[] }) {
  const previews = images.filter(canPreview)
  return (
    <>
      {previews.length > 0 && <ImageStrip images={previews} />}
      {previews.length !== images.length && (
        <div className="image-status">{previews.length ? "部分图片无法预览" : "图片无法预览"}</div>
      )}
    </>
  )
}

export const Question = memo(function Question({
  text,
  images = [],
  source,
}: {
  text: string
  images?: readonly (string | undefined)[]
  source?: ImageSource
}) {
  return (
    <div className="message user">
      <span className="avatar">
        <UserRound />
      </span>
      <div className="content">
        {source ? <DeferredImages {...source} /> : <Previews images={images} />}
        {text}
      </div>
    </div>
  )
})

export function Answer({
  session,
  text,
  files,
  streaming = false,
  acceptedAt,
  progress,
  time,
}: {
  session: Session
  text: string
  files?: Turn["files"]
  streaming?: boolean
  acceptedAt?: number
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
          {acceptedAt != null && <Elapsed start={acceptedAt} />}
          {time && <small>{time}</small>}
          {progress && <small role="status">{progress}</small>}
        </div>
        {streaming ? (
          <div className={text ? "content" : "content thinking"}>
            {text || (session.agent === "dsh" ? "等待 DSH 返回完整回复…" : "正在回复…")}
          </div>
        ) : (
          <>
            <ReplyMarkdown text={text} files={files} />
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
  const firstReply = turn.items?.findIndex((item) => item.type === "agentMessage" && item.text) ?? -1
  let userIndex = -1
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
          userIndex++
          const text = item.content
            ?.filter((b) => b.type === "text")
            .map((b) => b.text)
            .join("\n")
          const images = item.content?.filter((b) => b.type === "image").map((b) => b.url)
          return (
            <Question
              key={index}
              text={text || (images?.length ? "" : "非文本消息")}
              images={images}
              source={
                turn.imagePage && turn.id && images?.length
                  ? {
                      session,
                      page: turn.imagePage,
                      turnId: turn.id,
                      userIndex,
                      requestId: item.requestId,
                      clientId: item.clientId,
                      count: images.length,
                    }
                  : undefined
              }
            />
          )
        }
        return item.type === "agentMessage" && item.text ? (
          <Fragment key={index}>
            {index === firstReply && <ActivityLog items={turn.activities} />}
            <Answer
              session={session}
              text={item.text}
              files={turn.files}
              progress={
                justSent && turn.status === "completed" && item === turn.items?.at(-1)
                  ? "已完成"
                  : undefined
              }
            />
          </Fragment>
        ) : null
      })}
      {firstReply < 0 && <ActivityLog items={turn.activities} />}
      {turn.files?.length ? <OutputCards files={turn.files} /> : null}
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
