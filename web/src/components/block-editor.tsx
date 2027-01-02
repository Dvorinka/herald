import { Select } from "@/components/ui/select";
import { ChevronDown, ChevronUp, Copy, GripVertical, Plus, Trash2 } from "lucide-react";
import { useEffect, useRef, useState, type DragEvent } from "react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NumberField } from "@/components/ui/number-field";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { t, useLocale } from "@/lib/i18n";
import type { MessageKey } from "@/lib/messages";
import {
  createBlock,
  duplicateBlock,
  moveBlock,
  moveBlockTo,
  removeBlock,
  updateBlock,
  type BlockType,
  type TemplateBlock,
} from "@/lib/template-blocks";

const PALETTE: BlockType[] = ["heading", "paragraph", "button", "image", "columns", "divider", "spacer"];

const TYPE_KEYS: Record<BlockType, MessageKey> = {
  heading: "Heading",
  paragraph: "Paragraph",
  button: "Button",
  image: "Image",
  divider: "Divider",
  spacer: "Spacer",
  columns: "Two columns",
};

export const blockTypeLabel = (type: BlockType) => t(TYPE_KEYS[type]!);
const newId = () => (typeof crypto !== "undefined" && "randomUUID" in crypto ? crypto.randomUUID() : `b-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`);

function summary(b: TemplateBlock): string {
  const raw = b.type === "columns" ? `${b.left ?? ""} / ${b.right ?? ""}` : (b.text ?? b.url ?? b.alt ?? "");
  return raw.replace(/\s+/g, " ").trim().slice(0, 60);
}

/**
 * Block list + palette + inspector. Every drag operation has a keyboard
 * equivalent: the up/down buttons on each block row. Deleting a block moves
 * focus to the neighbouring block's select button (or the palette).
 */
