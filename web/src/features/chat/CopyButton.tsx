import { Copy } from "lucide-react"
import { createPortal } from "react-dom"
import { createContext, useContext, useEffect, useRef, useState, type ReactNode } from "react"
import { Button } from "@/components/ui/button"

const Feedback = createContext<(message: string) => void>(() => {})

export function CopyFeedback({ children }: { children: ReactNode }) {
  const [message, setMessage] = useState("")
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined)
  useEffect(() => () => clearTimeout(timer.current), [])
  function show(text: string) {
    clearTimeout(timer.current)
    setMessage(text)
    timer.current = setTimeout(() => setMessage(""), 1700)
  }
  const toast = (
    <div id="toast" role="status">
      {message}
    </div>
  )
  const drawer = message && document.querySelector("dialog.output-drawer[open]")
  return (
    <Feedback value={show}>
      {children}
      {drawer ? createPortal(toast, drawer) : toast}
    </Feedback>
  )
}

// Clipboard API is optional on plain LAN HTTP. Keep the fallback synchronous
// with the click and select exactly the requested source.
function copySelection(text: string) {
  const focus = document.activeElement
  const field = document.createElement("textarea")
  field.className = "copy-source"
  field.readOnly = true
  field.value = text
  const parent = focus?.closest("dialog") ?? document.body
  parent.append(field)
  try {
    field.focus({ preventScroll: true })
    field.select()
    return document.execCommand("copy")
  } finally {
    field.remove()
    if (focus instanceof HTMLElement) focus.focus({ preventScroll: true })
  }
}

export function CopyButton({
  text,
  code = false,
  title,
}: {
  text: string
  code?: boolean
  title?: string
}) {
  const show = useContext(Feedback)
  const label = title ?? (code ? "复制代码" : "复制回复")
  async function copy() {
    try {
      if (navigator.clipboard?.writeText) await navigator.clipboard.writeText(text)
      else if (!copySelection(text)) throw new Error("copy unavailable")
      show("已复制")
    } catch {
      show("请选中文字后手动复制")
    }
  }
  return (
    <Button
      variant={code ? "ghost" : "icon"}
      className={code ? undefined : "copy"}
      title={label}
      aria-label={label}
      onClick={copy}
    >
      <Copy />
      {code && "复制"}
    </Button>
  )
}
