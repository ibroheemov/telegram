# Regenerates the Jamgram launcher and notification icons (bubble with a J) using only the Python standard library.
# Usage: python3 Tools/jamgram/generate_icons.py
import math, os, struct, sys, zlib

RES = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..", "TMessagesProj", "src", "main", "res")
C1 = (0x35, 0x8C, 0xFF)   # gradient start (blue)
C2 = (0x86, 0x5A, 0xF4)   # gradient end (violet)
INK = (0x4E, 0x70, 0xFA)  # colour of the J on the white bubble
SS = 4                    # supersampling per axis

def rrect(x, y, x0, y0, x1, y1, r):
    if x < x0 or x > x1 or y < y0 or y > y1:
        return False
    cx = min(max(x, x0 + r), x1 - r)
    cy = min(max(y, y0 + r), y1 - r)
    return (x - cx) ** 2 + (y - cy) ** 2 <= r * r

def tri(px, py, a, b, c):
    def s(p1, p2, p3):
        return (p1[0] - p3[0]) * (p2[1] - p3[1]) - (p2[0] - p3[0]) * (p1[1] - p3[1])
    d1, d2, d3 = s((px, py), a, b), s((px, py), b, c), s((px, py), c, a)
    neg = d1 < 0 or d2 < 0 or d3 < 0
    pos = d1 > 0 or d2 > 0 or d3 > 0
    return not (neg and pos)

def bubble(x, y):
    return rrect(x, y, 30, 30, 78, 66, 10) or tri(x, y, (36, 62), (54, 66), (34, 80))

def bez(p0, p1, p2, n=14):
    return [((1 - t) ** 2 * p0[0] + 2 * (1 - t) * t * p1[0] + t * t * p2[0],
             (1 - t) ** 2 * p0[1] + 2 * (1 - t) * t * p1[1] + t * t * p2[1]) for t in [i / n for i in range(n + 1)]]

J_SEGMENTS = None
def j_points():
    global J_SEGMENTS
    if J_SEGMENTS is None:
        stem = [(58, 39.5), (58, 52)]
        hook = bez((58, 52), (58, 59), (50, 58.5))
        bar = [(50.5, 39.5), (65.5, 39.5)]
        J_SEGMENTS = [bar, stem, hook]
    return J_SEGMENTS

def dist_seg(px, py, a, b):
    ax, ay = a; bx, by = b
    dx, dy = bx - ax, by - ay
    l2 = dx * dx + dy * dy
    t = 0 if l2 == 0 else max(0, min(1, ((px - ax) * dx + (py - ay) * dy) / l2))
    return math.hypot(px - (ax + t * dx), py - (ay + t * dy))

def jmark(x, y, w=2.6):
    for poly in j_points():
        for i in range(len(poly) - 1):
            if dist_seg(x, y, poly[i], poly[i + 1]) <= w:
                return True
    return False

def mix(a, b, t):
    return tuple(int(round(a[i] + (b[i] - a[i]) * t)) for i in range(3))

def write_png(path, w, h, pix):
    raw = b"".join(b"\x00" + bytes(pix[y * w * 4:(y + 1) * w * 4]) for y in range(h))
    def chunk(t, d):
        c = struct.pack(">I", len(d)) + t + d
        return c + struct.pack(">I", zlib.crc32(t + d) & 0xffffffff)
    data = b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 6, 0, 0, 0)) + chunk(b"IDAT", zlib.compress(raw, 9)) + chunk(b"IEND", b"")
    if os.path.dirname(path):
        os.makedirs(os.path.dirname(path), exist_ok=True)
    open(path, "wb").write(data)

def render(size, kind):
    """kind: fg (adaptive foreground), legacy, round, notif"""
    pix = bytearray(size * size * 4)
    for py in range(size):
        for pxl in range(size):
            r = g = b = a = 0.0
            for sy in range(SS):
                for sx in range(SS):
                    fx = (pxl + (sx + 0.5) / SS) / size
                    fy = (py + (sy + 0.5) / SS) / size
                    if kind == "fg":
                        x, y = fx * 108, fy * 108
                    elif kind in ("legacy", "round"):
                        x, y = 54 + (fx * 108 - 54) / 1.32, 54 + (fy * 108 - 54) / 1.32
                    else:
                        x, y = 24 + fx * 62, 24 + fy * 62
                    col = None
                    alpha = 0.0
                    if kind in ("legacy", "round"):
                        if kind == "round":
                            inside = (fx - 0.5) ** 2 + (fy - 0.5) ** 2 <= 0.25
                        else:
                            inside = rrect(fx, fy, 0, 0, 1, 1, 0.22)
                        if inside:
                            col = mix(C1, C2, (fx + fy) / 2)
                            alpha = 1.0
                    if bubble(x, y):
                        if kind == "notif":
                            alpha, col = (0.0, (255, 255, 255)) if jmark(x, y) else (1.0, (255, 255, 255))
                        else:
                            col, alpha = ((INK) if jmark(x, y) else (255, 255, 255)), 1.0
                    if col is not None and alpha > 0:
                        r += col[0] * alpha; g += col[1] * alpha; b += col[2] * alpha; a += alpha
            n = SS * SS
            o = (py * size + pxl) * 4
            if a > 0:
                pix[o:o + 3] = bytes(int(round(v / a)) for v in (r, g, b))
                pix[o + 3] = int(round(255 * a / n))
    return pix

DENS = {"mdpi": 1.0, "hdpi": 1.5, "xhdpi": 2.0, "xxhdpi": 3.0, "xxxhdpi": 4.0}
if __name__ == "__main__":
    only = sys.argv[1] if len(sys.argv) > 1 else "all"
    if only == "preview":
        write_png(sys.argv[2], 192, 192, render(192, "legacy"))
        write_png(sys.argv[3], 96, 96, render(96, "notif"))
        sys.exit(0)
    for d, m in DENS.items():
        s48, s108 = int(48 * m), int(108 * m)
        write_png(f"{RES}/mipmap-{d}/ic_launcher.png", s48, s48, render(s48, "legacy"))
        write_png(f"{RES}/mipmap-{d}/ic_launcher_round.png", s48, s48, render(s48, "round"))
        write_png(f"{RES}/mipmap-{d}/icon_foreground.png", s108, s108, render(s108, "fg"))
        write_png(f"{RES}/mipmap-{d}/icon_foreground_round.png", s108, s108, render(s108, "fg"))
    for d, px in {"mdpi": 24, "hdpi": 36, "xhdpi": 48, "xxhdpi": 72}.items():
        write_png(f"{RES}/drawable-{d}/notification.png", px, px, render(px, "notif"))
    print("done")
