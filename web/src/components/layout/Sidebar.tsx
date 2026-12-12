import { useLayoutEffect, useRef, useState, type RefObject } from "react"
import { useStore } from "zustand"
import { useShallow } from "zustand/react/shallow"
import {
  ChevronDown,
  CircleHelp,
  FoldVertical,
  Folder,
  LogOut,
  MessageSquare,
  Monitor,
  PanelLeft,
  Plus,
  RefreshCw,
  Search,
  SquarePen,
  UnfoldVertical,
} from "lucide-react"
import { logo, proxyName, useListing, useProjects, useView, useWorkspace } from "@/app/context"
import type { Project, Session } from "@/api/types"
import { agentName, folder, projectDraft } from "@/features/sessions/catalog"
import { Button, IconButton } from "@/components/ui/button"

function updated(session: Session) {
  if ("time" in session && typeof session.time === "string") return session.time
  if (!session.updatedAt) return ""
  const date = new Date(session.updatedAt * 1000)
  const today = date.toDateString() === new Date().toDateString()
  return date.toLocaleString(
    "zh-CN",
    today ? { hour: "2-digit", minute: "2-digit" } : { month: "numeric", day: "numeric" },
  )
}

interface Props {
  search: RefObject<HTMLInputElement | null>
  collapse: RefObject<HTMLButtonElement | null>
  close: () => void
  choose: () => void
  guide: () => void
  create: (p: Project) => void
  select: (s: Session) => void
}

export function Sidebar({ search, collapse, close, choose, guide, create, select }: Props) {
  const workspace = useWorkspace()
  const { current, connected, listing, sending, listError, status } = useView((s) => s)
  const { sessions, nextCursor } = useListing()
  const projects = useProjects()
  const drafts = useStore(
    workspace.outbox.store,
    useShallow((state) =>
      projects.filter((p) => state.drafts.get(projectDraft(p).id)?.text).map((p) => p.id),
    ),
  )
  const [filter, setFilter] = useState("")
  const [folded, setFolded] = useState(new Set<string>())
  const nav = useRef<HTMLElement>(null)

  useLayoutEffect(() => {
    if (current?.projectId) {
      setFilter("")
      setFolded((old) => {
        const next = new Set(old)
        next.delete(current.cwd)
        return next
      })
    }
    nav.current?.querySelector("[aria-current]")?.scrollIntoView({ block: "nearest" })
  }, [current?.id, current?.projectId, current?.cwd])

  const query = filter.trim().toLowerCase()
  const groups = new Map<string, Session[]>()
  const allowed = new Map(projects.map((p) => [p.cwd, p]))
  for (const p of projects) {
    if (![p.cwd, p.name].some((v) => v.toLowerCase().includes(query))) continue
    const draft = projectDraft(p)
    groups.set(p.cwd, current?.id === draft.id || drafts.includes(p.id) ? [draft] : [])
  }
  for (const s of sessions) {
    if (![s.title, s.cwd, s.id, s.agent].some((v) => v?.toLowerCase().includes(query))) continue
    if (!groups.has(s.cwd)) groups.set(s.cwd, [])
    groups.get(s.cwd)!.push(s)
  }
  const collapsed = !!groups.size && [...groups.keys()].every((cwd) => folded.has(cwd))
  function toggle(cwd: string) {
    const next = new Set(folded)
    if (next.has(cwd)) next.delete(cwd)
    else next.add(cwd)
    setFolded(next)
  }

  return (
    <aside id="sidebar" aria-label="会话列表">
      <div className="brand" translate="no">
        <img src={logo} alt="" width="36" height="36" />
        SessionHub
        <IconButton ref={collapse} label="收起会话列表" onClick={close}>
          <PanelLeft />
        </IconButton>
      </div>
      {connected && (
        <Button variant="ghost" className="new-session" onClick={choose} disabled={!!sending}>
          <SquarePen />
          新建会话
        </Button>
      )}
      <label className="search">
        <Search />
        <input
          ref={search}
          id="search"
          type="search"
          name="search"
          autoComplete="off"
          placeholder="搜索会话…"
          aria-label="搜索会话"
          aria-keyshortcuts="Control+k Meta+k"
          value={filter}
          onChange={(e) => {
            setFilter(e.target.value)
            setFolded(new Set())
          }}
        />
        <kbd>Ctrl K</kbd>
      </label>
      <div className="list-head">
        <span>{connected ? "项目会话" : "示例项目"}</span>
        {connected && (
          <IconButton
            id="reloadList"
            label="刷新会话列表"
            onClick={() => workspace.loadList()}
            disabled={listing || !!sending}
          >
            <RefreshCw />
          </IconButton>
        )}
        <IconButton
          label={collapsed ? "展开全部项目" : "折叠全部项目"}
          disabled={!groups.size}
          onClick={() => setFolded(new Set(collapsed ? [] : groups.keys()))}
        >
          {collapsed ? <UnfoldVertical /> : <FoldVertical />}
        </IconButton>
      </div>
      <nav ref={nav} aria-label="项目">
        <div id="projects" inert={!!sending}>
          {[...groups].map(([cwd, entries]) => {
            const project = allowed.get(cwd)
            return (
              <section key={cwd}>
                <div className="project-head flex items-center gap-[2px]">
                  <Button
                    variant="ghost"
                    className="project"
                    title={cwd}
                    aria-expanded={!folded.has(cwd)}
                    onClick={() => toggle(cwd)}
                  >
                    <Folder />
                    <span>{project?.name || folder(entries[0])}</span>
                    <ChevronDown />
                  </Button>
                  {project && (
                    <IconButton
                      label={"在 " + project.name + " 新建会话"}
                      title={"在 " + cwd + " 新建会话"}
                      onClick={() => create(project)}
                    >
                      <Plus />
                    </IconButton>
                  )}
                </div>
                {!folded.has(cwd) &&
                  entries.map((s) => (
                    <Button
                      key={s.id}
                      variant="ghost"
                      className="row"
                      title={[s.title, agentName(s), s.cwd, !s.projectId && s.id]
                        .filter(Boolean)
                        .join(" · ")}
                      aria-label={s.projectId ? "继续编辑「" + project?.name + "」的新会话" : undefined}
                      aria-current={s.id === current?.id ? true : undefined}
                      onClick={() => (s.projectId && project ? create(project) : select(s))}
                    >
                      {s.projectId ? <SquarePen /> : <MessageSquare />}
                      <span>
                        {s.readOnly && "子会话 · "}
                        {s.blank && s.title === s.id ? "空白会话" : s.title || s.id}
                      </span>
                      <small>{s.projectId ? "草稿" : updated(s)}</small>
                    </Button>
                  ))}
              </section>
            )
          })}
          {!groups.size && <p>{query ? "没有匹配的会话" : "暂无会话"}</p>}
        </div>
        <Button
          id="moreSessions"
          variant="plain"
          onClick={() => workspace.loadList(nextCursor)}
          disabled={!!sending || listing}
          hidden={!nextCursor}
        >
          加载更多会话
        </Button>
        {listError && (
          <p id="listError" role="alert">
            {listError}
          </p>
        )}
      </nav>
      <div className="connection">
        <span className="device">
          <Monitor />
        </span>
        <div>
          <strong title={location.host}>{proxyName}</strong>
          <span id="status" role="status">
            {status}
          </span>
        </div>
        {connected ? (
          <IconButton label="断开连接" onClick={() => workspace.login.connect("logout")}>
            <LogOut />
          </IconButton>
        ) : (
          <IconButton label="如何连接" onClick={guide}>
            <CircleHelp />
          </IconButton>
        )}
      </div>
    </aside>
  )
}
