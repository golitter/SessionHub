import { createRef } from "react"
import { MemoryRouter } from "react-router"
import { QueryClientProvider } from "@tanstack/react-query"
import { afterEach, expect, it, vi } from "vitest"
import { act, cleanup, fireEvent, render } from "@testing-library/react"
import { ProxyClient } from "@/api/client"
import { WorkspaceContext } from "@/app/context"
import { Workspace } from "@/stores/workspace"
import Chat from "./Chat"

const session = { id: "a", agent: "codex" as const, title: "", cwd: "/work" }
const uri = "data:image/png;base64,AAAA"
const ids = ["a".repeat(32), "b".repeat(32)]
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

it("counts each acknowledged payload byte once across a fallback and multiple images", async () => {
  const large = 384 * 1024
  const small = 64 * 1024
  const first = uri.padEnd(large + small + 6, "A")
  const totalBytes = first.length + uri.length
  const received = vi.fn()
  const fetch = vi
    .fn()
    .mockResolvedValueOnce(Response.json({ imageId: ids[0], offset: large }))
    .mockResolvedValueOnce(Response.json({ code: "upload_too_large" }, { status: 413 }))
    .mockResolvedValueOnce(Response.json({ imageId: ids[0], offset: large + small }))
    .mockResolvedValueOnce(Response.json({ imageId: ids[0], offset: first.length }))
    .mockResolvedValueOnce(Response.json({ imageId: ids[1], offset: uri.length }))
  vi.stubGlobal("fetch", fetch)
  const result = await new ProxyClient().uploadImages(
    session,
    [first, uri],
    new AbortController().signal,
    received,
  )
  expect(result).toEqual(ids)
  expect(received.mock.calls.map(([p]) => p)).toEqual(
    [
      [1, 0],
      [1, large],
      [1, large + small],
      [1, first.length],
      [2, first.length],
      [2, totalBytes],
    ].map(([image, uploadedBytes]) => ({ image, count: 2, uploadedBytes, totalBytes })),
  )
})

it("never credits a mismatched chunk or submits a partial upload", async () => {
  const update = vi.fn()
  const fetch = vi.fn().mockResolvedValue(Response.json({ imageId: ids[0], offset: 1 }))
  vi.stubGlobal("fetch", fetch)
  await expect(
    new ProxyClient().uploadImages(session, [uri], new AbortController().signal, update),
  ).rejects.toThrow("回执不匹配")
  expect(update.mock.calls).toEqual([[{ image: 1, count: 1, uploadedBytes: 0, totalBytes: uri.length }]])
  expect(fetch).toHaveBeenCalledTimes(1)
})

it("shows image number and byte-weighted progress, then submitting until native acceptance", async () => {
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      disconnect() {}
    },
  )
  const workspace = new Workspace()
  workspace.store.setState({ connected: true, current: session })
  workspace.outbox.edit("a", "看看")
  const images = [uri, uri.padEnd(78, "A")]
  workspace.outbox.editImages("a", images)
  const uploads = images.map(() => {
    let resolve!: (response: Response) => void
    const promise = new Promise<Response>((done) => {
      resolve = done
    })
    return { promise, resolve }
  })
  let stream!: ReadableStreamDefaultController<Uint8Array>
  const body = new ReadableStream<Uint8Array>({
    start(controller) {
      stream = controller
    },
  })
  const fetch = vi
    .fn()
    .mockReturnValueOnce(uploads[0].promise)
    .mockReturnValueOnce(uploads[1].promise)
    .mockResolvedValueOnce(new Response(body))
  vi.stubGlobal("fetch", fetch)
  const view = render(
    <MemoryRouter>
      <QueryClientProvider client={workspace.repo.api.cache}>
        <WorkspaceContext.Provider value={workspace}>
          <Chat input={createRef<HTMLTextAreaElement>()} mobile choose={vi.fn()} />
        </WorkspaceContext.Provider>
      </QueryClientProvider>
    </MemoryRouter>,
  )
  fireEvent.click(view.getByRole("button", { name: "发送消息" }))
  view.getByText(/正在上传图片 1\/2/)
  const progress = view.getByRole("progressbar") as HTMLProgressElement
  expect(progress.value).toBe(0)
  expect(progress.max).toBe(104)
  await act(async () => uploads[0].resolve(Response.json({ imageId: ids[0], offset: 26 })))
  view.getByText(/正在上传图片 2\/2/)
  view.getByText(/25%/)
  expect(progress.value).toBe(26)
  expect(fetch).toHaveBeenCalledTimes(2)
  await act(async () => uploads[1].resolve(Response.json({ imageId: ids[1], offset: 78 })))
  view.getByText(/图片上传完成，正在提交/)
  expect(view.queryByRole("progressbar")).toBeNull()
  expect(view.queryByText("已接受")).toBeNull()
  expect(JSON.parse(fetch.mock.calls[2][1].body)).toEqual({ text: "看看", imageIds: ids })
  const emit = (event: object) => stream.enqueue(new TextEncoder().encode(JSON.stringify(event) + "\n"))
  await act(async () => emit({ type: "turn.accepted", sessionId: "a", turnId: "t" }))
  view.getByText("已接受")
  expect(view.queryByText(/正在提交/)).toBeNull()
  await act(async () => {
    emit({ method: "turn/completed", params: { turn: { id: "t", status: "completed" } } })
    stream.close()
  })
  expect(view.queryByText("已接受")).toBeNull()
})
