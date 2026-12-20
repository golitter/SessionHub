import { useStore } from "zustand"
import { useNavigate } from "react-router"
import { ArrowRight, ArrowUp, Square } from "lucide-react"
import type { RefObject } from "react"
import { Elapsed } from "./ActivityLog"
import { AgentLogo } from "@/components/AgentLogo"
import { Button } from "@/components/ui/button"
import { useListing, useView, useWorkspace } from "@/app/context"
import { agentName, statusFor } from "@/features/sessions/catalog"
import type { Pending } from "./outbox"
import { ImagePicker, ImageStrip } from "./ImageAttachments"
import { useImageInput } from "./useImageInput"
import "./stop.css"

function queueText(pending: Pending | undefined, submitting: boolean) {
  if (!pending)
    return submitting
      ? "正在加入 Codex 队列…"
      : "另一端的 Codex 正在使用这条会话。消息尚未发送，可排队等它处理。"
  if (!pending.until) return "请在原会话核对结果。停止跟踪不会撤回消息。"
  if (pending.uncertain) return "未确认是否入队。正在核对原会话，请勿重发。"
  if (pending.started) return "原会话已收到消息，正在等待结果…"
  return "已加入 Codex 队列，原会话处理后会自动更新。"
}

interface Props {
  input: RefObject<HTMLTextAreaElement | null>
  submit: () => void
}

