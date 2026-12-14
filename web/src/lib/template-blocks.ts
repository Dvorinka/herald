// Block model for the template block editor.
//
// Storage: saving from Blocks mode sends blocksToStored(blocks) alongside the
// generated HTML/text; the server snapshots them with the template version
// (mirroring html/subject). Reopening a template with stored blocks restores
// Blocks mode; a Code-mode save sends blocks: null, clearing them so stale
// blocks never resurrect. blocksFromHTML is a best-effort import for HTML
// this generator itself emitted (table.tpl-container rows); arbitrary
// third-party HTML is out of scope and reported as skipped regions. Undo is
// out of scope.

export type BlockType = "heading" | "paragraph" | "button" | "image" | "divider" | "spacer" | "columns";
export type BlockAlign = "left" | "center" | "right";

export interface TemplateBlock {
  id: string;
  type: BlockType;
  text?: string;
  level?: 1 | 2;
  align?: BlockAlign;
  url?: string;
  alt?: string;
  height?: number;
  left?: string;
  right?: string;
}

const DEFAULTS: Record<BlockType, Omit<TemplateBlock, "id" | "type">> = {
  heading: { text: "", level: 1, align: "left" },
  paragraph: { text: "", align: "left" },
  button: { text: "", url: "", align: "center" },
  image: { url: "", alt: "" },
  divider: {},
  spacer: { height: 24 },
  columns: { left: "", right: "" },
};

export function createBlock(type: BlockType, id: string): TemplateBlock {
  return { id, type, ...DEFAULTS[type] };
}

// ---- pure list operations (the keyboard move buttons and drag both use these)

export function moveBlock(blocks: TemplateBlock[], id: string, dir: -1 | 1): TemplateBlock[] {
  const i = blocks.findIndex((b) => b.id === id);
  const j = i + dir;
  if (i < 0 || j < 0 || j >= blocks.length) return blocks;
  const next = [...blocks];
  const [moved] = next.splice(i, 1);
  next.splice(j, 0, moved!);
  return next;
}

/** Move the block at `from` to index `to` (HTML5 drag-and-drop). */
export function moveBlockTo(blocks: TemplateBlock[], from: number, to: number): TemplateBlock[] {
  if (from < 0 || from >= blocks.length || to < 0 || to >= blocks.length || from === to) return blocks;
  const next = [...blocks];
  const [moved] = next.splice(from, 1);
  next.splice(to, 0, moved!);
  return next;
}

export function duplicateBlock(blocks: TemplateBlock[], id: string, newId: string): TemplateBlock[] {
  const i = blocks.findIndex((b) => b.id === id);
  if (i < 0) return blocks;
  const next = [...blocks];
  next.splice(i + 1, 0, { ...blocks[i]!, id: newId });
  return next;
}

export function removeBlock(blocks: TemplateBlock[], id: string): TemplateBlock[] {
  return blocks.filter((b) => b.id !== id);
}

export function updateBlock(blocks: TemplateBlock[], id: string, patch: Partial<TemplateBlock>): TemplateBlock[] {
  return blocks.map((b) => (b.id === id ? { ...b, ...patch } : b));
}

/** Every block must be complete before saving: content blocks need their text,
 *  buttons need text plus a URL, images need a URL and alt text. */
export function blocksComplete(blocks: TemplateBlock[]): boolean {
  if (blocks.length === 0) return false;
  return blocks.every((b) => {
    switch (b.type) {
      case "heading":
      case "paragraph":
        return (b.text ?? "").trim() !== "";
      case "button":
        return (b.text ?? "").trim() !== "" && (b.url ?? "").trim() !== "";
      case "image":
        return (b.url ?? "").trim() !== "" && (b.alt ?? "").trim() !== "";
      case "columns":
        return (b.left ?? "").trim() !== "" && (b.right ?? "").trim() !== "";
      default:
        return true;
    }
  });
}

// ---- HTML generation (table layout, inline styles, 600px, Outlook-safe)

const esc = (s: string) =>
  s.replaceAll("&", "&amp;").replaceAll("<", "&lt;").replaceAll(">", "&gt;").replaceAll('"', "&quot;").replaceAll("'", "&#39;");

/** Escaped text with line breaks preserved as <br>. Template {{variables}} pass through untouched. */
const richText = (s: string) => esc(s).replaceAll("\n", "<br>");

const FONT = "font-family:Arial,Helvetica,sans-serif;";
const clampHeight = (h: number | undefined) => Math.min(80, Math.max(8, Math.round(h ?? 24) || 24));

