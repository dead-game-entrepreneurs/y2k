#!/usr/bin/env python3
"""Build and read the NBA 2K12 gameplay RNG logger through PCSX2 PINE.

The patch hooks the retail RNG step at 0x004c6bf8 and records each draw from
the gameplay generator at 0x0099d4b8 in PCSX2's extended RAM. See
patches/nba2k12/README.md for usage.
"""
import argparse
import csv
import os
import socket
import struct
import sys
from collections import Counter
from pathlib import Path

RNG_STEP = 0x004C6BF8
RNG_STEP_RESUME = RNG_STEP + 8
RNG_STEP_ORIGINAL = (0x0080302D, 0x8CC30004)  # daddu a2,a0,zero; lw v1,4(a2)
RNG_FLOAT_RETURN = 0x004C6C7C  # rng_float saves its caller at 0(sp)
RNG_INIT_RETURN = 0x004C6BD8  # warm-up draws while seeding
GAMEPLAY_RNG = 0x0099D4B8
FRAME_COUNTER = 0x0096EE00  # next local lockstep frame

# Alignment padding between .string_consts and .data. The UTF-16 string that
# ends .string_consts needs its terminator at 0x0094c008.
GUARD = 0x0094C010
GUARD_END = 0x0094C080

LOG = 0x04000000  # extended RAM (Dev Console); unmapped on retail settings
BODY = LOG + 0x40
ENTRIES = LOG + 0x1000
CAPACITY = 0x10000
ENTRY_SIZE = 8
MAGIC = 0x524E474C  # "LGNR" in memory
VERSION = 1

ZERO, AT, V0, V1, A0, A1, A2, A3 = range(8)
T0, T1, T2, T3 = range(8, 12)
SP, RA = 29, 31


def i_type(op, rs, rt, imm):
    return op << 26 | rs << 21 | rt << 16 | (imm & 0xFFFF)


def lui(rt, imm):
    return i_type(0x0F, 0, rt, imm)


def ori(rt, rs, imm):
    return i_type(0x0D, rs, rt, imm)


def andi(rt, rs, imm):
    return i_type(0x0C, rs, rt, imm)


def addiu(rt, rs, imm):
    return i_type(0x09, rs, rt, imm)


def load(op, rt, offset, base):
    return i_type(op, base, rt, offset)


def lw(rt, offset, base):
    return load(0x23, rt, offset, base)


def lhu(rt, offset, base):
    return load(0x25, rt, offset, base)


def lbu(rt, offset, base):
    return load(0x24, rt, offset, base)


def sw(rt, offset, base):
    return load(0x2B, rt, offset, base)


def sh(rt, offset, base):
    return load(0x29, rt, offset, base)


def sb(rt, offset, base):
    return load(0x28, rt, offset, base)


def addu(rd, rs, rt):
    return rs << 21 | rt << 16 | rd << 11 | 0x21


def sll(rd, rt, shift):
    return rt << 16 | rd << 11 | shift << 6


def jr(rs):
    return rs << 21 | 0x08


def j(target):
    return 0x02 << 26 | (target >> 2 & 0x03FFFFFF)


NOP = 0


def assemble(base, program):
    """Resolve labels and branch offsets in a list of words and tuples."""
    labels, address = {}, base
    for item in program:
        if isinstance(item, str):
            labels[item] = address
        else:
            address += 4
    words, address = [], base
    for item in program:
        if isinstance(item, str):
            continue
        if isinstance(item, tuple):
            op, rs, rt, label = item
            offset = (labels[label] - address - 4) >> 2
            item = i_type(op, rs, rt, offset)
        words.append(item)
        address += 4
    return words


def beq(rs, rt, label):
    return (0x04, rs, rt, label)


def bne(rs, rt, label):
    return (0x05, rs, rt, label)


def resume():
    # Replay the two instructions replaced by the hook, in order.
    return [RNG_STEP_ORIGINAL[0], j(RNG_STEP_RESUME), RNG_STEP_ORIGINAL[1]]


def guard_code():
    # Uses only caller-saved temporaries. Without extended RAM PCSX2 reads
    # zero at LOG, so the magic check fails and the draw runs unchanged.
    return assemble(GUARD, [
        lui(T0, LOG >> 16),
        lw(T1, 0, T0),
        lui(T2, MAGIC >> 16),
        ori(T2, T2, MAGIC & 0xFFFF),
        bne(T1, T2, "resume"),
        NOP,
        ori(T1, T0, BODY & 0xFFFF),
        jr(T1),
        NOP,
        "resume",
        *resume(),
    ])


