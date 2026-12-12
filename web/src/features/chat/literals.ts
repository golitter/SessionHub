export interface Literal {
  raw: string
  source: string
  display?: boolean
}

// Preserve the supported TeX delimiters before Markdown can consume escapes,
// underscores, or a line starting with a plus/minus sign. A single dollar
// must touch the formula and must not pair prices such as "$10、$20".
const inline =
  /(?<![\\`])(`+)(?!`)([^\n]+?)(?<!`)\1(?!`)|(?<!\\)(?:\$\$([\s\S]{1,1024}?)\$\$|\\\[([\s\S]{1,1024}?)\\\]|\\\(([^\n]{1,1024}?)\\\)|(?<!\$)\$(?![\s$]|[+-]?\d+(?:\.\d+)?[，。！？；：、])([^$\n]{1,1024}?)(?<![\s\\])\$(?![$\d]))/g

function codeSpan(text: string) {
  return text.startsWith(" ") && text.endsWith(" ") && /[^ ]/.test(text) ? text.slice(1, -1) : text
}

export function prepare(text: string) {
  const literals = new Map<string, Literal[]>()
  let count = 0
  const protect = (input: string) => {
    let end = -1
    let group: Literal[] = []
    return input.replace(inline, (raw, fence, code, block, bracket, paren, dollar, offset) => {
      if (!fence && ++count > 48) return raw
      const source = fence ? codeSpan(code) : (block ?? bracket ?? paren ?? dollar).trim()
      const literal = { raw, source, display: fence ? undefined : block != null || bracket != null }
      // A single code span keeps pipes inside GFM cells and prevents adjacent
      // placeholders from merging their backticks into a different delimiter.
      const adjacent = offset === end
      end = offset + raw.length
      if (adjacent) {
        group.push(literal)
        return ""
      }
      group = [literal]
      const key = "\uE000" + literals.size
      literals.set(key, group)
      return "`" + key + "`"
    })
  }
  // Code fences must never enter the math parser.
  let start = 0,
    source = ""
  const fence = /^ {0,3}(`{3,}|~{3,})[^`~\n]*$/gm
  let open: RegExpExecArray | null
  while ((open = fence.exec(text))) {
    source += protect(text.slice(start, open.index))
    const close = new RegExp("^ {0,3}" + open[1][0] + "{" + open[1].length + ",}[ \\t]*\\r?$", "gm")
    close.lastIndex = fence.lastIndex
    if (!close.exec(text)) return { source: source + text.slice(open.index), literals }
    source += text.slice(open.index, close.lastIndex)
    start = fence.lastIndex = close.lastIndex
  }
  return { source: source + protect(text.slice(start)), literals }
}
