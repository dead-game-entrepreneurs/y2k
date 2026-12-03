#!/usr/bin/env python3
"""List ASCII and UTF-16LE strings in file-backed ELF32 load segments."""
import argparse
import re
import struct
from pathlib import Path


def load_segments(data):
    if data[:6] != b"\x7fELF\x01\x01":
        raise ValueError("expected a little-endian ELF32 executable")
    header = struct.unpack_from("<16sHHIIIIIHHHHHH", data)
    phoff, phsize, phcount = header[5], header[9], header[10]
    for index in range(phcount):
        kind, offset, vaddr, _, size, _, _, _ = struct.unpack_from(
            "<IIIIIIII", data, phoff + index * phsize
        )
        if kind == 1:
            yield offset, offset + size, vaddr


def mapped_address(segments, start, end):
    for file_start, file_end, base in segments:
        if file_start <= start and end <= file_end:
            return base + start - file_start
    return None


def scan(path, minimum):
    data = path.read_bytes()
    segments = list(load_segments(data))
    patterns = (
        ("ascii", re.compile(rb"[\x20-\x7e]{%d,}" % minimum)),
        ("utf16le", re.compile(rb"(?:[\x20-\x7e]\x00){%d,}" % minimum)),
    )
    rows = []
    for encoding, pattern in patterns:
        for match in pattern.finditer(data):
            address = mapped_address(segments, match.start(), match.end())
            if address is None:
                continue
            codec = "ascii" if encoding == "ascii" else "utf-16le"
            rows.append((match.start(), address, encoding, match[0].decode(codec)))
    yield from sorted(rows)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("elf", type=Path)
    parser.add_argument("--minimum", type=int, default=5)
    args = parser.parse_args()
    if args.minimum < 1:
        parser.error("--minimum must be positive")
    print("file_offset\tvirtual_address\tencoding\ttext")
    for offset, address, encoding, value in scan(args.elf, args.minimum):
        print(f"0x{offset:08x}\t0x{address:08x}\t{encoding}\t{value}")


if __name__ == "__main__":
    main()
