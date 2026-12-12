import { X } from "lucide-react"
import { useLayoutEffect, useRef, type ReactNode } from "react"
import { IconButton } from "./button"

export function Dialog({
  title,
  children,
  onDismiss,
}: {
  title: string
  children: ReactNode
  onDismiss: () => void
}) {
  const ref = useRef<HTMLDialogElement>(null)
  useLayoutEffect(() => {
    const dialog = ref.current!
    dialog.showModal()
    return () => dialog.close()
  }, [])
  return (
    <dialog ref={ref} aria-labelledby="dialogTitle" onCancel={onDismiss}>
      <div className="dialog-head mb-[14px] flex items-center justify-between">
        <h2 id="dialogTitle">{title}</h2>
        <IconButton label="关闭" onClick={onDismiss}>
          <X />
        </IconButton>
      </div>
      {children}
    </dialog>
  )
}
