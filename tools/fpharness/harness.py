"""Run NBA 2K12 EE code in Unicorn under a chosen float model.

Unicorn has no R5900 model, so this uses its MIPS64 core for integer work,
loads, stores and float register moves, and a code hook emulates what differs
on the PS2:

* single-precision arithmetic, compares and conversions, computed by the
  selected model (see MODELS: "ps2" = PS2Float, "ee" = stock PCSX2
  recompiler, "ee_chop" = recompiler with EE division rounding set to Chop);
* the R5900's 128-bit lq/sq and its three-operand mult/multu.

Usage from Python:

    m = Machine("ps2", elf=ELF, snapshot="ram.bin")
    m.call(0x00114560, ints=[ptr], floats=[dt])
    m.draws   # [(caller_ra, state)] for every RNG step

See README.md in this directory.
"""
import struct

import unicorn as U
import unicorn.mips_const as M

import ps2float
from elf import load_segments

RAM_SIZE = 0x08000000  # 128 MB: the RNG logger lives in extended RAM
SCRATCHPAD = 0x70000000
STACK_TOP = 0x01FF0000  # inside RAM; the game's own stack is not used
STOP = 0x00000100  # return address that ends a call
RNG_STEP = 0x004C6BF8

GPR = [getattr(M, f"UC_MIPS_REG_{i}") for i in range(32)]
FPR = [getattr(M, f"UC_MIPS_REG_F{i}") for i in range(32)]
FCSR_C = 1 << 23

def _ee_div_chop(a, b):
    """EE DIV.S with FPUDiv.Roundmode = Chop: the stock zero check, then chop."""
    if (b & 0x7F800000) == 0:
        return ((a ^ b) & 0x80000000) | ps2float.FMAX
    return ps2float.chop_div(a, b)


# "ps2" is PS2Float as FPU.cpp runs it. "ee" is the stock PCSX2 EE recompiler
# (division and square root round to nearest). "ee_chop" is the recompiler
# with EE division rounding set to Chop, the setting the online guide uses.
MODELS = {
    "ps2": dict(add=ps2float.add, sub=ps2float.sub, mul=ps2float.mul, div=ps2float.fpu_div, sqrt=ps2float.sqrt),
    "ee": dict(add=ps2float.ee_add, sub=ps2float.ee_sub, mul=ps2float.ee_mul, div=ps2float.ee_div,
               sqrt=ps2float.ee_sqrt),
    "ee_chop": dict(add=ps2float.ee_add, sub=ps2float.ee_sub, mul=ps2float.ee_mul, div=_ee_div_chop,
                    sqrt=ps2float.chop_sqrt),
}


def f2u(x):
    return struct.unpack("<I", struct.pack("<f", x))[0]


def u2f(x):
    return struct.unpack("<f", struct.pack("<I", x & 0xFFFFFFFF))[0]


def _sext32(v):
    v &= 0xFFFFFFFF
    return v - (1 << 32) if v & 0x80000000 else v


def _daz(u):
    """PS2 FPU compares and converts treat denormals as zero."""
    return u & 0x80000000 if (u >> 23) & 0xFF == 0 else u


def _key(u):
    """Total order on PS2 floats (no NaN or Inf exists on the PS2 FPU)."""
    u = _daz(u)
    if u & 0x7FFFFFFF == 0:
        return 0
    return -(u & 0x7FFFFFFF) if u & 0x80000000 else u


class Unsupported(Exception):
    pass


