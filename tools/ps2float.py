"""PS2-accurate single-precision float arithmetic (port of PCSX2's PS2Float).

Pure-Python, dependency-free port of pcsx2/PS2Float.cpp + PS2Float.h, i.e. the
"software float" path the EE FPU interpreter (pcsx2/FPU.cpp, fpuAccurate*) and
the VU interpreter (pcsx2/VUops.cpp, vuAccurate*) use. Every value is a raw
u32 bit pattern. The port is checked bit-for-bit (results and dz/iv/of/uf
flags) against the C++ by tools/ps2float_test/test_ps2float.py.

Quick API (all take/return u32 ints):

    add(a, b)  sub(a, b)  mul(a, b)  div(a, b)  sqrt(a)  rsqrt(a, b) = a/sqrt(b)
    madd(acc, a, b) = acc + a*b     msub(acc, a, b) = acc - a*b   (MADD.S/MSUB.S)
    fpu_div(a, b)    DIV.S as FPU.cpp runs it (checkDivideByZero first)
    *_ex(...)        same, but return the PS2Float object with .dz .iv .of .uf

Stock-PCSX2 (hardware float, default settings) models, also verified on real
SSE against the C++ driver:

    chop_add/chop_sub/chop_mul/chop_div/chop_sqrt
        IEEE single, round-toward-zero, DAZ+FTZ, iFPU.cpp fpuFloat() clamp
        (+-Inf -> +-0x7f7fffff, any NaN -> +0x7f7fffff). This is what microVU
        does for VU ADD/SUB/MUL. chop_div/chop_sqrt take rounding=NEAREST too.
    ee_add/ee_sub/ee_mul/ee_div/ee_sqrt/ee_madd/ee_msub
        exactly what the EE FPU recompiler (x86/iFPU.cpp) emits by default:
        add/sub pre-mask the smaller operand to one guard bit (FPU_ADD_SUB)
        before the chop add; DIV.S and SQRT.S run with round-to-NEAREST
        (FPUDivFPCR default / recSQRT_S_xmm), DIV.S by 0/denormal -> +-fmax.

Names mirror the C++ (Add -> add, DoAdd -> do_add, MulMantissa -> mul_mantissa,
...) so the two files can be read side by side.
"""

import math
import struct

M32 = 0xFFFFFFFF
M64 = 0xFFFFFFFFFFFFFFFF


def _s32(x):
    """Reinterpret a u32 as s32."""
    x &= M32
    return x - (1 << 32) if x & 0x80000000 else x


# ---------------------------------------------------------------------------
# Common:: helpers (common/BitUtils.h)
# ---------------------------------------------------------------------------

NORMALIZE_AMOUNTS = (
    0, 0, 0, 0, 0, 0, 0, 0, 0, 8, 8, 8, 8, 8, 8, 8,
    8, 16, 16, 16, 16, 16, 16, 16, 16, 24, 24, 24, 24, 24, 24, 24)


def bit_scan_reverse(b):
    b &= M32
    return b.bit_length() - 1 if b else -1


def count_leading_sign_bits(n):
    n = _s32(n)
    if n < 0:
        n = ~n
    if n == 0:
        return 32
    return 32 - n.bit_length()


# ---------------------------------------------------------------------------
# Radix Divisor (DOI 10.1109/ARITH.1995.465363)
# ---------------------------------------------------------------------------

def _csa(a, b, c):
    """Carry-save adder: returns (sum, carry)."""
    u = a ^ b
    h = (a & b) | (u & c)
    l = u ^ c
    return l & M32, (h << 1) & M32


def _quotient_select(cur_sum, cur_carry):
    # Note: Decimal point is between bits 24 and 25
    mask = (1 << 24) - 1  # Bit 23 needs to be or'd in instead of added
    test = _s32((((cur_sum & ~mask) & M32) + cur_carry) | (cur_sum & mask))
    if test >= 1 << 23:      # test >= 0.25
        return 1
    elif test < -(1 << 24):  # test < -0.5
        return -1
    return 0


def _mantissa(x):
    return (x & 0x7fffff) | 0x800000


def _exponent(x):
    return (x >> 23) & 0xff


# ---------------------------------------------------------------------------
# Booth Multiplier
# ---------------------------------------------------------------------------

