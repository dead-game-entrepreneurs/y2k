#!/usr/bin/env python3
"""Bit-exact check of tools/ps2float.py against PCSX2's C++ PS2Float.

    tools/ps2float_test/build.sh                    # builds build/ps2float_ref
    python3 tools/ps2float_test/test_ps2float.py    # runs everything
    python3 tools/ps2float_test/test_ps2float.py -n 20000 --ops add,div -j 8
    python3 tools/ps2float_test/test_ps2float.py --examples   # ps2 vs chop diffs

For every op it generates hand-picked edge cases plus N realistic random cases
(exponent 100..160), N/2 fully random bit patterns and N/4 structured cases
(1-ULP neighbours, exponent gaps 0..30, cancellation, rounding-boundary
mantissas), feeds them all to the C++ driver and compares result bits and
dz/iv/of/uf flags with the Python port. Exit status 1 on any mismatch.
"""
import argparse
import os
import random
import subprocess
import sys
import time
from concurrent.futures import ProcessPoolExecutor

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.dirname(HERE))
import ps2float as P  # noqa: E402

REF = os.path.join(HERE, "build", "ps2float_ref")

# op name -> (arity, python fn returning (raw, flags))
def _soft(fn):
    return lambda *a: (lambda r: (r.raw, r.flags()))(fn(*a))


def _hard(fn):
    return lambda *a: (fn(*a), "0000")


OPS = {
    # PS2Float (soft float) paths
    "add": (2, _soft(P.add_ex)),
    "sub": (2, _soft(P.sub_ex)),
    "mul": (2, _soft(P.mul_ex)),
    "div": (2, _soft(P.div_ex)),
    "sqrt": (1, _soft(P.sqrt_ex)),
    "rsqrt": (2, _soft(P.rsqrt_ex)),
    "madd": (3, _soft(P.madd_ex)),
    "msub": (3, _soft(P.msub_ex)),
    "madda": (4, _soft(P.madda_ex)),
    "msuba": (4, _soft(P.msuba_ex)),
    "fpudiv": (2, _soft(P.fpu_div_ex)),
    # stock hardware-float models, checked against real SSE
    "cadd": (2, _hard(P.chop_add)),
    "csub": (2, _hard(P.chop_sub)),
    "cmul": (2, _hard(P.chop_mul)),
    "cdiv": (2, _hard(P.chop_div)),
    "csqrt": (1, _hard(P.chop_sqrt)),
    "ndiv": (2, _hard(lambda a, b: P.chop_div(a, b, P.NEAREST))),
    "nsqrt": (1, _hard(lambda a: P.chop_sqrt(a, P.NEAREST))),
    "eadd": (2, _hard(P.ee_add)),
    "esub": (2, _hard(P.ee_sub)),
    "emul": (2, _hard(P.ee_mul)),
    "ediv": (2, _hard(P.ee_div)),
    "esqrt": (1, _hard(P.ee_sqrt)),
    "emadd": (3, _hard(P.ee_madd)),
    "emsub": (3, _hard(P.ee_msub)),
}

EDGES = [
    0x00000000, 0x80000000,              # zeros
    0x00000001, 0x80000001, 0x007FFFFF, 0x807FFFFF, 0x00400000,  # denormals
    0x00800000, 0x80800000, 0x00800001, 0x00FFFFFF, 0x01000000,  # min normals
    0x0C000000, 0x1F800000, 0x33800000, 0x34000000,
    0x3F000000, 0x3F7FFFFF, 0x3F800000, 0x3F800001, 0xBF800000, 0xBF800001,
    0x3FFFFFFF, 0x40000000, 0x40000001, 0x40400000, 0xC0400000,
    0x3E800000, 0x40490FDB, 0x3DCCCCCD, 0x3EAAAAAB, 0x3F3504F3, 0x42C80000,
    0x4B000000, 0x4B7FFFFF, 0x4B800000, 0x4C000001,
    0x5F000000, 0x60000000, 0x7E800000, 0x7EFFFFFF, 0x7F000000,
    0x7F7FFFFE, 0x7F7FFFFF, 0xFF7FFFFF,  # +-fmax
    0x7F800000, 0xFF800000, 0x7F800001, 0x7FC00000, 0xFFC00000,  # exp 255
    0x7FFFFFFE, 0x7FFFFFFF, 0xFFFFFFFF,  # PS2 max/min
    0x3F800000 ^ 0x80000000 ^ 0x7FFFFF,
]


