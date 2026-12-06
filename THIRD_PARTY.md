# Acknowledgments, sources and licensing notes

Y2K is an independent compatibility project. It is not affiliated with 2K,
Visual Concepts, Take-Two Interactive or Sony Interactive Entertainment.

## Go dependencies

The server binary links these modules. Their license texts ship in
[`third_party/licenses/`](third_party/licenses/) and are copied into the
container image at `/licenses/`.

| Module | Version | License | File |
| --- | --- | --- | --- |
| Go standard library | 1.27.4 | BSD-3-Clause | `Go-LICENSE.txt` |
| `golang.org/x/crypto` | v0.59.0 | BSD-3-Clause | `Go-x-crypto-LICENSE.txt` |
| `golang.org/x/sync` | v0.25.0 | BSD-3-Clause | `Go-x-sync-LICENSE.txt` |
| `golang.org/x/text` | v0.44.0 | BSD-3-Clause | `Go-x-text-LICENSE.txt` |
| `github.com/jackc/pgx/v5` | v5.13.0 | MIT | `pgx-LICENSE.txt` |
| `github.com/jackc/pgpassfile` | v1.0.0 | MIT | `pgpassfile-LICENSE.txt` |
| `github.com/jackc/pgservicefile` | v0.0.0-20240606120523-5a60cdf6a761 | MIT | `pgservicefile-LICENSE.txt` |
| `github.com/jackc/puddle/v2` | v2.2.3 | MIT | `puddle-LICENSE.txt` |

The Compose file also runs the official `postgres:18` image, which is not
redistributed here.

## Research sources

The protocol notes come from local analysis of the US retail executable
(`SLUS-219.50`) with Ghidra and from traffic between unmodified clients and
this server under PCSX2. No original 2K server code, captures or binaries were
available or used.

[PSHome-MultiServer](https://github.com/GitHubProUser67/PSHome-MultiServer)
was searched for related 2K work. It lists GameSpy keys for other 2K releases
but has no code for the PS2 Visual Concepts protocol, so nothing was taken
from it.

The [PCSX2 network settings source](https://github.com/PCSX2/pcsx2/blob/master/pcsx2-qt/Settings/DEV9SettingsWidget.cpp)
and the PCSX2 PINE protocol were consulted for the test setup and the RNG
logger's memory reader.

## Game files

This repository contains no disc images, executables, decompiler exports,
packet captures or player data. The server's login constants (a greeting key
and password salt, both placeholder strings in the retail client) are written
in `internal/games/nba2k12`.
