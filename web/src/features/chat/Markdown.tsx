import { memo, type ReactNode } from "react"
import type { OutputFile } from "@/api/types"
import { linkedOutput } from "@/api/outputFiles"
import { CodeXml } from "lucide-react"
import ReactMarkdown, { type Components, type ExtraProps } from "react-markdown"
import remarkGfm from "remark-gfm"
import { CopyButton } from "./CopyButton"
import { Equation } from "./Equation"
import { prepare } from "./literals"

function Snippet({ language, source }: { language: string; source: string }) {
  const names: Record<string, string> = {
    typescript: "TypeScript",
    javascript: "JavaScript",
    css: "CSS",
    go: "Go",
  }
  const tokens =
    /("[^"\n]*"|'[^'\n]*')|\b(const|let|var|async|function|await|return|if|else|new|func|def|import|from)\b|\b\w+(?=\()/g
  const nodes: ReactNode[] = []
  let start = 0
  for (const match of source.matchAll(tokens)) {
    const kind = match[1] ? "string" : match[2] ? "keyword" : "call"
    nodes.push(
      source.slice(start, match.index),
      <span key={match.index} className={kind}>
        {match[0]}
      </span>,
    )
    start = match.index + match[0].length
  }
  return (
    <div className="snippet">
      <div>
        <CodeXml />
        {Object.hasOwn(names, language) ? names[language] : language || "代码"}
        <CopyButton code text={source} />
      </div>
      <pre>
        {nodes}
        {source.slice(start)}
      </pre>
    </div>
  )
}

const align = (value?: string) =>
  value === "center" ? "md-center" : value === "right" ? "md-right" : undefined

// Markdown permits the same raw tag in a paragraph or as a standalone block.
const blockParents = new Set(["root", "blockquote", "listItem", "footnoteDefinition"])

// Render completed responses only. Keep arbitrary HTML and links literal,
// including the destination. The copy button always uses the unmodified input.
export const Markdown = memo(function Markdown({
  text,
  files,
  onPreview,
}: {
  text: string
  files?: OutputFile[]
  onPreview?: (file: OutputFile) => void
}) {
  if (
    text.length > 96 * 1024 ||
    text.includes("\uE000") ||
    text.split(/[\n`*|"'($\\[\]>~]/, 4097).length > 4096
  )
    return <div className="content">{text}</div>

  const { source, literals } = prepare(text)
  const restore = (value: string) =>
    value.replace(
      /`(\uE000\d+)`/g,
      (raw, key) =>
        literals
          .get(key)
          ?.map((part) => part.raw)
          .join("") ?? raw,
    )
  const original = ({ node }: ExtraProps) => {
    const pos = node?.position
    if (!pos) return ""
    return restore(source.slice(pos.start.offset, pos.end.offset))
  }
  const components: Components = {
    a: ({ href, children, node }) => {
      const file = href && files && linkedOutput(files, href)
      if (!file || !onPreview) return original({ node })
      return (
        <button
          type="button"
          className="md-file-link"
          title={"预览 " + file.name}
          onClick={() => onPreview(file)}
        >
          {children || file.name}
        </button>
      )
    },
    img: original,
    table: ({ children }) => (
      <div className="md-table" tabIndex={0} role="region" aria-label="表格，可横向滚动">
        <table>{children}</table>
      </div>
    ),
    th: ({ children, style }) => (
      <th scope="col" className={align(style?.textAlign)}>
        {children}
      </th>
    ),
    td: ({ children, style }) => <td className={align(style?.textAlign)}>{children}</td>,
    code: ({ children }) => {
      const group = typeof children === "string" && literals.get(children)
      if (!group) return <code>{children}</code>
      return group.map((literal, index) =>
        literal.display === undefined ? (
          <code key={index}>{literal.source}</code>
        ) : (
          <Equation key={index} literal={literal} />
        ),
      )
    },
    pre: ({ node }) => {
      const raw = original({ node })
      const start = /^(`{3,}|~{3,})(.*)\r?\n/.exec(raw)
      if (!start) return <pre>{raw}</pre>
      const end = /\r?\n[ \t>]*(`{3,}|~{3,})[ \t]*$/.exec(raw)
      if (!end || !end[1].startsWith(start[1])) return <p>{raw}</p>
      // The Markdown parser has removed list and blockquote prefixes. Use
      // that text for display and copy, without the renderer's final newline.
      const code = node?.children[0]
      const body = code?.type === "element" && code.children[0]
      return (
        <Snippet
          language={start[2].trim().split(/\s+/)[0]}
          source={body && body.type === "text" ? restore(body.value.replace(/\r?\n$/, "")) : ""}
        />
      )
    },
  }
  return (
    <div className="content markdown">
      <ReactMarkdown
        remarkPlugins={[remarkGfm]}
        remarkRehypeOptions={{
          handlers: {
            // Raw HTML bypasses the code renderer, and reference definitions
            // would normally disappear after resolving links and images.
            html: (_, node, parent) => ({
              type: "element",
              tagName: parent && blockParents.has(parent.type) ? "div" : "span",
              properties: { className: ["whitespace-pre-wrap"] },
              children: [{ type: "text", value: restore(node.value) }],
            }),
            definition: (_, node) => ({
              type: "element",
              tagName: "p",
              properties: {},
              children: [{ type: "text", value: original({ node }) }],
            }),
          },
        }}
        components={components}
      >
        {source}
      </ReactMarkdown>
    </div>
  )
})