def realistic(rng):
    return (rng.getrandbits(1) << 31) | (rng.randint(100, 160) << 23) | rng.getrandbits(23)


def any_bits(rng):
    return rng.getrandbits(32)


BOUNDARY_MANTS = [0x000000, 0x000001, 0x000002, 0x3FFFFF, 0x400000, 0x400001,
                  0x7FFFFE, 0x7FFFFF, 0x555555, 0x2AAAAA, 0x7FFF80, 0x000080]


def structured_pair(rng):
    a = realistic(rng)
    kind = rng.randrange(5)
    if kind == 0:   # 1..4 ULP neighbours, any sign -> cancellation
        b = (a + rng.randint(-4, 4)) & 0xFFFFFFFF
        if rng.getrandbits(1):
            b ^= 0x80000000
    elif kind == 1:  # exponent gap 0..30
        ea = (a >> 23) & 0xFF
        eb = max(1, min(254, ea - rng.randint(0, 30)))
        b = (rng.getrandbits(1) << 31) | (eb << 23) | rng.getrandbits(23)
        if rng.getrandbits(1):
            a, b = b, a
    elif kind == 2:  # rounding-boundary mantissas
        a = (a & 0xFF800000) | rng.choice(BOUNDARY_MANTS)
        b = (rng.getrandbits(1) << 31) | (rng.randint(100, 160) << 23) | rng.choice(BOUNDARY_MANTS)
    elif kind == 3:  # exponent extremes (overflow / underflow territory)
        a = (rng.getrandbits(1) << 31) | (rng.choice([rng.randint(1, 12), rng.randint(243, 255)]) << 23) | rng.getrandbits(23)
        b = (rng.getrandbits(1) << 31) | (rng.choice([rng.randint(1, 12), rng.randint(115, 140), rng.randint(243, 255)]) << 23) | rng.getrandbits(23)
    else:            # an edge value against a random one
        a = rng.choice(EDGES)
        b = realistic(rng) if rng.getrandbits(1) else any_bits(rng)
        if rng.getrandbits(1):
            a, b = b, a
    return a, b