function blockRow(block: TemplateBlock): string {
  switch (block.type) {
    case "heading": {
      const level = block.level === 2 ? 2 : 1;
      const size = level === 1 ? "28px;line-height:34px" : "22px;line-height:28px";
      return `<tr><td style="padding:24px 24px 8px;">`
        + `<h${level} style="margin:0;${FONT}font-size:${size};color:#111111;text-align:${block.align ?? "left"};">${richText(block.text ?? "")}</h${level}>`
        + `</td></tr>`;
    }
    case "paragraph":
      return `<tr><td style="padding:8px 24px;">`
        + `<p style="margin:0;${FONT}font-size:16px;line-height:24px;color:#222222;text-align:${block.align ?? "left"};">${richText(block.text ?? "")}</p>`
        + `</td></tr>`;
    case "button": {
      const align = block.align ?? "center";
      // MSO gets a padded table cell instead of inline-block padding.
      return `<tr><td align="${align}" style="padding:16px 24px;">`
        + `<table role="presentation" cellpadding="0" cellspacing="0" border="0" align="${align}"><tr>`
        + `<td style="border-radius:6px;background-color:#111111;">`
        + `<a href="${esc(block.url ?? "")}" style="display:inline-block;padding:12px 24px;${FONT}font-size:16px;line-height:20px;color:#ffffff;text-decoration:none;">${richText(block.text ?? "")}</a>`
        + `</td></tr></table></td></tr>`;
    }
    case "image":
      return `<tr><td style="padding:8px 24px;">`
        + `<img src="${esc(block.url ?? "")}" alt="${esc(block.alt ?? "")}" width="552" style="display:block;width:100%;height:auto;border:0;">`
        + `</td></tr>`;
    case "divider":
      return `<tr><td style="padding:16px 24px;"><div style="border-top:2px solid #e5e5e5;font-size:0;line-height:0;">&nbsp;</div></td></tr>`;
    case "spacer": {
      const h = clampHeight(block.height);
      return `<tr><td style="padding:0;"><div style="height:${h}px;line-height:${h}px;font-size:0;">&nbsp;</div></td></tr>`;
    }
    case "columns": {
      const cell = (text: string) =>
        `<p style="margin:0;${FONT}font-size:16px;line-height:24px;color:#222222;">${richText(text)}</p>`;
      return `<tr><td style="padding:8px 24px;"><table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0"><tr>`
        + `<!--[if mso]><td width="276" valign="top" style="padding-right:12px;"><![endif]-->`
        + `<td class="tpl-col" width="50%" valign="top" style="padding-right:12px;">${cell(block.left ?? "")}</td>`
        + `<!--[if mso]></td><td width="276" valign="top" style="padding-left:12px;"><![endif]-->`
        + `<td class="tpl-col" width="50%" valign="top" style="padding-left:12px;">${cell(block.right ?? "")}</td>`
        + `<!--[if mso]></td><![endif]--></tr></table></td></tr>`;
    }
  }
}

export function htmlFromBlocks(blocks: TemplateBlock[]): string {
  const rows = blocks.map(blockRow).join("\n");
  return [
    "<!doctype html>",
    '<html lang="en"><head>',
    '<meta charset="utf-8">',
    '<meta name="viewport" content="width=device-width,initial-scale=1">',
    "<style>",
    "@media only screen and (max-width:620px){.tpl-container{width:100%!important;}.tpl-col{display:block!important;width:100%!important;padding-right:0!important;padding-left:0!important;}}",
    "</style></head>",
    '<body style="margin:0;padding:0;background-color:#f4f4f4;">',
    '<div style="background-color:#f4f4f4;">',
    '<!--[if mso]><table role="presentation" width="600" align="center" cellpadding="0" cellspacing="0" border="0"><tr><td><![endif]-->',
    `<table class="tpl-container" role="presentation" width="600" align="center" cellpadding="0" cellspacing="0" border="0" style="width:600px;max-width:600px;background-color:#ffffff;">`,
    rows,
    "</table>",
    "<!--[if mso]></td></tr></table><![endif]-->",
    "</div></body></html>",
  ].join("\n");
}

// ---- stored shape ({type, props}) and HTML import

export interface StoredBlockProps {
  text?: string;
  level?: 1 | 2;
  align?: BlockAlign;
  url?: string;
  alt?: string;
  height?: number;
  left?: string;
  right?: string;
}

export interface StoredTemplateBlock {
  type: BlockType;
  props: StoredBlockProps;
}

