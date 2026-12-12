import temml from "./temml.min.js";

// Explicit TeX delimiters only. A single dollar must touch its formula
// and cannot close just before a digit (e.g. "$10–$20"). Treat a
// price followed by Chinese punctuation as text even without spaces.
const formulas = /(?<!\\)(?:\$\$([\s\S]{1,1024}?)\$\$|\\\[([\s\S]{1,1024}?)\\\]|\\\(([^\n]{1,1024}?)\\\)|(?<!\$)\$(?![\s$]|[+-]?\d+(?:\.\d+)?[，。！？；：、])([^$\n]{1,1024}?)(?<![\s\\])\$(?![$\d]))/g;

function equation(source, displayMode) {
  const box = document.createElement("span");
  box.className = displayMode ? "md-equation" : "md-math";
  try {
    temml.render(source, box, {
      displayMode, trust: false, strict: true, throwOnError: true,
      maxExpand: 64, maxSize: [12, 8],
    });
  } catch {
    return;
  }
  // Keep plain MathML. Presentation comes from the local stylesheet.
  const elements = box.querySelectorAll("*");
  if (elements.length > 768 || box.firstElementChild?.localName !== "math") return;
  for (const el of elements) {
    if (el.namespaceURI !== "http://www.w3.org/1998/Math/MathML") return;
    for (const attr of el.getAttributeNames()) {
      if (/^(?:on|href|src|xlink:)/i.test(attr)) return;
      if (attr === "style" || attr === "id" || attr === "class") el.removeAttribute(attr);
    }
  }
  return box;
}

export function renderMath(fragment) {
  const walker = document.createTreeWalker(fragment, NodeFilter.SHOW_TEXT);
  const targets = [];
  while (walker.nextNode()) {
    const node = walker.currentNode;
    if (/[$\\]/.test(node.data) && !node.parentElement.closest("code, .snippet, .md-literal")) targets.push(node);
  }
  let remaining = 48;
  for (const node of targets) {
    const parts = [];
    let start = 0;
    for (const match of node.data.matchAll(formulas)) {
      if (!remaining) break;
      const [raw, block, bracket, paren, dollar] = match;
      const source = (block ?? bracket ?? paren ?? dollar).trim();
      if (!source) continue;
      remaining--;
      const math = equation(source, Boolean(block || bracket));
      if (!math) continue;
      parts.push(node.data.slice(start, match.index), math);
      start = match.index + raw.length;
    }
    if (start) node.replaceWith(...parts, node.data.slice(start));
    if (!remaining) return;
  }
}
