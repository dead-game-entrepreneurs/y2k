<p align="center">
  <img src="docs/assets/y2k-logo.svg" alt="Y2K" width="640">
</p>

<h3 align="center">Bringing 2K Sports games back online</h3>

<p align="center">
  A replacement for the <b>Visual Concepts / 2K Sports</b> online services<br>
  used by PS2-era 2K titles, starting with an experimental<br>
  <b>NBA 2K12</b> PS2 adapter that speaks the stock client protocol.
</p>

<p align="center">
  <img alt="Go" src="https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white">
  <img alt="PostgreSQL" src="https://img.shields.io/badge/PostgreSQL-18-4169E1?logo=postgresql&logoColor=white">
  <img alt="Docker Compose" src="https://img.shields.io/badge/Docker-Compose-2496ED?logo=docker&logoColor=white">
  <img alt="PlayStation 2" src="https://img.shields.io/badge/PlayStation%202-online-003791?logo=playstation&logoColor=white">
</p>

<p align="center">
  <a href="#status">Status</a> ·
  <a href="#playing-on-an-emulator">Emulator setup</a> ·
  <a href="#dns-redirects">DNS redirects</a> ·
  <a href="#running-the-server">Running the server</a> ·
  <a href="docs/games/nba2k12/network-flow.md">NBA 2K12 notes</a> ·
  <a href="docs/games/nba2k12/testing.md">PCSX2 test guide</a> ·
  <a href="docs/games/nba2k12/lockstep.md">Gameplay lockstep</a>
</p>

---

## Status

**NBA 2K12** (US PS2, `SLUS-219.50`) is an experimental adapter. Testing has
used PCSX2 and ARMSX2 clients, real PS2s, and harnesses that run the retail
client's own decoders and callbacks against the server's replies.

