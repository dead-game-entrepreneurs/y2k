# NBA 2K12 Friends invite patch for PCSX2

The patch enables the game's existing UDP probe handler while hosting a
Friends invite. When the invited player accepts and retrieves the private
match, the Y2K server sends the host a `0x06` notice with the joiner's IPv4
address. The host sends a UDP probe to port `23658`. The joiner sends the
usual private-match handshake to the host.

Use the US PS2 release **SLUS-21950**, CRC **8442B88C**, with the current Y2K
server. Every PC that will send invites needs the patch. A PC that only
joins can run the stock game.

1. Copy [SLUS-21950_8442B88C.pnach](SLUS-21950_8442B88C.pnach) into PCSX2's
   `patches` folder. Check **Settings → Folders** for the active path. Flatpak
   defaults to `~/.var/app/net.pcsx2.PCSX2/config/PCSX2/patches/`.
2. In NBA 2K12's **Properties → Patches**, enable **NBA 2K12 Friends invite
   UDP**. Use the **Sockets** network backend on your LAN adapter.
3. Stop the game and boot it from the disc image. Send an invite from
   **Friends** and accept it on the other PC.

During the test, the server should send a `0xb3` private match result to
the joiner and a `0x06` notice to the host. Both clients should then send UDP
on port `23658`.

## RNG logger (debug)

The **NBA 2K12 RNG logger (debug)** patch in the same file records every
draw from the gameplay RNG at `0x0099D4B8`. Use it to find the function
behind a desync. [Gameplay lockstep](../../docs/games/nba2k12/lockstep.md)
explains the sync check. Each record holds the calling address, the low 16
bits of the lockstep frame counter, and the generator's two indices before
the draw. The ring buffer keeps the last 65,536 draws.

The hook at `0x004C6BF8` jumps to a 48-byte guard in the ELF's alignment
padding at `0x0094C010`. The guard enters the logger only when the logger's
header is present at `0x04000000`. That address exists only when PCSX2's
extended RAM is on. Without it, PCSX2 drops the patch's writes there and
reads them back as zero, so the hook does nothing. Draws made through
`rng_float` (`0x004C6C60`) are recorded under that function's caller.
Draws made while seeding are skipped.

1. Enable **Settings → Advanced → Enable Extended RAM (Dev Console)** and
   **Settings → Advanced → Enable PINE**. Keep the PINE slot at 28011.
2. In NBA 2K12's **Properties → Patches**, enable **NBA 2K12 RNG logger
   (debug)**. Then boot the game.
3. Check that the logger is armed:

   ```bash
   tools/nba2k12_rnglog.py status
   ```

4. Reset the count at the point to compare. Play, then dump the draws to a
   CSV file:

   ```bash
   tools/nba2k12_rnglog.py reset
   ```

   ```bash
   tools/nba2k12_rnglog.py dump run-a.csv
   ```

5. List callers, or find the first draw where two runs differ:

   ```bash
   tools/nba2k12_rnglog.py census run-a.csv
   ```

   ```bash
   tools/nba2k12_rnglog.py diff run-a.csv run-b.csv
   ```

Experiments that use this patch:

- **Replay.** Save a state during play and reset the count. Let the game run
  without input, then dump. Load the state, reset again, run the same length
  of time and dump again. Draws that differ between the runs depend on
  something other than input, such as timing.
- **Settings.** Repeat the replay, changing only the EE or VU rounding or
  clamping mode for the second run. The first difference shows the function
  that is sensitive to floating-point behaviour.
- **Two machines.** Run the logger on both PCs in an online match until the
  desync. Dump both, then pass `--by-frame` to `diff`. That aligns the dumps
  on lockstep frames rather than draw numbers.

The online lockstep loop updates the frame counter. Offline play leaves it
fixed, so offline dumps align on draw numbers instead. Compare runs only when
they use the same extended RAM setting. On Linux the tool talks to
`$XDG_RUNTIME_DIR/pcsx2.sock`, or the Flatpak sandbox's socket when that
exists. On Windows it connects to TCP port 28011 on 127.0.0.1. Use
`--socket` for another path or port.

For a match between two PCs, both need the same PCSX2 version and the same
EE and VU rounding and clamping settings, so they compute the same floats.
Set **EE division rounding** to Chop on both, which is what a PS2 reports. The patch section is generated with
`tools/nba2k12_rnglog.py pnach`. Regenerate it after changing the tool.
