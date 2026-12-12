export function readDeadline(task: AbortController, until = Infinity) {
  return setTimeout(
    () => {
      task.abort(new DOMException("读取超时，请检查网络后重试", "TimeoutError"))
    },
    Math.min(60000, until - Date.now()),
  )
}

// A slow optional read must leave enough time to open the rest of the workspace.
export async function withReadBudget<T>(
  parent: AbortSignal,
  ms: number,
  read: (signal: AbortSignal) => Promise<T>,
) {
  parent.throwIfAborted()
  const task = new AbortController()
  const abort = () => task.abort(parent.reason)
  parent.addEventListener("abort", abort)
  const timer = setTimeout(() => task.abort(), ms)
  try {
    const result = await read(task.signal)
    task.signal.throwIfAborted()
    return result
  } finally {
    clearTimeout(timer)
    parent.removeEventListener("abort", abort)
  }
}
