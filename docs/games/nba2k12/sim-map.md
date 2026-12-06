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
- When the interval is 1 and the four flags from `0x00954db4` (checked by
  `0x0011ce98`) are clear, `0x00132788` uses the measured time since the last
  frame instead, capped at 1/15 s. An offline exhibition in PCSX2 ran this
  way: interval 1, flags clear.
- Online play never uses measured time. `0x0011ce30(slot, interval, flag)`
  stores a requested interval and flag in one of four slots at `0x00954db0`
  and sets the frame interval to the largest request. The network frame
  update `0x00190650` calls it with slot 3, interval 2 and flag 1, so every
  online frame steps exactly `2 × frame time` (1/30 s). `0x0018ff70` and
  `0x00194198` restore slot 3 to interval 1, flag 0 when the session ends.
  A slower or faster emulator changes how long a frame takes, not `dt`.
  Lockstep waits for the other player's input, so a slow side slows both
  games down without changing the simulation.
- With `FPUDiv.Roundmode = 3`, the frame time read `0x3C888888` (the PS2
  value) during the match. Right after boot, at the menus, it read
  `0x3C888889`.
- `0x003a42b8` passes `dt` through `0x0011d030`, which only changes it when
  the debug slow-motion flag `0x00b81f24` is set.
- The lockstep input step itself counts per-button float timers down by `dt`
  in `0x00131010`.

## Random number generators

`0x004c6bf8` steps whichever generator state is passed in `a0`, and
`0x004c6c60` turns one step into a float in [0, 1). The synced gameplay
generator is the state at `0x0099d4b8`: the lockstep input step draws its
sync marker from it at `0x0013285c`. `0x004c6ce0` steps a second state at
`0x00b1e3a0`, which feeds non-synced code such as `0x0012e3b0`. The counts
below count every call to `0x004c6bf8` and `0x004c6c60`. All 22 live call
sites so far used `0x0099d4b8`.

How each generator is seeded:

| State | Seeded by | Seed | Reseeded for an online match |
| --- | --- | --- | --- |
| `0x0099d4b8` (synced) | `0x00131f80` at boot, then `0x0018e258` | Boot timer, then the shared match seed | Yes, by `0x0018e258` from `0x00190650` |
| `0x00b1e3a0` | `0x00131f80` at boot through `0x004c6cb8` | Boot timer (`0x004f52f0`) | No |
| `0x00a56bd8` | `0x0033d010`, `0x00425128` | Timer | No |

`0x0018e258` sets up an online match. It reseeds the synced generator and
calls `0x003e9748`, which resets the game state block at `0x00a57de0` and
draws one synced bit. It never touches the other two states, so they differ
between any two consoles for the whole match.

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
| 14 | `0x004b59e0` | 10 | 30 | 12 | 5 | 1 | Also reaches the state timers (`0x001cc100` → `0x001d77b8`) |
| 15 | `0x003a2108` | 9 | 21 | 18 | 0 | 0 | |
| 16 | `0x004b7ad0` | 16 | 29 | 14 | 3 | 0 | |
| 17 | `0x0037b360` | 14 | 84 | 19 | 0 | 1 | |
| 18 | `0x00384af8` | 5 | 5 | 2 | 0 | 0 | Skipped in modes 7 and 8. The state timers ran from here live (`0x001cce88`) |
| 19 | `0x00386c18` | 35 | 9 | 6 | 3 | 0 | Script timers (`0x00115308` → `0x00114560`) and state timers |
| 20 | `0x003a05c0` | 13 | 18 | 7 | 4 | 0 | |
| 21 | `0x003945e0` | 18 | 21 | 5 | 0 | 0 | |
| 22 | `0x0039dbf8` | 41 | 30 | 9 | 5 | 5 | |
| 23 | `0x0011e110` | 842 | 352 | 50 | 27 | 19 | Also reaches the script timers |
| | 13 others | 40 | 17 | 12 | 0 | 3 | |

Three functions under `0x00202b90` hold 70 of the 258 sites: `0x0021c980`
(32), `0x002b48e0` (29) and `0x0023e0a8` (9).

## Code reached through pointers

