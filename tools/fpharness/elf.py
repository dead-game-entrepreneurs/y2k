"""Minimal ELF32 little-endian loader for the NBA 2K12 PS2 executable."""
import struct


def load_segments(path):
    """Returns [(vaddr, bytes, memsz)] for each PT_LOAD segment."""
    data = open(path, "rb").read()
    assert data[:4] == b"\x7fELF" and data[4] == 1 and data[5] == 1, "not a 32-bit LE ELF"
    phoff, = struct.unpack_from("<I", data, 0x1C)
    phentsize, phnum = struct.unpack_from("<HH", data, 0x2A)
    segments = []
    for i in range(phnum):
        p_type, offset, vaddr, _paddr, filesz, memsz, _flags, _align = struct.unpack_from("<8I", data, phoff + i * phentsize)
        if p_type == 1:
            segments.append((vaddr, data[offset:offset + filesz], memsz))
    return segments


def word_at(segments, address):
    for vaddr, blob, _memsz in segments:
        if vaddr <= address < vaddr + len(blob):
            return struct.unpack_from("<I", blob, address - vaddr)[0]
    raise KeyError(hex(address))
