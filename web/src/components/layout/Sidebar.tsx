import {
  useLayoutEffect,
  useRef,
  useState,
  type Dispatch,
  type RefObject,
  type SetStateAction,
} from "react"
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
import { logo, proxyName, useListing, useTimeline, useView, useWorkspace } from "@/app/context"
import type { Project, Session } from "@/api/types"
import {
  creationProjects,
  folder,
  matchesSource,
  projectDraft,
  projectKey,
  sourceKey,
  sourceName,
} from "@/features/sessions/catalog"
import { AgentLogo } from "@/components/AgentLogo"
import { Button, IconButton } from "@/components/ui/button"
import { SourceFilter } from "./SourceFilter"
import { badgeLabels, rowStatus } from "./runStatus"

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
  source: string
  setSource: Dispatch<SetStateAction<string>>
  search: RefObject<HTMLInputElement | null>
  collapse: RefObject<HTMLButtonElement | null>
  close: () => void
  choose: () => void
  guide: () => void
  create: (p: Project) => void
  select: (s: Session) => void
}

const independentGroup = "independent"

export function Sidebar({
  search,
  collapse,
  close,
  choose,
  guide,
  create,
  select,
  source,
  setSource,
}: Props) {
  const workspace = useWorkspace()
  const view = useView((s) => s)
  const { current, connected, listing, sending, listError, status } = view
  const timeline = useTimeline(current)
  const queued = useStore(workspace.outbox.store, (state) => state.queued)
  const list = useListing()
  const { sessions, assistants, proxies, nextCursor } = list
  const projects = creationProjects(list)
  const targets = [...projects, ...(assistants ?? [])]
  const drafts = useStore(
    workspace.outbox.store,
    useShallow((state) =>
      targets.filter((p) => state.drafts.get(projectDraft(p).id)?.text).map((p) => p.id),
    ),
  )
  const [filter, setFilter] = useState("")
  const [folded, setFolded] = useState(new Set<string>())
  const nav = useRef<HTMLElement>(null)

  const currentGroup = current?.independent ? independentGroup : current && projectKey(current)
  const currentSource = current && sourceKey(current)
  const creating = !!current?.projectId
  useLayoutEffect(() => {
    if (creating && currentGroup) {
      setFilter("")
      setSource((old) => (old === currentSource || old === current?.agent ? old : ""))
      setFolded((old) => {
        const next = new Set(old)
        next.delete(currentGroup)
        return next
      })
    }
    nav.current?.querySelector("[aria-current]")?.scrollIntoView({ block: "nearest" })
  }, [current?.id, creating, current?.agent, currentGroup, currentSource, setSource])

  const query = filter.trim().toLowerCase()
  function matches(item: Project | Session, label: string) {
    if (!matchesSource(item, source)) return false
    return [
      label,
      item.independent ? undefined : item.cwd,
      item.id,
      item.nativeId,
      item.agent,
      item.proxyName,
      item.proxyId,
    ].some((v) => v?.toLowerCase().includes(query))
  }
  const groups = new Map<string, Session[]>()
  const independent: Session[] = []
  const allowed = new Map(projects.map((p) => [projectKey(p), p]))
  for (const p of targets) {
    if (!matches(p, p.name)) continue
    const draft = projectDraft(p)
    const active = current?.id === draft.id || drafts.includes(p.id)
    if (p.independent) {
      if (active) independent.push(draft)
    } else if (active || !p.fromHistory) {
      groups.set(projectKey(p), active ? [draft] : [])
    }
  }
  for (const s of sessions) {
    if (!matches(s, s.title)) continue
    if (s.independent) {
      independent.push(s)
      continue
    }
    // Read-only examples intentionally mix Codex and DSH under the same folder.
    const key = workspace.preview ? s.cwd : projectKey(s)
    if (!groups.has(key)) groups.set(key, [])
    groups.get(key)!.push(s)
  }
  const keys = [...groups.keys()]
  if (independent.length) keys.push(independentGroup)
  const collapsed = !!keys.length && keys.every((key) => folded.has(key))
  function toggle(key: string) {
    const next = new Set(folded)
    if (next.has(key)) next.delete(key)
    else next.add(key)
    setFolded(next)
  }

  function row(s: Session, project?: Project) {
    const badge = rowStatus(s, view, proxies, queued.get(s.id), timeline)
    const time = s.projectId ? "草稿" : updated(s)
    const origin = sourceName(s)
    const label = s.independent
      ? "继续编辑独立会话 · " + origin
      : ["继续编辑「" + project?.name + "」的新会话", s.proxyId && origin].filter(Boolean).join(" · ")
    return (
      <Button
        key={s.id}
        variant="ghost"
        className="row"
        title={[s.title, origin, !s.independent && s.cwd, !s.projectId && (s.nativeId || s.id)]
          .filter(Boolean)
          .join(" · ")}
        aria-label={s.projectId ? label : undefined}
        aria-description={badge && badgeLabels[badge]}
        aria-current={s.id === current?.id ? true : undefined}
        onClick={() => (s.projectId && project ? create(project) : select(s))}
      >
        {s.independent ? (
          <AgentLogo agent={s.agent} className="size-[18px]" />
        ) : s.projectId ? (
          <SquarePen />
        ) : (
          <MessageSquare />
        )}
        <span>
          {s.readOnly && "子会话 · "}
          {s.blank && (s.title === s.id || s.title === s.nativeId)
            ? "空白会话"
            : s.title || s.nativeId || s.id}
          {s.independent && <small className="source">{origin}</small>}
        </span>
        <small data-run-status={badge} aria-hidden={badge ? true : undefined} title={badge && time}>
          {badge ? badgeLabels[badge] : time}
        </small>
      </Button>
    )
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
      {proxies && (
        <SourceFilter
          proxies={proxies}
          value={source}
          onChange={(key) => {
            setSource(key)
            setFolded(new Set())
          }}
        />
      )}
      <div className="list-head">
        <span>{connected ? (independent.length ? "会话列表" : "项目会话") : "示例项目"}</span>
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
          disabled={!keys.length}
          onClick={() => setFolded(new Set(collapsed ? [] : keys))}
        >
          {collapsed ? <UnfoldVertical /> : <FoldVertical />}
        </IconButton>
      </div>
      <nav ref={nav} aria-label="项目">
        {!!independent.length && (
          <section id="independent" aria-label="独立会话" inert={!!sending}>
            <Button
              variant="ghost"
              className="project"
              aria-expanded={!folded.has(independentGroup)}
              onClick={() => toggle(independentGroup)}
            >
              <MessageSquare />
              <span>独立会话</span>
              <ChevronDown />
            </Button>
            {!folded.has(independentGroup) &&
              independent.map((s) =>
                row(
                  s,
                  assistants?.find((p) => p.id === s.projectId),
                ),
              )}
          </section>
        )}
        <div id="projects" inert={!!sending}>
          {!!independent.length && !!groups.size && (
            <h3 className="m-0 mb-2 px-[10px] text-xs font-medium tracking-wide text-(--muted)">
              项目会话
            </h3>
          )}
          {[...groups].map(([key, entries]) => {
            const project = allowed.get(key)
            const item = project || entries[0]
            const origin = item.proxyId ? sourceName(item) : ""
            const name = project?.name || folder(entries[0])
            return (
              <section key={key}>
                <div className="project-head flex items-center gap-[2px]">
                  <Button
                    variant="ghost"
                    className="project"
                    title={[item.cwd, origin].filter(Boolean).join(" · ")}
                    aria-expanded={!folded.has(key)}
                    onClick={() => toggle(key)}
                  >
                    <Folder />
                    <span>
                      {name}
                      {origin && <small className="source">{origin}</small>}
                    </span>
                    <ChevronDown />
                  </Button>
                  {(project || assistants) && (
                    <IconButton
                      label={["在 " + name + " 新建会话", origin].filter(Boolean).join(" · ")}
                      title={
                        project
                          ? ["在 " + project.cwd + " 新建会话", origin].filter(Boolean).join(" · ")
                          : "此项目暂时无法新建会话"
                      }
                      disabled={!project}
                      onClick={() => project && create(project)}
                    >
                      <Plus />
                    </IconButton>
                  )}
                </div>
                {!folded.has(key) && entries.map((s) => row(s, project))}
              </section>
            )
          })}
          {!keys.length && <p>{query || source ? "没有匹配的会话" : "暂无会话"}</p>}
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
          <strong title={location.host}>{proxies ? "统一后端" : proxyName}</strong>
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