def _booth(a, b, bit):
    """Returns (data, negate)."""
    test = ((b >> (bit * 2 - 1)) if bit else (b << 1)) & 7
    a = (a << (bit * 2)) & M32
    if test == 3 or test == 4:
        a = (a + a) & M32
    neg = M32 if 4 <= test <= 6 else 0
    pos = 1 << (bit * 2)
    a ^= neg & (-pos & M32)
    if not (1 <= test <= 6):
        a = 0
    return a, neg & pos


def _add3(a, b, c):
    """Returns (lo, hi)."""
    u = a ^ b
    return (u ^ c) & M32, (((u & c) | (a & b)) << 1) & M32


def mul_mantissa(a, b):
    full = a * b
    b0 = _booth(a, b, 0)
    b1 = _booth(a, b, 1)
    b2 = _booth(a, b, 2)
    b3 = _booth(a, b, 3)
    b4 = _booth(a, b, 4)
    b5 = _booth(a, b, 5)
    b6 = _booth(a, b, 6)
    b7d, b7neg = _booth(a, b, 7)

    # First cycle
    t0 = _add3(b1[0], b2[0], b3[0])
    t1lo, t1hi = _add3(b4[0] & ~0x7ff & M32, b5[0] & ~0xfff & M32, b6[0])
    # A few adds get skipped, squeeze them back in
    t1hi |= b6[1] | (b5[0] & 0x800)
    b7d |= ((b5[0] & 0x400) + b5[1]) & M32

    # Second cycle
    t2 = _add3(b0[0], t0[0], t0[1])
    t3 = _add3(b7d, t1lo, t1hi)

    # Third cycle
    t4 = _add3(t2[1], t3[0], t3[1])

    # Fourth cycle
    t5lo, t5hi = _add3(t2[0], t4[0], t4[1])

    # Discard bits and sum
    t5hi = (t5hi + b7neg) & M32
    t5lo &= ~0x7fff & M32
    t5hi &= ~0x7fff & M32
    ps2lo = (t5lo + t5hi) & M32
    return (full - ((ps2lo ^ full) & 0x8000)) & M64


# ---------------------------------------------------------------------------
# Float Processor
# ---------------------------------------------------------------------------

