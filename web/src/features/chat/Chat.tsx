import { useLayoutEffect, useMemo, type RefObject } from "react"
import { ArrowDown } from "lucide-react"
import { useWorkspace, useView, useTimeline } from "@/app/context"
import { Button, IconButton } from "@/components/ui/button"
import { examples } from "@/features/projects/examples"
import { Question, Answer, HistoryTurn } from "./Message"
import { CopyFeedback } from "./CopyButton"
import { Composer } from "./Composer"
import { Welcome } from "./Welcome"
import { useStream } from "./useStream"
import { visibleTurn } from "./timeline"
import { useTurnWindow } from "./useTurnWindow"
import "./turnWindow.css"

interface Props {
  choose: () => void
  input: RefObject<HTMLTextAreaElement | null>
  mobile: boolean
}

export default function Chat({ choose, input, mobile }: Props) {
  const workspace = useWorkspace()
  const { current, history, reading, sending } = useView((s) => s)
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
  const viewport = useTurnWindow({
    scope: JSON.stringify([current?.proxyId, current?.agent, current?.id]),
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
                <Answer
                  session={current}
                  text={live.answer}
                  streaming
                  progress={live.answer ? "生成中" : live.accepted ? "已接受" : "发送中"}
                />
              </>
            )}
          </div>
        </div>
      </div>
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