Direct calls miss part of the simulation. Breakpoints on `0x004c6bf8` and
`0x004c6c60` during a CPU demo game in PCSX2 collected 22 distinct call sites
on the gameplay generator ([live-rng-stacks.csv](data/live-rng-stacks.csv)).
Eight indirect calls lead to draws that the direct-call map did not reach:

| Call site | Dispatcher | Targets seen | Where the target comes from |
| --- | --- | --- | --- |
| `0x00228ea4` | `0x00228e58` | `0x0021c240`, `0x00230a98`, `0x00232f58` | Player behaviour stack. Entries of `0x70` bytes from `+0x460` in the player (`0x00229270`) point to a descriptor whose first word is the update function |
| `0x004c3684` | `0x004c34a0` | `0x00398230`, `0x00399818` | Script native table at `0x00b1d810`, 12-byte entries `{argument count, function, second function}` indexed by native number |
| `0x001087a0` | `0x00108710` | `0x0029f3e0` | Function pointer at `0x0053c348` |
| `0x00214524` | `0x00213f28` | `0x00210860` | Function pointer at `0x00536bd4` |
| `0x00245fb8` | `0x00245ef0` | `0x00244974` | Not stored as a plain pointer |
| `0x00397a1c` | `0x00397908` | `0x0011be94` | Not stored as a plain pointer |
| `0x0011ba8c` | `0x0011b9b8` | `0x0039d650` | Not stored as a plain pointer |
| `0x0011cd44` | `0x0011cc78` | `0x00397370` | Not stored as a plain pointer |

Behaviour descriptors are 16-byte records `{update, second function, flags,
pointer to the record itself}`. The self-pointer makes them easy to scan for:
114 records from `0x009e5ab0` to `0x00a06258` name 155 functions
([behavior-descriptors.csv](data/behavior-descriptors.csv)). The script
native table has 245 entries
([script-natives.csv](data/script-natives.csv)). Natives 169 (`0x00398230`)
and 245 (`0x00399818`) drew in the live stacks. Scripts in subsystem 4 called
them through the interpreter at `0x001183d8`.

Adding these as roots after the subsystems grows the map:

| Reached from | Functions | Float ops | Float compares | RNG sites | RNG functions |
| --- | --- | --- | --- | --- | --- |
| Subsystems | 5,409 | 6,685 | 1,923 | 258 | 131 |
| Behaviour descriptors | 479 | 1,373 | 581 | 58 | 42 |
| Script natives | 549 | 227 | 78 | 16 | 15 |
| Live callbacks | 177 | 660 | 381 | 29 | 22 |
| Total | 6,614 | 8,945 | 2,963 | 361 | 210 |

Every function in the live stacks is now in the map.
[gameplay-rng-callers.csv](data/gameplay-rng-callers.csv) lists the 210
functions that call `0x004c6bf8` or `0x004c6c60`, with the subsystem or table
that reaches them, depth and float counts. Several live draws feed a float
compare right away, such as `c.lt.s` after `0x002433ac`, `0x002330e0` and
`0x0039d6fc`. Those are chance rolls, where the threshold's float math
decides the outcome.

## What could make two consoles diverge

Two PS2s desynced once in two matches, so something besides float rounding
can split the simulation. A static review with
[Fragility.java](../../../ghidra/scripts/Fragility.java),
[PadAccess.java](../../../ghidra/scripts/PadAccess.java),
[CallArgs.java](../../../ghidra/scripts/CallArgs.java) and
[RangeRefs.java](../../../ghidra/scripts/RangeRefs.java) checked the ways a
console's own state can reach the world update.

### Candidates

