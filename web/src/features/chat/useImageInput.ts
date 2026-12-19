import { useLayoutEffect, useRef, useState } from "react"
import { MAX_IMAGE_BYTES, MAX_IMAGES, MAX_TOTAL_BYTES } from "./images"

const maxOriginalBytes = 20 * 1024 * 1024
const totalError = "图片总大小不能超过 4 MB，请减少图片或缩小尺寸。"
const decodeError = "无法读取图片，请重新选择 JPEG、PNG 或 WebP 图片。"

function dataBytes(url: string) {
  const padding = url.endsWith("==") ? 2 : url.endsWith("=") ? 1 : 0
  return ((url.length - url.indexOf(",") - 1) * 3) / 4 - padding
}

function readDataURL(blob: Blob) {
  return new Promise<string>((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result))
    reader.onerror = () => reject(new Error(decodeError))
    reader.readAsDataURL(blob)
  })
}

async function prepare(file: File) {
  if (!["image/jpeg", "image/png", "image/webp"].includes(file.type))
    throw new Error("请选择 JPEG、PNG 或 WebP 图片。")
  if (file.size > maxOriginalBytes) throw new Error("单张原图不能超过 20 MB。")

  const bitmap = await createImageBitmap(file).catch(() => {
    throw new Error(decodeError)
  })
  try {
    const { width, height } = bitmap
    const longest = Math.max(width, height)
    if (file.size <= MAX_IMAGE_BYTES && longest <= 8192 && width * height <= 16 * 1024 * 1024)
      return readDataURL(file)

    // Decode one file at a time and cap the canvas size even for panoramas.
    const canvas = document.createElement("canvas")
    const ctx = canvas.getContext("2d")
    if (!ctx) throw new Error(decodeError)
    for (const edge of [2560, 1920, 1280]) {
      const scale = Math.min(1, edge / longest)
      canvas.width = Math.max(1, Math.round(width * scale))
      canvas.height = Math.max(1, Math.round(height * scale))
      ctx.fillStyle = "white"
      ctx.fillRect(0, 0, canvas.width, canvas.height)
      ctx.drawImage(bitmap, 0, 0, canvas.width, canvas.height)
      const blob = await new Promise<Blob | null>((resolve) =>
        canvas.toBlob(resolve, "image/jpeg", 0.87),
      )
      if (blob && blob.size <= MAX_IMAGE_BYTES) return readDataURL(blob)
    }
    throw new Error("图片压缩后仍超过 2 MB，请选择较小的图片。")
  } finally {
    bitmap.close()
  }
}

export function useImageInput(
  id: string | undefined,
  disabled: boolean,
  images: readonly string[],
  change: (images: string[]) => void,
) {
  const [error, setError] = useState("")
  const [busy, setBusy] = useState(false)
  const active = useRef<symbol | null>(null)
  useLayoutEffect(() => {
    setBusy(false)
    setError("")
    return () => {
      active.current = null
    }
  }, [id, disabled])

  async function add(files: File[]) {
    if (!id || disabled || active.current || !files.length) return
    if (images.length + files.length > MAX_IMAGES) {
      setError(`每条消息最多添加 ${MAX_IMAGES} 张图片。`)
      return
    }
    const token = Symbol()
    active.current = token
    setBusy(true)
    setError("")
    try {
      const next = [...images]
      let total = images.reduce((n, url) => n + dataBytes(url), 0)
      for (const file of files) {
        if (total >= MAX_TOTAL_BYTES) throw new Error(totalError)
        const url = await prepare(file)
        // Never deliver a delayed selection to another draft after navigation.
        if (token !== active.current) return
        total += dataBytes(url)
        if (total > MAX_TOTAL_BYTES) throw new Error(totalError)
        next.push(url)
      }
      change(next)
    } catch (err) {
      if (token === active.current) setError(err instanceof Error ? err.message : decodeError)
    } finally {
      if (token === active.current) {
        active.current = null
        setBusy(false)
      }
    }
  }

  function remove(index: number) {
    if (!disabled && !busy) {
      setError("")
      change(images.filter((_, i) => i !== index))
    }
  }

  return { add, remove, busy, error }
}
