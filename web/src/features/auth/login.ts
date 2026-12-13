import { createStore } from "zustand/vanilla"
import { ApiError, browserSession, failure } from "@/api/client"
import { forgetSessions } from "@/features/sessions/catalog"

type Mode = "login" | "restore" | "load" | "logout"
export type MailLogin = "disabled" | "enabled" | "persistent"

export const credentials = {
  disabled: {
    label: "统一后端访问令牌",
    placeholder: "请输入网页令牌",
    hint: "本浏览器记住登录 7 天。",
  },
  enabled: {
    label: "访问令牌或邮件登录码",
    placeholder: "请输入令牌或登录码",
    hint: "令牌登录有效 7 天，邮件登录有效 1 小时。",
  },
  persistent: {
    label: "邮件密钥或网页令牌",
    placeholder: "请输入邮件密钥或网页令牌",
    hint: "邮件密钥可重复使用。本浏览器记住登录 7 天。",
  },
}

interface LoginState {
  unified?: boolean
  mailLogin?: MailLogin
  status?: string
  error?: string
  retry?: Exclude<Mode, "login">
  connected?: boolean
}

export type LockReason = "expired" | "logout" | "leave"

interface Options {
  enter(signal: AbortSignal, deadline: number): Promise<void>
  lock(reason: LockReason): void
}

function unifiedMailLogin(response: Response): MailLogin {
  const mode = response.headers.get("X-SessionHub-Mail-Login")
  return mode === "enabled" || mode === "persistent" ? mode : "disabled"
}

export function createLogin({ enter, lock }: Options) {
  const store = createStore<LoginState>(() => ({ status: "正在检查登录状态…" }))
  let unified = false
  let mailLogin: MailLogin = "enabled"
  const show = (next: LoginState = {}) => store.setState({ ...next, unified, mailLogin }, true)
  let active: AbortController | undefined
  let hints: AbortController | undefined
  let tabs: BroadcastChannel | undefined

  // Restarting the server can change the available login methods. Read the
  // hints only, even if another tab has already established a valid session.
  async function refreshHints() {
    const task = new AbortController()
    hints = task
    const timer = setTimeout(() => task.abort(), 5000)
    try {
      const response = await browserSession("GET", task.signal)
      if (task.signal.aborted || !response.ok || response.headers.get("X-SessionHub-Mode") !== "unified")
        return
      mailLogin = unifiedMailLogin(response)
      store.setState({ mailLogin })
    } catch {
      // Keep the last known hints and leave the login form usable.
    } finally {
      clearTimeout(timer)
      if (hints === task) hints = undefined
    }
  }

  function expire() {
    if (!store.getState().connected) return
    lock("expired")
    show({ error: "登录已失效，请重新登录。当前页面的草稿已保留。" })
    if (unified) void refreshHints()
  }

  async function connect(mode: Mode, key?: string) {
    if (active) return
    hints?.abort()
    if (mode === "login" && !key) return show({ error: "请输入" + credentials[mailLogin].label })
    if (mode === "logout") {
      forgetSessions()
      lock("logout")
    }
    const task = new AbortController()
    active = task
    const deadline = Date.now() + 60000
    const timer = setTimeout(() => task.abort(), 60000)
    let retry: LoginState["retry"] = mode === "logout" ? "logout" : "restore"
    show({ status: mode === "logout" ? "正在退出…" : "正在连接代理…" })
    try {
      if (mode !== "load") {
        const response = await browserSession(
          mode === "logout" ? "DELETE" : key ? "POST" : "GET",
          task.signal,
          key,
        )
        task.signal.throwIfAborted()
        unified = response.headers.get("X-SessionHub-Mode") === "unified"
        mailLogin = unified ? unifiedMailLogin(response) : "enabled"
        if (mode === "logout") {
          if (!response.ok) throw new Error("未能确认退出，请重试。")
          tabs?.postMessage("logout")
          return show()
        }
        if (response.status === 204) return show()
        if (response.status === 401) {
          if (mailLogin === "persistent") {
            if (key?.startsWith("SHM-"))
              return show({ error: "请使用以 SHK- 开头的长期密钥或统一后端的网页令牌。" })
            return show({ error: "网页令牌或长期密钥无效，请核对统一后端的登录凭据。" })
          }
          if (mailLogin === "enabled" && key?.startsWith("SHM-"))
            return show({
              error: unified
                ? "邮件登录码无效、已使用或已过期，请使用统一后端的网页令牌"
                : "邮件登录码无效、已使用或已过期，请使用本次启动的终端令牌",
            })
          return show({
            error: unified
              ? "访问令牌无效，请核对统一后端的网页令牌"
              : "访问令牌无效，请核对启动代理的终端",
          })
        }
        if (!response.ok) throw new Error("无法确认登录，请检查代理状态。")
      }
      // The browser now holds the cookie. Never exchange a single-use code twice.
      retry = "load"
      await enter(task.signal, deadline)
      if (active === task) show({ connected: true })
    } catch (error) {
      if (active !== task) return
      if (error instanceof ApiError && error.status === 401) {
        show({ error: "未能恢复登录，请允许此站点使用 Cookie 后重新登录。" })
      } else {
        show({ error: task.signal.aborted ? "读取超时，请检查网络后重试" : failure(error), retry })
      }
    } finally {
      clearTimeout(timer)
      task.abort()
      if (active === task) active = undefined
    }
  }

  function cancel() {
    hints?.abort()
    active?.abort()
    active = undefined
  }

  function mountPrivatePage() {
    let mounted = true
    // Do not start a restore from an effect already cleaned up in StrictMode.
    queueMicrotask(() => {
      if (mounted) void connect("restore")
    })
    return () => {
      mounted = false
      cancel()
      lock("leave")
      show(store.getInitialState())
    }
  }

  function mount(signal: AbortSignal) {
    if (typeof BroadcastChannel === "function") {
      tabs = new BroadcastChannel("sessionhub-login")
      tabs.onmessage = (event) => {
        if (event.data !== "logout") return
        cancel()
        forgetSessions()
        lock("logout")
        show()
      }
    }
    signal.addEventListener(
      "abort",
      () => {
        cancel()
        tabs?.close()
        tabs = undefined
      },
      { once: true },
    )
  }
  return { store, connect, expire, mount, mountPrivatePage }
}
