import { afterEach, expect, it } from "vitest"
import { cleanup, render } from "@testing-library/react"
import { Markdown } from "./Markdown"

afterEach(cleanup)

it("keeps remote markdown, HTML and raw addresses literal", () => {
  const source =
    "**说明** [查看](https://example.invalid) ![图](https://example.invalid/i) <img src=/never>"
  const { container } = render(<Markdown text={source} />)
  expect(container.querySelector("strong")?.textContent).toBe("说明")
  expect(container.querySelector("a,img")).toBeNull()
  expect(container.textContent).toContain(
    "[查看](https://example.invalid) ![图](https://example.invalid/i) <img src=/never>",
  )
})

it("restores math and code verbatim in raw HTML while formatting the surrounding Markdown", () => {
  const block = "<div>价格和公式 $x$ 与 `code`</div>"
  const tag = '<img title="$z$" src="https://example.invalid/i">'
  const { container } = render(<Markdown text={`${block}\n\n**说明** $y$ ${tag}`} />)
  expect(container.textContent).toContain(block)
  expect(container.textContent).toContain(tag)
  expect(container.textContent).not.toContain("\uE000")
  expect(container.querySelector("img,code")).toBeNull()
  expect(container.querySelector("strong")?.textContent).toBe("说明")
  expect(container.querySelectorAll("math")).toHaveLength(1)
})

it("separates raw HTML blocks while keeping tags in prose inline", () => {
  const { getByText } = render(
    <Markdown text={"<div>$x$</div>\n\n<pre>\n  a\n  b\n</pre>\n\n前面 <br> 后面"} />,
  )
  expect(getComputedStyle(getByText("<div>$x$</div>")).display).toBe("block")
  expect(getComputedStyle(getByText("<pre> a b </pre>")).display).toBe("block")
  expect(getComputedStyle(getByText("<br>")).display).toBe("inline")
})

it("keeps link and image references with their original destination definitions", () => {
  const refs = "[详情][doc] ![图片][pic]"
  const link = '[doc]: <https://example.invalid/doc> "说明 $x$"'
  const image = "[pic]: https://example.invalid/image.png"
  const { container } = render(<Markdown text={`${refs}\n\n${link}\n${image}`} />)
  expect(container.textContent).toContain(refs)
  expect(container.textContent).toContain(link)
  expect(container.textContent).toContain(image)
  expect(container.querySelector("a,img,math")).toBeNull()
})

it("protects multiline TeX and code with delimiters inside GFM tables", () => {
  const { container } = render(
    <Markdown text={"| A | B |\n| --- | ---: |\n| `a|b` | $x^2$ |\n\n\\[\n- y\n\\]\n\n$10、$20"} />,
  )
  expect(container.querySelector("td code")?.textContent).toBe("a|b")
  expect(container.querySelectorAll("math")).toHaveLength(2)
  expect(container.querySelectorAll("li, [style]")).toHaveLength(0)
  expect(container.textContent).toContain("$10、$20")
})

it("preserves unclosed fences and falls back to the full original for large replies", () => {
  const { container, rerender } = render(<Markdown text={"```ts\n$x$"} />)
  expect(container.textContent).toBe("```ts\n$x$")
  const text = "**x** ".repeat(24000)
  rerender(<Markdown text={text} />)
  expect(container.textContent).toBe(text)
  expect(container.querySelector("strong")).toBeNull()
})

it("renders adjacent equations and code without exposing temporary markers", () => {
  const { container } = render(<Markdown text={"\\(x\\)\\(y\\)`foo`$z$`  a|b  `"} />)
  expect(container.querySelectorAll("math")).toHaveLength(3)
  expect([...container.querySelectorAll("code")].map((el) => el.textContent)).toEqual(["foo", " a|b "])
  expect(container.textContent).not.toContain("\uE000")
})

it("excludes quote and list prefixes from fenced code, preserving code indentation and TeX", () => {
  const { container } = render(
    <Markdown
      text={"> ```ts\n> const t = '$x$'\n>   next()\n> ```\n\n- item\n\n  ~~~\n  a\n    b\n  ~~~"}
    />,
  )
  expect([...container.querySelectorAll(".snippet pre")].map((el) => el.textContent)).toEqual([
    "const t = '$x$'\n  next()",
    "a\n  b",
  ])
  expect(container.querySelector("math")).toBeNull()
})

it("opens only the exact verified file for this turn and restores nested link labels", () => {
  const files = ["a/报告 1.md", "b/报告 1.md"].map((path, i) => ({
    id: String(i).repeat(64),
    name: "报告 1.md",
    targets: [path],
    size: 4,
    kind: "markdown" as const,
  }))
  const opened: string[] = []
  const text = "[查看 **报告**](./b/报告%201.md#part) [另一份](<a/报告 1.md>)"
  const { container, rerender } = render(
    <Markdown text={text} files={files} onPreview={(file) => opened.push(file.id)} />,
  )
  const buttons = container.querySelectorAll("button")
  expect(buttons).toHaveLength(2)
  expect(buttons[0].textContent).toBe("查看 报告")
  buttons[0].click()
  buttons[1].click()
  expect(opened).toEqual([files[1].id, files[0].id])
  rerender(<Markdown text={text} />)
  expect(container.querySelector("button,a")).toBeNull()
  expect(container.textContent).toBe(text)
})

it("does not link by filename, external URL, traversal, malformed encoding or ambiguous target", () => {
  const file = {
    id: "0".repeat(64),
    name: "report.md",
    size: 4,
    kind: "markdown" as const,
    targets: ["a/report.md"],
  }
  const text = [
    "[external](https://example.invalid/a/report.md)",
    "[other](b/report.md)",
    "[missing](report.md)",
    "[escape](../a/report.md)",
    "[invalid](%ZZ/report.md)",
    "[query](a/report.md?x)",
    "![image](a/report.md)",
    "[ambiguous](a/report.md)",
  ].join(" ")
  const { container, rerender } = render(
    <Markdown text={text.split(" [ambiguous]")[0]} files={[file]} onPreview={() => {}} />,
  )
  expect(container.querySelector("button,a,img")).toBeNull()
  rerender(<Markdown text={text} files={[file, { ...file, id: "1".repeat(64) }]} onPreview={() => {}} />)
  expect(container.querySelector("button,a,img")).toBeNull()
  expect(container.textContent).toBe(text)
})