const BLOCK_TYPES: BlockType[] = ["heading", "paragraph", "button", "image", "divider", "spacer", "columns"];

/** Editor blocks -> the stored shape sent with a Blocks-mode save. Spacer
 *  heights are clamped here so the stored value matches what the generator
 *  emitted (heights outside 8-80 are rejected by the server). */
export function blocksToStored(blocks: TemplateBlock[]): StoredTemplateBlock[] {
  return blocks.map((b) => {
    const props: StoredBlockProps = {};
    if (b.text !== undefined) props.text = b.text;
    if (b.level !== undefined) props.level = b.level === 2 ? 2 : 1;
    if (b.align !== undefined) props.align = b.align;
    if (b.url !== undefined) props.url = b.url;
    if (b.alt !== undefined) props.alt = b.alt;
    if (b.height !== undefined) props.height = clampHeight(b.height);
    if (b.left !== undefined) props.left = b.left;
    if (b.right !== undefined) props.right = b.right;
    return { type: b.type, props };
  });
}

/**
 * Stored shape -> editor blocks, or null when anything is unreadable (an
 * unknown block type from a newer server, or a mistyped prop). Callers fall
 * back to Code mode with a notice on null; this never throws. Unknown prop
 * keys are ignored so newer props do not break older readers.
 */
export function blocksFromStored(value: unknown, makeId: (index: number) => string): TemplateBlock[] | null {
  if (!Array.isArray(value)) return null;
  const out: TemplateBlock[] = [];
  for (let i = 0; i < value.length; i++) {
    const item: unknown = value[i];
    if (typeof item !== "object" || item === null) return null;
    // SAFETY: item is a non-null object (checked above); its fields are re-checked by type below before use.
    const { type, props } = item as { type?: unknown; props?: unknown };
    // SAFETY: BLOCK_TYPES is the BlockType union as a string list, so includes() proves membership.
    if (typeof type !== "string" || !(BLOCK_TYPES as string[]).includes(type)) return null;
    if (props !== undefined && props !== null && (typeof props !== "object" || Array.isArray(props))) return null;
    // SAFETY: type membership in BLOCK_TYPES was just proven, so it is a BlockType.
    const block = createBlock(type as BlockType, makeId(i));
    // SAFETY: props was checked to be a non-null, non-array object (or absent); each field is type-checked below before assignment.
    const p = (props ?? {}) as { text?: unknown; url?: unknown; alt?: unknown; left?: unknown; right?: unknown; level?: unknown; align?: unknown; height?: unknown };
    if (p.text !== undefined) {
      if (typeof p.text !== "string") return null;
      block.text = p.text;
    }
    if (p.url !== undefined) {
      if (typeof p.url !== "string") return null;
      block.url = p.url;
    }
    if (p.alt !== undefined) {
      if (typeof p.alt !== "string") return null;
      block.alt = p.alt;
    }
    if (p.left !== undefined) {
      if (typeof p.left !== "string") return null;
      block.left = p.left;
    }
    if (p.right !== undefined) {
      if (typeof p.right !== "string") return null;
      block.right = p.right;
    }
    if (p.level !== undefined) {
      if (p.level !== 1 && p.level !== 2) return null;
      block.level = p.level;
    }
    if (p.align !== undefined) {
      if (p.align !== "left" && p.align !== "center" && p.align !== "right") return null;
      block.align = p.align;
    }
    if (p.height !== undefined) {
      if (typeof p.height !== "number" || !Number.isFinite(p.height)) return null;
      block.height = p.height;
    }
    out.push(block);
  }
  return out;
}

export interface BlockImport {
  blocks: TemplateBlock[];
  /** Human-readable labels ("Row 3 <span>") for regions that did not match a
   *  generator shape and were left out. */
  skipped: string[];
}

function styleValue(el: Element, name: string): string {
  const style = el.getAttribute("style") ?? "";
  for (const part of style.split(";")) {
    const [k, ...rest] = part.split(":");
    if (k?.trim().toLowerCase() === name) return rest.join(":").trim().toLowerCase();
  }
  return "";
}

function alignOf(el: Element): BlockAlign | undefined {
  const v = styleValue(el, "text-align");
  return v === "center" || v === "right" || v === "left" ? v : undefined;
}

/** Text content with <br> back to newlines (the inverse of richText). */
function textOf(node: Node): string {
  if (node.nodeType === 3) return node.textContent ?? "";
  let out = "";
  for (const child of node.childNodes) {
    // SAFETY: nodeType 1 means Element in the DOM, so tagName is present.
    if (child.nodeType === 1 && (child as Element).tagName === "BR") out += "\n";
    else out += textOf(child);
  }
  return out;
}

