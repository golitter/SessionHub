import { useLayoutEffect, useRef } from "react"
import temml from "temml"

import type { Literal } from "./literals"

function equation(source: string, displayMode: boolean) {
  let box: Document
  try {
    const xml = temml.renderToString(source, {
      xml: true,
      displayMode,
      trust: false,
      strict: true,
      throwOnError: true,
      maxExpand: 64,
      maxSize: [12, 8],
    })
    box = new DOMParser().parseFromString(xml, "application/xml")
  } catch {
    return
  }
  // Only insert local MathML. Leave unsupported input in its original form.
  const elements = box.querySelectorAll("*")
  if (elements.length > 768 || box.firstElementChild?.localName !== "math") return
  for (const el of elements) {
    if (el.namespaceURI !== "http://www.w3.org/1998/Math/MathML") return
    for (const attr of el.getAttributeNames()) {
      if (/^(?:on|href|src|xlink:)/i.test(attr)) return
      if (attr === "style" || attr === "id" || attr === "class") el.removeAttribute(attr)
    }
  }
  return box.firstElementChild
}

export function Equation({ literal }: { literal: Literal }) {
  const ref = useRef<HTMLSpanElement>(null)
  const { raw, source, display } = literal
  useLayoutEffect(() => {
    const node = ref.current!
    const math = equation(source, !!display)
    node.replaceChildren(math ?? raw)
    node.className = math ? (display ? "md-equation" : "md-math") : ""
  }, [display, raw, source])
  return <span ref={ref} />
}
