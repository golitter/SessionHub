import { describe, expect, it } from "vitest"
import type { Session } from "@/api/types"
import { emptyTimeline } from "@/features/chat/timeline"
import { rowStatus } from "./runStatus"

const current: Session = { id: "one", agent: "codex", cwd: "/project", title: "test" }
const view = { current, connected: true, listError: "", missing: false, history: "ready" } as const
const active = { ...emptyTimeline, turns: [{ status: "inProgress" }] }
const pending = { until: Number.MAX_SAFE_INTEGER }

describe("sidebar run status", () => {
  it("isolates background sessions from current activity and ignores offline proxies", () => {
    const session = { ...current, id: "two", agent: "dsh", proxyId: "p", runStatus: "waiting" } as const
    const proxy = { proxyId: "p", name: "remote", agent: "dsh", online: true } as const
    const live = { ...view, sending: "send", approval: {} } as const
    expect(rowStatus(session, live, [proxy], undefined, active)).toBe("waiting")
    expect(rowStatus(session, live, [{ ...proxy, online: false }], undefined, active)).toBeUndefined()
    expect(rowStatus(session, live, [{ ...proxy, error: "timeout" }], undefined, active)).toBeUndefined()
    expect(
      rowStatus({ ...session, runStatus: undefined }, live, [proxy], undefined, active),
    ).toBeUndefined()
  })

  it("prioritizes stop, approval and acceptance over stale list entries", () => {
    const session = { ...current, runStatus: "failed" } as const
    const sending = { ...view, sending: "send" } as const
    const accepted = { ...sending, acceptedAt: 1 }
    const approving = { ...accepted, approval: {} }
    expect(rowStatus(session, sending, undefined, undefined, active)).toBe("sending")
    expect(rowStatus(session, accepted, undefined, undefined, active)).toBe("running")
    expect(rowStatus(session, approving, undefined, undefined, active)).toBe("approval")
    expect(
      rowStatus(session, { ...approving, stop: { pending: true } }, undefined, undefined, active),
    ).toBe("stopping")
    expect(
      rowStatus(session, { ...sending, connected: false }, undefined, undefined, active),
    ).toBeUndefined()
  })

  it("shows queue delivery progress and unknown outcomes", () => {
    expect(rowStatus(current, view, undefined, pending, active)).toBe("queued")
    expect(rowStatus(current, view, undefined, { ...pending, started: true }, active)).toBe("running")
    expect(rowStatus(current, view, undefined, { ...pending, uncertain: true }, active)).toBe(
      "unconfirmed",
    )
    expect(rowStatus(current, view, undefined, { until: 0 }, active)).toBe("unconfirmed")
  })

  it("clears stale activity and distinguishes interrupted snapshots from confirmed stops", () => {
    expect(rowStatus(current, view, undefined, undefined, active)).toBe("running")
    expect(
      rowStatus({ ...current, runStatus: "idle" }, view, undefined, undefined, active),
    ).toBeUndefined()
    const done = { ...active, local: [{ turn: { status: "completed" } }] }
    expect(
      rowStatus({ ...current, runStatus: "running" }, view, undefined, undefined, done),
    ).toBeUndefined()
    expect(
      rowStatus({ ...current, runStatus: "approval" }, view, undefined, undefined, done),
    ).toBeUndefined()
    expect(
      rowStatus({ ...current, agent: "dsh" }, view, undefined, undefined, {
        ...active,
        turns: [{ status: "error" }],
      }),
    ).toBe("failed")
    const turn = { status: "interrupted" }
    expect(rowStatus(current, view, undefined, undefined, { ...active, turns: [turn] })).toBeUndefined()
    expect(
      rowStatus(current, view, undefined, undefined, {
        ...active,
        turns: [{ ...turn, completedAt: 1 }],
      }),
    ).toBe("stopped")
  })
})
