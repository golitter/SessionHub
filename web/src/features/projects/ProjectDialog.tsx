import { Folder, ChevronRight } from "lucide-react"
import { useListing } from "@/app/context"
import type { Project } from "@/api/types"
import { Dialog } from "@/components/ui/dialog"
import { Button } from "@/components/ui/button"
import { sourceName } from "@/features/sessions/catalog"

export function ProjectDialog({
  close,
  choose,
}: {
  close: () => void
  choose: (project: Project) => void
}) {
  const { projects, proxies } = useListing()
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
