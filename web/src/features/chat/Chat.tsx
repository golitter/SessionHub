import { useLayoutEffect, useMemo, useRef, type RefObject } from "react"
import { useWorkspace, useView, useTimeline } from "@/app/context"
import { Button } from "@/components/ui/button"
import { examples } from "@/features/projects/examples"
import { Question, Answer, HistoryTurn } from "./Message"
import { CopyFeedback } from "./CopyButton"
import { Composer } from "./Composer"
import { Welcome } from "./Welcome"
import { useStream } from "./useStream"
import { visibleTurn, type Timeline } from "./timeline"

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
  const scroll = useRef<HTMLDivElement>(null)
  const previousBottom = useRef(0)
  const older = useRef<{ before: Timeline; height: number }>(undefined)

  async function loadOlder() {
    const box = scroll.current!
    const anchor = { before: timeline, height: box.scrollHeight }
    older.current = anchor
    const loaded = await workspace.loadHistory("older")
    // A later sync appends new messages; only a successful prepend may
    // compensate for the change in height above the reader.
    if (!loaded && older.current === anchor) older.current = undefined
  }

  useLayoutEffect(() => {
    // A project may be chosen before this chunk loads. Do not steal focus
    // if the user has moved to search or another control in the meantime.
    const field = input.current
    if (current?.projectId && field?.closest("main") === document.activeElement) field?.focus()
  }, [current?.projectId, input])
  useLayoutEffect(() => {
    previousBottom.current = 0
    older.current = undefined
  }, [current?.id, current?.agent])
  useLayoutEffect(() => {
    const box = scroll.current!
    const anchor = older.current
    // The browser updates scrollTop before dispatching a scroll event. Check
    // the live position against the old bottom before following a new reply.
    if (anchor && anchor.before !== timeline) {
      box.scrollTop += box.scrollHeight - anchor.height
      older.current = undefined
    } else if (!anchor && previousBottom.current - box.scrollTop < 80) {
      box.scrollTop = example ? 0 : box.scrollHeight
    }
    previousBottom.current = box.scrollHeight - box.clientHeight
  }, [example, timeline, history, live])

  const turns = useMemo(
    () =>
      [
        ...timeline.turns.slice().reverse(),
        ...timeline.replays.slice().reverse(),
        ...timeline.local.map((l) => l.turn),
      ].filter(visibleTurn),
    [timeline],
  )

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
    if (!turns.length && !live) return <p>暂无文字消息</p>
    const lastSent = timeline.local.at(-1)?.turn ?? (timeline.replacingLatest && timeline.turns[0])
    return turns.map((turn, i) => (
      <HistoryTurn
        key={turn.id || "unknown:" + i}
        session={current}
        turn={turn}
        justSent={!live && lastSent === turn}
      />
    ))
  }

  return (
    <CopyFeedback>
      <div
        id="scroll"
        ref={scroll}
        onScroll={(event) => {
          const box = event.currentTarget
          previousBottom.current = box.scrollHeight - box.clientHeight
        }}
      >
        <div className="column">
          <Button
            id="older"
            variant="plain"
            disabled={reading || !!sending}
            onClick={loadOlder}
            hidden={history !== "ready" || !timeline.nextCursor}
          >
            加载更早的消息
          </Button>
          <div id="log" role="log" aria-label="对话内容" aria-live="polite">
            {transcript()}
            {current && live && (
              <>
                <Question text={live.prompt} />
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
      <Composer
        input={input}
        submit={async () => {
          previousBottom.current = 0
          await send()
          if (!mobile) input.current?.focus()
        }}
      />
    </CopyFeedback>
  )
}