class PS2Float:
    BIAS = 127
    MANTISSA_BITS = 23
    SIGNMASK = 0x80000000
    MAX_FLOATING_POINT_VALUE = 0x7FFFFFFF
    MIN_FLOATING_POINT_VALUE = 0xFFFFFFFF
    ONE = 0x3F800000
    MIN_ONE = 0xBF800000

    __slots__ = ("raw", "dz", "iv", "of", "uf")

    def __init__(self, raw=0):
        self.raw = raw & M32
        self.dz = False
        self.iv = False
        self.of = False
        self.uf = False

    @classmethod
    def from_parts(cls, sign, exponent, mantissa):
        return cls(((1 if sign else 0) << 31)
                   | ((exponent << cls.MANTISSA_BITS) & M32)
                   | (mantissa & 0x7FFFFF))

    def mantissa(self):
        return self.raw & 0x7FFFFF

    def exponent(self):
        return (self.raw >> 23) & 0xFF

    def sign(self):
        return (self.raw >> 31) & 1 != 0

    @classmethod
    def max(cls):
        return cls(cls.MAX_FLOATING_POINT_VALUE)

    @classmethod
    def min(cls):
        return cls(cls.MIN_FLOATING_POINT_VALUE)

    def copy(self):
        r = PS2Float(self.raw)
        r.dz, r.iv, r.of, r.uf = self.dz, self.iv, self.of, self.uf
        return r

    def flags(self):
        """'dz iv of uf' as a 4-char string of 0/1, e.g. '0010' = overflow."""
        return "%d%d%d%d" % (self.dz, self.iv, self.of, self.uf)

    def __repr__(self):
        return "PS2Float(0x%08x, flags=%s)" % (self.raw, self.flags())

    # --- add / sub -------------------------------------------------------

    def add(self, addend):
        if self.is_denormalized() or addend.is_denormalized():
            sign = PS2Float.determine_addition_operation_sign(self, addend)
            if self.is_denormalized() and not addend.is_denormalized():
                return PS2Float.from_parts(sign, addend.exponent(), addend.mantissa())
            elif not self.is_denormalized() and addend.is_denormalized():
                return PS2Float.from_parts(sign, self.exponent(), self.mantissa())
            # both denormalized
            if not self.sign() or not addend.sign():
                return PS2Float.from_parts(False, 0, 0)
            return PS2Float.from_parts(True, 0, 0)

        a = self.raw
        b = addend.raw

        # exponent difference
        exp_diff = self.exponent() - addend.exponent()

        # diff = 1 .. 24, expt < expd
        if 0 < exp_diff < 25:
            exp_diff = exp_diff - 1
            b = ((self.MIN_FLOATING_POINT_VALUE << exp_diff) & M32) & b
        # diff = -24 .. -1 , expd < expt
        elif -25 < exp_diff < 0:
            exp_diff = -exp_diff
            exp_diff = exp_diff - 1
            a = a & ((self.MIN_FLOATING_POINT_VALUE << exp_diff) & M32)

        return PS2Float(a).do_add(PS2Float(b))

    def sub(self, subtrahend):
        if self.is_denormalized() or subtrahend.is_denormalized():
            sign = PS2Float.determine_subtraction_operation_sign(self, subtrahend)
            if self.is_denormalized() and not subtrahend.is_denormalized():
                return PS2Float.from_parts(sign, subtrahend.exponent(), subtrahend.mantissa())
            elif not self.is_denormalized() and subtrahend.is_denormalized():
                return PS2Float.from_parts(sign, self.exponent(), self.mantissa())
            # both denormalized
            if not self.sign() or subtrahend.sign():
                return PS2Float.from_parts(False, 0, 0)
            return PS2Float.from_parts(True, 0, 0)

        a = self.raw
        b = subtrahend.raw

        # exponent difference
        exp_diff = self.exponent() - subtrahend.exponent()

        # diff = 1 .. 24, expt < expd
        if 0 < exp_diff < 25:
            exp_diff = exp_diff - 1
            b = ((self.MIN_FLOATING_POINT_VALUE << exp_diff) & M32) & b
        # diff = -24 .. -1 , expd < expt
        elif -25 < exp_diff < 0:
            exp_diff = -exp_diff
            exp_diff = exp_diff - 1
            a = a & ((self.MIN_FLOATING_POINT_VALUE << exp_diff) & M32)

        return PS2Float(a).do_add(PS2Float(b).negate())

    def do_add(self, other):
        self_exponent = self.exponent()
        res_exponent = self_exponent - other.exponent()

        if res_exponent < 0:
            return other.do_add(self)
        elif res_exponent >= 25:
            return self.copy()

        rounding_multiplier = 6

        self_mantissa = self.mantissa() | 0x800000
        if self.raw & self.SIGNMASK:
            self_mantissa = -self_mantissa
        other_mantissa = other.mantissa() | 0x800000
        if other.raw & self.SIGNMASK:
            other_mantissa = -other_mantissa

        # s32 arithmetic; magnitudes stay below 2^31 so no wrap is possible
        man = (self_mantissa << rounding_multiplier) + \
              ((other_mantissa << rounding_multiplier) >> res_exponent)
        abs_man = abs(man)
        if abs_man == 0:
            return PS2Float(0)

        raw_exp = self_exponent - rounding_multiplier

        amount = NORMALIZE_AMOUNTS[count_leading_sign_bits(abs_man)]
        raw_exp -= amount
        abs_man <<= amount

        msb_index = bit_scan_reverse(abs_man >> self.MANTISSA_BITS)
        raw_exp += msb_index
        abs_man >>= msb_index

        if raw_exp > 255:
            result = PS2Float.min() if man < 0 else PS2Float.max()
            result.of = True
            return result
        elif raw_exp < 1:
            result = PS2Float.from_parts(man < 0, 0, 0)
            result.uf = True
            return result

        return PS2Float(((man & M32) & self.SIGNMASK)
                        | (raw_exp << self.MANTISSA_BITS)
                        | (abs_man & 0x7FFFFF))

    # --- mul / mac -------------------------------------------------------

    def mul(self, mulend):
        if (self.is_denormalized() or mulend.is_denormalized()
                or self.is_zero() or mulend.is_zero()):
            return PS2Float.from_parts(
                PS2Float.determine_multiplication_division_operation_sign(self, mulend), 0, 0)
        return self.do_mul(mulend)

    def do_mul(self, other):
        self_exponent = self.exponent()
        other_exponent = other.exponent()
        self_mantissa = self.mantissa() | 0x800000
        other_mantissa = other.mantissa() | 0x800000
        sign = (self.raw ^ other.raw) & self.SIGNMASK

        res_exponent = self_exponent + other_exponent - 127
        res_mantissa = (mul_mantissa(self_mantissa, other_mantissa) >> self.MANTISSA_BITS) & M32

        if res_mantissa > 0xFFFFFF:
            res_mantissa >>= 1
            res_exponent += 1

        if res_exponent > 255:
            result = PS2Float(sign | self.MAX_FLOATING_POINT_VALUE)
            result.of = True
            return result
        elif res_exponent < 1:
            result = PS2Float(sign)
            result.uf = True
            return result

        return PS2Float(sign | (res_exponent << self.MANTISSA_BITS) | (res_mantissa & 0x7FFFFF))

    def _mac(self, opsend, optend, is_sub, mode, write_acc):
        mulres = opsend.mul(optend)
        addres = self.sub(mulres) if is_sub else self.add(mulres)
        rawres, oflw, uflw = PS2Float.determine_mac_exception(
            mode, self.raw, self.of, mulres.of, 1 if mulres.sign() else 0,
            addres.raw, addres.of, addres.uf)
        if write_acc:
            self.raw = rawres
            self.of = oflw
        result = PS2Float(rawres)
        result.of = oflw
        result.uf = uflw
        return result

    def mul_add(self, opsend, optend):
        return self._mac(opsend, optend, False, 3, False)

    def mul_add_acc(self, opsend, optend):
        return self._mac(opsend, optend, False, 8, True)

    def mul_sub(self, opsend, optend):
        return self._mac(opsend, optend, True, 4, False)

    def mul_sub_acc(self, opsend, optend):
        return self._mac(opsend, optend, True, 9, True)

    # --- div / sqrt ------------------------------------------------------

    def div(self, divend):
        a = self.raw
        b = divend.raw
        sign_xor = ((b >> 31) != (a >> 31))
        if (a & 0x7F800000) == 0 and (b & 0x7F800000) != 0:
            return PS2Float(int(sign_xor) << 31)
        if (a & 0x7F800000) != 0 and (b & 0x7F800000) == 0:
            result = PS2Float(self.MAX_FLOATING_POINT_VALUE | (int(sign_xor) << 31))
            result.dz = True
            return result
        if (a & 0x7F800000) == 0 and (b & 0x7F800000) == 0:
            result = PS2Float(self.MAX_FLOATING_POINT_VALUE | (int(sign_xor) << 31))
            result.iv = True
            return result

        am = _mantissa(a) << 2
        bm = _mantissa(b) << 2
        cur_sum, cur_carry = am, 0
        quotient = 0
        quotient_bit = 1
        for _ in range(25):
            quotient = ((quotient << 1) + quotient_bit) & M32
            add = (~bm & M32) if quotient_bit > 0 else (bm if quotient_bit < 0 else 0)
            cur_carry = (cur_carry + (quotient_bit > 0)) & M32
            csa_sum, csa_carry = _csa(cur_sum, cur_carry, add)
            if quotient_bit:
                quotient_bit = _quotient_select(csa_sum, csa_carry)
            else:
                quotient_bit = _quotient_select(cur_sum, cur_carry)
            cur_sum = (csa_sum << 1) & M32
            cur_carry = (csa_carry << 1) & M32

        sign = (a ^ b) & 0x80000000
        dvdtexp = _exponent(a)
        dvsrexp = _exponent(b)
        cexp = dvdtexp - dvsrexp + 126
        if quotient >= (1 << 24):
            cexp += 1
            quotient >>= 1
        # (zero-exponent branches below are unreachable after the early-outs
        #  above; kept to mirror the C++)
        if dvdtexp == 0 and dvsrexp == 0:
            result = PS2Float(sign | self.MAX_FLOATING_POINT_VALUE)
            result.iv = True
            return result
        elif dvdtexp == 0 or dvsrexp != 0:
            if dvdtexp == 0 and dvsrexp != 0:
                return PS2Float(sign)
        else:
            result = PS2Float(sign | self.MAX_FLOATING_POINT_VALUE)
            result.dz = True
            return result
        if cexp > 255:
            result = PS2Float(sign | self.MAX_FLOATING_POINT_VALUE)
            result.of = True
            return result
        elif cexp < 1:
            result = PS2Float(sign)
            result.uf = True
            return result
        return PS2Float((quotient & 0x7fffff) | (cexp << 23) | sign)

    def sqrt(self):
        a = self.raw
        if (a & 0x7F800000) == 0:
            result = PS2Float(0)
            result.iv = ((a >> 31) & 1) != 0
            return result
        m = _mantissa(a) << 1
        if not (a & 0x800000):  # If exponent is odd after subtracting bias of 127
            m <<= 1
        cur_sum, cur_carry = m, 0
        quotient = 0
        quotient_bit = 1
        for i in range(25):
            # Adding n to quotient adds n * (2*quotient + n) to quotient^2
            # (which is what we need to subtract from the remainder)
            adjust = (quotient + (quotient_bit << (24 - i))) & M32
            quotient = (quotient + (quotient_bit << (25 - i))) & M32
            add = (~adjust & M32) if quotient_bit > 0 else (adjust if quotient_bit < 0 else 0)
            cur_carry = (cur_carry + (quotient_bit > 0)) & M32
            csa_sum, csa_carry = _csa(cur_sum, cur_carry, add)
            if quotient_bit:
                quotient_bit = _quotient_select(csa_sum, csa_carry)
            else:
                quotient_bit = _quotient_select(cur_sum, cur_carry)
            cur_sum = (csa_sum << 1) & M32
            cur_carry = (csa_carry << 1) & M32

        dvdtexp = _exponent(a)
        if dvdtexp == 0:
            return PS2Float(0)
        dvdtexp = (dvdtexp + 127) >> 1
        result = PS2Float(((quotient >> 2) & 0x7fffff) | (dvdtexp << 23))
        if self.sign():
            if result.sign():
                result = result.negate()
            result.iv = True
        return result

    def rsqrt(self, other):
        sqrt = PS2Float.from_parts(False, other.exponent(), other.mantissa()).sqrt()
        div = self.div(sqrt)
        result = PS2Float(div.raw)
        result.dz = sqrt.dz or div.dz
        result.iv = sqrt.iv or div.iv
        result.of = div.of
        result.uf = div.uf
        return result

    # --- VU EFU ops ------------------------------------------------------

    def ercpr(self):
        return PS2Float(self.ONE).div(self)

    def esqrt(self):
        return self.sqrt()

    def esqur(self):
        return self.mul(self)

    def ersqrt(self):
        return PS2Float(self.ONE).rsqrt(self)

    # --- misc ------------------------------------------------------------

    def is_denormalized(self):
        return self.exponent() == 0

    def is_zero(self):
        return self.abs() == 0

    def abs(self):
        return self.raw & self.MAX_FLOATING_POINT_VALUE

    def negate(self):
        return PS2Float(self.raw ^ self.SIGNMASK)

    def compare_to(self, other):
        s = self.abs()
        if self.sign():
            s = -s
        o = other.abs()
        if other.sign():
            o = -o
        return -1 if s < o else (0 if s == o else 1)

    def compare_operands(self, other):
        s = self.abs()
        o = other.abs()
        return -1 if s < o else (0 if s == o else 1)

    def to_double(self):
        """PS2 value as a Python float (exponent 255 is a normal number)."""
        e = self.exponent()
        if e == 0:
            return -0.0 if self.sign() else 0.0
        v = (self.mantissa() | 0x800000) * 2.0 ** (e - 150)
        return -v if self.sign() else v

    @staticmethod
    def clip(f1, f2):
        """Returns (cplus, cminus) like PS2Float::Clip."""
        if (f1 & 0x7F800000) == 0:
            f1 &= 0xFF800000
        a = f1
        if (f2 & 0x7F800000) == 0:
            f2 &= 0xFF800000
        f1 &= PS2Float.MAX_FLOATING_POINT_VALUE
        f2 &= PS2Float.MAX_FLOATING_POINT_VALUE
        cplus = _s32(a) > -1 and f2 < f1
        cminus = _s32(a) < 0 and f2 < f1
        return cplus, cminus

    @staticmethod
    def determine_multiplication_division_operation_sign(a, b):
        return a.sign() ^ b.sign()

    @staticmethod
    def determine_addition_operation_sign(a, b):
        return a.sign() if a.compare_operands(b) >= 0 else b.sign()

    @staticmethod
    def determine_subtraction_operation_sign(a, b):
        return a.sign() if a.compare_operands(b) >= 0 else not b.sign()

    @staticmethod
    def determine_mac_exception(mode, acc, acc_oflw, moflw, msign, addsubres, oflw, uflw):
        """Returns the (possibly replaced) (addsubres, oflw, uflw)."""
        if mode in (3, 8):
            round_to_max = msign == 0
        elif mode in (4, 9):
            round_to_max = msign != 0
        else:
            raise ValueError("Unhandled MacFlag operation flags")

        if not acc_oflw:
            if moflw:
                addsubres = (PS2Float.MAX_FLOATING_POINT_VALUE if round_to_max
                             else PS2Float.MIN_FLOATING_POINT_VALUE)
                uflw = False
                oflw = True
        elif not moflw:
            addsubres = acc
            uflw = False
            oflw = True
        else:
            addsubres = (PS2Float.MAX_FLOATING_POINT_VALUE if round_to_max
                         else PS2Float.MIN_FLOATING_POINT_VALUE)
            uflw = False
            oflw = True
        return addsubres, oflw, uflw


