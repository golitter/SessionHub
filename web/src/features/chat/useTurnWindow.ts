import { useLayoutEffect, useMemo, useRef, useState } from "react"
import type { Cursor, Turn } from "@/api/types"

const overscan = 4
const tailDistance = 80
const loadDistance = 160

interface Layout {
  scope: string
  keys: string[]
  heights: Map<string, number>
  offsets: number[]
  gap: number
  origin: number
  top: number
  bottom: number
}

interface WindowRange {
  first?: string
  count: number
  away: boolean
}

// Each offset includes the gap before that turn. The final sentinel makes
// both spacers simple differences, even when only one turn is mounted.
function offsetsFor(keys: string[], heights: Map<string, number>, gap: number) {
  const offsets = [0]
  for (const key of keys) offsets.push(offsets[offsets.length - 1] + (heights.get(key) ?? 220) + gap)
  return offsets
}

function indexAt(layout: Layout, top: number) {
  let low = 0
  let high = layout.keys.length
  while (low + 1 < high) {
    const mid = (low + high) >> 1
    if (layout.origin + layout.offsets[mid] <= top) low = mid
    else high = mid
  }
  return low
}

function rangeAt(layout: Layout, height: number) {
  const { top, bottom, keys } = layout
  const start = Math.max(0, indexAt(layout, top) - overscan)
  const end = Math.min(keys.length, indexAt(layout, top + height) + overscan + 1)
  return { first: keys[start], count: end - start, away: bottom - top >= tailDistance }
}

interface Options {
  scope: string
  turns: Turn[]
  preview: boolean
  cursor: Cursor
  busy: boolean
  load: () => void
}

export function useTurnWindow({ scope, turns, preview, cursor, busy, load }: Options) {
  const scroll = useRef<HTMLDivElement>(null)
  const list = useRef<HTMLDivElement>(null)
  const layout = useRef<Layout>(undefined)
  // Remember a native turn and its relative position, never the transcript.
  const bookmarks = useRef(new Map<string, { key: string; delta: number }>())
  const [range, setRange] = useState<WindowRange>({ away: false, count: 0 })
  const previous = useRef(range)
  const timer = useRef<number>(undefined)
  const attempted = useRef(false)

  // Retain the first mounted key across prepends. Keep a count instead of
  // an end key so inserts in the middle cannot expand the window unboundedly.
  const { keys, indices } = useMemo(() => {
    const keys = turns.map((turn, i) => (turn.id ? "id:" + turn.id : "anonymous:" + (turns.length - i)))
    return { keys, indices: new Map(keys.map((key, i) => [key, i])) }
  }, [turns])
  const first = indices.get(range.first ?? "")
  const small = keys.length <= 20
  const start = small ? 0 : (first ?? Math.max(0, keys.length - 12))
  const end = small || first === undefined ? keys.length : Math.min(keys.length, start + range.count)

  function updateRange(box: HTMLElement, current: Layout) {
    const next = rangeAt(current, box.clientHeight)
    const old = previous.current
    if (old.first === next.first && old.count === next.count && old.away === next.away) return
    previous.current = next
    setRange(next)
  }

  useLayoutEffect(() => {
    const box = scroll.current!
    const rows = list.current
    function measure() {
      const prior = layout.current
      if (prior && prior.scope !== scope && prior.keys.length) {
        const saved = bookmarks.current
        saved.delete(prior.scope)
        const i = indexAt(prior, prior.top + 64)
        if (prior.bottom - prior.top >= tailDistance && prior.keys[i].startsWith("id:")) {
          saved.set(prior.scope, {
            key: prior.keys[i],
            delta: prior.top - prior.origin - prior.offsets[i],
          })
          if (saved.size > 50) saved.delete(saved.keys().next().value!)
        }
      }
      const old = prior?.scope === scope ? prior : undefined
      const heights = old?.heights ?? new Map<string, number>()
      if (old && old.keys !== keys) {
        for (const key of heights.keys()) if (!indices.has(key)) heights.delete(key)
      }
      const gap = rows ? parseFloat(getComputedStyle(rows).rowGap) : 0
      let changed = old?.keys !== keys || old.gap !== gap
      if (rows) {
        for (const [i, row] of Array.from(rows.children).entries()) {
          const height = row.getBoundingClientRect().height
          const key = keys[start + i]
          if (height !== heights.get(key)) {
            changed = true
            heights.set(key, height)
          }
        }
      }
      // Read the live position, not just the last scroll event. A history
      // response can arrive after a wheel movement but before that event.
      const actual = box.scrollTop
      // Removing rows can clamp scrollTop before the replacement spacers
      // are sized. Keep the pre-commit position in that case.
      const clamped = old && actual < old.top && actual >= box.scrollHeight - box.clientHeight - 1
      const top = clamped ? old.top : actual
      const origin = rows
        ? rows.getBoundingClientRect().top - box.getBoundingClientRect().top + actual
        : 0
      const offsets = !changed && old ? old.offsets : offsetsFor(keys, heights, gap)
      if (rows) {
        rows.style.paddingTop = offsets[start] + "px"
        rows.style.paddingBottom = offsets[keys.length] - offsets[end] + "px"
      }
      const bottom = box.scrollHeight - box.clientHeight
      if (!old || (!old.keys.length && keys.length)) {
        const mark = bookmarks.current.get(scope)
        const index = mark && indices.get(mark.key)
        box.scrollTop = preview
          ? 0
          : mark && index !== undefined
            ? origin + offsets[index] + mark.delta
            : bottom
        if (keys.length) bookmarks.current.delete(scope)
      } else if (!preview && old.bottom - top < tailDistance && (bottom !== old.bottom || clamped)) {
        box.scrollTop = bottom
      } else if (old.keys.length && (changed || clamped || origin !== old.origin)) {
        // Anchor just inside the viewport so a gap or the copy control of
        // the preceding answer doesn't become the reader's anchor.
        const i = indexAt(old, top + 64)
        const j = indices.get(old.keys[i])
        if (j !== undefined) box.scrollTop = top + origin + offsets[j] - old.origin - old.offsets[i]
      }
      const current = { scope, keys, heights, offsets, gap, origin, top: box.scrollTop, bottom }
      layout.current = current
      updateRange(box, current)
    }

    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(box)
    observer.observe(box.firstElementChild!) // Includes the live reply and pagination button.
    if (rows) for (const row of rows.children) observer.observe(row)
    return () => observer.disconnect()
  }, [scope, keys, indices, start, end, preview])

  useLayoutEffect(() => {
    // One automatic attempt per page. A failure or repeated cursor leaves
    // the button available without starting a retry loop.
    attempted.current = false
  }, [scope, cursor])
  useLayoutEffect(() => () => clearTimeout(timer.current), [scope, cursor, busy])

  function loadOlder() {
    clearTimeout(timer.current)
    if (!cursor || busy) return
    attempted.current = true
    load()
  }

  function onScroll() {
    const box = scroll.current!
    const current = layout.current
    if (!current) return
    const upward = box.scrollTop < current.top
    current.top = box.scrollTop
    updateRange(box, current)

    if (current.top > loadDistance) clearTimeout(timer.current)
    else if (upward && cursor && !busy && !attempted.current) {
      clearTimeout(timer.current)
      timer.current = window.setTimeout(loadOlder, 160)
    }
  }

  function jump() {
    const box = scroll.current!
    box.scrollTop = box.scrollHeight
    onScroll()
  }

  return { scroll, list, keys, start, end, away: range.away, onScroll, jump, loadOlder }
}
