# Research

Research tools read your own disc into ignored local directories. Keep disc
extracts, Ghidra projects, decompiler exports, captures and logs out of
contributions.

## Extract the executable

```sh
tools/extract_disc.sh '/path/to/NBA 2K12 (USA).iso'
```

This writes `disc/nba2k12/` and records hashes, ELF headers and strings in
`work/nba2k12/`. Compare the hashes with [build.json](games/nba2k12/build.json).

## Ghidra

```sh
tools/ghidra.sh import
tools/ghidra.sh scope
tools/ghidra.sh decompile work/nba2k12/custom.c code:0x001ec420
```

The wrapper uses Ghidra 12.1.4 with an Emotion Engine processor module
(`r5900:LE:32:default`). Set `GHIDRA_INSTALL_DIR` to choose another
installation. Ghidra settings, projects and exports stay under `work/` and
`ghidra/`, which Git ignores. `ghidra/scripts/Research.java` accepts
`code:`, `asm:` and `refs:` selectors.

## Simulation map

```sh
tools/ghidra.sh map work/nba2k12/worldmap.tsv
tools/ghidra.sh callers work/nba2k12/callers.txt 0x00114560
```

`map` lists every function the gameplay world update reaches, with float and
RNG counts. `callers` walks up from a function to the pointer-dispatched
roots that reach it. See the [simulation map](games/nba2k12/sim-map.md).

## Gameplay RNG logger

`tools/nba2k12_rnglog.py` generates the RNG logger PNACH and reads its log
from a running PCSX2 through PINE. See the
[patch guide](../patches/nba2k12/README.md#rng-logger-debug) and
[Gameplay lockstep](games/nba2k12/lockstep.md).

## Writing notes

Record the executable address for every claim, say how it was checked
(static reading, a retail-routine harness or a live client) and mark anything
not yet observed in a client as unverified.
