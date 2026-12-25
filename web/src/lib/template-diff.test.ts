// @vitest-environment node
import { describe, expect, it } from "vitest";

import { diffLines, diffTemplateVersions } from "./template-diff";

const big = (prefix: string) => Array.from({ length: 1500 }, (_, i) => `${prefix}${i}`).join("\n");

describe("diffLines", () => {
  it("marks unchanged, removed and added lines in order", () => {
    expect(diffLines("one\ntwo\nthree", "one\n2\nthree\nfour")).toEqual([
      { kind: "same", text: "one" },
      { kind: "del", text: "two" },
      { kind: "add", text: "2" },
      { kind: "same", text: "three" },
      { kind: "add", text: "four" },
    ]);
  });

  it("treats a missing part as empty", () => {
    expect(diffLines(null, "hello")).toEqual([{ kind: "add", text: "hello" }]);
    expect(diffLines("hello", undefined)).toEqual([{ kind: "del", text: "hello" }]);
    expect(diffLines(null, null)).toEqual([]);
  });

  it("falls back to remove-all then add-all for very large parts", () => {
    const out = diffLines(big("a"), big("b"));
    expect(out).toHaveLength(3000);
    expect(out[0]).toEqual({ kind: "del", text: "a0" });
    expect(out.at(-1)).toEqual({ kind: "add", text: "b1499" });
  });
});

describe("diffTemplateVersions", () => {
  const v1 = { subject: "Hi {{name}}", html: "<p>Hi</p>", text: "Hi {{name}}", variables: ["name"] };

  it("reports subject, variable and body changes", () => {
    const v2 = {
      subject: "Hello {{name}}",
      html: "<p>Hello</p>",
      text: "Hi {{name}}",
      variables: ["name", "amount"],
    };
    const diff = diffTemplateVersions(v1, v2);
    expect(diff.subjectChanged).toBe(true);
    expect(diff.addedVariables).toEqual(["amount"]);
    expect(diff.removedVariables).toEqual([]);
    expect(diff.html).toEqual([
      { kind: "del", text: "<p>Hi</p>" },
      { kind: "add", text: "<p>Hello</p>" },
    ]);
    expect(diff.text).toEqual([{ kind: "same", text: "Hi {{name}}" }]);
    expect(diff.identical).toBe(false);
  });

  it("reports removed variables and a dropped part", () => {
    const diff = diffTemplateVersions(v1, { subject: v1.subject, html: null, text: v1.text, variables: [] });
    expect(diff.removedVariables).toEqual(["name"]);
    expect(diff.html).toEqual([{ kind: "del", text: "<p>Hi</p>" }]);
    expect(diff.identical).toBe(false);
  });

  it("calls equal versions identical", () => {
    expect(diffTemplateVersions(v1, { ...v1 }).identical).toBe(true);
  });
});