function directChild(el: Element, tag: string): Element | null {
  for (const child of el.children) if (child.tagName === tag) return child;
  return null;
}

/**
 * Best-effort import of HTML this generator emitted: rows of table.tpl-container
 * whose cells carry the generator's signatures (heading/paragraph styles,
 * the ink button table, the 552px image, the divider/spacer divs, tpl-col
 * cells). Anything else is reported in `skipped` and left out. Arbitrary
 * third-party HTML is out of scope by design.
 */
export function blocksFromHTML(html: string, makeId: (index: number) => string): BlockImport {
  const blocks: TemplateBlock[] = [];
  const skipped: string[] = [];
  if (!html.trim()) return { blocks, skipped };
  const doc = new DOMParser().parseFromString(html, "text/html");
  const container = doc.querySelector("table.tpl-container");
  if (!container) {
    skipped.push("no herald block table (table.tpl-container)");
    return { blocks, skipped };
  }
  const rows = [...container.querySelectorAll("tr")].filter((tr) => tr.closest("table") === container);
  rows.forEach((row, i) => {
    const id = makeId(blocks.length + skipped.length);
    const cell = directChild(row, "TD");
    const skip = () => {
      const first = cell?.firstElementChild;
      skipped.push(`row ${i + 1}${first ? ` <${first.tagName.toLowerCase()}>` : ""}`);
    };
    if (!cell) return skip();

    const headingEl = directChild(cell, "H1") ?? directChild(cell, "H2");
    if (headingEl) {
      blocks.push({ id, type: "heading", text: textOf(headingEl), level: headingEl.tagName === "H2" ? 2 : 1, align: alignOf(headingEl) ?? "left" });
      return;
    }
    const cols = [...cell.querySelectorAll("td.tpl-col")];
    if (cols.length === 2) {
      const colText = (td: Element) => {
        const p = directChild(td, "P");
        return textOf(p ?? td);
      };
      blocks.push({ id, type: "columns", left: colText(cols[0]!), right: colText(cols[1]!) });
      return;
    }
    const anchor = cell.querySelector("a");
    if (anchor && directChild(cell, "TABLE")) {
      const alignAttr = cell.getAttribute("align") ?? directChild(cell, "TABLE")?.getAttribute("align") ?? "";
      const align: BlockAlign = alignAttr === "left" || alignAttr === "right" ? alignAttr : "center";
      blocks.push({ id, type: "button", text: textOf(anchor), url: anchor.getAttribute("href") ?? "", align });
      return;
    }
    const img = directChild(cell, "IMG");
    if (img) {
      blocks.push({ id, type: "image", url: img.getAttribute("src") ?? "", alt: img.getAttribute("alt") ?? "" });
      return;
    }
    const div = directChild(cell, "DIV");
    if (div && styleValue(div, "border-top").startsWith("2px solid #e5e5e5")) {
      blocks.push({ id, type: "divider" });
      return;
    }
    if (div) {
      const m = /height:\s*(\d+)px/.exec(div.getAttribute("style") ?? "");
      if (m) {
        blocks.push({ id, type: "spacer", height: Number(m[1]) });
        return;
      }
    }
    const p = directChild(cell, "P");
    if (p && styleValue(p, "font-size") === "16px") {
      blocks.push({ id, type: "paragraph", text: textOf(p), align: alignOf(p) ?? "left" });
      return;
    }
    skip();
  });
  return { blocks, skipped };
}

/** Plain-text part generated alongside the HTML, so sends keep a text alternative. */
export function textFromBlocks(blocks: TemplateBlock[]): string {
  const parts: string[] = [];
  for (const b of blocks) {
    switch (b.type) {
      case "heading":
      case "paragraph":
        if (b.text?.trim()) parts.push(b.text.trim());
        break;
      case "button":
        if (b.url?.trim()) parts.push(b.text?.trim() ? `${b.text.trim()}: ${b.url.trim()}` : b.url.trim());
        else if (b.text?.trim()) parts.push(b.text.trim());
        break;
      case "image":
        if (b.alt?.trim()) parts.push(`[Image: ${b.alt.trim()}]`);
        break;
      case "columns":
        if (b.left?.trim()) parts.push(b.left.trim());
        if (b.right?.trim()) parts.push(b.right.trim());
        break;
      default:
        break;
    }
  }
  return parts.join("\n\n");
}
