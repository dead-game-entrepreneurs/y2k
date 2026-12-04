# NBA 2K12 gameplay simulation map

Online matches stay in step only while both clients make the same simulation
decisions every frame. This map limits a fix for PCSX2-against-PS2 desyncs to
the code that runs during a match, and ranks the parts most likely to diverge.
See [Gameplay lockstep](lockstep.md) for the sync check and the captured
desyncs.

## One in-game frame

```text
0x001328c8  main loop
└─ 0x00131798  in-game frame
   ├─ 0x00132788  dt = frame interval × frame time
   ├─ 0x00132840  lockstep input: RNG marker, encode, wait, apply (0x00131010)
   ├─ 0x001bd220(dt, state) ──▶ state handler through a table entry
   │     {flags, handler, 0, 0, 0, 0}, e.g. 0x00518d18 → 0x001009c8 and
   │     0x005507b8 → 0x003a3800
   │     └─ 0x003a42b8  gameplay world update (when 0x00a3bc74 == 3)
   ├─ other per-frame updates (0x00113440, 0x0010b258, 0x001932c8, …)
   └─ rendering (0x004d8338, 0x004d8818, …)
```

The direct-call graph from `0x00131798` reaches 1,807 functions and only 10
gameplay RNG call sites, because the simulation hangs off the state table.
Walking callers up from the known RNG suspects with
[CallerRoots.java](../../../ghidra/scripts/CallerRoots.java) found the table
entries and `0x003a42b8`.

### Frame time

- `0x00132788` returns `DAT_00b25f6c × DAT_00b25f68`. `DAT_00b25f6c` is the
  configured frame interval that the vblank handler at `0x004d7748` counts
  down, not a measurement. `DAT_00b25f68` is `1.0 / 60` from `0x004d7ec0`.
  The result matches a PS2 only when PCSX2 divides with Chop rounding (see
  [the version attribute](network-flow.md#matchmaking-discovery)).
- When the interval is 1 and the flags at `0x00954db4` are clear,
  `0x00132788` uses measured time instead. The in-game interval during online
  play still needs a live check.
- `0x003a42b8` passes `dt` through `0x0011d030`, which only changes it when
  the debug slow-motion flag `0x00b81f24` is set.
- The lockstep input step itself counts per-button float timers down by `dt`
  in `0x00131010`.

## World update subsystems

`0x003a42b8` calls these in order with `dt`. Each row counts the functions
reached through direct calls that an earlier row did not already reach. The
whole set is 5,409 functions with 6,685 float arithmetic instructions, 1,923
float comparisons, 258 gameplay RNG call sites in 131 functions and 392
unresolved indirect calls.

| Order | Function | Functions | Float ops | Float compares | RNG sites | Indirect calls | Notes |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 1 | `0x0011d030` | 33 | 273 | 20 | 0 | 0 | Debug dt scaling |
| 2 | `0x001c9fa0` | 2 | 2 | 1 | 0 | 1 | |
| 3 | `0x00116010` | 19 | 3 | 2 | 0 | 6 | |
| 4 | `0x0030bd28` | 69 | 17 | 14 | 2 | 32 | |
| 5 | `0x001be520` | 13 | 1 | 6 | 0 | 0 | Skipped when dt is 0 |
| 6 | `0x00325338` | 79 | 40 | 25 | 0 | 21 | |
| 7 | `0x00202b90` | 3,966 | 5,200 | 1,613 | 208 | 292 | Most of the simulation, including the shoe squeaks (`0x00375cf0`) |
| 8 | `0x00392250` | 18 | 166 | 23 | 0 | 0 | |
| 9 | `0x002529f8` | 48 | 132 | 17 | 1 | 0 | |
| 10 | `0x001ac6f8` | 17 | 30 | 7 | 0 | 2 | |
| 11 | `0x00487ec8` | 14 | 6 | 2 | 0 | 2 | |
| 12 | `0x00491bb8` | 31 | 75 | 13 | 0 | 1 | Skipped in mode 4 |
| 13 | `0x00304e48` | 57 | 124 | 26 | 0 | 6 | |
| 14 | `0x004b59e0` | 10 | 30 | 12 | 5 | 1 | Reaches the state timers (`0x001cc100` → `0x001d77b8`) |
| 15 | `0x003a2108` | 9 | 21 | 18 | 0 | 0 | |
| 16 | `0x004b7ad0` | 16 | 29 | 14 | 3 | 0 | |
| 17 | `0x0037b360` | 14 | 84 | 19 | 0 | 1 | |
| 18 | `0x00384af8` | 5 | 5 | 2 | 0 | 0 | Skipped in modes 7 and 8 |
| 19 | `0x00386c18` | 35 | 9 | 6 | 3 | 0 | Script timers (`0x00115308` → `0x00114560`) and state timers |
| 20 | `0x003a05c0` | 13 | 18 | 7 | 4 | 0 | |
| 21 | `0x003945e0` | 18 | 21 | 5 | 0 | 0 | |
| 22 | `0x0039dbf8` | 41 | 30 | 9 | 5 | 5 | |
| 23 | `0x0011e110` | 842 | 352 | 50 | 27 | 19 | Also reaches the script timers |
| | 13 others | 40 | 17 | 12 | 0 | 3 | |

[gameplay-rng-callers.csv](data/gameplay-rng-callers.csv) lists the 131
functions that call `0x004c6bf8` or `0x004c6c60`, with their subsystem, depth
and float counts. Three functions under `0x00202b90` hold 70 of the 258
sites: `0x0021c980` (32), `0x002b48e0` (29) and `0x0023e0a8` (9).

## What diverged so far

| Capture | Diverging draws | Where |
| --- | --- | --- |
| PS2 against PCSX2, frame 2037 | `0x001d7954`, `0x001d7ab0` in `0x001d77b8`; `0x00114638` in `0x00114560` | Subsystems 14 and 19 (state and script timers) |
| Unicorn rounding experiment | Up to three draws in `0x003759d8` | Subsystem 7 (shoe squeaks) |

Both live suspects decide when to draw by comparing an accumulated float
timer with a threshold.

## Next steps

1. Resolve the 392 indirect calls. A PCSX2 run with breakpoints on the RNG
   draw functions during a match gives real call stacks. Static vtable
   recovery can fill in the rest.
2. Rank decision points. A float comparison that controls an RNG draw, a
   timer threshold or game state is a candidate. One that only feeds
   rendering is not.
3. Use relay captures and RNG logger dumps to confirm which candidates diverge
   between a PS2 and PCSX2, then make only those calculations match the PS2.

## Regenerating

```sh
tools/ghidra.sh map work/nba2k12/worldmap.tsv
tools/ghidra.sh callers work/nba2k12/callers.txt 0x00114560 0x001d77b8
```

[MapCalls.java](../../../ghidra/scripts/MapCalls.java) writes one row per
reachable function: root, depth, size, float arithmetic, compares and
conversions, gameplay RNG calls, calls to the separate generator
(`0x004c6ce0`), indirect calls and caller count.
