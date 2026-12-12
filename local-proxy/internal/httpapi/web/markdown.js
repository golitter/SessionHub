import { renderMath } from "./math.js";

// A small Markdown subset for assistant replies. Raw HTML, URLs, image
// syntax and command output remain literal text.
function element(tag, text) {
  const node = document.createElement(tag);
  if (text != null) node.textContent = text;
  return node;
}

function inline(node, text) {
  let start = 0;
  for (const match of text.matchAll(/`([^`\n]+)`|\*\*([^*\n]+)\*\*/g)) {
    if (match.index > start) node.append(text.slice(start, match.index));
    if (match[1]) node.append(element("code", match[1]));
    else node.append(inline(element("strong"), match[2])); // No asterisks in this capture.
    start = match.index + match[0].length;
  }
  if (start < text.length) node.append(text.slice(start));
  return node;
}

// Optional outside pipes are not cells. Escaped pipes and those inside
// inline code belong to the cell rather than separating columns.
function cells(line) {
  line = line.trim();
  const result = [];
  let start = 0;
  for (const match of line.matchAll(/\\[\\|`]|`[^`]+`|\|/g)) {
    if (match[0] !== "|") continue;
    if (match.index) result.push(line.slice(start, match.index).trim());
    start = match.index + 1;
  }
  if (start && start < line.length) result.push(line.slice(start).trim());
  return result;
}

function tableBlock(lines, i) {
  const rule = lines[i + 1];
  if (!rule?.includes("|") || !/^[ \t:|-]+$/.test(rule)) return;
  const separators = cells(rule);
  const header = cells(lines[i]);
  if (!header.length || header.length !== separators.length || !separators.every(s => /^:?-+:?$/.test(s))) return;
  const wrap = element("div");
  wrap.className = "md-table";
  wrap.tabIndex = 0;
  wrap.setAttribute("role", "region");
  wrap.setAttribute("aria-label", "表格，可横向滚动");
  const table = element("table");
  wrap.append(table);
  function row(section, values, tag) {
    const tr = section.insertRow();
    values.forEach((value, col) => {
      const cell = inline(element(tag), value.replaceAll("\\|", "|"));
      if (tag === "th") cell.scope = "col";
      const spec = separators[col];
      if (spec.endsWith(":")) cell.className = spec.startsWith(":") ? "md-center" : "md-right";
      tr.append(cell);
    });
  }
  row(table.createTHead(), header, "th");
  const body = table.createTBody();
  i += 2;
  while (i < lines.length && lines[i].includes("|")) {
    const values = cells(lines[i]);
    // Don't silently discard a malformed row or swallow following text.
    if (values.length !== header.length) break;
    row(body, values, "td");
    i++;
  }
  return { block: wrap, next: i };
}

const listItem = /^( {0,12})([-+*]|\d{1,9}[.)])[ \t]+(.*)$/s;

function listBlock(parent, lines, i) {
  const stack = [];
  for (; i < lines.length; i++) {
    const item = listItem.exec(lines[i]);
    if (!item) break;
    const depth = item[1].length;
    const ordered = item[2].length > 1;
    while (stack.length && stack.at(-1).depth > depth) stack.pop();
    if (stack.at(-1)?.depth === depth && stack.at(-1).ordered !== ordered) stack.pop();
    if (stack.at(-1)?.depth !== depth) {
      const list = element(ordered ? "ol" : "ul");
      if (ordered) list.start = parseInt(item[2], 10);
      (stack.at(-1)?.list.lastElementChild || parent).append(list);
      stack.push({ list, depth, ordered });
    }
    stack.at(-1).list.append(inline(element("li"), item[3]));
  }
  return i;
}

export function format(node, text, snippet) {
  node.classList.add("markdown");
  // Bound both input size and structural complexity, including strings
  // highlighted by snippet(). Keep the entire reply readable and copyable.
  if (text.length > 96 * 1024 || text.split(/[\n`*|"'($\\]/, 4097).length > 4096) {
    node.textContent = text;
    return;
  }
  const fragment = document.createDocumentFragment();
  const source = text.split("\n");
  const lines = source.map(line => line.replace(/\r$/, ""));
  const paragraph = [];
  function flush() {
    if (paragraph.length) fragment.append(inline(element("p"), paragraph.join("\n")));
    paragraph.length = 0;
  }
  for (let i = 0; i < lines.length;) {
    const line = lines[i];
    // A leading + or - inside a display formula is not a list marker.
    const marker = line.trim();
    if (marker === "$$" || marker === "\\[") {
      const close = marker === "$$" ? marker : "\\]";
      let end = i + 1;
      while (end < lines.length && lines[end].trim() !== close) end++;
      if (end < lines.length) {
        flush();
        fragment.append(element("p", lines.slice(i, end + 1).join("\n")));
        i = end + 1;
        continue;
      }
    }
    const fence = /^ {0,3}(`{3,}|~{3,})([^`~]*)$/.exec(line);
    const heading = /^ {0,3}(#{1,6})[ \t]+(.+)$/s.exec(line);
    const table = !fence && !heading && line.includes("|") && tableBlock(lines, i);
    if (fence) {
      flush();
      let end = i + 1;
      while (end < lines.length && lines[end].trim() !== fence[1]) end++;
      if (end === lines.length) {
        const literal = element("p", source.slice(i).join("\n"));
        literal.className = "md-literal";
        fragment.append(literal);
        break;
      }
      const language = fence[2].trim().split(/\s+/, 1)[0];
      // Keep original line endings on the clipboard, including CRLF.
      fragment.append(snippet(language, source.slice(i + 1, end).join("\n").replace(/\r$/, "")));
      i = end + 1;
    } else if (heading) {
      flush();
      fragment.append(inline(element("h" + heading[1].length), heading[2]));
      i++;
    } else if (table) {
      flush();
      fragment.append(table.block);
      i = table.next;
    } else if (/^ {0,3}>/.test(line)) {
      flush();
      const quote = [];
      while (i < lines.length && /^ {0,3}>/.test(lines[i])) {
        quote.push(lines[i++].replace(/^ {0,3}>[ \t]?/, ""));
      }
      fragment.append(inline(element("blockquote"), quote.join("\n")));
    } else if (listItem.test(line) && !line.startsWith("    ")) {
      flush();
      i = listBlock(fragment, lines, i);
    } else {
      if (line.trim()) paragraph.push(line);
      else flush();
      i++;
    }
  }
  flush();
  if (/[$\\]/.test(text)) renderMath(fragment);
  node.replaceChildren(fragment);
}
