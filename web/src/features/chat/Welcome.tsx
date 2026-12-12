import { Folder, MessageSquare } from "lucide-react"
import { AgentLogo } from "@/components/AgentLogo"
import { Button } from "@/components/ui/button"
import { useListing, useView } from "@/app/context"
import { folder, sourceName } from "@/features/sessions/catalog"

export function Welcome({ choose }: { choose: () => void }) {
  const { projects, proxies, assistants } = useListing()
  const current = useView((s) => s.current)
  const missing = useView((s) => s.missing)
  return (
    <div className="welcome flex flex-col items-center text-center">
      {current?.independent ? (
        <AgentLogo agent={current.agent} className="size-[44px]" />
      ) : !current && assistants ? (
        <MessageSquare />
      ) : (
        <Folder />
      )}
      {current?.projectId ? (
        missing ? (
          <>
            <h2>{folder(current)}</h2>
            <p>{current.independent ? "此助手暂时不可用。" : "此项目无法再新建会话。"}</p>
          </>
        ) : current.independent ? (
          <>
            <h2>新建独立会话</h2>
            <p>{sourceName(current)}</p>
            <p>发送第一条消息时，系统会为这次会话创建独立的工作目录。</p>
          </>
        ) : (
          <>
            <h2>在 {folder(current)} 开始新会话</h2>
            <p>{current.cwd}</p>
            <p>发送第一条消息时，将在此目录创建 {sourceName(current)} 会话。</p>
          </>
        )
      ) : assistants?.length ? (
        <>
          <h2>开始新会话</h2>
          <p>使用助手开始独立会话，也可以点击项目旁的加号在该项目中开始。</p>
          <Button onClick={choose}>选择助手</Button>
        </>
      ) : !assistants && projects.length ? (
        <>
          <h2>开始新会话</h2>
          <p>选择一个项目，发送你的第一条消息。</p>
          <Button onClick={choose}>选择项目</Button>
        </>
      ) : proxies || assistants ? (
        <>
          <h2>{proxies?.length === 0 ? "尚未配置代理" : "暂无可用会话"}</h2>
          <p>可在会话列表查看代理状态。代理上线后，项目和会话会自动更新。</p>
        </>
      ) : (
        <>
          <h2>暂无会话</h2>
          <p>
            尚未配置可新建会话的项目。请在 projects.json 中列出目录或启动时使用
            -project，或在原应用中创建会话后刷新列表。
          </p>
        </>
      )}
    </div>
  )
}
