import { act, createElement, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { flushSync } from "react-dom";
import { afterEach, describe, expect, it } from "vitest";

import { adjacentId, isTypingTarget, moveSel, useDetailKeys, useListKeys } from "./keyboard";

// SAFETY: React reads this well-known test global to enable act(); setting it is the documented switch.
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

function press(key: string) {
  window.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true }));
}

const mounted: Root[] = [];
afterEach(() => {
  act(() => {
    for (const root of mounted.splice(0)) root.unmount();
  });
});

/** Mount synchronously and dispatch a keypress in the same tick, the way a
 *  key typed right after navigating lands on the freshly committed screen.
 *  The hooks register in a layout effect so the listener is live before the
 *  screen paints; a passive effect left the first keypress droppable. */
function mount(ui: ReturnType<typeof createElement>) {
  const container = document.createElement("div");
  document.body.append(container);
  const root = createRoot(container);
  mounted.push(root);
  return { root, ui };
}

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

describe("keyboard hooks answer keypresses on a freshly mounted screen", () => {
  it("useListKeys answers a keypress dispatched in the mount tick", () => {
    const seen: number[] = [];
    function Probe() {
      const [sel, setSel] = useState(0);
      useListKeys({
        sel,
        count: 3,
        onSel: (n) => {
          seen.push(n);
          setSel(n);
        },
        onRefresh: () => {},
      });
      return null;
    }
    const { root, ui } = mount(createElement(Probe));
    act(() => {
      flushSync(() => root.render(ui));
      press("j");
    });
    expect(seen).toEqual([1]);
  });

  it("useDetailKeys answers ] dispatched in the mount tick", async () => {
    const navigated: string[] = [];
    function Probe() {
      useDetailKeys({
        id: "em_b",
        ids: ["em_b", "em_a"],
        hasNextPage: false,
        fetchNextPage: async () => ({ ids: ["em_b", "em_a"], hasNextPage: false }),
        onBack: () => {},
        navigateTo: (next) => navigated.push(next),
      });
      return null;
    }
    const { root, ui } = mount(createElement(Probe));
    act(() => {
      flushSync(() => root.render(ui));
      press("]");
    });
    await act(async () => {});
    expect(navigated).toEqual(["em_a"]);
  });
});
