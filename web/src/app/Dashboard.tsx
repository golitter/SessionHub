import { lazy, Suspense, useEffect, useLayoutEffect, useRef, useState } from "react"
import { flushSync } from "react-dom"
import { cn } from "@/lib/utils"
import type { Project } from "@/api/types"
import { Sidebar } from "@/components/layout/Sidebar"
import { Header } from "@/components/layout/Header"
import { Button } from "@/components/ui/button"
import { Details } from "@/features/sessions/Details"
import { assistantChoices } from "@/features/sessions/catalog"
import { Guide } from "@/features/auth/Guide"
import { ProjectDialog } from "@/features/projects/ProjectDialog"
import { useWorkspace } from "./context"

// A tab left open across an upgrade can reference a retired asset hash.
// Keep the sidebar and sign-out accessible until the user chooses to reload.
const Chat = lazy(() => import("@/features/chat/Chat").catch(() => ({ default: ChatUnavailable })))

function ChatUnavailable() {
  return (
    <div className="m-auto flex flex-col items-center gap-4 p-6 text-center">
      <p role="alert">无法加载对话。请检查网络后重新加载网页。</p>
      <Button onClick={() => location.reload()}>重新加载网页</Button>
    </div>
  )
}

type Popup = "help" | "details" | "projects"
const mobile = matchMedia("(max-width: 800px)")

export default function Dashboard() {
  const workspace = useWorkspace()
  const [popup, setPopup] = useState<Popup>()
  const [source, setSource] = useState("")
  const [open, setOpen] = useState(!mobile.matches)
  const [small, setSmall] = useState(mobile.matches)
  const search = useRef<HTMLInputElement>(null)
  const collapse = useRef<HTMLButtonElement>(null)
  const opener = useRef<HTMLButtonElement>(null)
  const container = useRef<HTMLDivElement>(null)
  const main = useRef<HTMLElement>(null)
  const input = useRef<HTMLTextAreaElement>(null)
  const drawer = open && small

  function closeSidebar() {
    flushSync(() => setOpen(false))
    opener.current?.focus()
  }
  function choose() {
    const list = workspace.repo.listing
    if (list.assistants) {
      const choices = assistantChoices(list, source).filter((item) => item.project)
      if (choices.length === 1 && choices[0].project) return create(choices[0].project)
    }
    setPopup("projects")
  }
  function close() {
    setPopup(undefined)
  }
  function create(project: Project) {
    flushSync(() => {
      close()
      if (small) setOpen(false)
      workspace.create(project)
    })
    const target = input.current ?? main.current
    target?.focus()
  }

  // Reset the tab order after leaving the login page, even while the chat chunk loads.
  useLayoutEffect(() => {
    container.current?.focus({ preventScroll: true })
  }, [])
  useLayoutEffect(() => {
    if (drawer) collapse.current?.focus()
  }, [drawer])
  useEffect(() => {
    function resize() {
      setSmall(mobile.matches)
      setOpen(!mobile.matches)
    }
    function keyboard(e: KeyboardEvent) {
      if (popup) return
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault()
        flushSync(() => setOpen(true))
        search.current?.focus()
        search.current?.select()
      }
      if (e.key === "Escape") {
        if (drawer) closeSidebar()
        else search.current?.blur()
      }
    }
    mobile.addEventListener("change", resize)
    document.addEventListener("keydown", keyboard)
    return () => {
      mobile.removeEventListener("change", resize)
      document.removeEventListener("keydown", keyboard)
    }
  }, [drawer, popup])

  return (
    <div
      ref={container}
      tabIndex={-1}
      className={cn("workspace outline-none", { connected: !workspace.preview, drawer, closed: !open })}
    >
      <a
        className="skip"
        href="#conversation"
        onClick={(event) => {
          event.preventDefault()
          main.current?.focus()
        }}
      >
        跳到对话
      </a>
      <Sidebar
        source={source}
        setSource={setSource}
        search={search}
        collapse={collapse}
        close={closeSidebar}
        choose={choose}
        guide={() => setPopup("help")}
        create={create}
        select={(session) => {
          flushSync(() => {
            if (small) setOpen(false)
            if (workspace.store.getState().current?.id !== session.id) workspace.select(session)
          })
          main.current?.focus({ preventScroll: true })
        }}
      />
      <div id="scrim" onClick={closeSidebar} />
      <main ref={main} inert={drawer} id="conversation" tabIndex={-1}>
        <Header
          opener={opener}
          open={() => setOpen(true)}
          choose={choose}
          details={() => setPopup("details")}
        />
        <Suspense
          fallback={
            <p role="status" className="m-auto">
              正在加载对话…
            </p>
          }
        >
          <Chat input={input} choose={choose} mobile={small} />
        </Suspense>
      </main>
      {popup === "projects" && <ProjectDialog source={source} close={close} choose={create} />}
      {popup === "help" && <Guide close={close} />}
      {popup === "details" && <Details close={close} />}
    </div>
  )
}