1. **Per-console generators inside the world update.** The simulation draws
   from `0x00b1e3a0` and `0x00a56bd8`, which are seeded from each console's
   timer and never reseeded (see above). Every draw differs between consoles
   from the first frame. The uses found are cosmetic:

   | Function | Generator | Use |
   | --- | --- | --- |
   | `0x001bb308`, `0x001bada8`, `0x001bbfc0` | `0x00b1e3a0` | Front-end music playlist |
   | `0x003848a0` | `0x00b1e3a0` | Crowd setup shuffle |
   | `0x004c17c8` | `0x00b1e3a0` | Particle positions and velocities |
   | `0x0012e3b0` | `0x00b1e3a0` | Random intervals in the draw list at `0x00b8ba60`, rendered by `0x0012e9c8` |
   | `0x00399570` | `0x00b1e3a0` | A random angle passed to `0x0010dbc8` |
   | `0x0010e6d0`, `0x0010ad28` | `0x00b1e3a0` | Camera shake offsets in the camera structs (`0x4e0` bytes each, near `0x00951e60`). Script native `0x003076b8` and `0x003a2c60` start the shake through `0x0010e690` |
   | `0x003ad538`, `0x003ae6a0` | `0x00a56bd8` | Event queue entries with random IDs and variants in subsystem 23 |

   A desync needs one of these outputs to reach gameplay. The camera is the
   most likely path: script natives such as `0x00110148` read camera fields,
   so a script that uses camera state would see different values on each
   console. No such use has been confirmed. Code outside the simulation, such
   as `0x001929e0` and `0x00192c08` in the network code, also steps
   `0x00b1e3a0`.
2. **Synced draws on paths outside the simulation.** 806 call sites pass the
   synced state. 441 functions contain them, and 256 of those are reachable
   from a root without passing through the simulation map. Many of those roots
   are pointer-table targets that the simulation may also reach. One case is
   proven: after a match ended, one PCSX2 drew from `0x003e97c4`
   (`0x003e9748`) and the other did not. That was after play, but it shows
   the synced generator can be touched by flow that differs between consoles.
   A draw like that during play would desync at once.
3. **Audio and streaming completion.** The IOP returns sound and disc status
   by DMA, which this review cannot see. Code that draws from the synced
   generator when a sound or stream finishes would draw at a wall-clock time,
   and lockstep stalls shift that time differently on each console. The event
   queue in candidate 1 is a place to start.

### Ruled out

- **Pads.** The pad table at `0x009726fc` holds 16 slots of `0x224` bytes,
  eight per console. Each slot has the input lockstep applied at `+0x004` and
  the local console's raw pad at `+0x114`. Every simulation read of buttons,
  sticks and analog values uses the applied half. Only `0x00113138` and
  `0x00195c78` read the raw half, to store the controller type names in
  `0x00b80558`. Rumble (`0x00131550`) writes to the local pad and keeps no
  state.