def body_code():
    # Entered from the guard with T0 = LOG.
    return assemble(BODY, [
        lui(T2, GAMEPLAY_RNG >> 16),
        ori(T2, T2, GAMEPLAY_RNG & 0xFFFF),
        bne(A0, T2, "resume"),
        addu(T3, RA, ZERO),
        lui(T2, RNG_FLOAT_RETURN >> 16),
        ori(T1, T2, RNG_FLOAT_RETURN & 0xFFFF),
        bne(T3, T1, "caller"),
        ori(T1, T2, RNG_INIT_RETURN & 0xFFFF),
        lw(T3, 0, SP),
        "caller",
        beq(T3, T1, "resume"),
        lw(T1, 4, T0),
        andi(T2, T1, CAPACITY - 1),
        sll(T2, T2, 3),
        addu(T2, T2, T0),
        sw(T3, 0x1000, T2),
        lui(T3, (FRAME_COUNTER + 0x8000) >> 16),
        lhu(T3, FRAME_COUNTER & 0xFFFF, T3),
        sh(T3, 0x1004, T2),
        lbu(T3, 0, A0),
        sb(T3, 0x1006, T2),
        lbu(T3, 4, A0),
        sb(T3, 0x1007, T2),
        addiu(T1, T1, 1),
        sw(T1, 4, T0),
        "resume",
        *resume(),
    ])


def patch_writes():
    """Return (address, word, comment) rows for the pnach section."""
    guard = guard_code()
    assert GUARD + 4 * len(guard) <= GUARD_END
    rows = [(GUARD + 4 * i, w, "") for i, w in enumerate(guard)]
    rows[0] = (*rows[0][:2], "Guard in .string_consts padding: skip unless the log is present.")
    body = body_code()
    assert BODY + 4 * len(body) <= ENTRIES
    start = len(rows)
    rows += [(BODY + 4 * i, w, "") for i, w in enumerate(body)]
    rows[start] = (*rows[start][:2], "Logger body in extended RAM.")
    header = len(rows)
    rows += [(LOG + 8, CAPACITY, ""), (LOG + 12, VERSION, ""), (LOG, MAGIC, "")]
    rows[header] = (*rows[header][:2], "Header: capacity, version, then the magic that arms the guard.")
    rows.append((RNG_STEP, j(GUARD), "Enter the guard from the RNG step."))
    rows.append((RNG_STEP + 4, NOP, ""))
    return rows


def pnach_section():
    lines = [
        "[NBA 2K12 RNG logger (debug)]",
        "description=Records each gameplay RNG draw for desync debugging. Needs Enable Extended RAM (Dev Console). Generated by tools/nba2k12_rnglog.py.",
        "author=Y2K",
    ]
    for address, word, comment in patch_writes():
        if comment:
            lines += ["", f"// {comment}"]
        lines.append(f"patch=1,EE,{address:08X},word,{word:08X}")
    return "\n".join(lines) + "\n"