class Machine:
    def __init__(self, model, elf, snapshot=None, trace_ops=False):
        self.model = MODELS[model]
        self.name = model
        self.mu = U.Uc(U.UC_ARCH_MIPS, U.UC_MODE_MIPS64 | U.UC_MODE_LITTLE_ENDIAN)
        # The R5900 runs MIPS IV code (movn, movz); the default R4000 model
        # lacks those. The 5KF is MIPS64 with an FPU.
        self.mu.ctl_set_cpu_model(M.UC_CPU_MIPS64_5KF)
        mu = self.mu
        mu.mem_map(0, RAM_SIZE)
        mu.mem_map(SCRATCHPAD, 0x4000)
        if snapshot:
            data = open(snapshot, "rb").read()
            mu.mem_write(0, data[:RAM_SIZE])
        else:
            for vaddr, blob, _memsz in load_segments(elf):
                mu.mem_write(vaddr, blob)
        mu.mem_write(STOP, struct.pack("<II", 0, 0))
        # Coprocessor 1 usable, 32 independent 64-bit FPRs.
        mu.reg_write(M.UC_MIPS_REG_CP0_STATUS, mu.reg_read(M.UC_MIPS_REG_CP0_STATUS) | (1 << 29) | (1 << 26))
        self.draws = []
        self.ops = []  # (pc, op, a, b, result) when trace_ops
        self.trace_ops = trace_ops
        self.error = None
        mu.hook_add(U.UC_HOOK_CODE, self._hook, begin=0x00100000, end=0x00CFFFFF)

    # -- registers -------------------------------------------------------
    def gpr(self, i):
        return self.mu.reg_read(GPR[i]) if i else 0

    def set_gpr(self, i, v):
        if i:
            self.mu.reg_write(GPR[i], v & 0xFFFFFFFFFFFFFFFF)

    def fpr(self, i):
        return self.mu.reg_read(FPR[i]) & 0xFFFFFFFF

    def set_fpr(self, i, v):
        self.mu.reg_write(FPR[i], v & 0xFFFFFFFF)

    def set_cond(self, c):
        fcsr = self.mu.reg_read(M.UC_MIPS_REG_FCSR)
        self.mu.reg_write(M.UC_MIPS_REG_FCSR, (fcsr | FCSR_C) if c else (fcsr & ~FCSR_C))

    def cond(self):
        return bool(self.mu.reg_read(M.UC_MIPS_REG_FCSR) & FCSR_C)

    # -- memory ----------------------------------------------------------
    def read32(self, a):
        return struct.unpack("<I", self.mu.mem_read(a, 4))[0]

    def write32(self, a, v):
        self.mu.mem_write(a, struct.pack("<I", v & 0xFFFFFFFF))

    def readf(self, a):
        return self.read32(a)

    # -- calls -----------------------------------------------------------
    def call(self, fn, ints=(), floats=(), max_instructions=5_000_000):
        """Calls fn with the PS2 EABI: ints in a0-a3, t0-t3; floats in f12+."""
        for reg, v in zip([4, 5, 6, 7, 8, 9, 10, 11], ints):
            self.set_gpr(reg, v)
        for i, v in enumerate(floats):
            self.set_fpr(12 + i, v)
        self.set_gpr(29, STACK_TOP)
        self.set_gpr(31, STOP)
        self.error = None
        self.mu.emu_start(fn, STOP, count=max_instructions)
        if self.error:
            raise self.error
        if self.mu.reg_read(M.UC_MIPS_REG_PC) != STOP:
            raise RuntimeError(f"stopped at {self.mu.reg_read(M.UC_MIPS_REG_PC):#x}, not the return address")
        return self.gpr(2), self.fpr(0)

    # -- emulation -------------------------------------------------------
    def _special(self, w):
        op = w >> 26
        if op in (0x1E, 0x1F):  # lq, sq
            return True
        if op == 0 and (w & 0x3F) in (0x18, 0x19) and (w >> 11) & 0x1F:  # mult rd
            return True
        if op == 0x11:
            fmt = (w >> 21) & 0x1F
            return fmt in (0x10, 0x14)  # S and W formats; moves and bc1 run natively
        return False

    def _hook(self, mu, pc, size, _user):
        if self.error:
            return
        try:
            if pc == RNG_STEP:
                self.draws.append((self.gpr(31), self.gpr(4) & 0xFFFFFFFF))
            w = self.read32(pc)
            if self._special(w):
                self._emulate(pc, w)
                mu.reg_write(M.UC_MIPS_REG_PC, pc + 4)
                return
            nxt = self.read32(pc + 4)
            if self._is_branch(w) and self._special(nxt):
                target, taken, likely = self._branch(pc, w)
                if taken or not likely:
                    self._emulate(pc + 4, nxt)
                mu.reg_write(M.UC_MIPS_REG_PC, target if taken else pc + 8)
        except Exception as e:  # surface errors after emu_start returns
            self.error = e
            mu.emu_stop()

    def _is_branch(self, w):
        op = w >> 26
        if op in (0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x14, 0x15, 0x16, 0x17):
            return True
        if op == 0 and (w & 0x3F) in (0x08, 0x09):
            return True
        if op == 0x01:
            return True
        if op == 0x11 and (w >> 21) & 0x1F == 0x08:
            return True
        return False

    def _branch(self, pc, w):
        """Returns (target, taken, likely) and performs links."""
        op, rs, rt = w >> 26, (w >> 21) & 31, (w >> 16) & 31
        off = ((w & 0xFFFF) ^ 0x8000) - 0x8000
        rel = pc + 4 + (off << 2)
        s = _sext32(self.gpr(rs)) if True else 0
        s64 = self.gpr(rs)
        t64 = self.gpr(rt)
        signed = lambda v: v - (1 << 64) if v & (1 << 63) else v
        if op == 0x02:
            return (pc + 4) & 0xF0000000 | (w & 0x3FFFFFF) << 2, True, False
        if op == 0x03:
            self.set_gpr(31, pc + 8)
            return (pc + 4) & 0xF0000000 | (w & 0x3FFFFFF) << 2, True, False
        if op == 0:
            if (w & 0x3F) == 0x09:
                self.set_gpr((w >> 11) & 31, pc + 8)
            return self.gpr(rs) & 0xFFFFFFFF, True, False
        if op in (0x04, 0x14):
            return rel, s64 == t64, op == 0x14
        if op in (0x05, 0x15):
            return rel, s64 != t64, op == 0x15
        if op in (0x06, 0x16):
            return rel, signed(s64) <= 0, op == 0x16
        if op in (0x07, 0x17):
            return rel, signed(s64) > 0, op == 0x17
        if op == 0x01:
            likely = rt in (0x02, 0x03, 0x12, 0x13)
            if rt in (0x10, 0x11, 0x12, 0x13):
                self.set_gpr(31, pc + 8)
            lt = signed(s64) < 0
            return rel, lt if rt in (0x00, 0x02, 0x10, 0x12) else not lt, likely
        if op == 0x11:
            tf, likely = rt & 1, bool(rt & 2)
            return rel, self.cond() == bool(tf), likely
        raise Unsupported(f"branch {w:#010x} at {pc:#x}")

    def _emulate(self, pc, w):
        op = w >> 26
        if op in (0x1E, 0x1F):
            base, rt = (w >> 21) & 31, (w >> 16) & 31
            off = ((w & 0xFFFF) ^ 0x8000) - 0x8000
            addr = (self.gpr(base) + off) & 0xFFFFFFF0
            if op == 0x1E:
                lo, _hi = struct.unpack("<QQ", self.mu.mem_read(addr, 16))
                self.set_gpr(rt, lo)  # the upper 64 bits are not modelled
            else:
                self.mu.mem_write(addr, struct.pack("<QQ", self.gpr(rt), 0))
            return
        if op == 0:
            rs, rt, rd = (w >> 21) & 31, (w >> 16) & 31, (w >> 11) & 31
            a, b = self.gpr(rs) & 0xFFFFFFFF, self.gpr(rt) & 0xFFFFFFFF
            if w & 0x3F == 0x18:
                prod = _sext32(a) * _sext32(b)
            else:
                prod = a * b
            lo, hi = _sext32(prod), _sext32(prod >> 32)
            self.mu.reg_write(M.UC_MIPS_REG_LO, lo & 0xFFFFFFFFFFFFFFFF)
            self.mu.reg_write(M.UC_MIPS_REG_HI, hi & 0xFFFFFFFFFFFFFFFF)
            self.set_gpr(rd, lo)
            return
        fmt, ft, fs, fd, fn = (w >> 21) & 31, (w >> 16) & 31, (w >> 11) & 31, (w >> 6) & 31, w & 0x3F
        if fmt == 0x14:  # W
            if fn == 0x20:  # cvt.s.w
                v = _sext32(self.fpr(fs))
                self.set_fpr(fd, self._cvt_s_w(v))
                return
            raise Unsupported(f"cop1.w fn {fn:#x} at {pc:#x}")
        a, b = self.fpr(fs), self.fpr(ft)
        m = self.model
        if fn in (0, 1, 2, 3):
            r = (m["add"], m["sub"], m["mul"], m["div"])[fn](a, b)
            r = r[0] if isinstance(r, tuple) else r
            if self.trace_ops:
                self.ops.append((pc, "+-*/"[fn], a, b, r))
            self.set_fpr(fd, r)
        elif fn == 4:
            r = m["sqrt"](b)
            r = r[0] if isinstance(r, tuple) else r
            if self.trace_ops:
                self.ops.append((pc, "sqrt", b, 0, r))
            self.set_fpr(fd, r)
        elif fn == 5:
            self.set_fpr(fd, a & 0x7FFFFFFF)
        elif fn == 6:
            self.set_fpr(fd, a)
        elif fn == 7:
            self.set_fpr(fd, a ^ 0x80000000)
        elif fn == 0x24:  # cvt.w.s
            self.set_fpr(fd, self._cvt_w_s(a))
        elif fn == 0x28:  # max.s
            self.set_fpr(fd, a if _key(a) >= _key(b) else b)
        elif fn == 0x29:  # min.s
            self.set_fpr(fd, a if _key(a) <= _key(b) else b)
        elif fn in (0x30, 0x32, 0x34, 0x36):  # c.f, c.eq, c.lt, c.le
            ka, kb = _key(a), _key(b)
            self.set_cond({0x30: False, 0x32: ka == kb, 0x34: ka < kb, 0x36: ka <= kb}[fn])
        else:
            raise Unsupported(f"cop1.s fn {fn:#x} at {pc:#x}")

    @staticmethod
    def _cvt_s_w(v):
        """Int to float, rounding toward zero (the PS2 and PCSX2 both chop)."""
        if v == 0:
            return 0
        sign = 0x80000000 if v < 0 else 0
        m = abs(v)
        e = m.bit_length() - 1
        if e > 23:
            m >>= e - 23
        else:
            m <<= 23 - e
        return sign | (e + 127) << 23 | (m & 0x7FFFFF)

    @staticmethod
    def _cvt_w_s(u):
        """Float to int, truncating and saturating as the PS2 does."""
        e = (u >> 23) & 0xFF
        if e < 127:
            return 0
        if e >= 158:
            return 0x80000000 if u & 0x80000000 else 0x7FFFFFFF
        m = (u & 0x7FFFFF) | 0x800000
        v = m << (e - 150) if e >= 150 else m >> (150 - e)
        return (-v) & 0xFFFFFFFF if u & 0x80000000 else v
