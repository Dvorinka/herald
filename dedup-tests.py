import re
import sys

p = sys.argv[1]
lines = open(p).read().splitlines(keepends=True)
starts = []
for i, l in enumerate(lines):
    m = re.match(r'test\("((?:[^"\\]|\\.)*)"', l)
    if m:
        starts.append((m.group(1), i))
seen = {}
dups = []
for title, i in starts:
    if title in seen:
        dups.append((title, i))
    else:
        seen[title] = i
print("dup titles:", [(t, i + 1) for t, i in dups])
for title, s in sorted(dups, key=lambda x: -x[1]):
    e = next(i for i in range(s + 1, len(lines)) if lines[i].startswith("});"))
    del lines[s:e + 1]
open(p, "w").write("".join(lines))
print("removed", len(dups), "duplicate tests")
