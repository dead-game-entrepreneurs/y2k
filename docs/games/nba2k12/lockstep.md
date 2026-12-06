# NBA 2K12 PS2 gameplay lockstep

Gameplay is deterministic lockstep. Each PS2 runs the full simulation for both
teams and the ball. The peers exchange only controller input over UDP `23658`.
No game state is sent after tip-off. Both clients must make exactly the same
calls into the gameplay RNG at `0x0099D4B8` on every frame. Static analysis of
the US retail ELF found no resynchronization path.

## Frame loop

`0x00132840` runs once per simulation step. Online play uses a fixed
`1/30` s step (`0x3D088889`) chosen by `0x00132788`. Measured frame time does
not change it.

1. Draw one value from the gameplay RNG. Its low five bits become the frame's
   sync marker.
2. `0x00130e88` reads up to eight pads, and `0x0012f988` encodes the local frame
   into the ring at `0x0096efb8`.
3. `0x00130968` waits for the peer's copy of the frame due to execute. While it
   is missing, `0x00194948` shows **Waiting For Opponent**.
4. `0x00131010` applies both players' input for that frame through `0x0012fdc0`,
   then the simulation runs.

| Address | Meaning |
| --- | --- |
| `0x0096edf0` | Lockstep state. `2` is starting and `3` is running. |
| `0x0096edfc` | Local player index, `0` or `1`. |
| `0x0096ee00` | Next local frame number. |
| `0x0096ee04` | First remote frame not yet received. |
| `0x0096ee08` | Input delay in frames. The executing frame is `ee00 - ee08 - 1`. |
| `0x0096ee14`, `0x0096ee18` | Frames per record and records per send. Both are `1` in observed play. |
| `0x0096ee1c` | Frames repeated in each datagram. The observed value is `8`. |
| `0x0096efb8` | Local ring: 128 slots of `0x37` bytes, a present byte and a record. |
| `0x00970b3c` | Remote ring with the same layout. |

`0x00130b20` sets the initial delay from the measured link and caps it at 24.
Every 256 frames each side appends its average wait time to a record.
`0x0012f810` reads both values and moves the delay by one frame. Both peers
see the same bytes, so they make the same decision.

## Input record

Records are big-endian, except that byte 0 is a bit field.

| Offset | Content |
| --- | --- |
| `0` | Bits 7–6: repeat count minus one. Bit 5: a trailing timing byte follows. Bits 4–0: RNG sync marker. |
| `1` | Bit mask of active pad slots (eight slots). |
| `2` | High byte of a per-frame game-state word from `0x00305188`. Its meaning is unverified. |
| `3–4` | Fourteen flag bits from `0x0096ee34`. Their meaning is unverified. |
| `5…` | Six bytes per active pad. |
| last | Optional timing byte from `0x0012f7e0`, sent every 256 frames. |

`0x0012f0a0` decodes a pad as one 48-bit value:

| Bits | Content |
| --- | --- |
| 0–15 | Buttons. The encoder masks them with `0xf3ff`. |
| 16–19, 20–23 | Two analog values in steps of 1/15. These come from pad axes 12 and 13. |
| 24–29, 30–35, 36–41, 42–47 | Four signed stick axes in steps of 1/31. |

A record is `5 + 6 × active pads` bytes, plus one byte when bit 5 is set.

## Datagram

UDP kind 4 is the only kind without the eight-byte sender ID. The payload
holds the first frame number's low byte and then consecutive records.
`0x0012f5f0` sends one after every frame. Each datagram repeats the last
`ee1c` frames, which tolerates loss. A one-byte kind 4 payload requests a
resend. `0x0012f7b8` sends it when a frame stays missing longer than
`0x0096ee28`. `0x00130588` answers from the local ring. The receiver at
`0x00190170` accepts kind 4 only from the selected peer IPv4.

## Desync detection

`0x0012fdc0` stores each player's marker for the executing frame at
`0x009726f4` and `0x009726f5`. After applying player 1 it compares them. If
both are nonzero and differ, it sets `0x009726f0`. A zero marker is not
checked.

`0x001932c8` polls the flag through `0x00130cf8` every frame. When bit 40 of
`0x0098fd00` is set, a mismatch skips the normal online update. It then
calls the same teardown routines as the lost-connection branch,
`0x00194198` and `0x00196530`, with different arguments. What sets bit 40 has
not been traced. The game reports the desync and ends the match. It has no
state transfer or rollback.

## Captured desync

A PCSX2 memory capture taken at the moment of a desync has
`ee00 = 1990`, `ee08 = 2`, and `0x009726f0 = 1`. The executing frame was 1987.
`0x009726f4` holds `0x0a16`, so the markers were 22 and 10. Both rings agree
on every earlier retained frame, 1862 through 1986. The clients matched at
one frame's check and differed at the next. The divergence happened inside
one simulation step, about 66 seconds into play at the fixed step. A slow
drift would not look like this.

## Console against PCSX2 through the relay

A ranked Quick Match between a PS2 and PCSX2 ran through the forced relay with
the RNG logger enabled. PCSX2 used Chop division rounding, so both clients
reported version `0x3c0027`. The match desynced about 68 seconds in.

- `ee00 = 2045`, `ee08 = 7`, `0x009726f0 = 1`, markers `0x1114`.
- Both rings agree through frame 2036. Frame 2037 has marker 17 locally and
  20 from the PS2, so the clients diverged in the single loop pass between
  those marker draws, which simulated frame 2028.
- The PCSX2 log shows three gameplay draws in that pass, from `0x001d7954`,
  `0x001d7ab0` and `0x00114638`. Most frames in the surrounding window draw
  only from the same two functions.