# ---------------------------------------------------------------------------
# PS2Float convenience API (raw u32 in, PS2Float / u32 out)
# ---------------------------------------------------------------------------

def add_ex(a, b):
    return PS2Float(a).add(PS2Float(b))


def sub_ex(a, b):
    return PS2Float(a).sub(PS2Float(b))


def mul_ex(a, b):
    return PS2Float(a).mul(PS2Float(b))


def div_ex(a, b):
    return PS2Float(a).div(PS2Float(b))


def sqrt_ex(a):
    return PS2Float(a).sqrt()


def rsqrt_ex(a, b):
    """a / sqrt(|b|), as FPU.cpp RSQRT_S: PS2Float(Fs).Rsqrt(Ft)."""
    return PS2Float(a).rsqrt(PS2Float(b))


def madd_ex(acc, a, b):
    """acc + a*b, as FPU.cpp fpuAccurateMulAdd (MADD.S/MADDA.S)."""
    return PS2Float(acc).mul_add(PS2Float(a), PS2Float(b))


def msub_ex(acc, a, b):
    """acc - a*b, as FPU.cpp fpuAccurateMulSub (MSUB.S/MSUBA.S)."""
    return PS2Float(acc).mul_sub(PS2Float(a), PS2Float(b))


def madda_ex(acc, a, b, acc_of=False):
    """VU MADDA path (vuAccurateMulAddAcc): acc carries a sticky overflow."""
    f = PS2Float(acc)
    f.of = bool(acc_of)
    return f.mul_add_acc(PS2Float(a), PS2Float(b))


