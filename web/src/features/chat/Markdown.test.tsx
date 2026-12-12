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