export function BlockEditor({
  blocks,
  onChange,
  idPrefix,
}: {
  blocks: TemplateBlock[];
  onChange: (blocks: TemplateBlock[]) => void;
  idPrefix: string;
}) {
  useLocale();
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [dragIndex, setDragIndex] = useState<number | null>(null);
  const [overIndex, setOverIndex] = useState<number | null>(null);
  const [announcement, setAnnouncement] = useState("");
  const pendingFocusId = useRef<string | null>(null);
  const rootRef = useRef<HTMLDivElement>(null);

  const selected = blocks.find((b) => b.id === selectedId) ?? null;

  useEffect(() => {
    const target = pendingFocusId.current;
    if (!target) return;
    pendingFocusId.current = null;
    rootRef.current?.querySelector<HTMLElement>(`[data-testid="block-select-${target}"]`)?.focus();
    // oxlint-disable-next-line react/exhaustive-effect-dependencies -- must run after the blocks render commits, to move focus to the new row
  }, [blocks]);

  const announce = (next: TemplateBlock[], id: string) => {
    const i = next.findIndex((b) => b.id === id);
    if (i >= 0) setAnnouncement(t("{type} block, position {position} of {count}", { type: blockTypeLabel(next[i]!.type), position: i + 1, count: next.length }));
  };

  const add = (type: BlockType) => {
    const block = createBlock(type, newId());
    const next = [...blocks, block];
    onChange(next);
    setSelectedId(block.id);
    announce(next, block.id);
    pendingFocusId.current = block.id;
  };

  const move = (id: string, dir: -1 | 1) => {
    const next = moveBlock(blocks, id, dir);
    if (next === blocks) return;
    onChange(next);
    announce(next, id);
  };

  const drop = (target: number) => (e: DragEvent) => {
    e.preventDefault();
    setOverIndex(null);
    if (dragIndex === null) return;
    const next = moveBlockTo(blocks, dragIndex, target);
    setDragIndex(null);
    if (next === blocks) return;
    onChange(next);
    const moved = next[target];
    if (moved) announce(next, moved.id);
  };

  const duplicate = (id: string) => {
    const copyId = newId();
    onChange(duplicateBlock(blocks, id, copyId));
    setSelectedId(copyId);
    announce(duplicateBlock(blocks, id, copyId), copyId);
    pendingFocusId.current = copyId;
  };

  const remove = (id: string) => {
    const i = blocks.findIndex((b) => b.id === id);
    const next = removeBlock(blocks, id);
    onChange(next);
    if (selectedId === id) setSelectedId(next[Math.min(i, next.length - 1)]?.id ?? null);
    const focusTarget = next[Math.min(i, next.length - 1)] ?? next[next.length - 1];
    if (focusTarget) pendingFocusId.current = focusTarget.id;
    else rootRef.current?.querySelector<HTMLElement>('[data-testid^="add-block-"]')?.focus();
    setAnnouncement("");
  };

  const patch = (patchFields: Partial<TemplateBlock>) => {
    if (!selected) return;
    onChange(updateBlock(blocks, selected.id, patchFields));
  };

  const alignSelect = (block: TemplateBlock) => (
    <div className="field">
      <Label htmlFor={`${idPrefix}-${block.id}-align`}>{t("Alignment")}</Label>
      <Select
        id={`${idPrefix}-${block.id}-align`}
        className="select"
        value={block.align ?? "left"}
        onChange={(e) => patch({ align: e.target.value === "center" ? "center" : e.target.value === "right" ? "right" : "left" })}
        data-testid={`block-${block.id}-align`}
      >
        <option value="left">{t("Left")}</option>
        <option value="center">{t("Center")}</option>
        <option value="right">{t("Right")}</option>
      </Select>
    </div>
  );

  const inspector = (block: TemplateBlock) => {
    const fid = (name: string) => `${idPrefix}-${block.id}-${name}`;
    switch (block.type) {
      case "heading":
        return (
          <>
            <div className="field">
              <Label htmlFor={fid("text")}>{t("Text")}</Label>
              <Input id={fid("text")} value={block.text ?? ""} onChange={(e) => patch({ text: e.target.value })} data-testid={`block-${block.id}-text`} />
            </div>
            <div className="field">
              <Label htmlFor={fid("level")}>{t("Heading level")}</Label>
              <Select id={fid("level")} className="select" value={block.level ?? 1} onChange={(e) => patch({ level: e.target.value === "2" ? 2 : 1 })} data-testid={`block-${block.id}-level`}>
                <option value={1}>1</option>
                <option value={2}>2</option>
              </Select>
            </div>
            {alignSelect(block)}
          </>
        );
      case "paragraph":
        return (
          <>
            <div className="field">
              <Label htmlFor={fid("text")}>{t("Text")}</Label>
              <Textarea id={fid("text")} rows={4} value={block.text ?? ""} onChange={(e) => patch({ text: e.target.value })} data-testid={`block-${block.id}-text`} />
            </div>
            {alignSelect(block)}
          </>
        );
      case "button":
        return (
          <>
            <div className="field">
              <Label htmlFor={fid("text")}>{t("Button text")}</Label>
              <Input id={fid("text")} value={block.text ?? ""} onChange={(e) => patch({ text: e.target.value })} data-testid={`block-${block.id}-text`} />
            </div>
            <div className="field">
              <Label htmlFor={fid("url")}>{t("Link URL")}</Label>
              <Input id={fid("url")} type="url" value={block.url ?? ""} onChange={(e) => patch({ url: e.target.value })} placeholder="https://…" spellCheck={false} data-testid={`block-${block.id}-url`} />
            </div>
            {alignSelect(block)}
          </>
        );
      case "image":
        return (
          <>
            <div className="field">
              <Label htmlFor={fid("url")}>{t("Image URL")}</Label>
              <Input id={fid("url")} type="url" value={block.url ?? ""} onChange={(e) => patch({ url: e.target.value })} placeholder="https://…" spellCheck={false} data-testid={`block-${block.id}-url`} />
            </div>
            <div className="field">
              <Label htmlFor={fid("alt")}>{t("Alt text")}</Label>
              <Input id={fid("alt")} required value={block.alt ?? ""} onChange={(e) => patch({ alt: e.target.value })} data-testid={`block-${block.id}-alt`} />
              <span className="field-help">{t("Needed when images are blocked, and for screen readers.")}</span>
            </div>
          </>
        );
      case "columns":
        return (
          <>
            <div className="field">
              <Label htmlFor={fid("left")}>{t("Left column")}</Label>
              <Textarea id={fid("left")} rows={3} value={block.left ?? ""} onChange={(e) => patch({ left: e.target.value })} data-testid={`block-${block.id}-left`} />
            </div>
            <div className="field">
              <Label htmlFor={fid("right")}>{t("Right column")}</Label>
              <Textarea id={fid("right")} rows={3} value={block.right ?? ""} onChange={(e) => patch({ right: e.target.value })} data-testid={`block-${block.id}-right`} />
            </div>
          </>
        );
      case "spacer":
        return (
          <div className="field">
            <Label htmlFor={fid("height")}>{t("Height (px)")}</Label>
            <NumberField id={fid("height")} min={8} max={80} step={4} value={block.height ?? 24} onChange={(e) => patch({ height: Number(e.target.value) })} data-testid={`block-${block.id}-height`} />
          </div>
        );
      case "divider":
        return <p className="text-sm text-fg-subtle">{t("A divider has no settings.")}</p>;
    }
  };

  return (
    <div ref={rootRef} className="grid gap-4" data-testid="block-editor">
      <div className="flex flex-wrap gap-2" role="group" aria-label={t("Add a block")}>
        {PALETTE.map((type) => (
          <Button key={type} type="button" variant="secondary" size="sm" onClick={() => add(type)} aria-label={t("Add {type} block", { type: blockTypeLabel(type) })} data-testid={`add-block-${type}`}>
            <Plus />
            {blockTypeLabel(type)}
          </Button>
        ))}
      </div>

      <span className="sr-only" role="status" aria-live="polite">
        {announcement}
      </span>

      {blocks.length === 0 ? (
        <p className="text-sm text-fg-subtle">{t("No blocks yet. Add one from the palette.")}</p>
      ) : (
        <ol className="grid gap-2" aria-label={t("Blocks")}>
          {blocks.map((block, i) => {
            const label = blockTypeLabel(block.type);
            const isSelected = block.id === selectedId;
            return (
              <li
                key={block.id}
                className={`flex flex-wrap items-center gap-2 rounded-md border p-2 ${isSelected ? "border-border-strong bg-bg-selected" : "border-border"} ${overIndex === i ? "ring-2 ring-ring" : ""}`}
                data-testid={`block-row-${block.id}`}
              >
                <span
                  className="cursor-grab text-fg-subtle"
                  draggable
                  title={t("Drag to reorder")}
                  aria-hidden="true"
                  data-testid={`block-drag-${block.id}`}
                  onDragStart={(e) => { setDragIndex(i); e.dataTransfer.effectAllowed = "move"; e.dataTransfer.setData("text/plain", block.id); }}
                  onDragEnd={() => { setDragIndex(null); setOverIndex(null); }}
                >
                  <GripVertical size={16} />
                </span>
                <button
                  type="button"
                  className="min-h-6 min-w-0 flex-1 py-1 text-left"
                  aria-pressed={isSelected}
                  aria-label={t("Select {type} block", { type: label })}
                  onClick={() => setSelectedId(block.id)}
                  onDragOver={(e) => { e.preventDefault(); setOverIndex(i); }}
                  onDragLeave={() => setOverIndex((v) => (v === i ? null : v))}
                  onDrop={drop(i)}
                  data-testid={`block-select-${block.id}`}
                >
                  <span className="font-medium">{label}</span>
                  {summary(block) && <span className="subtle block truncate text-sm">{summary(block)}</span>}
                </button>
                <Button type="button" variant="secondary" size="icon" disabled={i === 0} onClick={() => move(block.id, -1)} aria-label={t("Move {type} block up", { type: label })} title={t("Move {type} block up", { type: label })} data-testid={`block-up-${block.id}`}>
                  <ChevronUp />
                </Button>
                <Button type="button" variant="secondary" size="icon" disabled={i === blocks.length - 1} onClick={() => move(block.id, 1)} aria-label={t("Move {type} block down", { type: label })} title={t("Move {type} block down", { type: label })} data-testid={`block-down-${block.id}`}>
                  <ChevronDown />
                </Button>
                <Button type="button" variant="secondary" size="icon" onClick={() => duplicate(block.id)} aria-label={t("Duplicate {type} block", { type: label })} title={t("Duplicate {type} block", { type: label })} data-testid={`block-duplicate-${block.id}`}>
                  <Copy />
                </Button>
                <Button type="button" variant="secondary" size="icon" onClick={() => remove(block.id)} aria-label={t("Delete {type} block", { type: label })} title={t("Delete {type} block", { type: label })} data-testid={`block-delete-${block.id}`}>
                  <Trash2 />
                </Button>
              </li>
            );
          })}
        </ol>
      )}

      <div className="grid gap-4" aria-label={t("Block settings")}>
        <h3 className="text-sm font-medium">{t("Block settings")}</h3>
        {selected ? (
          <div className="grid gap-4 sm:grid-cols-2">{inspector(selected)}</div>
        ) : (
          <p className="text-sm text-fg-subtle">{t("Select a block to edit it here.")}</p>
        )}
      </div>
    </div>
  );
}
