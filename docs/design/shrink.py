#!/usr/bin/env python3
"""Shrink rendered PNGs to 256-colour palettes without shifting design colours.

Every hex value in prototype/css/tokens.css is pinned in the palette, the rest
is filled adaptively per image, and ffmpeg maps pixels to their exact nearest
entry (Pillow's own palette mapping is approximate and drifts flat colours).
Needs Pillow and ffmpeg.

    python3 docs/design/shrink.py docs/design/screens/*.png
"""
import os
import re
import subprocess
import sys
import tempfile

from PIL import Image

HERE = os.path.dirname(os.path.abspath(__file__))
TOKENS = open(os.path.join(HERE, "prototype/css/tokens.css")).read()
FIXED = sorted({h.upper() for h in re.findall(r"#[0-9a-fA-F]{6}\b", TOKENS)})
FIXED = [tuple(int(h[i:i + 2], 16) for i in (1, 3, 5)) for h in FIXED]

for path in sys.argv[1:]:
    before = os.path.getsize(path)
    im = Image.open(path).convert("RGB")
    n = 256 - len(FIXED)
    flat = im.quantize(colors=n, method=Image.Quantize.MEDIANCUT,
                       dither=Image.Dither.NONE).getpalette()[: n * 3]
    colours = FIXED + [tuple(flat[i:i + 3]) for i in range(0, len(flat), 3)]
    colours = (colours + [colours[-1]] * 256)[:256]
    with tempfile.TemporaryDirectory() as tmp:
        pal, out = os.path.join(tmp, "pal.png"), os.path.join(tmp, "out.png")
        swatch = Image.new("RGB", (16, 16))
        swatch.putdata(colours)
        swatch.save(pal)
        subprocess.run(["ffmpeg", "-v", "error", "-y", "-i", path, "-i", pal,
                        "-lavfi", "paletteuse=dither=none", "-pix_fmt", "pal8", out],
                       check=True)
        Image.open(out).save(path, optimize=True)
    print(f"{path}: {before // 1024} KB -> {os.path.getsize(path) // 1024} KB")
