// @vitest-environment jsdom
import { describe, expect, it } from "vitest";

import {
  blocksComplete,
  blocksFromHTML,
  blocksFromStored,
  blocksToStored,
  createBlock,
  duplicateBlock,
  htmlFromBlocks,
  moveBlock,
  moveBlockTo,
  removeBlock,
  textFromBlocks,
  type TemplateBlock,
} from "./template-blocks";

const idFor = (i: number) => `gen-${i}`;

const blocks: TemplateBlock[] = [
  { id: "h1", type: "heading", text: "Hello <script>alert(1)</script>", level: 1, align: "left" },
  { id: "p1", type: "paragraph", text: 'It\'s "quoted" & raw\nsecond line {{name}}', align: "left" },
  { id: "b1", type: "button", text: "Pay now", url: "https://example.com/pay?a=1&b=2", align: "center" },
  { id: "i1", type: "image", url: "https://example.com/a.png", alt: 'A "pic" & <more>' },
  { id: "c1", type: "columns", left: "Left cell", right: "Right cell" },
  { id: "s1", type: "spacer", height: 500 },
  { id: "d1", type: "divider" },
];

describe("htmlFromBlocks", () => {
  const html = htmlFromBlocks(blocks);

  it("escapes markup in text, attributes and alt text", () => {
    expect(html).toContain("&lt;script&gt;alert(1)&lt;/script&gt;");
    expect(html).not.toContain("<script>alert(1)</script>");
    expect(html).toContain("It&#39;s &quot;quoted&quot; &amp; raw");
    expect(html).toContain('alt="A &quot;pic&quot; &amp; &lt;more&gt;"');
    expect(html).toContain('href="https://example.com/pay?a=1&amp;b=2"');
  });

  it("passes template variables through for server rendering", () => {
    expect(html).toContain("{{name}}");
  });

  it("turns line breaks into <br>", () => {
    expect(html).toContain("second line {{name}}");
    expect(html).toContain("raw<br>second line");
  });

  it("renders a 600px table document with an Outlook ghost table", () => {
    expect(html).toContain("<!doctype html>");
    expect(html).toContain('width="600"');
    expect(html).toContain("<!--[if mso]>");
    expect(html).toContain('role="presentation"');
  });

  it("aligns the button per its alignment and colours it ink-on-white", () => {
    expect(html).toContain('<td align="center" style="padding:16px 24px;">');
    expect(html).toContain("background-color:#111111");
    expect(html).toContain(">Pay now</a>");
  });

  it("lays columns out as two cells with MSO ghost cells and a stacking class", () => {
    expect(html).toContain('class="tpl-col" width="50%"');
    expect(html).toContain("Left cell");
    expect(html).toContain("Right cell");
    expect(html).toContain("<!--[if mso]><td width=\"276\"");
    expect(html).toContain(".tpl-col{display:block!important;width:100%!important");
  });

  it("clamps spacer height into the allowed range", () => {
    expect(html).toContain("height:80px");
    expect(htmlFromBlocks([{ id: "s", type: "spacer", height: 1 }])).toContain("height:8px");
  });

  it("renders heading levels and alignment", () => {
    const h = htmlFromBlocks([{ id: "h", type: "heading", text: "Sub", level: 2, align: "center" }]);
    expect(h).toContain("<h2");
    expect(h).toContain("text-align:center");
  });
});

describe("textFromBlocks", () => {
  it("derives a plain-text version with button labels and links", () => {
    const text = textFromBlocks(blocks);
    expect(text).toContain("Hello <script>");
    expect(text).toContain("Pay now: https://example.com/pay?a=1&b=2");
    expect(text).toContain("[Image: A \"pic\" & <more>]");
    expect(text).toContain("Left cell");
    expect(text).toContain("Right cell");
  });
});

describe("stored round-trip", () => {
  it("blocks -> stored -> blocks regenerates identical HTML", () => {
    const restored = blocksFromStored(blocksToStored(blocks), idFor);
    expect(restored).not.toBeNull();
    expect(htmlFromBlocks(restored!)).toBe(htmlFromBlocks(blocks));
    expect(restored!.map((b) => b.type)).toEqual(blocks.map((b) => b.type));
  });

  it("clamps spacer heights into the server range when storing", () => {
    expect(blocksToStored([{ id: "s", type: "spacer", height: 500 }])[0]!.props.height).toBe(80);
    expect(blocksToStored([{ id: "s", type: "spacer", height: 1 }])[0]!.props.height).toBe(8);
  });

  it("rejects unknown types and mistyped props instead of throwing", () => {
    expect(blocksFromStored([{ type: "video", props: {} }], idFor)).toBeNull();
    expect(blocksFromStored([{ type: "heading", props: { text: 3 } }], idFor)).toBeNull();
    expect(blocksFromStored([{ type: "heading", props: { level: 3 } }], idFor)).toBeNull();
    expect(blocksFromStored("nope", idFor)).toBeNull();
    expect(blocksFromStored(null, idFor)).toBeNull();
  });

  it("fills type defaults for sparse stored props and ignores unknown keys", () => {
    const restored = blocksFromStored([{ type: "button", props: { future: true } }], idFor);
    expect(restored).toEqual([{ id: "gen-0", type: "button", text: "", url: "", align: "center" }]);
  });
});

