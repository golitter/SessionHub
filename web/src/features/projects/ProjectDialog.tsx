import { Folder, ChevronRight } from "lucide-react"
import { useListing } from "@/app/context"
import type { Project } from "@/api/types"
import { AgentLogo } from "@/components/AgentLogo"
import { Dialog } from "@/components/ui/dialog"
import { Button } from "@/components/ui/button"
import { agentName, assistantChoices, sourceKey, sourceName } from "@/features/sessions/catalog"

export function ProjectDialog({
  close,
  choose,
  source,
}: {
  close: () => void
  choose: (project: Project) => void
  source: string
}) {
  const list = useListing()
  const { projects, proxies, assistants } = list
  if (assistants) {
    const choices = assistantChoices(list, source)
    const servers = new Map<string, typeof choices>()
    for (const item of choices) {
      const key = item.proxyId || ""
      if (!servers.has(key)) servers.set(key, [])
      servers.get(key)!.push(item)
    }
    return (
      <Dialog title="选择助手" onDismiss={close}>
        <p>发送第一条消息时，系统会为这次会话创建独立的工作目录。</p>
        <div id="choices">
          {!choices.length && <p>暂无可用助手，请检查筛选条件和代理状态。</p>}
          {[...servers].map(([id, items]) => (
            <section key={id} className="grid gap-2">
              {id && (
                <h3 className="mt-2 mb-0 text-sm font-medium wrap-anywhere">
                  {items[0].proxyName || id}
                </h3>
              )}
              {items.map((item) => {
                const { project } = item
                return (
                  <Button
                    key={sourceKey(item)}
                    aria-label={sourceName(item)}
                    variant="ghost"
                    disabled={!project}
                    onClick={() => project && choose(project)}
                  >
                    <AgentLogo agent={item.agent} className="size-[24px]" />
                    <span>{agentName(item)}</span>
                    {project ? (
                      <ChevronRight />
                    ) : (
                      <small className="ml-auto">{item.offline ? "离线" : "暂不可用"}</small>
                    )}
                  </Button>
                )
              })}
            </section>
          ))}
        </div>
      </Dialog>
    )
  }
  return (
    <Dialog title="选择项目" onDismiss={close}>
      <p>选择一个已配置的项目，发送第一条消息时创建会话。</p>
      <div id="choices">
        {!projects.length && (
          <p>
            {proxies
              ? "暂无可用项目，请检查代理状态和项目配置。"
              : "尚未配置可新建会话的项目。请在 projects.json 中列出目录或启动时使用 -project。"}
          </p>
        )}
        {projects.map((project) => (
          <Button key={project.id} variant="ghost" onClick={() => choose(project)}>
            <Folder />
            <span>
              {project.name}
              {project.proxyId && <small>{sourceName(project)}</small>}
              <small>{project.cwd}</small>
            </span>
            <ChevronRight />
          </Button>
        ))}
      </div>
    </Dialog>
  )
}
