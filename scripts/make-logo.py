"""Regenerate the Stratus icon assets from assets/logo/stratus-logo.png.

    python -I scripts/make-logo.py

Writes the square cloud mark (no wordmark) used by the tray, dashboard and
executables. Outputs are committed; rerun only when the logo changes.
Needs Pillow.
"""
import os
import sys
from PIL import Image, ImageFilter

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SRC = os.path.join(ROOT, "assets", "logo", "stratus-logo.png")
WORDMARK_TOP = 715  # rows below this are the "Stratus" text


def mark():
    im = Image.open(SRC).convert("RGBA")
    cloud = im.crop((0, 0, im.width, WORDMARK_TOP))
    # Drop faint background speckle, keep anti-aliased edges.
    r, g, b, a = cloud.split()
    a = a.point(lambda v: 0 if v < 24 else v)
    cloud = Image.merge("RGBA", (r, g, b, a))
    cloud = cloud.crop(cloud.getbbox())
    side = max(cloud.size)
    pad = int(side * 0.04)
    sq = Image.new("RGBA", (side + 2 * pad, side + 2 * pad), (0, 0, 0, 0))
    sq.paste(cloud, (pad + (side - cloud.width) // 2, pad + (side - cloud.height) // 2), cloud)
    return sq


def scaled(m, n):
    out = m.resize((n, n), Image.LANCZOS)
    if n <= 32:
        out = out.filter(ImageFilter.UnsharpMask(radius=0.6, percent=60, threshold=0))
    return out


def main():
    m = mark()
    logo = os.path.join(ROOT, "assets", "logo")
    scaled(m, 512).save(os.path.join(logo, "stratus-mark.png"))
    sizes = [16, 20, 24, 32, 40, 48, 64, 128, 256]
    big = scaled(m, 256)
    big.save(os.path.join(logo, "stratus.ico"), sizes=[(n, n) for n in sizes])
    # Tray frames (the tray adds a status badge at run time) and the dashboard header.
    tray = os.path.join(ROOT, "cmd", "pcs-tray", "mark")
    os.makedirs(tray, exist_ok=True)
    for n in (16, 20, 24, 32, 40, 48):
        scaled(m, n).save(os.path.join(tray, "mark-%d.png" % n), optimize=True)
    scaled(m, 96).save(os.path.join(tray, "header.png"), optimize=True)
    return 0


if __name__ == "__main__":
    sys.exit(main())