export function Composer({ input, submit }: Props) {
  const workspace = useWorkspace()
  const { proxies } = useListing()
  const navigate = useNavigate()
  const { current, connected, notice, missing, sending, reading, history, stop, recoveredAt } = useView(
    (s) => s,
  )
  const canStop = stop && connected && sending === "send" && current?.id === stop.id
  const source = current && statusFor(current, proxies)
  const listFailure = current?.projectId && !current.fromHistory ? source?.projectError : source?.error
  const draft = useStore(workspace.outbox.store, (state) => current && state.drafts.get(current.id))
  const pending = useStore(workspace.outbox.store, (state) => current && state.queued.get(current.id))
  const offer = !missing && draft?.offer
  const restriction = current?.readOnly
    ? "DSH 子会话只读，请在父会话中继续"
    : current?.requiresMigration
      ? "请先在 DSH 中打开会话，完成格式升级"
      : ""
  const disabled = !connected || !current || !!restriction || history !== "ready" || !!sending
  const text = sending === "send" ? "" : draft?.text || ""
  const images = sending === "send" ? [] : (draft?.images ?? [])
  const attachments = useImageInput(current?.id, disabled, images, (next) => {
    if (current) workspace.outbox.editImages(current.id, next)
  })
  const hasContent = !!text.trim() || images.length > 0
  const blockedDraft = hasContent && !missing && restriction
  const uncertain = recoveredAt == null && !sending && !missing && draft?.uncertain
  const canSend =
    !disabled &&
    recoveredAt == null &&
    !pending &&
    !missing &&
    !reading &&
    !uncertain &&
    !attachments.busy &&
    hasContent
  const session = current?.projectId ? undefined : current
  const codex = session?.agent === "codex"
  const model = session?.model || (codex ? "模型未知" : "")
  const value = session?.reasoningEffort
  const effort = value ? value[0].toUpperCase() + value.slice(1) : "强度未知"

  return (
    <footer className="column">
      {recoveredAt != null && !missing && (
        <div className="thinking flex flex-wrap items-center gap-2" role="status">
          <span>原任务运行中，正在同步记录</span>
          <Elapsed start={recoveredAt} />
        </div>
      )}
      {((notice && recoveredAt == null) || uncertain || blockedDraft) && (
        <div id="notice" role="alert">
          <div className="min-w-0 max-h-[15dvh] overflow-auto">
            {notice}
            {blockedDraft && <p>{restriction}</p>}
            {uncertain && (
              <p>
                {uncertain.kind === "creation"
                  ? "未能确认新会话是否已创建，请先刷新会话列表核对，避免重复创建。"
                  : uncertain.turnId
                    ? "Codex 已接受消息，结果待核对。请确认后再发送。"
                    : "尚未收到发送回执，请先在原会话核对。"}
              </p>
            )}
          </div>
          {uncertain && (
            <Button
              variant="ghost"
              className="min-h-9 px-2 font-medium underline"
              disabled={disabled || reading}
              onClick={() => workspace.allowRetry()}
            >
              {uncertain.kind === "creation" ? "允许重新创建" : "允许重新发送"}
            </Button>
          )}
        </div>
      )}
      {missing && (
        <div id="unavailable" role="alert">
          {current?.proxyId && !source?.online
            ? "当前代理已离线，已暂停发送。草稿仍在，重新连接后可继续。"
            : listFailure
              ? "列表读取失败，已暂停发送。草稿仍在，请稍后刷新列表。"
              : current?.projectId && (current.independent || current.fromHistory)
                ? "此处暂时无法新建会话，已暂停发送。草稿仍在，请刷新会话列表核对。"
                : current?.projectId
                  ? "项目已不在配置列表中，已暂停发送。请复制保存草稿后再切换项目。"
                  : "当前会话已不在会话列表中，已暂停发送。草稿仍在，请刷新列表核对。"}
        </div>
      )}
      {(pending || offer || sending === "queue") && (
        <div id="queuePanel">
          <div>
            <p id="queueStatus" role="status">
              {queueText(pending, !!sending)}
            </p>
            {pending && <p id="queuePreview">{pending.text}</p>}
          </div>
          {offer && (
            <Button
              id="enqueue"
              disabled={disabled || reading || attachments.busy}
              onClick={() => workspace.submit()}
            >
              加入队列
            </Button>
          )}
          {pending && !pending.until && (
            <Button id="stopTracking" variant="ghost" onClick={() => workspace.stopTracking()}>
              停止跟踪
            </Button>
          )}
        </div>
      )}
      {!connected && (
        <Button id="backToLogin" onClick={() => navigate("/", { replace: true })}>
          返回登录
          <ArrowRight />
        </Button>
      )}
      <form
        id="composer"
        className="box"
        method="post"
        hidden={!connected || !current}
        onDragOver={(event) => {
          if (event.dataTransfer.types.includes("Files")) {
            event.preventDefault()
            event.dataTransfer.dropEffect = disabled || attachments.busy ? "none" : "copy"
          }
        }}
        onDrop={(event) => {
          if (!event.dataTransfer.files.length) return
          event.preventDefault()
          void attachments.add(Array.from(event.dataTransfer.files))
        }}
        onPaste={(event) => {
          if (!event.clipboardData.files.length) return
          event.preventDefault()
          void attachments.add(Array.from(event.clipboardData.files))
        }}
        onSubmit={(event) => {
          event.preventDefault()
          if (canSend) submit()
        }}
      >
        {images.length > 0 && (
          <ImageStrip
            images={images}
            remove={attachments.remove}
            disabled={disabled || attachments.busy}
          />
        )}
        {attachments.busy && (
          <p className="image-status" role="status">
            正在处理图片…
          </p>
        )}
        {attachments.error && (
          <p className="image-warning" role="alert">
            {attachments.error}
          </p>
        )}
        {canStop && stop.pending && (
          <p className="stop-progress" role="status">
            正在停止生成…
          </p>
        )}
        <textarea
          ref={input}
          id="message"
          name="message"
          aria-label="消息"
          aria-describedby="notice unavailable queueStatus"
          rows={1}
          autoComplete="off"
          placeholder={restriction || (current?.projectId ? "输入第一条消息…" : "输入消息，继续对话…")}
          required={!images.length}
          disabled={disabled}
          value={text}
          onChange={(event) => {
            if (current) workspace.outbox.edit(current.id, event.target.value)
          }}
          onKeyDown={(event) => {
            if (
              event.key === "Enter" &&
              !event.shiftKey &&
              !event.nativeEvent.isComposing &&
              event.keyCode !== 229
            ) {
              event.preventDefault()
              if (canSend) event.currentTarget.form?.requestSubmit()
            }
          }}
        />
        <div className="composer-actions">
          <ImagePicker
            key={current?.id}
            disabled={disabled || attachments.busy}
            onPick={attachments.add}
          />
          <div className="toolbar flex items-center gap-[6px]">
            {current && <AgentLogo agent={current.agent} />}
            <strong id="agent">{current && agentName(current)}</strong>
            {current?.proxyName && (
              <span id="proxyName" title={current.proxyName}>
                {current.proxyName}
              </span>
            )}
            {model && (
              <span id="model" title={(codex ? "会话模型" : "上次使用的模型") + " · " + model}>
                {model}
              </span>
            )}
            {(codex || value) && (
              <span id="effort" title={(codex ? "推理强度" : "上次推理强度") + " · " + effort}>
                {effort}
              </span>
            )}
            {canStop ? (
              <Button
                id="stop"
                aria-label="停止生成"
                title="停止生成"
                disabled={stop.pending}
                onClick={() => void workspace.stopGeneration()}
              >
                <Square size={16} fill="currentColor" />
              </Button>
            ) : (
              <>
                <span className="send-hint">Enter 发送，Shift + Enter 换行</span>
                <Button
                  type="submit"
                  id="send"
                  aria-label="发送消息"
                  title="发送消息"
                  disabled={!canSend}
                >
                  <ArrowUp />
                </Button>
              </>
            )}
          </div>
        </div>
      </form>
    </footer>
  )
}
