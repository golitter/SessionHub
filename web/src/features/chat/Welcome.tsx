import { Folder } from "lucide-react"
import { Button } from "@/components/ui/button"
import { useListing, useView } from "@/app/context"
import { folder, sourceName } from "@/features/sessions/catalog"

export function Welcome({ choose }: { choose: () => void }) {
  const { projects, proxies } = useListing()
  const current = useView((s) => s.current)
  const missing = useView((s) => s.missing)
  return (
    <div className="welcome flex flex-col items-center text-center">
      <Folder />
      {current?.projectId ? (
        missing ? (
          <>
            <h2>{folder(current)}</h2>
            <p>此项目无法再新建会话。</p>
          </>
        ) : (
          <>
            <h2>在 {folder(current)} 开始新会话</h2>
            <p>{current.cwd}</p>
            <p>发送第一条消息时，将创建独立的 {sourceName(current)} 会话。</p>
          </>
        )
      ) : projects.length ? (
        <>
          <h2>开始新会话</h2>
          <p>选择一个项目，发送你的第一条消息。</p>
          <Button onClick={choose}>选择项目</Button>
        </>
      ) : proxies ? (
        <>
          <h2>{proxies.length ? "暂无可用会话" : "尚未配置代理"}</h2>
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
