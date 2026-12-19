import {
  createContext,
  lazy,
  Suspense,
  useCallback,
  useContext,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react"
import { Download, FileCode2, FileText, FileType2, LoaderCircle, X } from "lucide-react"
import { sameFile } from "@/api/outputFiles"
import type { OutputFile, Turn } from "@/api/types"
import { failure } from "@/api/client"
import { useWorkspace } from "@/app/context"
import { Button, IconButton } from "@/components/ui/button"
import { withReadBudget } from "@/lib/deadlines"
import { CopyButton } from "./CopyButton"
import { Markdown } from "./Markdown"
import "./outputDocuments.css"

const PdfOutput = lazy(() => import("./PdfOutput").catch(() => ({ default: Unavailable })))
const CodeOutput = lazy(() => import("./CodeOutput").catch(() => ({ default: Unavailable })))

function Unavailable() {
  return (
    <p className="output-notice" role="alert">
      暂时无法预览，请下载文件查看。
    </p>
  )
}

const labels = { markdown: "Markdown", pdf: "PDF", code: "代码", text: "文本" }
function FileInfo({ file }: { file: OutputFile }) {
  const Icon = file.kind === "code" ? FileCode2 : file.kind === "pdf" ? FileType2 : FileText
  const size =
    file.size < 1024
      ? file.size + " B"
      : file.size < 1024 * 1024
        ? (file.size / 1024).toFixed(1) + " KiB"
        : (file.size / (1024 * 1024)).toFixed(1) + " MiB"
  return (
    <>
      <span className={"output-symbol " + file.kind}>
        <Icon size={20} />
      </span>
      <span className="output-info">
        <strong dir="auto" title={file.name}>
          {file.name}
        </strong>
        <small>
          {labels[file.kind]} · {size}
        </small>
      </span>
    </>
  )
}

function save(file: OutputFile, bytes: Uint8Array<ArrayBuffer>) {
  const url = URL.createObjectURL(new Blob([bytes], { type: "application/octet-stream" }))
  const link = document.createElement("a")
  link.download = file.name
  link.href = url
  link.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

interface DocumentState {
  file: OutputFile
  downloading: boolean
  bytes?: Uint8Array<ArrayBuffer>
  error?: string
}
interface Actions {
  open(file: OutputFile, downloading?: boolean): void
  download?: DocumentState
}
const ActionsContext = createContext<Actions | null>(null)

export function ReplyMarkdown({ text, files }: { text: string; files?: OutputFile[] }) {
  const actions = useContext(ActionsContext)
  return <Markdown text={text} files={files} onPreview={actions?.open} />
}

export function OutputCards({ files }: { files: OutputFile[] }) {
  const { open, download } = useContext(ActionsContext)!
  return (
    <div className="output-files">
      {files.map((file) => {
        const active = download?.file.id === file.id ? download : undefined
        const busy = active && !active.error
        return (
          <div className="output-file" key={file.id}>
            <button
              type="button"
              className="output-open"
              aria-label={"预览 " + file.name}
              onClick={() => open(file)}
            >
              <FileInfo file={file} />
            </button>
            <IconButton label={"下载 " + file.name} disabled={busy} onClick={() => open(file, true)}>
              {busy ? <LoaderCircle className="motion-safe:animate-spin" /> : <Download />}
            </IconButton>
            {active?.error && <small role="alert">{active.error}</small>}
          </div>
        )
      })}
    </div>
  )
}

function hasFile(turns: readonly Turn[], file: OutputFile) {
  return turns.some((turn) => turn.files?.some((candidate) => sameFile(candidate, file)))
}

// This owner is keyed by the full session identity, outside the virtualized
// rows. Closing or switching invalidates the pending preview and download.
export function OutputDocuments({
  sessionId,
  turns,
  mobile,
  children,
}: {
  sessionId?: string
  turns: readonly Turn[]
  mobile: boolean
  children: ReactNode
}) {
  const { api } = useWorkspace().repo
  const task = useRef<AbortController>(undefined)
  const [view, setView] = useState<DocumentState>()
  const latest = useRef(turns)
  useLayoutEffect(() => {
    latest.current = turns
  }, [turns])
  useLayoutEffect(() => () => task.current?.abort(), [])

  function close() {
    task.current?.abort()
    setView(undefined)
  }

  const open = useCallback(
    async (file: OutputFile, downloading = false) => {
      if (!sessionId) return
      task.current?.abort()
      const controller = new AbortController()
      task.current = controller
      setView({ file, downloading })
      try {
        const bytes = await withReadBudget(controller.signal, 60000, (signal) =>
          api.outputFile(sessionId, file, signal),
        )
        if (controller.signal.aborted) return
        if (downloading) {
          // The card may have been withdrawn while the bytes were in flight.
          if (hasFile(latest.current, file)) save(file, bytes)
          setView(undefined)
        } else setView({ file, bytes, downloading })
      } catch (error) {
        if (!controller.signal.aborted) setView({ file, downloading, error: failure(error) })
      }
    },
    [api, sessionId],
  )
  const download = view?.downloading ? view : undefined
  const actions = useMemo(() => ({ open, download }), [open, download])

  return (
    <ActionsContext value={actions}>
      {children}
      {view && !view.downloading && (
        <Drawer
          key={view.file.id}
          view={view}
          stale={!hasFile(turns, view.file)}
          mobile={mobile}
          close={close}
          retry={() => open(view.file)}
        />
      )}
    </ActionsContext>
  )
}

function Drawer({
  view,
  stale,
  mobile,
  close,
  retry,
}: {
  view: DocumentState
  stale: boolean
  mobile: boolean
  close: () => void
  retry: () => void
}) {
  const { file, bytes, error } = view
  const dialog = useRef<HTMLDialogElement>(null)
  useLayoutEffect(() => {
    const node = dialog.current!
    if (mobile) node.showModal()
    else node.show()
    return () => node.close()
  }, [mobile])
  const loading = (
    <p className="output-notice" role="status">
      正在加载文件…
    </p>
  )
  return (
    <dialog
      ref={dialog}
      className="output-drawer"
      aria-label={file.name}
      onCancel={close}
      onKeyDown={(e) => {
        if (e.key === "Escape") close()
      }}
    >
      <div className="output-head">
        <FileInfo file={file} />
        <Button variant="ghost" disabled={!bytes || stale} onClick={() => bytes && save(file, bytes)}>
          <Download size={16} />
          下载
        </Button>
        <IconButton label="关闭" onClick={close}>
          <X />
        </IconButton>
      </div>
      {stale ? (
        <p className="output-notice" role="alert">
          文件已更新或不再可用，请关闭预览后重新查看会话。
        </p>
      ) : error ? (
        <div className="output-notice" role="alert">
          <p>{error}</p>
          <Button variant="plain" onClick={retry}>
            重新读取
          </Button>
        </div>
      ) : !bytes ? (
        loading
      ) : (
        <Suspense fallback={loading}>
          {file.kind === "pdf" ? <PdfOutput bytes={bytes} /> : <TextOutput file={file} bytes={bytes} />}
        </Suspense>
      )}
    </dialog>
  )
}

function TextOutput({ file, bytes }: { file: OutputFile; bytes: Uint8Array }) {
  const [source, setSource] = useState(false)
  const text = useMemo(() => {
    try {
      return new TextDecoder("utf-8", { fatal: true }).decode(bytes)
    } catch {
      return undefined
    }
  }, [bytes])
  if (text === undefined) return <Unavailable />
  const markdown = file.kind === "markdown"
  const code = file.kind === "code"
  return (
    <>
      <div className="output-tools">
        {markdown && (
          <>
            <Button variant="ghost" aria-pressed={!source} onClick={() => setSource(false)}>
              预览
            </Button>
            <Button variant="ghost" aria-pressed={source} onClick={() => setSource(true)}>
              源码
            </Button>
          </>
        )}
        <CopyButton code title={code ? "复制代码" : "复制全文"} text={text} />
      </div>
      {!text ? (
        <p className="output-notice">空文件</p>
      ) : code ? (
        <CodeOutput name={file.name} text={text} />
      ) : (
        <div className="output-content" key={String(source)} tabIndex={0}>
          {markdown && !source ? <Markdown text={text} /> : <pre>{text}</pre>}
        </div>
      )}
    </>
  )
}