- **Frame step.** Fixed at `2 × frame time` online (see
  [Frame time](#frame-time)).
- **Background threads and interrupts.** Seven threads and the
  interrupt and DMA handlers registered through the syscall wrappers write
  109 addresses. The simulation reads four groups of them, all in the
  renderer, the network library or other library code. The cycle counter is
  not read anywhere in the simulation.
- **The relay.** Both input streams in the PS2 capture were clean.

Two PCSX2 instances with the same build and settings played two matches on
2026-12-06, one with 350 ms of added delay, without a mismatch. Their RNG
logs agreed draw for draw over the last 4,400 frames of the first match.

## What diverged so far

| Capture | Diverging draws | Where |
| --- | --- | --- |
| PS2 against PCSX2, frame 2037 | `0x001d7954`, `0x001d7ab0` in `0x001d77b8`; `0x00114638` in `0x00114560` | Subsystems 18 and 19 (state and script timers), confirmed live |
| Unicorn rounding experiment | Up to three draws in `0x003759d8` | Subsystem 7 (shoe squeaks) |
| Two PS2s through the relay, relay frame 4780 | Not logged | Unknown. A second full match between the same consoles stayed in step |
| Float harness, PS2Float against PCSX2 with Chop division, frame 1992 | `0x001d77b8` (through `0x004c6c60`) draws one frame earlier on the PS2 than `0x00114560` | Subsystem 19 (state and script timers) |
| Float harness, PS2Float against stock PCSX2, frame 2196 | `0x00114638` draws one frame later | Subsystem 19 |

### Float harness

[tools/fpharness](../../../tools/fpharness/README.md) ran the script and
state timers from a save state of a CPU demo for 5,400 frames, once with
PS2Float results and once with PCSX2's recompiler results:

| | PS2 | PCSX2, Chop division | PCSX2, default division |
| --- | --- | --- | --- |
| Frame time `1.0 / 60` | `0x3c888889` | `0x3c888888` | `0x3c888889` |
| `dt = 2 × frame time` | `0x3d088888` | `0x3d088888` | `0x3d088889` |
| Timer fields differing after 300 frames | | 78 of 266 | 68 of 266 |
| First draw on a different frame | | 1992 (66 s) | 2196 (73 s) |

The PS2's multiplier returns one ULP under the exact `2 × 0x3c888889`, so
only Chop division happens to produce the PS2's `dt`. The timers still drift,
because script opcode 1 sets each interval with `1.0 / n`, and division is
where neither PCSX2 setting matches the PS2. Each later subtraction carries
the difference. The first moved draw at frame 1992 matches the captured
desyncs at frames 1987 and 2037, about 66 to 68 seconds into play, and the
same timer functions.

PCSX2's recompiler already matches the PS2 for addition and subtraction: it
trims the smaller operand to one guard bit as the hardware does. It differs
for about 0.1% of multiplications, and for about 18% (nearest) or 38% (chop)
of divisions and square roots, where the PS2 returns the chop result or one
ULP above it. The simulation map has 468 `div.s`, 183 `sqrt.s`, 74
`rsqrt.s` and 3,877 `mul.s` instructions, and about 900 VU0 macro operations,
so stock PCSX2 cannot stay bit-identical with a PS2 through a full match.
Two PCSX2 instances with identical settings do stay identical.

On 2026-12-06 a PCSX2 built with PS2Float and the recompiler fallback in
[patches/pcsx2](../../../patches/pcsx2/README.md) played a ranked match
against a real PS2 through the relay: 12 minutes 50 seconds, 19,912 frames,
19,293 compared, no mismatch. Both sides stopped within half a second of each
other. Stock PCSX2 never got past about frame 2,000 against a PS2. The
remaining stock float path is VU1, which the game appears to use only for
rendering.

Both live suspects in the PCSX2 capture decide when to draw by comparing an
accumulated float timer with a threshold. The match between [two real
consoles](lockstep.md#two-consoles-through-the-relay) shows that the
simulation also diverges without any float difference. Some draw depends on
state that differs between machines, such as wall-clock callbacks or the
local player. The float timers may be only part of the PCSX2 problem.

## Next steps

1. Resolve the remaining indirect calls (423 in the extended map). The
   behaviour stack and script natives cover the dispatchers seen so far.
   Sampling during a human-played match, especially shots, fouls and steals,
   may show more. PCSX2 aborted in `recRecompile` when the game moved from the
   demo into a match with conditional breakpoints set, so clear breakpoints
   before menus and loading screens.
2. Confirm during an online match that `0x00b25f6c` reads 2.
3. Rank decision points. A float comparison that controls an RNG draw, a
   timer threshold or game state is a candidate. One that only feeds
   rendering is not.
4. Use relay captures and RNG logger dumps to confirm which candidates diverge
   between a PS2 and PCSX2, then make only those calculations match the PS2.
5. Test the per-console generators. Reseed `0x00b1e3a0` and `0x00a56bd8`
   from the shared match seed in `0x0018e258`. If desyncs stop or become
   rarer, candidate 1 is confirmed and the reseed becomes the fix, as long as
   only the simulation draws from those states during play.
6. Find the draw behind the console-against-console desync. Two PCSX2
   instances with the same settings compute the same floats, so a split
   between them through the relay is the same machine-dependent bug. Run
   both with the RNG logger and compare the logs at the first differing
   marker. Add latency, because the console match diverged with about 730 ms
   between players.

## Regenerating

```sh
tools/ghidra.sh map work/nba2k12/worldmap.tsv
tools/ghidra.sh callers work/nba2k12/callers.txt 0x00114560 0x001d77b8
```

`map` adds the behaviour descriptors, script natives and live callbacks from
the data files as roots after the subsystems.
[MapCalls.java](../../../ghidra/scripts/MapCalls.java) creates functions at
roots that analysis never made functions, and writes one row per reachable
function: root, depth, size, float arithmetic, compares and
conversions, gameplay RNG calls, calls to the separate generator
(`0x004c6ce0`), indirect calls and caller count.