def msuba_ex(acc, a, b, acc_of=False):
    f = PS2Float(acc)
    f.of = bool(acc_of)
    return f.mul_sub_acc(PS2Float(a), PS2Float(b))


def fpu_div_ex(a, b):
    """DIV.S exactly as FPU.cpp runs it with soft div enabled.

    checkDivideByZero() runs first: a zero/denormal divisor gives
    sign|0x7F7FFFFF (not PS2Float's 0x7FFFFFFF) and sets D (or I for 0/0).
    """
    if (b & 0x7F800000) == 0:
        r = PS2Float(((b ^ a) & 0x80000000) | 0x7F7FFFFF)
        if (a & 0x7F800000) == 0:
            r.iv = True
        else:
            r.dz = True
        return r
    return PS2Float(a).div(PS2Float(b))


def add(a, b):
    return add_ex(a, b).raw


def sub(a, b):
    return sub_ex(a, b).raw


def mul(a, b):
    return mul_ex(a, b).raw


def div(a, b):
    return div_ex(a, b).raw


def sqrt(a):
    return sqrt_ex(a).raw


def rsqrt(a, b):
    return rsqrt_ex(a, b).raw


def madd(acc, a, b):
    return madd_ex(acc, a, b).raw


def msub(acc, a, b):
    return msub_ex(acc, a, b).raw


