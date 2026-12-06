# EE float harness

Runs NBA 2K12 code from a PCSX2 save state in Unicorn, once with PS2 float
results and once with what PCSX2 computes, and compares what the game does.

- [harness.py](harness.py) wraps Unicorn's MIPS64 5KF core. A code hook
  emulates what differs on the R5900: single-precision arithmetic, compares
  and conversions (through the selected model), the 128-bit `lq`/`sq`, and
  three-operand `mult`. It records every call to the RNG step `0x004c6bf8`.
- [../ps2float.py](../ps2float.py) is a Python port of PCSX2's PS2Float
  (`pcsx2-softfloat/pcsx2/PS2Float.cpp`), checked bit for bit against the C++
  on 8.9 million cases by [../ps2float_test](../ps2float_test). It also models
  the stock EE recompiler (`ee_*`) and plain chop SSE (`chop_*`).
- [timers.py](timers.py) steps the script timers (`0x00114560`) and state
  timers (`0x001cc100` on the lists that `0x001cce88` uses) frame by frame
  and reports drift and the first draw that moves.

Models in `harness.MODELS`:

| Name | Meaning |
| --- | --- |
| `ps2` | PS2Float, as `FPU.cpp` runs it |
| `ee` | Stock PCSX2 EE recompiler: add and subtract with one guard bit, chop multiply, nearest division and square root |
| `ee_chop` | The recompiler with EE division rounding set to Chop |

## Running

Take a save state during play with extended RAM on, then extract it:

```sh
python3 -c "import zipfile; z = zipfile.ZipFile('state.p2s'); z.extract('eeMemory.bin'); z.extract('Scratchpad.bin')"
PYTHONPATH=.. python3 timers.py eeMemory.bin 900 --scratchpad Scratchpad.bin --against ee_chop
```

The harness needs `pip install unicorn` (2.1 or later).

## Limits

- Calls must stay inside code the hook supports. VU0 macro instructions,
  multimedia instructions and the accumulator ops (`madd.s`, `adda.s` and so
  on) raise `Unsupported`.
- `lq` loads only the low 64 bits.
- Timers are stepped alone. The rest of the simulation does not run between
  frames, so this shows how the float model changes timer behaviour from a
  real state, not a full match.
