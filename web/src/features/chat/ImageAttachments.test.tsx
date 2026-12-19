import { afterEach, expect, it, vi } from "vitest"
import { act, cleanup, fireEvent, render, renderHook } from "@testing-library/react"
import { HistoryTurn } from "./Message"
import { ImagePicker, ImageStrip } from "./ImageAttachments"
import { useImageInput } from "./useImageInput"
import { MAX_IMAGES, MAX_TOTAL_BYTES } from "./images"

const data = "data:image/png;base64,iVBORw0KGgo="
const image = new File(["1"], "example.png", { type: "image/png" })
const session = { id: "a", title: "a", agent: "codex" as const, cwd: "/" }

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

// jsdom implements the dialog element but does not yet have the modal methods.
Object.assign(HTMLDialogElement.prototype, {
  showModal(this: HTMLDialogElement) {
    this.open = true
  },
  close(this: HTMLDialogElement) {
    this.open = false
  },
})

it("does not fetch remote, local or SVG history images, or discard the text", () => {
  const content = [
    { type: "text", text: "帮忙看图" },
    ...[data, "https://example.invalid/i", "/file", "data:image/svg+xml;base64,PHN2Zy8+", undefined].map(
      (url) => ({ type: "image", url }),
    ),
  ]
  const turn = { items: [{ type: "userMessage", content }] }
  const { container, getByText } = render(<HistoryTurn session={session} turn={turn} justSent={false} />)
  getByText("帮忙看图")
  getByText("部分图片无法预览")
  expect(container.querySelectorAll("img")).toHaveLength(1)
  expect(container.querySelector("img")?.src).toEqual(data)
})

it("expands a preview and removes only the selected image", () => {
  const remove = vi.fn()
  const { getByRole, queryByRole } = render(<ImageStrip images={[data, data]} remove={remove} />)
  fireEvent.click(getByRole("button", { name: "放大图片 1" }))
  expect(getByRole("dialog").querySelector("img")?.src).toEqual(data)
  fireEvent.click(getByRole("button", { name: "关闭" }))
  expect(queryByRole("dialog")).toBeNull()
  fireEvent.click(getByRole("button", { name: "移除图片 2" }))
  expect(remove).toHaveBeenCalledWith(1)
})

it("offers camera and multiple selection and resets the file input", () => {
  const onPick = vi.fn()
  const { container, getByRole } = render(<ImagePicker onPick={onPick} disabled={false} />)
  fireEvent.click(getByRole("button", { name: "添加图片" }))
  getByRole("button", { name: "选择图片" })
  getByRole("button", { name: "拍照" })
  expect(container.querySelector("input[capture=environment]")).not.toBeNull()
  const input = container.querySelector<HTMLInputElement>("input[multiple]")!
  fireEvent.change(input, { target: { files: [image] } })
  expect(onPick).toHaveBeenCalledWith([image])
  expect(input.value).toBe("")
})

it("enforces format, file size and count before decoding", async () => {
  const change = vi.fn()
  const { result } = renderHook(() => useImageInput("a", false, [], change))
  await act(() => result.current.add([new File(["no"], "x.svg", { type: "image/svg+xml" })]))
  expect(result.current.error).toMatch(/PNG/)
  await act(() => result.current.add([{ size: 21 << 20, type: "image/png" } as File]))
  expect(result.current.error).toMatch(/20/)
  await act(() => result.current.add(Array(MAX_IMAGES + 1).fill(image)))
  expect(result.current.error).toMatch(/最多/)
  expect(change).not.toHaveBeenCalled()
})

it("discards pending images when leaving the selected conversation", async () => {
  const bitmap = { width: 1, height: 1, close: vi.fn() }
  vi.stubGlobal("createImageBitmap", vi.fn().mockResolvedValue(bitmap))
  const change = vi.fn()
  const { result, rerender } = renderHook((id) => useImageInput(id, false, [], change), {
    initialProps: "a",
  })
  let pending: Promise<void>
  act(() => {
    pending = result.current.add([image])
  })
  expect(result.current.busy).toBe(true)
  rerender("b")
  await act(async () => pending)
  expect(bitmap.close).toHaveBeenCalledOnce()
  expect(change).not.toHaveBeenCalled()
  expect(result.current.busy).toBe(false)
})

it("keeps images in selection order and releases decoded bitmaps", async () => {
  const bitmap = { width: 1, height: 1, close: vi.fn() }
  vi.stubGlobal("createImageBitmap", vi.fn().mockResolvedValue(bitmap))
  const change = vi.fn()
  const { result } = renderHook(() => useImageInput("a", false, [data], change))
  await act(() => result.current.add([image, new File(["2"], "two.png", { type: "image/png" })]))
  expect(change).toHaveBeenCalledWith([data, "data:image/png;base64,MQ==", "data:image/png;base64,Mg=="])
  expect(bitmap.close).toHaveBeenCalledTimes(2)
})

it("rejects over-budget batches without changing existing images", async () => {
  const change = vi.fn()
  const urls = Array(2).fill("data:image/png;base64," + "A".repeat(Math.ceil(MAX_TOTAL_BYTES / 6) * 4))
  const { result } = renderHook(() => useImageInput("a", false, urls, change))
  await act(() => result.current.add([image]))
  expect(result.current.error).toMatch(/总大小/)
  expect(change).not.toHaveBeenCalled()
})