def fpu_div(a, b):
    return fpu_div_ex(a, b).raw


# ---------------------------------------------------------------------------
# Stock PCSX2 (hardware float) models: IEEE single on SSE with MXCSR
# DAZ|FTZ, exceptions masked, rounding CHOP (or NEAREST), plus fpuFloat clamp.
# ---------------------------------------------------------------------------

CHOP = "chop"
NEAREST = "nearest"

FMAX = 0x7F7FFFFF
FMIN = 0xFF7FFFFF
_QNAN = 0xFFC00000   # x86 "real indefinite"; any NaN clamps to +FMAX anyway
_INF = 0x7F800000

_ZERO, _NUM, _INFK, _NAN = 0, 1, 2, 3


def _unpack(x):
    """DAZ decode -> (sign, kind, mag, exp) with value = mag * 2**exp."""
    s = x >> 31
    e = (x >> 23) & 0xFF
    m = x & 0x7FFFFF
    if e == 0:
        return s, _ZERO, 0, 0
    if e == 255:
        return s, (_INFK if m == 0 else _NAN), 0, 0
    return s, _NUM, m | 0x800000, e - 150


def _round_pack(sign, mag, exp, sticky, rmode):
    """Round (mag + sticky*epsilon) * 2**exp to single, FTZ on tiny results.

    mag must carry >= 2 bits beyond the 24-bit significand whenever sticky is
    set (callers guarantee that). Tininess is detected after rounding, as x86.
    """
    n = mag.bit_length()
    guard = False
    if n > 24:
        sh = n - 24
        rem = mag & ((1 << sh) - 1)
        half = 1 << (sh - 1)
        guard = bool(rem & half)
        sticky = sticky or bool(rem & (half - 1))
        mag >>= sh
        exp += sh
    else:
        mag <<= 24 - n
        exp -= 24 - n
    if rmode == NEAREST and guard and (sticky or (mag & 1)):
        mag += 1
        if mag == 1 << 24:
            mag >>= 1
            exp += 1
    be = exp + 150
    if be >= 255:
        return (sign << 31) | (_INF if rmode == NEAREST else FMAX)
    if be <= 0:
        return sign << 31            # FTZ
    return (sign << 31) | (be << 23) | (mag & 0x7FFFFF)


