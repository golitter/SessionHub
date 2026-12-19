import { Camera, ImagePlus, Plus, X } from "lucide-react"
import { useRef, useState, type ChangeEvent } from "react"
import { createPortal } from "react-dom"
import { Button, IconButton } from "@/components/ui/button"
import { Dialog } from "@/components/ui/dialog"
import "./imageAttachments.css"

export function ImagePicker({
  disabled,
  onPick,
}: {
  disabled: boolean
  onPick: (files: File[]) => void
}) {
  const photos = useRef<HTMLInputElement>(null)
  const camera = useRef<HTMLInputElement>(null)
  const [open, setOpen] = useState(false)
  function pick(event: ChangeEvent<HTMLInputElement>) {
    const files = Array.from(event.currentTarget.files ?? [])
    event.currentTarget.value = ""
    onPick(files)
  }
  function choose(field: HTMLInputElement | null) {
    setOpen(false)
    field?.click()
  }
  const accept = "image/jpeg,image/png,image/webp"
  return (
    <>
      <IconButton
        label="添加图片"
        disabled={disabled}
        aria-haspopup="dialog"
        onClick={() => setOpen(true)}
      >
        <Plus />
      </IconButton>
      <input hidden type="file" ref={photos} accept={accept} multiple onChange={pick} />
      <input hidden type="file" ref={camera} accept={accept} capture="environment" onChange={pick} />
      {open && !disabled && (
        <Dialog title="添加图片" onDismiss={() => setOpen(false)}>
          <div className="image-choices">
            <Button variant="plain" onClick={() => choose(photos.current)}>
              <ImagePlus /> 选择图片
            </Button>
            <Button variant="plain" onClick={() => choose(camera.current)}>
              <Camera /> 拍照
            </Button>
          </div>
          <p>支持 JPEG、PNG 和 WebP，可直接粘贴或拖入输入框。每次最多 4 张，较大的图片会自动压缩。</p>
        </Dialog>
      )}
    </>
  )
}

export function ImageStrip({
  images,
  remove,
  disabled,
}: {
  images: readonly string[]
  remove?: (index: number) => void
  disabled?: boolean
}) {
  const [zoom, setZoom] = useState<number>()
  const preview = zoom === undefined ? undefined : images[zoom]
  return (
    <div className="image-strip">
      {images.map((url, i) => (
        <div key={i}>
          <Button variant="ghost" aria-label={`放大图片 ${i + 1}`} onClick={() => setZoom(i)}>
            <img src={url} alt={`图片 ${i + 1}`} loading="lazy" decoding="async" />
          </Button>
          {remove && (
            <IconButton label={`移除图片 ${i + 1}`} disabled={disabled} onClick={() => remove(i)}>
              <X />
            </IconButton>
          )}
        </div>
      ))}
      {preview &&
        createPortal(
          <Dialog title="图片预览" onDismiss={() => setZoom(undefined)}>
            <img className="image-preview" src={preview} alt="放大预览" />
          </Dialog>,
          document.body,
        )}
    </div>
  )
}
