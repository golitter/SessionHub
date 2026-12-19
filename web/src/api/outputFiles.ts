import type { OutputFile } from "./types"

export function outputMetadata(value: unknown) {
  if (!Array.isArray(value)) return
  const files: OutputFile[] = []
  for (const item of value.slice(0, 8)) {
    if (!item || typeof item !== "object") continue
    const { id, name, kind, size } = item
    if (
      typeof id !== "string" ||
      !/^[0-9a-f]{64}$/.test(id) ||
      typeof name !== "string" ||
      !name.trim() ||
      name.length > 512 ||
      name === "." ||
      name === ".." ||
      /[\\/\p{Cc}\u202a-\u202e\u2066-\u2069]/u.test(name) ||
      !Number.isSafeInteger(size) ||
      size < 0 ||
      size > 10 * 1024 * 1024 ||
      !["markdown", "pdf", "code", "text"].includes(kind) ||
      files.some((file) => file.id === id)
    )
      continue
    const targets = Array.isArray(item.targets)
      ? item.targets
          .slice(0, 32)
          .filter(
            (path: unknown): path is string =>
              typeof path === "string" &&
              path.length <= 2048 &&
              validTarget(path) &&
              (path === name || path.endsWith("/" + name)),
          )
      : []
    files.push({ id, name, kind, size, ...(targets.length && { targets }) })
  }
  if (files.length) return files
}

function validTarget(path: string) {
  return (
    !!path &&
    !path.startsWith("//") &&
    !/[\\:?#%\p{Cc}\p{Cf}]/u.test(path) &&
    !path.split("/").some((part) => part === "." || part === "..")
  )
}

// Never resolve a URL against the page, or send a Markdown path to the server.
export function linkedOutput(files: OutputFile[], href: string) {
  let path: string
  try {
    path = decodeURIComponent(href.split("#", 1)[0]).replace(/^\.\//, "")
  } catch {
    return
  }
  if (!validTarget(path)) return
  const matches = files.filter((file) => file.targets?.includes(path))
  if (matches.length === 1) return matches[0]
}

export function sameFile(a: OutputFile, b: OutputFile) {
  return a.id === b.id && a.name === b.name && a.kind === b.kind && a.size === b.size
}

export function decodeOutput(
  response: OutputFile & { sessionId: string; data: string },
  sessionId: string,
  expected: OutputFile,
) {
  if (response?.sessionId !== sessionId || !sameFile(response, expected))
    throw new Error("文件信息已变化，请刷新对话后重试。")
  const { data, size } = response
  if (typeof data === "string" && data.length === Math.ceil(size / 3) * 4) {
    try {
      const raw = atob(data)
      if (raw.length === size) {
        const bytes = new Uint8Array(size)
        for (let i = 0; i < size; i++) bytes[i] = raw.charCodeAt(i)
        return bytes
      }
    } catch {
      // Invalid base64 must not turn into a truncated preview or download.
    }
  }
  throw new Error("文件内容不完整，请重新读取。")
}
