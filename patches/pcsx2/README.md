# PCSX2 with PS2 float results

Stock PCSX2 cannot match a PS2's float results in division, square root and
some multiplications, so a match between PCSX2 and a PS2 drifts apart. See
[the float harness results](../../docs/games/nba2k12/sim-map.md#float-harness).
These patches build a PCSX2 that computes PS2 results at full speed.

Apply both to PCSX2 v2.8.2:

1. [ps2float-base.patch](ps2float-base.patch) adds `PS2Float`, a software
   model of the PS2's FPU and VU arithmetic, used by the EE FPU and VU
   interpreters when the `fpuSoft*`, `vu0Soft*` or `vu1Soft*` options are on.
2. [softfloat-recompiler.patch](softfloat-recompiler.patch) makes the EE
   recompiler call those interpreter ops for FPU arithmetic, and the VU0 macro
   recompiler for COP2 ops, whenever the matching software-float option is on.
   Everything else stays recompiled. Without it the options need the EE and
   VU0 interpreters, which ran NBA 2K12 at about a third of full speed.

```sh
git -C pcsx2 checkout v2.8.2
git -C pcsx2 apply ../patches/pcsx2/ps2float-base.patch ../patches/pcsx2/softfloat-recompiler.patch
```

NBA 2K12 game settings (`gamesettings/SLUS-21950_8442B88C.ini`):

```ini
[EmuCore/CPU/Recompiler]
fpuSoftAddSub = true
fpuSoftMul = true
fpuSoftDivSqrt = true
vu0SoftAddSub = true
vu0SoftMul = true
vu0SoftDivSqrt = true
```

To check that it works, read the frame time at `0x00b25f68` after boot with
EE division rounding set to Chop. Software float gives the PS2 value
`0x3c888889`. The plain recompiler gives `0x3c888888`.

On an i9-9900K the patched build ran the menus at 60 frames per second and a
CPU demo at about 58.
