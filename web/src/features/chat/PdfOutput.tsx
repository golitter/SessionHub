import { useEffect, useRef, useState } from "react"
import { ChevronLeft, ChevronRight, Minus, Plus } from "lucide-react"
import {
  AnnotationMode,
  getDocument,
  GlobalWorkerOptions,
  type PDFDocumentProxy,
  type RenderTask,
} from "pdfjs-dist"
import worker from "pdfjs-dist/build/pdf.worker.min.mjs?url"
import { IconButton } from "@/components/ui/button"

GlobalWorkerOptions.workerSrc = worker

export default function PdfOutput({ bytes }: { bytes: Uint8Array }) {
  const [pdf, setPdf] = useState<PDFDocumentProxy>()
  const [error, setError] = useState(false)
  const [page, setPage] = useState(1)
  const [zoom, setZoom] = useState(100)

  useEffect(() => {
    let closed = false
    // The worker takes ownership of data. Keep the original bytes available
    // for downloads. Do not create scripting, link, attachment or form layers.
    const task = getDocument({
      data: bytes.slice(),
      useWorkerFetch: false,
      useWasm: false,
      enableXfa: false,
      maxImageSize: 16_000_000,
    })
    task.promise.then(
      (doc) => {
        if (!closed) setPdf(doc)
      },
      () => {
        if (!closed) setError(true)
      },
    )
    return () => {
      closed = true
      void task.destroy().catch(() => {})
    }
  }, [bytes])

  if (error)
    return (
      <p className="output-notice" role="alert">
        无法预览此 PDF，请下载后查看。
      </p>
    )
  if (!pdf)
    return (
      <p className="output-notice" role="status">
        正在打开 PDF…
      </p>
    )
  return (
    <>
      <div className="output-tools pdf-tools">
        <IconButton label="上一页" disabled={page <= 1} onClick={() => setPage(page - 1)}>
          <ChevronLeft />
        </IconButton>
        <span aria-live="polite">
          {page} / {pdf.numPages}
        </span>
        <IconButton label="下一页" disabled={page >= pdf.numPages} onClick={() => setPage(page + 1)}>
          <ChevronRight />
        </IconButton>
        <IconButton label="缩小" disabled={zoom <= 50} onClick={() => setZoom(zoom - 25)}>
          <Minus />
        </IconButton>
        <span>{zoom}%</span>
        <IconButton label="放大" disabled={zoom >= 300} onClick={() => setZoom(zoom + 25)}>
          <Plus />
        </IconButton>
      </div>
      <PdfPage key={page} pdf={pdf} page={page} zoom={zoom} />
    </>
  )
}

function PdfPage({ pdf, page, zoom }: { pdf: PDFDocumentProxy; page: number; zoom: number }) {
  const container = useRef<HTMLDivElement>(null)
  const [error, setError] = useState(false)
  useEffect(() => {
    const box = container.current!
    let render: RenderTask | undefined
    let cancelled = false
    let observer: ResizeObserver | undefined
    async function display() {
      const source = await pdf.getPage(page)
      if (cancelled) return
      const unit = source.getViewport({ scale: 1 })
      function draw() {
        render?.cancel()
        const width = (Math.max(1, box.clientWidth - 28) * zoom) / 100
        const height = (width * unit.height) / unit.width
        if (!Number.isFinite(height) || height <= 0 || height > 32768) {
          setError(true)
          return
        }
        const ratio = Math.min(
          devicePixelRatio,
          2,
          8192 / Math.max(width, height),
          Math.sqrt(12_000_000 / (width * height)),
        )
        const viewport = source.getViewport({ scale: (width * ratio) / unit.width })
        const canvas = document.createElement("canvas")
        canvas.width = Math.ceil(viewport.width)
        canvas.height = Math.ceil(viewport.height)
        canvas.style.width = width + "px"
        canvas.setAttribute("aria-label", "PDF 第 " + page + " 页")
        const current = source.render({ canvas, viewport, annotationMode: AnnotationMode.DISABLE })
        render = current
        current.promise.then(
          () => {
            if (!cancelled && current === render) box.replaceChildren(canvas)
          },
          () => {
            if (!cancelled && current === render) setError(true)
          },
        )
      }
      observer = new ResizeObserver(() => {
        try {
          draw()
        } catch {
          setError(true)
        }
      })
      observer.observe(box)
    }
    void display().catch(() => {
      if (!cancelled) setError(true)
    })
    return () => {
      cancelled = true
      observer?.disconnect()
      render?.cancel()
    }
  }, [pdf, page, zoom])
  return error ? (
    <p className="output-notice" role="alert">
      无法绘制此页，请下载后查看。
    </p>
  ) : (
    <div className="pdf-page" ref={container} tabIndex={0} />
  )
}
