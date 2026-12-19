import { createRef } from "react"
import { MemoryRouter } from "react-router"
import { QueryClientProvider } from "@tanstack/react-query"
import { afterEach, expect, it, vi } from "vitest"
import { act, cleanup, fireEvent, render } from "@testing-library/react"
import { WorkspaceContext } from "@/app/context"
import { Workspace } from "@/stores/workspace"
import type { Session } from "@/api/types"
import { Composer } from "./Composer"

const stopToken = "f".repeat(64)
const codex: Session = { id: "route/a", agent: "codex", cwd: "/work", title: "a" }
const stopButton = { name: "停止生成" }

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function composer(current: Session) {
  const workspace = new Workspace()
  workspace.store.setState({ connected: true, current })
  workspace.outbox.edit(current.id, "你好")
  let stream!: ReadableStreamDefaultController<Uint8Array>
  const body = new ReadableStream<Uint8Array>({
    start(c) {
      stream = c
    },
  })
  const fetch = vi.fn().mockResolvedValueOnce(new Response(body))
  vi.stubGlobal("fetch", fetch)
  let done: Promise<void>
  const view = render(
    <MemoryRouter>
      <QueryClientProvider client={workspace.repo.api.cache}>
        <WorkspaceContext.Provider value={workspace}>
          <Composer
            input={createRef<HTMLTextAreaElement>()}
            submit={() => {
              done = workspace.submit(() => {})
            }}
          />
        </WorkspaceContext.Provider>
      </QueryClientProvider>
    </MemoryRouter>,
  )
  const emit = (e: object) => stream.enqueue(new TextEncoder().encode(JSON.stringify(e) + "\n"))
  const end = (e: object) =>
    act(async () => {
      emit(e)
      stream.close()
      await done
    })
  expect(view.queryByRole("button", stopButton)).toBeNull()
  fireEvent.click(view.getByRole("button", { name: "发送消息" }))
  expect(view.queryByRole("button", stopButton)).toBeNull()
  return { ...view, workspace, fetch, emit, end }
}

it("stops the exact accepted Codex turn once and waits for a confirmed terminal event", async () => {
  const { workspace, fetch, emit, end, findByRole, queryByRole, getByText } = composer(codex)
  emit({ type: "turn.accepted", sessionId: codex.id, turnId: "t", stopToken })
  emit({ method: "item/agentMessage/delta", params: { turnId: "t", delta: "保留这部分" } })
  const stop = await findByRole("button", stopButton)
  fetch.mockResolvedValueOnce(Response.json({ sessionId: codex.id, accepted: true }, { status: 202 }))
  await act(async () => {
    fireEvent.click(stop)
    fireEvent.click(stop)
  })
  expect(fetch).toHaveBeenCalledTimes(2)
  expect(fetch.mock.calls[1][0]).toBe("/api/v1/sessions/route%2Fa/stop")
  expect(JSON.parse(fetch.mock.calls[1][1].body)).toEqual({ turnId: "t", stopToken })
  expect(fetch.mock.calls[0][1].signal.aborted).toBe(false)
  expect(workspace.store.getState().sending).toBe("send")
  expect(stop.hasAttribute("disabled")).toBe(true)
  expect(JSON.stringify(workspace.outbox.draft(codex.id))).not.toContain(stopToken)
  await end({
    method: "turn/completed",
    params: { threadId: codex.id, turn: { id: "t", status: "interrupted" } },
  })
  expect(queryByRole("button", stopButton)).toBeNull()
  getByText("已停止生成")
  const stopped = workspace.repo.timeline(codex).local[0].turn
  expect(stopped.status).toBe("interrupted")
  expect(stopped.items?.at(-1)?.text).toBe("保留这部分")
  expect(workspace.outbox.draft(codex.id)).toEqual({ text: "你好" })
})

it("targets the created DSH session, allows a manual retry after ownership conflict and keeps listening", async () => {
  const { workspace, fetch, emit, end, findByRole, findByText } = composer({
    ...codex,
    agent: "dsh",
    projectId: "pr",
  })
  emit({ type: "session.created", sessionId: "new", cwd: "/work", requestId: "r" })
  emit({ type: "turn.accepted", sessionId: "new", requestId: "r", stopToken })
  const stop = await findByRole("button", stopButton)
  fetch.mockResolvedValueOnce(Response.json({}, { status: 409 }))
  fireEvent.click(stop)
  await findByText(/未请求停止/)
  expect(stop.hasAttribute("disabled")).toBe(false)
  expect(fetch.mock.calls[1][0]).toBe("/api/v1/sessions/new/stop")
  expect(JSON.parse(fetch.mock.calls[1][1].body)).toEqual({ requestId: "r", stopToken })
  fetch.mockResolvedValueOnce(Response.json({ sessionId: "wrong", accepted: true }, { status: 202 }))
  fireEvent.click(stop)
  await findByText(/未能确认停止/)
  await end({
    type: "turn.error",
    sessionId: "new",
    turnId: "dsh-42",
    requestId: "r",
    message: "已停止生成",
  })
  expect(workspace.outbox.draft("new")).toEqual({ text: "你好" })
  expect(workspace.outbox.draft(codex.id)).toBeUndefined()
})

it.each([{ turnId: "t" }, { requestId: "r", stopToken }, { turnId: "t", requestId: "r", stopToken }])(
  "hides stop when the original turn is not verifiable",
  async (data) => {
    const { emit, end, queryByRole, fetch } = composer(codex)
    await act(async () => emit({ type: "turn.accepted", sessionId: codex.id, ...data }))
    expect(queryByRole("button", stopButton)).toBeNull()
    await end({ method: "turn/completed", params: { turn: { id: "t", status: "completed" } } })
    expect(fetch).toHaveBeenCalledTimes(1)
  },
)