class Pine:
    READ32, READ64, WRITE32, TITLE, ID, STATUS = 0x02, 0x03, 0x06, 0x0B, 0x0C, 0x0F

    def __init__(self, path):
        # PCSX2 serves PINE on a Unix socket, except on Windows, where it
        # listens on TCP 127.0.0.1 at the PINE slot number.
        if path.isdigit():
            self.sock = socket.create_connection(("127.0.0.1", int(path)))
        else:
            self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
            self.sock.connect(path)

    def call(self, commands):
        body = b"".join(commands)
        self.sock.sendall(struct.pack("<I", len(body) + 4) + body)
        header = self._recv(4)
        reply = self._recv(struct.unpack("<I", header)[0] - 4)
        if reply[0] != 0:
            raise RuntimeError("PINE request failed. Is a game running?")
        return reply[1:]

    def _recv(self, size):
        data = b""
        while len(data) < size:
            chunk = self.sock.recv(size - len(data))
            if not chunk:
                raise ConnectionError("PINE closed the connection")
            data += chunk
        return data

    def read32(self, address):
        return struct.unpack("<I", self.call([struct.pack("<BI", self.READ32, address)]))[0]

    def write32(self, address, value):
        self.call([struct.pack("<BII", self.WRITE32, address, value)])

    def read(self, address, size):
        # Batch 64-bit reads below PCSX2's 450,000-byte reply limit.
        out, batch = bytearray(), 8192
        for start in range(address, address + size, batch * 8):
            count = min(batch, (address + size - start + 7) // 8)
            commands = [struct.pack("<BI", self.READ64, start + 8 * i) for i in range(count)]
            out += self.call(commands)
        return bytes(out[:size])

    def string(self, opcode):
        reply = self.call([struct.pack("<B", opcode)])
        return reply[4:4 + struct.unpack_from("<I", reply)[0]].rstrip(b"\0").decode(errors="replace")


def default_sockets():
    if os.name == "nt":
        return ["28011"]
    runtime = os.environ.get("XDG_RUNTIME_DIR")
    if not runtime:
        return ["/tmp/pcsx2.sock"]
    return [f"{runtime}/pcsx2.sock", f"{runtime}/.flatpak/net.pcsx2.PCSX2/xdg-run/pcsx2.sock"]


def connect(args):
    # A PCSX2 that exited uncleanly leaves its socket behind, so try each
    # default location until one answers.
    candidates = [args.socket] if args.socket else default_sockets()
    errors = []
    for path in candidates:
        try:
            return Pine(path)
        except OSError as error:
            errors.append(f"{path}: {error}")
    sys.exit(f"cannot reach PCSX2 PINE ({'; '.join(errors)}). Enable PINE under Settings > Advanced.")


def header(pine):
    magic, count, capacity, version = struct.unpack("<4I", pine.read(LOG, 16))
    if magic != MAGIC:
        sys.exit("logger is not active: enable the patch and Enable Extended RAM (Dev Console), then reboot the game")
    if version != VERSION:
        sys.exit(f"logger version {version} does not match this tool ({VERSION})")
    return count, capacity


def command_status(args):
    pine = connect(args)
    print(f"game: {pine.string(Pine.ID)} {pine.string(Pine.TITLE)}")
    count, capacity = header(pine)
    print(f"draws recorded: {count} (ring holds the last {capacity})")
    print(f"lockstep frame: {pine.read32(FRAME_COUNTER)}")


def command_reset(args):
    pine = connect(args)
    header(pine)
    pine.write32(LOG + 4, 0)
    print("draw count reset to 0")


def command_dump(args):
    pine = connect(args)
    count, capacity = header(pine)
    raw = pine.read(ENTRIES, capacity * ENTRY_SIZE)
    # The game keeps drawing while the ring is read. Draws made meanwhile
    # overwrite the oldest slots, so drop every slot that may have been reused.
    after, _ = header(pine)
    first = min(max(0, after - capacity), count)
    kept = count - first
    with open(args.output, "w", newline="") as file:
        writer = csv.writer(file)
        writer.writerow(["draw", "frame", "caller", "i", "j"])
        for draw in range(first, count):
            caller, frame, i, j_index = struct.unpack_from("<IHBB", raw, (draw % capacity) * ENTRY_SIZE)
            writer.writerow([draw, frame, f"0x{caller:08x}", i, j_index])
    note = f", oldest {first} overwritten" if first else ""
    print(f"wrote {kept} draws to {args.output}{note}")


def read_dump(path):
    with open(path, newline="") as file:
        return [(int(r["draw"]), int(r["frame"]), r["caller"], int(r["i"]), int(r["j"])) for r in csv.DictReader(file)]


def command_census(args):
    rows = read_dump(args.dump)
    frames = {row[1] for row in rows}
    print(f"{len(rows)} draws across {len(frames)} distinct frame values")
    for caller, count in Counter(row[2] for row in rows).most_common():
        print(f"{caller}  {count:8d}  {count / max(len(frames), 1):8.2f} per frame")


def command_diff(args):
    a, b = read_dump(args.a), read_dump(args.b)
    if args.by_frame:
        # Online dumps start at different draw counts; align on lockstep frames.
        # Skip each dump's oldest frame, which the ring may have cut short.
        oldest = max(min(r[1] for r in a), min(r[1] for r in b)) if a and b else 0
        common = sorted(({r[1] for r in a} & {r[1] for r in b}) - {oldest})
        common = [frame for frame in common if frame > oldest]
        if not common:
            sys.exit("the dumps share no complete frames")
        a = [r for r in a if r[1] >= common[0]]
        b = [r for r in b if r[1] >= common[0]]
    for index, (left, right) in enumerate(zip(a, b)):
        if left[1:] != right[1:]:
            break
    else:
        shorter = min(len(a), len(b))
        print(f"identical for {shorter} draws" + ("" if len(a) == len(b) else f"; lengths differ ({len(a)} vs {len(b)})"))
        return
    print(f"first difference at aligned draw {index}")
    print("  side  draw     frame  caller      i   j")
    for offset in range(max(0, index - args.context), min(index + args.context + 1, len(a), len(b))):
        mark = ">" if offset == index else " "
        for name, row in (("A", a[offset]), ("B", b[offset])):
            print(f"{mark} {name}    {row[0]:<8} {row[1]:<6} {row[2]}  {row[3]:<3} {row[4]}")


def main():
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--socket", help="PINE socket path, or a TCP port on Windows "
                        f"(default: the first of {', '.join(default_sockets())} that answers)")
    commands = parser.add_subparsers(dest="command", required=True)
    commands.add_parser("pnach", help="print the patch section").set_defaults(func=lambda a: print(pnach_section(), end=""))
    commands.add_parser("status", help="check the game and logger").set_defaults(func=command_status)
    commands.add_parser("reset", help="clear the draw count").set_defaults(func=command_reset)
    dump = commands.add_parser("dump", help="save recorded draws as CSV")
    dump.add_argument("output", type=Path)
    dump.set_defaults(func=command_dump)
    census = commands.add_parser("census", help="count draws by caller")
    census.add_argument("dump", type=Path)
    census.set_defaults(func=command_census)
    diff = commands.add_parser("diff", help="find the first differing draw")
    diff.add_argument("a", type=Path)
    diff.add_argument("b", type=Path)
    diff.add_argument("--by-frame", action="store_true", help="align on lockstep frame numbers (two online machines)")
    diff.add_argument("--context", type=int, default=5)
    diff.set_defaults(func=command_diff)
    args = parser.parse_args()
    args.func(args)


if __name__ == "__main__":
    main()
