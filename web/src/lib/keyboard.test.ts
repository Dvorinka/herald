import { describe, expect, it } from "vitest";

import { adjacentId, isTypingTarget, moveSel } from "./keyboard";

describe("moveSel", () => {
  it("moves and clamps at both ends", () => {
    expect(moveSel(0, 3, 1)).toBe(1);
    expect(moveSel(2, 3, 1)).toBe(2);
    expect(moveSel(0, 3, -1)).toBe(0);
    expect(moveSel(1, 3, -1)).toBe(0);
  });

  it("stays at 0 for an empty list", () => {
    expect(moveSel(0, 0, 1)).toBe(0);
    expect(moveSel(4, 0, -1)).toBe(0);
  });
});

describe("adjacentId", () => {
  const ids = ["em_c", "em_b", "em_a"];

  it("next is the older row, previous the newer one", () => {
    expect(adjacentId(ids, "em_b", 1)).toBe("em_a");
    expect(adjacentId(ids, "em_b", -1)).toBe("em_c");
  });

  it("is null at either end and for an absent id", () => {
    expect(adjacentId(ids, "em_c", -1)).toBeNull();
    expect(adjacentId(ids, "em_a", 1)).toBeNull();
    expect(adjacentId(ids, "em_missing", 1)).toBeNull();
    expect(adjacentId([], "em_a", 1)).toBeNull();
  });
});

describe("isTypingTarget", () => {
  it("blocks fields, editable text, dialogs and menus, not plain rows", () => {
    const input = document.createElement("input");
    document.body.append(input);
    expect(isTypingTarget(input)).toBe(true);

    const dialog = document.createElement("div");
    dialog.setAttribute("role", "dialog");
    const button = document.createElement("button");
    dialog.append(button);
    document.body.append(dialog);
    expect(isTypingTarget(button)).toBe(true);

    const editable = document.createElement("div");
    // jsdom does not compute isContentEditable from the attribute.
    Object.defineProperty(editable, "isContentEditable", { value: true });
    document.body.append(editable);
    expect(isTypingTarget(editable)).toBe(true);

    const row = document.createElement("tr");
    document.body.append(row);
    expect(isTypingTarget(row)).toBe(false);
    expect(isTypingTarget(document.body)).toBe(false);
    expect(isTypingTarget(null)).toBe(false);
  });
});
