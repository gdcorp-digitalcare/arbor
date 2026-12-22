#!/usr/bin/env python3
"""
A cyanotype crop to a plate the console can draw (src/design/Cyanotype.tsx):
the print's blue ground becomes transparent and the specimen stays as alpha,
so the page paints it in its own ink. assets/cyanotypes/SOURCES.md says where
each crop came from.

  python3 scripts/plate-alpha.py <crop.webp|.png> <out.webp> [lo hi]

Needs dwebp and cwebp (libwebp) on the PATH and nothing else. The red channel
tells the two apart (Prussian blue has almost none, the paper the specimen
shielded has all of it): alpha rises smoothly from `lo` to `hi`, two fractions
of the way from the ground's red (the 10th percentile) to the paper's (the
99th), default 0.22 and 0.80.
"""
import struct, subprocess, sys, tempfile, zlib, os


def read_ppm(path):
    with open(path, 'rb') as f:
        data = f.read()
    parts, i = [], 0
    while len(parts) < 4:
        while data[i:i + 1].isspace():
            i += 1
        j = i
        while not data[j:j + 1].isspace():
            j += 1
        parts.append(data[i:j])
        i = j
    w, h = int(parts[1]), int(parts[2])
    return w, h, data[i + 1:]


def write_png(path, w, h, alpha):
    rows = bytearray()
    for y in range(h):
        rows.append(0)
        for a in alpha[y * w:(y + 1) * w]:
            rows += bytes((255, 255, 255, a))

    def chunk(kind, body):
        return struct.pack('>I', len(body)) + kind + body + struct.pack('>I', zlib.crc32(kind + body))

    with open(path, 'wb') as f:
        f.write(b'\x89PNG\r\n\x1a\n' + chunk(b'IHDR', struct.pack('>IIBBBBB', w, h, 8, 6, 0, 0, 0))
                + chunk(b'IDAT', zlib.compress(bytes(rows), 9)) + chunk(b'IEND', b''))


def main():
    src, out = sys.argv[1], sys.argv[2]
    lo_f, hi_f = (float(sys.argv[3]), float(sys.argv[4])) if len(sys.argv) > 4 else (0.22, 0.80)
    with tempfile.TemporaryDirectory() as tmp:
        ppm, png = os.path.join(tmp, 'p.ppm'), os.path.join(tmp, 'p.png')
        subprocess.run(['dwebp', '-quiet', src, '-ppm', '-o', ppm], check=True)
        w, h, px = read_ppm(ppm)
        red = px[0::3]
        ranked = sorted(red)
        ground, paper = ranked[len(ranked) // 10], ranked[len(ranked) * 99 // 100]
        lo = ground + lo_f * (paper - ground)
        hi = ground + hi_f * (paper - ground)
        span = max(hi - lo, 1)
        alpha = bytearray(len(red))
        for i, r in enumerate(red):
            t = min(max((r - lo) / span, 0.0), 1.0)
            alpha[i] = round(255 * t * t * (3 - 2 * t))
        write_png(png, w, h, alpha)
        subprocess.run(['cwebp', '-quiet', '-q', '50', '-alpha_q', '30', '-m', '6', png, '-o', out], check=True)


if __name__ == '__main__':
    main()
