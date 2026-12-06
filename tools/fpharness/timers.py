"""Steps NBA 2K12's script and state timers under two float models.

Usage: python3 timers.py SNAPSHOT_EE.bin [FRAMES] [--scratchpad Scratchpad.bin]

SNAPSHOT_EE.bin is eeMemory.bin from a PCSX2 save state taken during play.
From that state, each frame calls the script timer update 0x00114560 for every
entry in the table at 0x009537e8 (count at 0x009537e4, 0x40 bytes each) and
the state timer loop 0x001cc100 on the list at 0x00a32830, with the online
frame step dt = 2 x (1 / 60) computed by each model. The report gives the
first frame where the two models draw from the gameplay generator differently,
and the timer fields that drifted.
"""
import argparse
import struct
import sys

import harness
import ps2float
from harness import Machine, f2u, u2f

ELF = "/home/logan/code/2k-server/disc/nba2k12/SLUS_219.50"
SCRIPT_COUNT, SCRIPT_TABLE, SCRIPT_ON = 0x009537E4, 0x009537E8, 0x00953780
# 0x001cce88 runs the state timers on these lists: from 0x00386c18,
# 0x00384af8 and 0x004b59e0.
STATE_LISTS = (0x00A32830, 0x00A2FEB0, 0x00AF2F8C)
SYNCED = 0x0099D4B8


def frame_step(model):
    """dt = interval x (1.0 / refresh), as 0x004d7ec0 and 0x00132788 compute it."""
    ops = harness.MODELS[model]
    ft = ops["div"](f2u(1.0), f2u(60.0))
    return ft, ops["mul"](f2u(2.0), ft)


def run(model, snapshot, scratchpad, frames):
    m = Machine(model, ELF, snapshot)
    if scratchpad:
        m.mu.mem_write(harness.SCRATCHPAD, open(scratchpad, "rb").read())
    ft, dt = frame_step(model)
    script_n = m.read32(SCRIPT_COUNT) if m.read32(SCRIPT_ON) else 0
    script_base = m.read32(SCRIPT_TABLE)
    state_lists = [m.read32(a) for a in STATE_LISTS if m.read32(a)]
    log = []  # (frame, kind, caller)
    snapshots = []
    for frame in range(frames):
        before = len(m.draws)
        for i in range(script_n):
            m.call(0x00114560, ints=[script_base + 0x40 * i], floats=[dt])
        for state_list in state_lists:
            m.call(0x001CC100, ints=[state_list], floats=[dt])
        for ra, state in m.draws[before:]:
            if state == SYNCED:
                log.append((frame, ra))
        if frame % 300 == 0:
            snapshots.append((frame, timer_fields(m, script_n, script_base, state_lists)))
    return dict(ft=ft, dt=dt, draws=log, script_n=script_n, state_lists=state_lists,
                fields=timer_fields(m, script_n, script_base, state_lists), snapshots=snapshots)


def timer_fields(m, script_n, script_base, state_lists):
    """Float fields the timers accumulate: script +0x24/+0x28, state entry +0x14..+0x1c."""
    out = {}
    for i in range(script_n):
        e = script_base + 0x40 * i
        out[f"script{i}.acc"] = m.read32(e + 0x24)
        out[f"script{i}.limit"] = m.read32(e + 0x28)
    for j, state_list in enumerate(state_lists):
        n, arr = m.read32(state_list + 4), m.read32(state_list + 8)
        for i in range(n):
            e = arr + 0x24 * i + 0x10
            for k, name in ((4, "t1"), (8, "t2"), (12, "t3")):
                out[f"state{j}.{i}.{name}"] = m.read32(e + k)
    return out


def ulps(a, b):
    key = lambda u: -(u & 0x7FFFFFFF) if u & 0x80000000 else u
    return key(a) - key(b)


def main():
    p = argparse.ArgumentParser()
    p.add_argument("snapshot")
    p.add_argument("frames", type=int, nargs="?", default=1800)
    p.add_argument("--scratchpad")
    p.add_argument("--against", default="ee_chop", choices=["ee", "ee_chop"])
    a = p.parse_args()
    res = {model: run(model, a.snapshot, a.scratchpad, a.frames) for model in ("ps2", a.against)}
    ps2, chop = res["ps2"], res[a.against]
    print(f"comparing ps2 with {a.against}")
    print(f"frame time ps2 {ps2['ft']:#010x} pcsx2 {chop['ft']:#010x}; dt ps2 {ps2['dt']:#010x} pcsx2 {chop['dt']:#010x}")
    print(f"script timers {ps2['script_n']}, state lists {[hex(x) for x in ps2['state_lists']]}, frames {a.frames}")
    print(f"synced draws: ps2 {len(ps2['draws'])}, chop {len(chop['draws'])}")
    for i, (x, y) in enumerate(zip(ps2["draws"], chop["draws"])):
        if x != y:
            print(f"first different draw #{i}: ps2 frame {x[0]} from {x[1]:#x}, chop frame {y[0]} from {y[1]:#x}")
            ctx = lambda d: ", ".join(f"f{f}@{r:#x}" for f, r in d[max(0, i - 3):i + 4])
            print("  ps2: ", ctx(ps2["draws"]))
            print("  chop:", ctx(chop["draws"]))
            break
    else:
        print("draw sequences identical" + ("" if len(ps2["draws"]) == len(chop["draws"]) else " up to the shorter one"))
    drift = [(k, ps2["fields"][k], chop["fields"][k]) for k in ps2["fields"] if ps2["fields"][k] != chop["fields"][k]]
    print(f"timer fields differing at the end: {len(drift)} of {len(ps2['fields'])}")
    for k, x, y in drift[:20]:
        print(f"  {k}: ps2 {x:#010x} ({u2f(x):.9g}) chop {y:#010x} ({u2f(y):.9g}) ulps {ulps(x, y)}")
    for (f, sp), (_, sc) in zip(ps2["snapshots"], chop["snapshots"]):
        n = sum(1 for k in sp if sp[k] != sc.get(k))
        print(f"  frame {f}: {n} fields differ")


if __name__ == "__main__":
    sys.exit(main())