def ieee_add(a, b, rmode=CHOP):
    """SSE ADDSS with DAZ/FTZ, no clamp."""
    sa, ka, ma, ea = _unpack(a)
    sb, kb, mb, eb = _unpack(b)
    if ka == _NAN or kb == _NAN:
        return _QNAN
    if ka == _INFK or kb == _INFK:
        if ka == _INFK and kb == _INFK and sa != sb:
            return _QNAN
        return ((sa if ka == _INFK else sb) << 31) | _INF
    if ka == _ZERO and kb == _ZERO:
        return (sa & sb) << 31
    if ka == _ZERO:
        return b
    if kb == _ZERO:
        return a
    e = min(ea, eb)
    va = (ma << (ea - e)) * (-1 if sa else 1)
    vb = (mb << (eb - e)) * (-1 if sb else 1)
    s = va + vb
    if s == 0:
        return 0
    return _round_pack(int(s < 0), abs(s), e, False, rmode)


def ieee_sub(a, b, rmode=CHOP):
    return ieee_add(a, b ^ 0x80000000, rmode)


def ieee_mul(a, b, rmode=CHOP):
    sa, ka, ma, ea = _unpack(a)
    sb, kb, mb, eb = _unpack(b)
    s = sa ^ sb
    if ka == _NAN or kb == _NAN:
        return _QNAN
    if ka == _INFK or kb == _INFK:
        if ka == _ZERO or kb == _ZERO:
            return _QNAN
        return (s << 31) | _INF
    if ka == _ZERO or kb == _ZERO:
        return s << 31
    return _round_pack(s, ma * mb, ea + eb, False, rmode)


def ieee_div(a, b, rmode=CHOP):
    sa, ka, ma, ea = _unpack(a)
    sb, kb, mb, eb = _unpack(b)
    s = sa ^ sb
    if ka == _NAN or kb == _NAN:
        return _QNAN
    if ka == _INFK:
        return _QNAN if kb == _INFK else (s << 31) | _INF
    if kb == _INFK:
        return s << 31
    if kb == _ZERO:
        return _QNAN if ka == _ZERO else (s << 31) | _INF
    if ka == _ZERO:
        return s << 31
    q, r = divmod(ma << 27, mb)
    return _round_pack(s, q, ea - eb - 27, r != 0, rmode)


