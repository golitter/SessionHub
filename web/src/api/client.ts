import { QueryClient, type QueryKey } from "@tanstack/react-query"
import type { Cursor, HistoryPage, ProjectPage, SendInput, Session, SessionPage } from "./types"

// One client per browser workspace. The browser always uses its own origin;
// only this layer knows how a proxy is addressed.
const api = "/api/v1"
const headers = { "X-SessionHub": "web" }
const sessionPath = (id: string) => "/sessions/" + encodeURIComponent(id)

export class ApiError extends Error {
  status?: number
  proxyOffline?: boolean
  offer?: string
  finishedRequest?: string
  finishedTurn?: string

  // Only proxy_offline guarantees no forwarding. An interrupted gateway
  // response may have been lost after the assistant started the turn.
  get rejected() {
    return this.proxyOffline || (this.status !== undefined && (this.status < 500 || this.status === 501))
  }
}

export const noReply = "本轮已结束，但没有文字回复。请先核对原会话，重新发送会开启新一轮。"

export function failure(error: unknown) {
  if (error instanceof TypeError) return "无法连接代理，请检查网络和代理运行状态"
  if (error instanceof SyntaxError) return "回复中断，请刷新对话核对发送结果"
  if (!(error instanceof Error)) return "请求失败，请稍后重试"
  return error.message === "DSH turn has no assistant reply" ? noReply : error.message
}

export function browserSession(method: "GET" | "POST" | "DELETE", signal: AbortSignal, key?: string) {
  return fetch(api + "/browser-session", {
    method,
    signal,
    headers: key ? { ...headers, Authorization: "Bearer " + key } : headers,
  })
}

function query(params: { cursor?: Cursor; limit?: number; view?: string }) {
  const search = new URLSearchParams()
  for (const [key, value] of Object.entries(params)) if (value) search.set(key, String(value))
  return search.size ? "?" + search : ""
}

export class ProxyClient {
  readonly cache = new QueryClient({
    defaultOptions: {
      queries: {
        // A single foreground scheduler controls focus, reconnect and backoff.
        networkMode: "always",
        retry: false,
        refetchOnWindowFocus: false,
        refetchOnReconnect: false,
        refetchOnMount: false,
        structuralSharing: false,
      },
      mutations: { retry: false },
    },
  })
  readonly scope = ["local"] as const
  readonly sessionsKey = [...this.scope, "sessions"] as const
  historyKey(session?: Session) {
    return [...this.scope, "history", session?.proxyId, session?.agent, session?.id] as const
  }
  onExpired?: () => void

  // Only reads enter the cache. Abort a superseded fetch synchronously so a
  // fast switch back to the same key cannot reuse an already aborted promise.
  async read<T>(queryKey: QueryKey, signal: AbortSignal, fetchPage: () => Promise<T>) {
    signal.throwIfAborted()
    const cancel = () => {
      void this.cache.cancelQueries({ queryKey, exact: true })
    }
    signal.addEventListener("abort", cancel)
    try {
      const value = await this.cache.fetchQuery({ queryKey, queryFn: fetchPage })
      signal.throwIfAborted()
      return value
    } finally {
      signal.removeEventListener("abort", cancel)
    }
  }

  private async request(path: string, signal: AbortSignal, body?: SendInput) {
    const response = await fetch(api + path, {
      method: body ? "POST" : "GET",
      signal,
      headers: body ? { ...headers, "Content-Type": "application/json" } : headers,
      body: body && JSON.stringify(body),
    })
    if (response.ok) return response
    const result = await response.json().catch(() => null)
    signal.throwIfAborted()
    const status = response.status
    let reason = result?.error || "请求失败，请稍后重试"
    if (status === 401) this.onExpired?.()
    if (status === 409)
      reason = path.startsWith("/projects/")
        ? "项目目录已变化或暂时不可用，请检查代理配置。"
        : "会话被占用。请等当前回复结束，或关闭占用它的应用后重试"
    if (status === 404 && path.startsWith("/projects/"))
      reason = "项目已不在配置列表中，请刷新页面核对。"
    if (status === 502 && result?.code === "subagent_unavailable")
      reason = "DSH 无法核实这条子会话的信息，请在原生 DSH 中查看父会话。"
    const proxyOffline = status === 503 && result?.code === "proxy_offline"
    if (proxyOffline) reason = "此代理已离线，请在代理恢复后刷新列表核对。"
    const error = new ApiError(reason)
    error.status = status
    error.proxyOffline = proxyOffline
    if (status === 409 && result?.code === "active_writer") error.offer = result.requestId
    throw error
  }

  async projects(signal: AbortSignal): Promise<ProjectPage> {
    return (await this.request("/projects", signal)).json()
  }

  async sessions(signal: AbortSignal, cursor?: Cursor, limit?: number): Promise<SessionPage> {
    const response = await this.request("/sessions" + query({ cursor, limit }), signal)
    return response.json()
  }

  async history(id: string, signal: AbortSignal, cursor?: Cursor, limit?: number, compact = false) {
    const params = query({
      cursor,
      limit,
      view: compact ? "messages" : undefined,
    })
    const response = await this.request(sessionPath(id) + "/history" + params, signal)
    const page: HistoryPage = await response.json()
    signal.throwIfAborted()
    if (page.sessionId !== id) throw new Error("会话不匹配，请刷新列表")
    return page
  }

  send(session: Session, data: SendInput, signal: AbortSignal) {
    const path = session.projectId
      ? "/projects/" + encodeURIComponent(session.projectId) + "/sessions"
      : sessionPath(session.id) + "/messages"
    return this.request(path, signal, data)
  }

  async enqueue(id: string, data: Required<SendInput>, signal: AbortSignal) {
    const response = await this.request(sessionPath(id) + "/queue", signal, data)
    const receipt = await response.json()
    signal.throwIfAborted()
    if (
      response.status !== 202 ||
      receipt.sessionId !== id ||
      receipt.requestId !== data.requestId ||
      !receipt.queueId
    )
      throw new Error("队列回执不匹配")
  }
}
