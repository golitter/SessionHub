import { useEffect, useLayoutEffect, useState, type RefObject } from "react"
import { ChevronRight, Folder, Info, Moon, PanelLeft, RefreshCw, SquarePen, Sun } from "lucide-react"
import { useWorkspace, useView } from "@/app/context"
import { folder } from "@/features/sessions/catalog"
import { IconButton } from "@/components/ui/button"

interface Props {
  open: () => void
  opener: RefObject<HTMLButtonElement | null>
  choose: () => void
  details: () => void
}

export function Header({ open, opener, choose, details }: Props) {
  const workspace = useWorkspace()
  const { current, connected, sending, reading } = useView((s) => s)
  const agent = current?.agent ?? workspace.repo.projects[0]?.agent
  useEffect(() => {
    if (!connected || !agent) return
    const previous = document.title
    document.title = (agent === "dsh" ? "DSH" : "Codex") + " · SessionHub"
    return () => {
      document.title = previous
    }
  }, [agent, connected])
  const [dark, setDark] = useState(() => document.documentElement.classList.contains("dark"))
  useLayoutEffect(() => {
    document.documentElement.classList.toggle("dark", dark)
    document
      .querySelector('meta[name="theme-color"]')
      ?.setAttribute("content", dark ? "#1b1d26" : "#ffffff")
  }, [dark])
  return (
    <header>
      <IconButton id="open" label="打开会话列表" ref={opener} onClick={open}>
        <PanelLeft />
      </IconButton>
      {current && (
        <div className="crumb">
          <Folder />
          <span title={current.cwd}>{folder(current)}</span>
          <ChevronRight />
        </div>
      )}
      <h1 id="title">{current?.title || current?.id || "暂无会话"}</h1>
      {!connected && <span id="example">示例</span>}
      <div className="actions ml-auto flex items-center gap-[6px]">
        {connected && (
          <IconButton id="quickNew" label="新建会话" onClick={choose} disabled={!!sending}>
            <SquarePen />
          </IconButton>
        )}
        {connected && current && !current.projectId && (
          <IconButton
            id="reload"
            label="刷新对话"
            disabled={!!sending || reading}
            onClick={() => workspace.loadHistory()}
          >
            <RefreshCw />
          </IconButton>
        )}
        <IconButton label={dark ? "切换浅色模式" : "切换深色模式"} onClick={() => setDark(!dark)}>
          {dark ? <Sun /> : <Moon />}
        </IconButton>
        {current && (
          <IconButton label="会话详情" onClick={details}>
            <Info />
          </IconButton>
        )}
      </div>
    </header>
  )
}
