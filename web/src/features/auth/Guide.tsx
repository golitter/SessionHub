import { Dialog } from "@/components/ui/dialog"
import { lan, proxyName } from "@/app/context"

export function Guide({ close, unified }: { close: () => void; unified?: boolean }) {
  if (unified)
    return (
      <Dialog title="连接统一后端" onDismiss={close}>
        <p>
          使用启动统一后端时设置的网页令牌 <code>SESSIONHUB_TOKEN</code>{" "}
          登录。每台代理的连接令牌仅供代理进程使用。
        </p>
        <p>登录后可以在侧栏查看各台机器的连接状态，按代理或助手筛选会话。</p>
        <p>本浏览器的登录有效期为 7 天。退出、到期或后端重启后需重新登录。</p>
      </Dialog>
    )

  return (
    <Dialog title={"连接" + proxyName} onDismiss={close}>
      {lan ? (
        <p>
          请核对当前网址和代理终端显示的局域网地址。HTTP
          会明文传输令牌和对话内容，请仅在可信的局域网中连接。
        </p>
      ) : (
        <>
          <p>在电脑上启动 SessionHub 代理，选择要查看的助手。</p>
          <pre>sessionhub serve</pre>
          <p>默认连接 Codex。要读取 DSH 会话，请使用以下命令。</p>
          <pre>sessionhub serve -agent dsh</pre>
          <p>
            可在用户配置目录的 <code>sessionhub/projects.json</code> 中列出项目，或用一个或多个{" "}
            <code>-project</code> 指定这次启动允许新建会话的目录。
          </p>
          <pre>sessionhub serve -project .</pre>
        </>
      )}
      <p>
        从运行代理的电脑终端复制 <code>SessionHub bearer token</code>{" "}
        后面的令牌，粘贴到登录页。如果已设置 <code>SESSIONHUB_TOKEN</code>，请使用自己设置的值。
      </p>
      <p>
        如果启用了启动邮件，也可以粘贴邮件中的一次性登录码。登录码 10 分钟内可用一次，登录后有效 1
        小时。终端令牌登录有效 7 天。
      </p>
      <p>
        同一浏览器再次打开此地址会恢复登录。退出登录、登录过期或代理重启后需重新登录。公共设备用完请退出。
      </p>
    </Dialog>
  )
}
