import { useMemo, useState, type ReactNode } from "react"
import { createLowlight, common } from "lowlight"
import dart from "highlight.js/lib/languages/dart"
import powershell from "highlight.js/lib/languages/powershell"
import scala from "highlight.js/lib/languages/scala"
import { Button } from "@/components/ui/button"

const highlight = createLowlight({ ...common, dart, powershell, scala })
highlight.registerAlias("xml", "vue")
type Token = ReturnType<typeof highlight.highlight>["children"][number]

// Lowlight returns a syntax tree. Only text and token classes reach React.
function renderToken(node: Token, i: number): ReactNode {
  if (node.type === "text") return node.value
  if (node.type !== "element") return null
  const names = node.properties.className
  return (
    <span key={i} className={Array.isArray(names) ? names.join(" ") : undefined}>
      {node.children.map(renderToken)}
    </span>
  )
}

function code(text: string, name: string) {
  const extension = name.split(".").at(-1)!.toLowerCase()
  if (text.length <= 48 * 1024 && highlight.registered(extension)) {
    try {
      return highlight.highlight(extension, text).children.map(renderToken)
    } catch {
      return text
    }
  }
  return text
}

// Bound highlighting and the line-number gutter even for a 10 MiB source.
function sections(text: string) {
  const pages = [{ offset: 0, line: 1 }]
  let count = 0
  for (let i = text.indexOf("\n"); i >= 0 && i < text.length - 1; i = text.indexOf("\n", i + 1)) {
    const start = pages[pages.length - 1]
    count++
    if (count >= 500 || i - start.offset >= 32 * 1024) {
      pages.push({ offset: i + 1, line: start.line + count })
      count = 0
    }
  }
  return pages
}

export default function CodeOutput({ name, text }: { name: string; text: string }) {
  const pages = useMemo(() => sections(text), [text])
  const [index, setIndex] = useState(0)
  const { offset, line } = pages[index]
  const source = text.slice(offset, pages[index + 1]?.offset)
  const highlighted = useMemo(() => code(source, name), [source, name])
  const count = source.replace(/\n$/, "").split("\n").length
  return (
    <>
      <div className="output-code" key={index} tabIndex={0}>
        <pre aria-hidden="true">{Array.from({ length: count }, (_, i) => i + line).join("\n")}</pre>
        <pre>
          <code>{highlighted}</code>
        </pre>
      </div>
      {pages.length > 1 && (
        <div className="output-tools">
          <Button variant="ghost" disabled={!index} onClick={() => setIndex(index - 1)}>
            上一段
          </Button>
          <span>
            第 {line}–{line + count - 1} 行
          </span>
          <Button
            variant="ghost"
            disabled={index + 1 === pages.length}
            onClick={() => setIndex(index + 1)}
          >
            下一段
          </Button>
        </div>
      )}
    </>
  )
}