describe("HTML import (generator output only)", () => {
  it("round-trips every block type: blocks -> HTML -> import -> identical HTML", () => {
    const rich: TemplateBlock[] = [
      { id: "a", type: "heading", text: "Title & <tags>", level: 2, align: "right" },
      { id: "b", type: "paragraph", text: "It's \"quoted\"\nsecond line {{name}}", align: "center" },
      { id: "c", type: "button", text: "Pay\nnow", url: "https://example.com/pay?a=1&b=2", align: "left" },
      { id: "d", type: "button", text: "Buy", url: "https://example.com/buy", align: "right" },
      { id: "e", type: "image", url: "https://example.com/a.png", alt: 'A "pic" & <more>' },
      { id: "f", type: "columns", left: "Left\ncell", right: "Right cell" },
      { id: "g", type: "spacer", height: 500 },
      { id: "h", type: "divider" },
      { id: "i", type: "heading", text: "Top", level: 1, align: "left" },
      { id: "j", type: "spacer", height: 8 },
    ];
    const html = htmlFromBlocks(rich);
    const { blocks: imported, skipped } = blocksFromHTML(html, idFor);
    expect(skipped).toEqual([]);
    expect(imported.map((b) => b.type)).toEqual(rich.map((b) => b.type));
    expect(htmlFromBlocks(imported)).toBe(html);
  });

  it("imports what maps cleanly and lists skipped rows", () => {
    const generated = htmlFromBlocks([{ id: "p", type: "paragraph", text: "Kept", align: "left" }]);
    const html = generated.replace(
      "</table>\n<!--[if mso]></td></tr></table><![endif]-->",
      '<tr><td style="padding:8px 24px;"><span>Foreign</span></td></tr>\n</table>\n<!--[if mso]></td></tr></table><![endif]-->',
    );
    const { blocks: imported, skipped } = blocksFromHTML(html, idFor);
    expect(imported).toHaveLength(1);
    expect(imported[0]).toMatchObject({ type: "paragraph", text: "Kept" });
    expect(skipped).toEqual(["row 2 <span>"]);
  });

  it("refuses non-generator HTML with all of it skipped", () => {
    const { blocks: imported, skipped } = blocksFromHTML("<p>hello</p>", idFor);
    expect(imported).toEqual([]);
    expect(skipped).toHaveLength(1);
    expect(blocksFromHTML("", idFor)).toEqual({ blocks: [], skipped: [] });
  });
});

describe("block list operations", () => {
  const three = [createBlock("heading", "a"), createBlock("paragraph", "b"), createBlock("divider", "c")];

  it("creates blocks with type defaults", () => {
    expect(createBlock("button", "x")).toMatchObject({ align: "center", text: "", url: "" });
    expect(createBlock("spacer", "x").height).toBe(24);
  });

  it("moves a block up and down, staying in bounds", () => {
    expect(moveBlock(three, "b", -1).map((b) => b.id)).toEqual(["b", "a", "c"]);
    expect(moveBlock(three, "b", 1).map((b) => b.id)).toEqual(["a", "c", "b"]);
    expect(moveBlock(three, "a", -1)).toBe(three);
    expect(moveBlock(three, "c", 1)).toBe(three);
  });

  it("moves a block to an index (drag-and-drop) and ignores no-ops", () => {
    expect(moveBlockTo(three, 2, 0).map((b) => b.id)).toEqual(["c", "a", "b"]);
    expect(moveBlockTo(three, 0, 0)).toBe(three);
    expect(moveBlockTo(three, 0, 9)).toBe(three);
  });

  it("duplicates a block right after the original with a fresh id", () => {
    const out = duplicateBlock(three, "b", "b2");
    expect(out.map((b) => b.id)).toEqual(["a", "b", "b2", "c"]);
    expect(out[2]).toMatchObject({ type: "paragraph" });
    expect(duplicateBlock(three, "missing", "x")).toBe(three);
  });

  it("removes a block", () => {
    expect(removeBlock(three, "b").map((b) => b.id)).toEqual(["a", "c"]);
  });

  it("requires completeness: empty list and gaps fail, filled blocks pass", () => {
    expect(blocksComplete([])).toBe(false);
    expect(blocksComplete(three)).toBe(false);
    expect(blocksComplete([{ id: "i", type: "image", url: "https://x/y.png", alt: "" }])).toBe(false);
    expect(blocksComplete([{ id: "i", type: "image", url: "https://x/y.png", alt: "Chart" }])).toBe(true);
    expect(blocksComplete([{ id: "b", type: "button", text: "Go", url: "" }])).toBe(false);
    expect(blocksComplete([{ id: "c", type: "columns", left: "L", right: "" }])).toBe(false);
    expect(blocksComplete(blocks)).toBe(true);
  });
});