| Feature | Status |
| --- | --- |
| Account creation and sign-in | ✅ tested in game |
| V.I.P. profile upload and download | ✅ tested; survives a server restart |
| Quick Match discovery and peer introduction | ✅ two clients reach gameplay |
| Private matches from a Friends invite | ✅ with the [Friends invite patch](patches/nba2k12/README.md) on the inviting PC |
| Friends: add by name, accept, block, presence | ✅ two-client tests; retail decoders accept the replies |
| Friend Messages to signed-out friends | ✅ two-client tests across server restarts |
| Online menu **Online** and **Playing** counts | ✅ update live in game |
| Public lobby, roster and chat | ✅ members see each other join and leave |
| [Lobby challenges](docs/games/nba2k12/lobby-challenges.md) | ✅ two clients played ranked matches from a challenge |
| Postgame reporting, ranked records, 2K Rating and Top Five | 🧪 ranked matches register and report; record totals not yet checked |
| Voice chat | 🧪 requests and accepts work, and PCSX2 sends voice to its peer; two-way audio unverified |
| Full-length matches | ✅ with PS2-accurate float math (see [emulator setup](#playing-on-an-emulator)); stock PCSX2 desyncs |
| Gameplay relay for players behind strict NAT | ✅ `adaptive` and `forced` modes; relayed ranked matches stayed in sync |
| News, roster and skin downloads, leagues | Not implemented |

After the server introduces the players, both consoles run the match in
deterministic lockstep over UDP **23658**, exchanging only controller input.
Without the relay, gameplay never passes through the server. With
`Y2K_RELAY=adaptive`, players connect directly and the server forwards the
traffic for a pair whose direct attempt failed; `forced` relays every pair.

Both machines must compute bit-identical floats. Stock PCSX2 rounds some
results differently from a PS2, so a match between it and a console, or a
differently configured emulator, desyncs about a minute in. The game has no
rollback or state transfer. [Playing on an emulator](#playing-on-an-emulator)
covers the builds and settings that match a PS2. The
[lockstep notes](docs/games/nba2k12/lockstep.md) describe the sync check and
the float differences, and the
[RNG logger patch](patches/nba2k12/README.md#rng-logger-debug) finds the first
differing draw between two runs.

Players behind the same router are given each other's LAN address, so they
don't need hairpin NAT. Emulators report a virtual LAN address, so in
adaptive mode two emulators behind one router are relayed instead.

Real consoles are a project target; physical-console testing remains open.
Sign-in, lobbies and Quick Match need no PNACH or modified disc. Hosting a
private match from a Friends invite on PCSX2 Sockets currently needs the
Friends invite patch on the inviting PC.

## Playing on an emulator

Every player in a match needs PS2-accurate float math, or the match desyncs.
Real PS2s have it. Emulators need the build or settings below.

### PCSX2

1. Download **PCSX2 with PS2Float** for Windows, Linux or macOS from the
   [releases page](https://github.com/princebyyourlogic/pcsx2/releases/latest).
   It is PCSX2 v2.8.2 with
   [PCSX2#12001](https://github.com/PCSX2/pcsx2/pull/12001)'s software model
   of the PS2's float unit, wired into the recompilers so the game runs at
   full speed. Your settings, BIOS and memory cards carry over.
2. Turn off **Settings → Interface → Automatic Updater**. Updating replaces
   this build with stock PCSX2.
3. Right-click NBA 2K12, choose **Properties → Advanced**, and turn on all
   three **Software Float** options and all three **VU0 Software Float**
   options: Addition/Subtraction, Multiplication and Division/Square Root.
   Leave the EE and VU0 recompilers on.
4. Under **Settings → Network & HDD**, enable the network adapter with
   **Sockets**, and set DNS to a resolver that sends
   `nba2k9.games.2ksports.com` to the server and handles DNAS (see
   [DNS redirects](#dns-redirects)).

A 13-minute ranked match between this build and a real PS2 stayed in sync for
all 19,912 frames.

Voice chat needs **Controllers → USB Port 2 → Logitech USB Headset** with a
microphone and an output device. Stock PCSX2 fails to create that device on
some Linux builds (*Failed to create USB device … (Logitech USB Headset)*)
because its USB descriptor parser reads past the end of the table. A fix is
ready for the next release of the PS2Float build.

### ARMSX2

ARMSX2 (Android and iOS) has its own model of the PS2's float unit. Its
"Exact" clamp modes match PS2Float on every multiply, divide and square root
in a 10-million-case comparison, and differ only on add and subtract results
below the smallest normal float, which the game does not produce.

1. Long-press NBA 2K12 to open its own settings (on a controller, highlight
   it and press X).
2. Under **Performance → Speedhacks**, set **EE/FPU Clamping** to **Exact**
   and **VU Clamping** to **Exact**, and leave **VU1 Clamping** on
   **Same as VU0**.
3. Under **Network**, use **Online (Sockets)** and set **Primary DNS** to
   your resolver.
4. Restart the game.

A ranked match between ARMSX2 on these settings and the PCSX2 build above
compared 3,700 frames with no mismatch. ARMSX2 cannot do voice chat yet: it
gives its emulated headset no audio device, so the headset neither records
nor plays.

## How it fits together

```text
 PS2 / PCSX2 ──DNS──▶ your resolver ──▶ Y2K server address
      │
      ├── DNAS ─────────────────────▶ separately configured DNAS service
      ├── account / lobby / social ─▶ Y2K (Go, TCP 3659) ──▶ PostgreSQL
      └── gameplay ─────────────────▶ peer directly, UDP 23658 lockstep
                                       (or through Y2K's relay)
```

DNS and DNAS are configured separately. The game runs DNAS before it looks up
the 2K hostname. Y2K handles accounts, profiles, lobbies, matchmaking, friends,
messages and statistics.

## DNS redirects

For **NBA 2K12**, point this exact name at your Y2K server's reachable IPv4
address:

```text
nba2k9.games.2ksports.com
```

NBA 2K12 still uses the NBA 2K9 hostname. Set the console's network profile or
PCSX2 DNS to your resolver, or add a PCSX2 **Hosts** entry. Keep your DNAS
routing configured separately.
[configs/nba2k12.dns.yaml](configs/nba2k12.dns.yaml) is an example for
[revive-dns](https://github.com/dead-game-entrepreneurs/revive-dns); replace
its documentation address.

## Running the server

You need Docker with Compose on a host supporting Linux host networking.

```sh
git clone https://github.com/dead-game-entrepreneurs/y2k.git
cd y2k
cp .env.example .env
chmod 600 .env
```

Edit `.env`: set
`Y2K_POSTGRES_PASSWORD` to a new random password and `Y2K_BIND` to the address
players reach (`0.0.0.0` listens on every interface). Then:

```sh
docker compose up -d --build --wait
docker compose logs -f y2k
```

The bundled PostgreSQL (`COMPOSE_PROFILES=postgres`) listens only on loopback
and keeps its data in the `postgres` Compose volume. The server applies schema
migrations at startup. Stop with `docker compose down`; the volume stays until
you remove it with `-v`. To use an external PostgreSQL server instead, such as
one shared with other services, and for upgrades, backups and restores, see
[deployment](docs/deployment.md). An install from before the database profile
needs `COMPOSE_PROFILES=postgres` added to its `.env`.

Allow or forward these ports:

| Port | Purpose |
| --- | --- |
| TCP 3659 | Accounts, lobbies, matchmaking, friends and statistics |
| UDP 23658 | Peer-to-peer gameplay. Without the relay, forward it to each player's console. With `Y2K_RELAY=forced` or `adaptive`, open it on the server |

Y2K also serves `/healthz` and a public, read-only
[stats document](docs/stats-api.md) (`/api/v1/stats`: players online and open
lobbies and matches, never names or addresses) on loopback TCP 18110. Keep it
off the public internet; a website reads it over loopback.
[NBA 2K12's stats notes](docs/games/nba2k12/public-stats.md) say what each
field means for that title. [Ports](docs/ports.md) lists every port.

### Settings

| Variable | Default | Purpose |
| --- | --- | --- |
| `Y2K_GAME` | `nba2k12` | Adapter to run |
| `Y2K_BIND` | `127.0.0.1` (example uses `0.0.0.0`) | IPv4 listen address |
| `Y2K_PORT` | title's stock port (3659) | TCP listen port |
| `Y2K_HTTP_BIND`, `Y2K_HTTP_PORT` | `127.0.0.1`, `18110` | Loopback HTTP listener for `/healthz` and `/api/v1/stats`; port `0` turns it off |
| `COMPOSE_PROFILES` | `postgres` in the example | `postgres` runs the bundled database; empty uses `Y2K_DATABASE_URL` alone |
| `Y2K_POSTGRES_PASSWORD` | required in Compose | Password of the database role; Compose passes it as `PGPASSWORD` |
| `Y2K_PG_PORT` | `55437` | Bundled PostgreSQL's loopback port |
| `Y2K_DATABASE_URL` | the bundled database | PostgreSQL URI without the password, for an [external server](docs/deployment.md#using-an-external-postgresql) or a standalone binary (with `PGPASSWORD`) |
| `Y2K_TEST_ACCOUNT`, `Y2K_TEST_PASSWORD` | `2KTest`, empty | Optional seeded profile with ID 1 |
| `Y2K_PEER_ACCOUNT`, `Y2K_PEER_PASSWORD` | empty | Optional second seeded profile with ID 2 |
| `Y2K_RELAY` | `off` | `forced` sends all match traffic through the server's UDP 23658 relay; `adaptive` connects players directly and relays a pair after a direct attempt fails |
| `Y2K_RELAY_IP` | `Y2K_BIND` | Public IPv4 clients reach the relay on; required when binding `0.0.0.0` |
| `Y2K_RELAY_SYNC` | `check` | `mask` zeroes relayed sync markers so the game never ends a match on a desync; the relay still logs them |
| `Y2K_RELAY_CAPTURE_DIR` | empty | Directory for per-match frame and datagram captures; Compose mounts `./captures` at `/captures` |
| `Y2K_UID`, `Y2K_GID` | `1000` | Compose process UID and GID |

A standalone binary without `Y2K_DATABASE_URL` keeps nothing on disk and
accepts only its seeded test profiles.

### Accounts and privacy

Players create accounts from the game's online menu. The server stores the
account name, a permanent player ID and the title's password verifier, which
works as an authentication secret. Ask players to use a password unique to
this server. Keep `.env`, the PostgreSQL volume and backups private.

The server logs peer addresses, opcodes, titles and payload sizes, not
payloads or passwords.
Docker rotates JSON logs at 10 MiB with three files.

### PCSX2 patches

[patches/nba2k12/](patches/nba2k12/README.md) holds two optional PCSX2
patches for `SLUS-21950` (CRC `8442B88C`):

- **Friends invite UDP** lets a PCSX2 Sockets host receive the joiner of a
  Friends invite.
- **RNG logger (debug)** records every gameplay RNG draw for desync
  debugging. It needs PCSX2's extended RAM option and does nothing without it.

## Development

The pinned Go toolchain runs in Docker; a local Go install is optional.

```sh
scripts/go test ./...
scripts/go vet ./...
scripts/go build ./cmd/y2k
scripts/compose-smoke   # starts the stack with bundled and external PostgreSQL
```

| Path | Contents |
| --- | --- |
| `cmd/y2k` | Entry point and adapter registration |
| `internal/app` | Configuration, TCP listener, session registry and the loopback HTTP listener |
| `internal/game` | Game adapter contract, including the stats snapshot |
| `internal/protocol/vc` | Visual Concepts framing, legacy crypto and login |
| `internal/games/nba2k12` | NBA 2K12 lobbies, matchmaking, challenges, gameplay relay, V.I.P., friends, messages, rankings and feedback |
| `internal/storage` | PostgreSQL accounts, profiles, rankings, friends and embedded migrations |
| `internal/statstest` | The shared stats schema and its test validator |
| `configs/` | Example DNS rules |
| `scripts/` | Go toolchain wrapper and the Compose smoke test |
| `deploy/` | The daily backup script cron runs on a host ([deployment](docs/deployment.md#daily-backups)) |
| `patches/` | Optional PCSX2 patches and their guide |
| `tools/`, `ghidra/scripts/` | Local disc analysis and RNG logger helpers; not used by the server |

The layout follows [Quetzal](https://github.com/dead-game-entrepreneurs/quetzal).
Game-specific behavior stays in its adapter; titles share the Visual Concepts
framing and login. Go tests use synthetic accounts and fixtures. See
[architecture](docs/architecture.md) and
[research instructions](docs/research.md).

### Acknowledgments

See [acknowledgments, sources and licensing notes](THIRD_PARTY.md). Y2K is an
independent compatibility project, unaffiliated with 2K, Visual Concepts,
Take-Two Interactive or Sony Interactive Entertainment.

### Game files

This repository contains no disc images, game executables, decompiler exports,
packet captures or player data. Research tools read your own disc into
ignored local directories. Keep those files out of contributions.
