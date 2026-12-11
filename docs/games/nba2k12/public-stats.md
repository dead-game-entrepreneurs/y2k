# NBA 2K12 in the public stats document

How the [public stats document](../../stats-api.md) (`GET /api/v1/stats` on
the loopback HTTP listener) describes NBA 2K12. Player records and the 2K
Rating are a separate subject: see [stats and rankings](stats-rankings.md).

## Stats

The entry is `slug` `nba2k12`, `name` `NBA 2K12`, `platform` `PS2`. The
[adapter](../../../internal/games/nba2k12/stats.go) takes the snapshot under
the lobby lock and never reads the database.

| Field | Source |
| --- | --- |
| `players_online` | Matches the in-game online menu's **Online** count rather than counting every connected client ([counts](../../../internal/games/nba2k12/counts.go)): one per signed-in account with an open title session. The server opens the title session at the account's first request after login other than a keepalive; the retail client starts its post-login reads (the `0x4c` V.I.P. download, then `0x50` records) as soon as login succeeds (observed; [network flow](network-flow.md#post-login-records-and-rating)). A reconnecting player's new session replaces the old one, so an account never counts twice. |
| `players_in_lobbies` | Distinct online players who are in the Public Lobby, host a match advertisement, or report the `0x08` in-match flag (`0x2`, the online menu's **Playing** count). Players in a match the server cannot pair, such as a private match, count here without a `lobbies[]` entry. |

`lobbies[]` holds three kinds of entry, in this order:

| Kind | `id` | `state` | `players` | `max_players` | `game_type` | `started_at` |
| --- | --- | --- | --- | --- | --- | --- |
| Public Lobby, while someone is in it | `lobby-1` | `waiting` | members | 16 | `Public Lobby` | `null` |
| Match advertisement (`0x30`) | `ad-<n>` | `waiting` | 1 (the host) | 2 | `Quick Match` or `Private Match` | `null` |
| Registered match (`0x53`) | `game-<n>` | `playing` | players reporting the in-match flag | 2 | `null` | registration time |

`map` is always `null`: the client sends no court or arena in any of these
messages. `attributes` is always `{}`.

Evidence, by entry:

- **Public Lobby** (client code, observed). The server's `0x64` catalog lists
  one room, named `Public Lobby`, with capacity 16, and the client shows that
  name in its room browser. The capacity is the server's choice. The room is
  always open, so it is listed even when empty. Its `id` comes from the
  catalog's room ID 1.
- **Advertisements** (client code, observed). `0x30` from `0x001ed128`
  advertises a match and waits for an opponent. The first context word is 0
  for a public advertisement, which the Quick Match searches (`0x33` modes 2
  and 3) return, and 1 for a Friends invite, which only the invited player's
  mode-1 search finds. Hence `Quick Match` and `Private Match`. `0x31` or a
  disconnect removes the advertisement. `<n>` is the server's advertisement
  counter.
- **Matches** (client code, observed). `0x001962e8` sends `0x53` at entry to
  gameplay (state 4 in `0x001943f8`), one participant per console. The server
  pairs the two registrations into one match. `started_at` is the second
  registration's time. The entry lasts while either player reports the
  in-match flag, which `0x00190650` sets and `0x00190a68` clears at teardown.
  The registration does not say whether a match came from Quick Match, a
  ranked challenge or a custom challenge, so `game_type` is `null`. `<n>`
  counts registered matches. The server pairs registrations only after it
  introduced the players through Quick Match or a lobby challenge, and
  ignores them without a database. Matches from a Friends invite, and every
  match on a server without a database, appear only in `players_in_lobbies`.

Left out on purpose:

- Advertisements carry the host's games played (tag 1), rating (tag 2) and
  player ID (tag 5). These describe a player, not the match.
- The version attribute (tag 3) tells a PS2 (60) from most PCSX2 setups (59)
  ([network flow](network-flow.md#matchmaking-discovery)). It describes the
  host's machine.
- Tags 7 and 8 sit where the filtered search (mode 3) sends its games-played
  and rating limits (candidate). Their in-game meaning on an advertisement is
  not established.
- Ranked registrations carry each player's name (`0x55` subtype 2), and the
  lobby roster carries names and member records. None of it is used.
