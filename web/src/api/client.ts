import { QueryClient, type QueryKey } from "@tanstack/react-query"
import { decodeOutput } from "./outputFiles"
import type {
  ApprovalDecision,
  ApprovalRequest,
  Cursor,
  HistoryPage,
  OutputFile,
  ProjectPage,
  SendInput,
  Session,
  SessionPage,
  StopInput,
} from "./types"

// One client per browser workspace. The browser always uses its own origin;
// only this layer knows how a proxy is addressed.
const api = "/api/v1"
const headers = { "X-SessionHub": "web" }
const sessionPath = (id: string) => "/sessions/" + encodeURIComponent(id)

export class ApiError extends Error {
  status?: number
  code?: string
  proxyOffline?: boolean
  offer?: string
  finishedRequest?: string
  finishedTurn?: string
  interruptedText?: string

  historyCheckFailed?: boolean

  // The proxy explicitly identifies failures that occurred before creation.
  // An ordinary gateway error may follow an already submitted turn.
  get rejected() {
    return (
      this.proxyOffline ||
      this.historyCheckFailed ||
      (this.status !== undefined && (this.status < 500 || this.status === 501))
    )
  }
}

function rejectedImageChunk(err: unknown) {
  if (!(err instanceof ApiError)) return false
  return (
    (err.status === 400 && (err.code === "invalid_body" || err.code === "upload_interrupted")) ||
    (err.status === 408 && err.code === "upload_timeout") ||
    (err.status === 413 && err.code === "upload_too_large")
  )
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

function query(params: {
  cursor?: Cursor
  limit?: number
  view?: string
  model?: string
  images?: string
}) {
  const search = new URLSearchParams()
  for (const [key, value] of Object.entries(params)) if (value) search.set(key, String(value))
  return search.size ? "?" + search : ""
}

export interface ImageUploadProgress {
  image: number
  count: number
  uploadedBytes: number
  totalBytes: number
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

  private async request(
    path: string,
    signal: AbortSignal,
    body?: object,
    {
      creation,
      asBytes,
      file,
      approval,
    }: { creation?: Session; asBytes?: boolean; file?: boolean; approval?: boolean } = {},
  ) {
    const json = body && JSON.stringify(body)
    const response = await fetch(api + path, {
      ...((file || approval) && { mode: "same-origin", redirect: "error", cache: "no-store" }),
      method: body ? "POST" : "GET",
      signal,
      headers: body ? { ...headers, "Content-Type": "application/json" } : headers,
      body: asBytes ? new TextEncoder().encode(json) : json,
    })
    if (response.ok) return response
    const result = await response.json().catch(() => null)
    signal.throwIfAborted()
    const status = response.status
    let reason = result?.error || "请求失败，请稍后重试"
    if (status === 401) this.onExpired?.()
    if (creation && status === 409)
      reason = creation.independent
        ? "无法创建独立工作目录，请检查代理所在机器的目录权限。"
        : "项目目录已变化或暂时不可用，请刷新会话列表核对。"
    else if (status === 409 && !file) reason = "会话被占用。请等当前回复结束，或关闭占用它的应用后重试"
    if (creation && status === 404)
      reason = creation.independent
        ? "此助手暂时无法新建会话，请刷新会话列表后重新选择。"
        : "此项目暂时无法新建会话，请刷新会话列表核对。"
    if (status === 502 && result?.code === "subagent_unavailable")
      reason = "DSH 无法核实这条子会话的信息，请在原生 DSH 中查看父会话。"
    const proxyOffline = status === 503 && result?.code === "proxy_offline"
    if (proxyOffline) reason = "此代理已离线，请在代理恢复后刷新列表核对。"
    const historyCheckFailed =
      creation?.fromHistory &&
      (status === 502 || status === 504) &&
      result?.code === "history_check_failed"
    if (historyCheckFailed) reason = "暂时无法核对历史项目，尚未创建会话。请刷新列表后重试。"
    const error = new ApiError(reason)
    error.status = status
    error.code = result?.code
    error.proxyOffline = proxyOffline
    error.historyCheckFailed = historyCheckFailed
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

  async history(
    id: string,
    signal: AbortSignal,
    cursor?: Cursor,
    limit?: number,
    compact = false,
    extra?: "model" | "images",
  ) {
    const params = query({
      cursor,
      limit,
      view: compact ? "messages" : undefined,
      model: extra === "model" ? "1" : undefined,
      images: extra === "images" ? "only" : undefined,
    })
    const response = await this.request(sessionPath(id) + "/history" + params, signal)
    const page: HistoryPage = await response.json()
    signal.throwIfAborted()
    if (page.sessionId !== id) throw new Error("会话不匹配，请刷新列表")
    return page
  }

  async outputFile(sessionId: string, file: OutputFile, signal: AbortSignal) {
    const path = sessionPath(sessionId) + "/files?id=" + encodeURIComponent(file.id)
    const response = await this.request(path, signal, undefined, { file: true })
    const payload = await response.json()
    signal.throwIfAborted()
    return decodeOutput(payload, sessionId, file)
  }

  async uploadImages(
    session: Session,
    images: readonly string[],
    signal: AbortSignal,
    onProgress?: (progress: ImageUploadProgress) => void,
  ) {
    const path =
      (session.projectId
        ? "/projects/" + encodeURIComponent(session.projectId)
        : sessionPath(session.id)) + "/images"
    const ids: string[] = []
    // The proxy counts ASCII data URL bytes. Only validated offsets count,
    // including when a rejected chunk is split into smaller requests.
    const totalBytes = images.reduce((sum, image) => sum + image.length, 0)
    let uploadedBytes = 0
    const report = () =>
      onProgress?.({ image: ids.length + 1, count: images.length, uploadedBytes, totalBytes })
    let size = 384 * 1024
    const small = 64 * 1024
    for (const image of images) {
      signal.throwIfAborted()
      report()
      let imageId: string | undefined
      for (let offset = 0; offset < image.length;) {
        const data = image.slice(offset, offset + size)
        let response: Response
        try {
          const part = { imageId, offset, data }
          // Keep JSON on the wire but avoid the browser's string upload path
          // on fallback, including when the whole image fits in one chunk.
          response = await this.request(path, signal, part, { asBytes: size === small })
        } catch (err) {
          // Only these gateway rejections occur before forwarding. Never replay
          // an ambiguous request, an accepted chunk or the actual message.
          signal.throwIfAborted()
          if (size === small || !rejectedImageChunk(err)) throw err
          size = small
          continue
        }
        const chunk = await response.json().catch(() => null)
        signal.throwIfAborted()
        if (
          typeof chunk?.imageId !== "string" ||
          !/^[0-9a-f]{32}$/.test(chunk.imageId) ||
          (imageId && imageId !== chunk.imageId) ||
          chunk.offset !== offset + data.length
        )
          throw new Error("图片上传回执不匹配")
        imageId = chunk.imageId
        offset += data.length
        uploadedBytes += data.length
        report()
      }
      if (!imageId) throw new Error("图片为空")
      ids.push(imageId)
    }
    return ids
  }

  send(
    session: Session,
    data: SendInput & { imageIds?: string[]; approvals?: true; activity?: true; recovery?: true },
    signal: AbortSignal,
  ) {
    const path = session.projectId
      ? "/projects/" + encodeURIComponent(session.projectId) + "/sessions"
      : sessionPath(session.id) + "/messages"
    return this.request(path, signal, data, { creation: session.projectId ? session : undefined })
  }

  async approve(request: ApprovalRequest, decision: ApprovalDecision, signal: AbortSignal) {
    const { sessionId, approvalToken, turnId, requestId } = request
    const response = await this.request(
      sessionPath(sessionId) + "/approval",
      signal,
      { approvalToken, turnId, requestId, decision },
      { approval: true },
    )
    const receipt = await response.json()
    signal.throwIfAborted()
    if (response.status !== 202 || receipt?.sessionId !== sessionId || receipt.accepted !== true)
      throw new Error("未能确认审批结果")
  }

  async stop(id: string, data: StopInput, signal: AbortSignal) {
    const response = await this.request(sessionPath(id) + "/stop", signal, data)
    const receipt = await response.json()
    signal.throwIfAborted()
    if (response.status !== 202 || receipt?.sessionId !== id || receipt.accepted !== true)
      throw new Error("未能确认停止请求")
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
