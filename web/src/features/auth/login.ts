import { createStore } from "zustand/vanilla"
import { ApiError, browserSession, failure } from "@/api/client"
import { forgetSessions } from "@/features/sessions/catalog"

type Mode = "login" | "restore" | "load" | "logout"
interface LoginState {
  unified?: boolean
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

export function createLogin({ enter, lock }: Options) {
  const store = createStore<LoginState>(() => ({ status: "正在检查登录状态…" }))
  let unified = false
  const show = (next: LoginState = {}) => store.setState({ ...next, unified }, true)
  let active: AbortController | undefined
  let tabs: BroadcastChannel | undefined

  function expire() {
    if (!store.getState().connected) return
    lock("expired")
    show({ error: "登录已失效，请重新登录。当前页面的草稿已保留。" })
  }

  async function connect(mode: Mode, key?: string) {
    if (active) return
    if (mode === "login" && !key)
      return show({ error: unified ? "请输入统一后端的访问令牌" : "请输入访问令牌或邮件登录码" })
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
        if (mode === "logout") {
          if (!response.ok) throw new Error("未能确认退出，请重试。")
          tabs?.postMessage("logout")
          return show()
        }
        if (response.status === 204) return show()
        if (response.status === 401)
          return show({
            error: unified
              ? "访问令牌无效，请核对统一后端的网页令牌"
              : key?.startsWith("SHM-")
                ? "邮件登录码无效、已使用或已过期，请使用本次启动的终端令牌"
                : "访问令牌无效，请核对启动代理的终端",
          })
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
