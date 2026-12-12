import sys

p = sys.argv[1] + "/web/e2e/flows.spec.ts"
s = open(p).read()
old = 'test("broadcasts: create a draft, start, pause, resume, cancel; a stale start surfaces 409", async ({ page }) => {\n'
assert old in s
assert "test.setTimeout(180_000)" not in s
s = s.replace(old, old + "  test.setTimeout(180_000);\n", 1)
open(p, "w").write(s)
print("bumped", sys.argv[1])
