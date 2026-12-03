# Architecture

Y2K is one Go process with a TCP listener, a title adapter and a PostgreSQL
store.

```text
 cmd/y2k ──▶ internal/app ──▶ internal/protocol/vc ──▶ internal/games/nba2k12
                 │                                          │
                 └────────────── internal/storage ◀─────────┘
```

## Request path

1. `cmd/y2k` registers each adapter's `game.Definition` and calls
   `app.LoadConfig`. The `-game` flag or `Y2K_GAME` picks one.
2. The adapter's `LoadMaterial` reads the retail executable, checks its
   SHA-256 and derives the greeting key and password salt. No key material is
   stored in the repository.
3. `internal/app` accepts TCP connections on the title's stock port (3659 for
   NBA 2K12), sends the greeting and runs the shared login in
   `internal/protocol/vc`.
4. After login, each decoded frame goes to the adapter's `Session.Replies`.
   Pushes to other players go through the `notify` callback and the shared
   session registry.
5. `internal/storage` applies the embedded SQL migrations at startup and
   owns accounts, V.I.P. profiles, rankings, friends, messages and opponent
   feedback.

## Boundaries

- `internal/protocol/vc` holds framing, the legacy stream cipher and the
  login exchange shared by Visual Concepts titles of this era.
- `internal/game` is the adapter contract. It knows nothing about a specific
  title.
- `internal/games/nba2k12` owns every NBA 2K12 opcode, record layout and
  title policy.
- Gameplay never reaches the server. The two consoles run deterministic
  lockstep over UDP 23658 after the server introduces them. See
  [Gameplay lockstep](games/nba2k12/lockstep.md).

## Adding a title

Confirm the executable hash, greeting material, port and request and reply
formats first. Then add a package under `internal/games/`, register it in
`cmd/y2k`, add a DNS example under `configs/` and notes under `docs/games/`.