| Function | Caller | Draws |
| --- | --- | --- |
| `0x00114560` | `0x00115308`, for each of `DAT_009537e4` entries | Adds the step to `+0x24`. When it passes `+0x28`, runs script opcodes. Opcode 2 draws a wait of `(rand % 41 + 20) × 0.016666668` s, opcode 4 draws `rand % n`. |
| `0x001d77b8` | `0x001cc100`, for each list entry | Counts `+0xc` down by the step and clamps it at zero, then draws a float duration through `0x004c6c60` and a weighted next state through `0x004c6bf8`. |

Both decide how many draws to make by comparing accumulated floats with
thresholds. A one-bit difference in float addition or subtraction moves a
draw to another frame. PCSX2's EE FPU does not reproduce PS2 addition and
subtraction exactly, so these timers are the likely divergence. What the two
systems animate has not been identified.

The [simulation map](sim-map.md) places both functions in the gameplay world
update (`0x003a42b8`) and lists every function there that draws from the
gameplay RNG.

## Two consoles through the relay

On 2026-12-04 a tester played a ranked Quick Match between two real PS2s
behind one home router, through the forced relay with the sync marker masked.
The relay measured about 365 ms of UDP round trip to each console, so input
crossed about 730 ms between them, and the match ran at about 24 frames per
second instead of 30.

- The relay compared 900 frames at each of frames 1071, 2003, 2942 and 3868
  with no mismatch.
- At relay frame 4780, 3 minutes 13 seconds into the input stream, the markers
  were 16 and 27. From then on almost every frame differed. Because the
  markers were masked, neither console ended the match.
- Each side sent about 5,900 input datagrams. There were no resend requests,
  every repeated copy of a frame was identical, and neither stream had a stall
  near the divergence. The game-state byte (offset 2) and the flag bits
  (offsets 3–4) agreed on both sides up to and after the divergence.
- One console's pad stayed at rest all match. The other changed input 11 to 17
  record frames before the divergence and then held it.

Two consoles compute identical floats, so this desync is not an emulation
difference. Some part of the simulation depends on state that differs between
the two machines. Likely sources are code driven by wall-clock time rather
than game frames, such as audio, commentary or disc streaming callbacks, and
code that branches on which player is local. Lockstep stalls happen at
different moments on each console, and the high latency made them frequent.

The tester quit that match after 25 minutes. A second ranked match between
the same consoles, with the same relay latency, ran 52 minutes to the final
result: 68,561 frames compared, no mismatch. The divergence is intermittent
and needs some event during play, not just latency or particular hardware. In
the first match the player on console 6 was the active one. In the second it
was the player on console 5.

The input delay (`ee08`) was not captured, so the simulated frame behind the
first differing marker is not known. The relay numbered this capture's frames
128 too high: the first datagram's seven-bit frame number was read as
positive when the match starts at a negative pre-roll frame. The relay now
counts those frames as negative, so its frame numbers match the game's
lockstep counter and the RNG logger.

### Matches that stopped on one console

On 2026-12-05 the same household played five more relayed matches between two
PS2s (LAN addresses `.19` and `.77`). The relay compared every frame and found
no marker mismatch in any of them. Every match ended the same way: the `.19`
console stopped sending input in the middle of ordinary play, with no
disconnect message, after 3 to 11 minutes. The other console sent resend
requests (one-byte kind 4 payloads) for about 19 seconds, then gave up and
sent the match reports (`0x54`, `0x55`, `0x51` and the 32 KB `0x4a`). The
`.19` console's control connection went silent at the same moment and timed
out about 50 seconds later, while the `.77` console stayed connected for
hours. The `.19` console froze or lost its network. The players saw these as
desyncs, but the simulation never diverged.

The server and the household connection are ruled out:

- In the 30 seconds before each stop, the server sent the `.19` console only
  replies (`0xfe`) to its own keepalives (`0x7e`, about every 15 seconds).
  Its next keepalive never arrived, and the server closed the connection
  with a read timeout about 90 seconds after the last one.
- The `.19` console's input stream was steady to the end: the gaps in its
  last 30 seconds matched the 90 seconds before, with no sign of congestion.
  It stopped between one datagram and the next.
- The `.77` console shared the same public address and router and kept
  working throughout.
- The same server build had run a 52-minute match between the same two
  consoles on 2026-12-04, and the `.77` console later played 13 minutes
  against PCSX2 without a stop.

The other console's lockstep step ends the match after 20 seconds without
input, which is how the `.77` console left each time. A console that freezes
cannot tell its peer it is leaving, so this is the expected result.

The relay now logs `relay input stalled` when one side keeps sending while
the other has been silent for 3 seconds, `relay input resumed` when it comes
back, and `stopped_first` in `relay match ended`.

## Known RNG hazard

`0x00375cf0` updates shoe squeaks during live play. For each player it
truncates two speed magnitudes to integers and compares them with 50 and 149.
When the test passes, `0x003759d8` makes up to three draws from the gameplay
RNG. The draw count depends only on simulation state and the earlier draws.
The audio calls come after the draws, and their results are ignored.

Two real consoles compute identical floats, so this path stays in step on
hardware, although [two consoles still desynced](#two-consoles-through-the-relay)
for another reason. Under emulation, a one-ULP difference near the threshold changes the
draw count. A Unicorn harness reproduced that by switching the FPU rounding
mode. Two PCSX2 instances need bit-identical float results, so use the same
build and the same EE and VU rounding and clamping settings. PCSX2's game
database has no override for `SLUS-21950`, so the default Chop/Zero applies.

Other sound and presentation functions also call `0x004c6bf8` or `0x004c6c60`
with `0x0099D4B8`. Each one needs the same review. The [RNG logger
patch](../../../patches/nba2k12/README.md#rng-logger-debug) records the caller
of every gameplay draw. Use it to find the first draw where two runs differ.
