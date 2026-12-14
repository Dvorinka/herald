// Block model for the template block editor.
//
// Storage decision (v1): the template API has no metadata field, so blocks
// live only as editor state. Saving converts them to email-safe HTML (and a
// plain-text part) through the existing templates API; reopening a saved
// template shows that HTML in Code mode. Round-tripping HTML back to blocks
// is out of scope. Undo is also out of scope for v1.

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
