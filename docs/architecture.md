# Architecture

Y2K is one Go process with a TCP listener, a title adapter, a PostgreSQL
store and a loopback HTTP listener.

```text
 cmd/y2k ──▶ internal/app ──▶ internal/protocol/vc ──▶ internal/games/nba2k12
                 │                                          │
                 └────────────── internal/storage ◀─────────┘
```

## Request path

1. `cmd/y2k` registers each adapter's `game.Definition` and calls
   `app.LoadConfig`. The `-game` flag or `Y2K_GAME` picks one.
2. The adapter's definition carries the title's greeting key and password
   salt, which are fixed strings in the retail client.
3. `internal/app` accepts TCP connections on the title's stock port (3659 for
   NBA 2K12), sends the greeting and runs the shared login in
   `internal/protocol/vc`.
4. After login, each decoded frame goes to the adapter's `Session.Replies`.
   Pushes to other players go through the `notify` callback and the shared
   session registry.
5. `internal/storage` applies the embedded SQL migrations at startup and
   owns accounts, V.I.P. profiles, rankings, friends, messages and opponent
   feedback. The database is the bundled Compose container or an external
   server ([deployment](deployment.md)).
6. After migrations, `internal/app` opens the loopback HTTP listener for
   `/healthz` and the public [stats document](stats-api.md). The title's
   `Definition.Activity` snapshots players and lobbies under its own lock,
   without storage calls.

## Boundaries

- `internal/protocol/vc` holds framing, the legacy stream cipher and the
  login exchange shared by Visual Concepts titles of this era.
- `internal/game` is the adapter contract. It knows nothing about a specific
  title.
- `internal/games/nba2k12` owns every NBA 2K12 opcode, record layout and
  title policy.
- The stats document carries counts and game settings only. Adapters never
  put names, player IDs or addresses in `game.Activity`.
- Gameplay never reaches the server. The two consoles run deterministic
  lockstep over UDP 23658 after the server introduces them. See
  [Gameplay lockstep](games/nba2k12/lockstep.md).

## Adding a title

Confirm the executable hash, greeting material, port and request and reply
formats first. Then add a package under `internal/games/`, register it in
`cmd/y2k`, add a DNS example under `configs/` and notes under `docs/games/`,
including a "Stats" section for its `Activity` snapshot.
