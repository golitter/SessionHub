import { useLayoutEffect, useMemo, type RefObject } from "react"
import { ArrowDown } from "lucide-react"
import type { ImageUploadProgress } from "@/api/client"
import { useWorkspace, useView, useTimeline } from "@/app/context"
import { Button, IconButton } from "@/components/ui/button"
import { examples } from "@/features/projects/examples"
import { ActivityLog } from "./ActivityLog"
import { Question, Answer, HistoryTurn } from "./Message"
import { CopyFeedback } from "./CopyButton"
import { Composer } from "./Composer"
import { ApprovalCard } from "./ApprovalCard"
import { Welcome } from "./Welcome"
import { useStream } from "./useStream"
import { visibleTurn } from "./timeline"
import { useTurnWindow } from "./useTurnWindow"
import { OutputDocuments } from "./OutputDocuments"
import "./turnWindow.css"

interface Props {
  choose: () => void
  input: RefObject<HTMLTextAreaElement | null>
  mobile: boolean
}

function byteSize(bytes: number) {
  if (bytes < 1024) return bytes + " B"
  if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + " KiB"
  return (bytes / (1024 * 1024)).toFixed(2) + " MiB"
}

function UploadStatus({ image, count, uploadedBytes, totalBytes }: ImageUploadProgress) {
  if (uploadedBytes === totalBytes)
    return (
      <p className="thinking" role="status">
        图片上传完成，正在提交…
      </p>
    )
  const percent = Math.floor((uploadedBytes * 100) / totalBytes)
  return (
    <div className="thinking w-full max-w-sm" role="status">
      <div className="flex flex-wrap justify-between gap-x-3 tabular-nums">
        <span>
          正在上传图片 {image}/{count} · {percent}%
        </span>
        <span>
          {byteSize(uploadedBytes)} / {byteSize(totalBytes)}
        </span>
      </div>
      <progress
        aria-label="图片上传总进度"
        className="block h-2 w-full mt-2 accent-(--primary)"
        max={totalBytes}
        value={uploadedBytes}
      />
    </div>
  )
}

export default function Chat({ choose, input, mobile }: Props) {
  const workspace = useWorkspace()
  const { current, history, reading, sending, approval, acceptedAt } = useView((s) => s)
  const timeline = useTimeline(current)
  const example = workspace.preview ? examples.find((s) => s.id === current?.id) : undefined
  const { live, send } = useStream()

  useLayoutEffect(() => {
    // A project may be chosen before this chunk loads. Do not steal focus
    // if the user has moved to search or another control in the meantime.
    const field = input.current
    if (current?.projectId && field?.closest("main") === document.activeElement) field?.focus()
  }, [current?.projectId, input])

  const turns = useMemo(
    () =>
      history !== "ready" || example
        ? []
        : [
            ...timeline.turns.slice().reverse(),
            ...timeline.replays.slice().reverse(),
            ...timeline.local.map((l) => l.turn),
          ].filter(visibleTurn),
    [timeline, history, example],
  )
  const scope = JSON.stringify([current?.proxyId, current?.agent, current?.id])
  const viewport = useTurnWindow({
    scope,
    turns,
    preview: !!example,
    cursor: history === "ready" ? timeline.nextCursor : undefined,
    busy: reading || !!sending,
    load: () => void workspace.loadHistory("older"),
  })

  function transcript() {
    if (!current || current.projectId) return live ? null : <Welcome choose={choose} />
    if (example)
      return (
        <>
          <Question text={example.question} />
          <Answer session={example} text={example.answer} time={example.time} />
        </>
      )
    if (history === "loading") return <p>正在读取会话…</p>
    if (history === "failed")
      return <p>{current.readOnly ? "暂时无法读取子会话历史" : "读取失败，请点击右上角刷新"}</p>
    if (!turns.length) return live ? null : <p>暂无文字消息</p>
    const lastSent = timeline.local.at(-1)?.turn ?? (timeline.replacingLatest && timeline.turns[0])
    return (
      <div className="turn-list" ref={viewport.list}>
        {turns.slice(viewport.start, viewport.end).map((turn, i) => (
          <div className="turn-row" key={viewport.keys[viewport.start + i]}>
            <HistoryTurn session={current} turn={turn} justSent={!live && lastSent === turn} />
          </div>
        ))}
      </div>
    )
  }

  return (
    <CopyFeedback>
      <OutputDocuments key={scope} sessionId={current?.id} mobile={mobile} turns={turns}>
        <div
          id="scroll"
          ref={viewport.scroll}
          onScroll={viewport.onScroll}
          tabIndex={0}
          onKeyDown={(event) => {
            // Browser smooth Home/End scrolling may stop midway when measured
            // row heights change. Jump once, without stealing keys from controls.
            if (
              event.target !== event.currentTarget ||
              event.shiftKey ||
              event.altKey ||
              event.metaKey ||
              event.ctrlKey
            )
              return
            if (event.key === "Home" || event.key === "End") {
              event.preventDefault()
              if (event.key === "End") viewport.jump()
              else event.currentTarget.scrollTop = 0
            }
          }}
        >
          <div className="column">
            <Button
              id="older"
              variant="plain"
              disabled={reading || !!sending}
              onClick={viewport.loadOlder}
              hidden={history !== "ready" || !timeline.nextCursor}
            >
              加载更早的消息
            </Button>
            <div id="log" role="log" aria-label="对话内容" aria-live={viewport.away ? "off" : "polite"}>
              {transcript()}
              {current && live && (
                <>
                  <Question text={live.prompt} images={live.images} />
                  <ActivityLog items={live.activities} />
                  {live.upload ? (
                    <UploadStatus {...live.upload} />
                  ) : (
                    <Answer
                      session={current}
                      text={live.answer}
                      acceptedAt={acceptedAt}
                      streaming
                      progress={live.answer ? "生成中" : live.accepted ? "已接受" : "发送中"}
                    />
                  )}
                </>
              )}
            </div>
          </div>
        </div>
      </OutputDocuments>
      {viewport.away && !example && (
        <div className="jump-anchor">
          <IconButton
            label="回到底部"
            className="jump-bottom"
            onClick={(event) => {
              viewport.jump()
              if (!event.detail) viewport.scroll.current?.focus({ preventScroll: true })
            }}
          >
            <ArrowDown size={20} />
          </IconButton>
        </div>
      )}
      {approval && <ApprovalCard key={approval.request.approvalToken} {...approval} />}
      <Composer
        input={input}
        submit={async () => {
          viewport.jump()
          await send()
          if (!mobile) input.current?.focus()
        }}
      />
    </CopyFeedback>
  )
}