def ieee_sqrt(a, rmode=CHOP):
    s, k, m, e = _unpack(a)
    if k == _NAN:
        return _QNAN
    if k == _ZERO:
        return s << 31
    if s:
        return _QNAN
    if k == _INFK:
        return _INF
    if e & 1:
        m <<= 1
        e -= 1
    n = m << 52
    r = math.isqrt(n)
    return _round_pack(0, r, e // 2 - 26, r * r != n, rmode)


def clamp(x):
    """iFPU.cpp fpuFloat(): MINSS +fMax then MAXSS -fMax.

    +-Inf -> +-0x7F7FFFFF; every NaN (either sign) -> +0x7F7FFFFF.
    """
    if (x & 0x7F800000) == 0x7F800000:
        if x & 0x7FFFFF:
            return FMAX
        return FMIN if x >> 31 else FMAX
    return x


def chop_add(a, b):
    return clamp(ieee_add(a, b, CHOP))


def chop_sub(a, b):
    return clamp(ieee_sub(a, b, CHOP))


def chop_mul(a, b):
    return clamp(ieee_mul(a, b, CHOP))


def chop_div(a, b, rounding=CHOP):
    """Plain SSE DIVSS + clamp. Stock EE DIV.S is ee_div (NEAREST, /0 check);
    stock VU DIV (VU0/VU1 FPCR) rounds CHOP."""
    return clamp(ieee_div(a, b, rounding))


def chop_sqrt(a, rounding=CHOP):
    """|a| clamped to +fmax, then SQRTSS (same pre-processing as recSQRT_S)."""
    x = a & 0x7FFFFFFF
    if x > FMAX:            # +Inf or NaN: MINSS returns the +fMax operand
        x = FMAX
    return ieee_sqrt(x, rounding)


def _ee_mask(d, t):
    """x86/iFPU.cpp FPU_ADD_SUB(): truncate the smaller operand to 1 guard bit."""
    diff = ((d >> 23) & 0xFF) - ((t >> 23) & 0xFF)
    if diff >= 25:
        t &= 0x80000000
    elif diff > 0:
        t &= (M32 << (diff - 1)) & M32
    elif diff == 0:
        pass
    elif diff > -25:
        d &= (M32 << (-diff - 1)) & M32
    else:
        d &= 0x80000000
    return d, t


def ee_add(a, b):
    """EE ADD.S, stock recompiler (iFPU.cpp recADD_S_xmm)."""
    d, t = _ee_mask(a, b)
    return clamp(ieee_add(d, t, CHOP))


def ee_sub(a, b):
    d, t = _ee_mask(a, b)
    return clamp(ieee_sub(d, t, CHOP))


def ee_mul(a, b):
    return clamp(ieee_mul(a, b, CHOP))


def ee_div(a, b):
    """EE DIV.S: zero/denormal divisor -> sign|fmax; else NEAREST divss + clamp."""
    if (b & 0x7F800000) == 0:
        return ((a ^ b) & 0x80000000) | FMAX
    return clamp(ieee_div(a, b, NEAREST))


def ee_sqrt(a):
    """EE SQRT.S: |a|, clamp to +fmax, SQRTSS rounded to NEAREST."""
    return chop_sqrt(a, NEAREST)


def ee_madd(acc, a, b):
    """EE MADD.S: unclamped chop MULSS, then FPU_ADD_SUB-masked add, clamp."""
    p = ieee_mul(a, b, CHOP)
    d, t = _ee_mask(p, acc)
    return clamp(ieee_add(d, t, CHOP))


def ee_msub(acc, a, b):
    p = ieee_mul(a, b, CHOP)
    d, t = _ee_mask(acc, p)
    return clamp(ieee_sub(d, t, CHOP))


# ---------------------------------------------------------------------------
# helpers
# ---------------------------------------------------------------------------

def f2u(f):
    """Python float -> u32 bits (IEEE single, round-to-nearest)."""
    return struct.unpack("<I", struct.pack("<f", f))[0]


def u2f(u):
    """u32 bits -> Python float (IEEE interpretation; exp 255 = Inf/NaN)."""
    return struct.unpack("<f", struct.pack("<I", u & M32))[0]


__all__ = [
    "PS2Float", "add", "sub", "mul", "div", "sqrt", "rsqrt", "madd", "msub",
    "fpu_div", "add_ex", "sub_ex", "mul_ex", "div_ex", "sqrt_ex", "rsqrt_ex",
    "madd_ex", "msub_ex", "madda_ex", "msuba_ex", "fpu_div_ex",
    "chop_add", "chop_sub", "chop_mul", "chop_div", "chop_sqrt",
    "ee_add", "ee_sub", "ee_mul", "ee_div", "ee_sqrt", "ee_madd", "ee_msub",
    "ieee_add", "ieee_sub", "ieee_mul", "ieee_div", "ieee_sqrt", "clamp",
    "CHOP", "NEAREST", "FMAX", "FMIN", "f2u", "u2f",
]
