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
  <a href="#dns-redirects">DNS redirects</a> ·
  <a href="#running-the-server">Running the server</a> ·
  <a href="docs/games/nba2k12/network-flow.md">NBA 2K12 notes</a> ·
  <a href="docs/games/nba2k12/testing.md">PCSX2 test guide</a> ·
  <a href="docs/games/nba2k12/lockstep.md">Gameplay lockstep</a>
</p>

---

## Status

**NBA 2K12** (US PS2, `SLUS-219.50`) is an experimental adapter. Testing has
used two PCSX2 Sockets clients on one LAN, plus harnesses that run the retail
client's own decoders and callbacks against the server's replies.

| Feature | Status |
| --- | --- |
| Account creation and sign-in | ✅ tested in game |
| V.I.P. profile upload and download | ✅ tested; survives a server restart |
| Quick Match discovery and peer introduction | ✅ two clients reach gameplay |
| Private matches from a Friends invite | ✅ with the [Friends invite patch](patches/nba2k12/README.md) on the inviting PC |
| Friends: add by name, accept, block, presence | ✅ two-client tests; retail decoders accept the replies |
| Friend Messages to signed-out friends | ✅ two-client tests across server restarts |
| Public lobby, roster and chat | ✅ two players chatted in the hosted lobby |
| [Lobby challenges](docs/games/nba2k12/lobby-challenges.md) | 🧪 implemented from the retail code; two-client test pending |
| Postgame reporting, ranked records, 2K Rating and Top Five | 🧪 implemented; retail callbacks tested, a full ranked game pending |
| Voice request signaling | 🧪 offer and answer tested; peer audio unverified |
| Full-length matches | ⚠️ matches desync after a few minutes; see below |
| Forced gameplay relay for players behind strict NAT | 🧪 implemented (`Y2K_RELAY=forced`); in-game test pending |
| News, roster and skin downloads, leagues | Not implemented |

By default, gameplay never passes through the server. After the server
introduces the players, both consoles run the match in deterministic lockstep
over UDP **23658**, exchanging only controller input. With
`Y2K_RELAY=forced`, the server gives every client its own address instead and
forwards that traffic, for players whose routers block direct UDP. Under PCSX2 the two simulations
currently drift apart a few minutes in, and the game ends the match with a
desync. The game has no rollback or state transfer. The
[lockstep notes](docs/games/nba2k12/lockstep.md) describe the sync check, a
captured desync and a known float-sensitive RNG path. The
[RNG logger patch](patches/nba2k12/README.md#rng-logger-debug) finds the first
differing draw between two runs.

Players behind the same router are given each other's LAN address, so they
don't need hairpin NAT.

Real consoles are a project target; physical-console testing remains open.
Sign-in, lobbies and Quick Match need no PNACH or modified disc. Hosting a
private match from a Friends invite on PCSX2 Sockets currently needs the
Friends invite patch on the inviting PC.

## How it fits together

```text
 PS2 / PCSX2 ──DNS──▶ your resolver ──▶ Y2K server address
      │
      ├── DNAS ─────────────────────▶ separately configured DNAS service
      ├── account / lobby / social ─▶ Y2K (Go, TCP 3659) ──▶ PostgreSQL
      └── gameplay ─────────────────▶ peer directly, UDP 23658 lockstep
                                       (or through Y2K's forced relay)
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

You need Docker with Compose on a host supporting Linux host networking, and
your own NBA 2K12 (USA) disc image. The server reads the retail executable at
startup to derive the login key material.

```sh
git clone https://github.com/dead-game-entrepreneurs/y2k.git
cd y2k
tools/extract_disc.sh '/path/to/NBA 2K12 (USA).iso'
cp .env.example .env
chmod 600 .env
```

`tools/extract_disc.sh` needs `7z`, `readelf` and Python 3. Edit `.env`: set
`Y2K_POSTGRES_PASSWORD` to a new random password and `Y2K_BIND` to the address
players reach (`0.0.0.0` listens on every interface). Then:

```sh
docker compose up -d --build --wait
docker compose logs -f y2k
```

PostgreSQL listens only on loopback and keeps its data in the `postgres`
Compose volume. The server applies schema migrations at startup. Stop with
`docker compose down`; the volume stays until you remove it with `-v`.

Allow or forward these ports:

| Port | Purpose |
| --- | --- |
| TCP 3659 | Accounts, lobbies, matchmaking, friends and statistics |
| UDP 23658 | Peer-to-peer gameplay. Without the relay, forward it to each player's console. With `Y2K_RELAY=forced`, open it on the server |

### Settings

| Variable | Default | Purpose |
| --- | --- | --- |
| `Y2K_GAME` | `nba2k12` | Adapter to run |
| `Y2K_BIND` | `127.0.0.1` (example uses `0.0.0.0`) | IPv4 listen address |
| `Y2K_PORT` | title's stock port (3659) | TCP listen port |
| `Y2K_ELF` | `disc/nba2k12/SLUS_219.50` | Extracted retail executable |
| `Y2K_POSTGRES_PASSWORD` | required in Compose | PostgreSQL password |
| `Y2K_PG_PORT` | `55434` | Loopback PostgreSQL port |
| `Y2K_DATABASE_URL` | set by Compose | PostgreSQL URI for a standalone binary; use `PGPASSWORD` for the password |
| `Y2K_TEST_ACCOUNT`, `Y2K_TEST_PASSWORD` | `2KTest`, empty | Optional seeded profile with ID 1 |
| `Y2K_PEER_ACCOUNT`, `Y2K_PEER_PASSWORD` | empty | Optional second seeded profile with ID 2 |
| `Y2K_RELAY` | `off` | `forced` sends all match traffic through the server's UDP 23658 relay |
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
```

| Path | Contents |
| --- | --- |
| `cmd/y2k` | Entry point and adapter registration |
| `internal/app` | Configuration, TCP listener and session registry |
| `internal/game` | Game adapter contract |
| `internal/protocol/vc` | Visual Concepts framing, legacy crypto and login |
| `internal/games/nba2k12` | NBA 2K12 lobbies, matchmaking, challenges, gameplay relay, V.I.P., friends, messages, rankings and feedback |
| `internal/storage` | PostgreSQL accounts, profiles, rankings, friends and embedded migrations |
| `configs/` | Example DNS rules |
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
