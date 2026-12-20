// Before acceptance retain the legacy submission deadline. Once a capable
// proxy acknowledges, even a silent model generates a heartbeat every 15s.
export function sendDeadline(task: AbortController, direct: boolean) {
  const listeners = new AbortController()
  let confirmed = false
  let timer: ReturnType<typeof setTimeout>
  let last = 0
  let suspended = false
  function arm(delay: number) {
    clearTimeout(timer)
    timer = setTimeout(() => {
      // Background timers may fire before the browser delivers buffered
      // heartbeats. Recheck after the page becomes visible.
      if (confirmed && document.hidden) {
        suspended = true
        return
      }
      task.abort(
        new DOMException(
          confirmed
            ? "回复连接超时，正在核对原会话，请勿重发。"
            : "等待回复超时，请刷新对话核对发送结果",
          "TimeoutError",
        ),
      )
    }, delay)
  }
  arm(direct ? 330000 : 30000)
  function resume() {
    // Give buffered events a chance to flush after mobile suspension.
    if (confirmed && !document.hidden && (suspended || Date.now() - last >= 60000)) {
      suspended = false
      arm(20000)
    }
  }
  function heartbeat() {
    if (listeners.signal.aborted || task.signal.aborted) return
    if (!confirmed) {
      confirmed = true
      const options = { signal: listeners.signal }
      document.addEventListener("visibilitychange", resume, options)
      window.addEventListener("pageshow", resume, options)
    }
    suspended = false
    last = Date.now()
    arm(60000)
  }
  return {
    heartbeat,
    get confirmed() {
      return confirmed
    },
    close() {
      listeners.abort()
      clearTimeout(timer)
    },
  }
}