def gen_cases(op, n, seed):
    arity = OPS[op][0]
    rng = random.Random("%s:%d" % (op, seed))
    cases = []
    nargs = min(arity, 3)
    # 1) hand-picked edges
    if nargs == 1:
        cases += [(x,) for x in EDGES]
        cases += [(x ^ k,) for x in EDGES for k in (1, 2, 0x400000)]
    elif nargs == 2:
        cases += [(x, y) for x in EDGES for y in EDGES]
    else:
        small = EDGES[::3]
        cases += [(x, y, z) for x in small for y in small for z in small]
        cases += [tuple(rng.choice(EDGES) for _ in range(3)) for _ in range(5000)]
    # 2) random: realistic, fully random, structured
    for gen, count in ((realistic, n), (any_bits, n // 2)):
        cases += [tuple(gen(rng) for _ in range(nargs)) for _ in range(count)]
    for _ in range(n // 4):
        a, b = structured_pair(rng)
        if nargs == 1:
            cases.append((a,))
        elif nargs == 2:
            cases.append((a, b))
        else:
            # acc +- a*b: make the product land near acc to stress cancellation
            c = realistic(rng)
            p = P.ieee_mul(b, c)
            acc = a if rng.getrandbits(1) else (p + rng.randint(-3, 3)) & 0xFFFFFFFF
            if rng.getrandbits(1):
                acc ^= 0x80000000
            cases.append((acc, b, c))
    if arity == 4:  # VU MADDA/MSUBA: random sticky acc overflow flag
        cases = [c + (rng.getrandbits(1),) for c in cases]
    return cases


def run_ref(op, cases):
    data = "".join(op + " " + " ".join("%x" % v for v in c) + "\n" for c in cases)
    out = subprocess.run([REF], input=data.encode(), stdout=subprocess.PIPE, check=True).stdout
    lines = out.decode().split("\n")
    res = []
    for ln in lines[:len(cases)]:
        r, f = ln.split()
        res.append((int(r, 16), f))
    if len(res) != len(cases):
        raise RuntimeError("driver returned %d lines for %d cases" % (len(res), len(cases)))
    return res


def check_op(args):
    op, n, seed = args
    t0 = time.time()
    cases = gen_cases(op, n, seed)
    ref = run_ref(op, cases)
    fn = OPS[op][1]
    bad = []
    for c, (rr, rf) in zip(cases, ref):
        pr, pf = fn(*c)
        if pr != rr or pf != rf:
            bad.append((c, (rr, rf), (pr, pf)))
    return op, len(cases), bad, time.time() - t0


# ---------------------------------------------------------------------------
# ps2float vs chop-model disagreement examples
# ---------------------------------------------------------------------------

def examples(seed, per_op=5):
    rng = random.Random(seed)
    pairs = [
        ("add", lambda a, b: P.add(a, b), P.chop_add, P.ee_add, 2),
        ("sub", lambda a, b: P.sub(a, b), P.chop_sub, P.ee_sub, 2),
        ("mul", lambda a, b: P.mul(a, b), P.chop_mul, P.ee_mul, 2),
        ("div", lambda a, b: P.div(a, b), P.chop_div, P.ee_div, 2),
        ("sqrt", lambda a: P.sqrt(a), P.chop_sqrt, P.ee_sqrt, 1),
        ("madd", lambda c, a, b: P.madd(c, a, b),
         lambda c, a, b: P.chop_add(c, P.chop_mul(a, b)), P.ee_madd, 3),
        ("msub", lambda c, a, b: P.msub(c, a, b),
         lambda c, a, b: P.chop_sub(c, P.chop_mul(a, b)), P.ee_msub, 3),
    ]
    for name, ps2, chop, ee, ar in pairs:
        found = []
        tries = 0
        stats = [0, 0, 0]
        while tries < 200000:
            tries += 1
            if ar == 1:
                args = (rng.randint(0x3F000000, 0x40800000) if len(found) < 3 else realistic(rng) & 0x7FFFFFFF,)
            else:
                a = (rng.getrandbits(1) << 31) | (rng.randint(122, 134) << 23) | rng.getrandbits(23)
                b = (rng.getrandbits(1) << 31) | (rng.randint(122, 134) << 23) | rng.getrandbits(23)
                args = (a, b) if ar == 2 else (realistic(rng) if rng.getrandbits(1) else
                                               (P.ieee_mul(a, b) ^ 0x80000000 ^ rng.getrandbits(4)), a, b)
            p, c, e = ps2(*args), chop(*args), ee(*args)
            stats[0] += 1
            stats[1] += p != c
            stats[2] += p != e
            if p != c and len(found) < per_op:
                found.append((args, p, c, e))
        print("%-5s ps2!=chop in %5.2f%%, ps2!=ee_rec in %5.2f%% of %d samples (exp 122..134)"
              % (name, 100.0 * stats[1] / stats[0], 100.0 * stats[2] / stats[0], stats[0]))
        for args, p, c, e in found:
            fa = ", ".join("0x%08x" % x for x in args)
            fv = ", ".join("%.9g" % P.PS2Float(x).to_double() for x in args)
            print("   (%s)  [%s]" % (fa, fv))
            print("      ps2=0x%08x  chop=0x%08x  ee_rec=0x%08x" % (p, c, e))


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("-n", type=int, default=200000, help="realistic random cases per op (default 200000)")
    ap.add_argument("--seed", type=int, default=1)
    ap.add_argument("--ops", default=",".join(OPS), help="comma-separated subset")
    ap.add_argument("-j", type=int, default=os.cpu_count() or 1)
    ap.add_argument("--examples", action="store_true", help="print ps2float vs chop/ee disagreement examples")
    args = ap.parse_args()

    if args.examples:
        examples(args.seed)
        return 0

    if not os.path.exists(REF):
        print("missing %s; run %s/build.sh first" % (REF, HERE))
        return 2
    ops = [o for o in args.ops.split(",") if o]
    total_bad = 0
    total = 0
    with ProcessPoolExecutor(max_workers=args.j) as ex:
        for op, count, bad, dt in ex.map(check_op, [(o, args.n, args.seed) for o in ops]):
            total += count
            total_bad += len(bad)
            print("%-7s %8d cases  %6d mismatches  (%.1fs)" % (op, count, len(bad), dt), flush=True)
            for c, (rr, rf), (pr, pf) in bad[:10]:
                print("    args=%s  c++=%08x/%s  py=%08x/%s"
                      % (" ".join("%08x" % v for v in c), rr, rf, pr, pf))
    print("TOTAL %d cases, %d mismatches" % (total, total_bad))
    return 1 if total_bad else 0


if __name__ == "__main__":
    sys.exit(main())
