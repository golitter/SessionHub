interface Options {
  enabled: () => boolean
  interval: () => number
  refresh: (signal: AbortSignal, immediate: boolean) => Promise<void>
  status: (label: string) => void
}

// Finish each background read before scheduling another. Foreground actions
// cancel the entire pass, including any optional pagination.
export function foregroundSync({ enabled, interval, refresh, status }: Options) {
  let timer: ReturnType<typeof setTimeout> | undefined
  let task: AbortController | undefined
  let failures = 0

  function stop() {
    clearTimeout(timer)
    timer = undefined
    task?.abort()
    task = undefined
    failures = 0
  }
  function schedule(firstDelay?: number) {
    if (!enabled() || document.hidden) return stop()
    if (timer || task) return
    const delay = failures ? Math.min(60000, 8000 * 2 ** failures) : (firstDelay ?? interval())
    timer = setTimeout(() => run(false), delay)
  }
  async function run(immediate: boolean) {
    timer = undefined
    if (!enabled() || task || document.hidden) return
    const controller = new AbortController()
    task = controller
    const deadline = setTimeout(() => controller.abort(), 20000)
    try {
      await refresh(controller.signal, immediate)
      if (task !== controller) return
      failures = 0
      status("已连接")
    } catch {
      if (task !== controller) return
      failures++
      status("同步重试中")
    } finally {
      clearTimeout(deadline)
      if (task === controller) {
        task = undefined
        schedule()
      }
    }
  }
  function resume() {
    stop()
    if (!document.hidden) void run(true)
  }
  function bind(signal: AbortSignal) {
    document.addEventListener("visibilitychange", resume, { signal })
    window.addEventListener("online", resume, { signal })
    window.addEventListener("pagehide", stop, { signal })
    window.addEventListener(
      "pageshow",
      (event) => {
        if (event.persisted) resume()
      },
      { signal },
    )
    signal.addEventListener("abort", stop, { once: true })
  }
  return { stop, schedule, bind }
}
