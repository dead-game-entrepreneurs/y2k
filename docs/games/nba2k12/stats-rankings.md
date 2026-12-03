# NBA 2K12 ranked match reports and stats

The retail client uses separate calls for each player's season records, match reporting, and the V.I.P. file. `0x001959e0` supplies the in-game ranked flag. `0x00190650` uses it to choose the ranked warning or “Starting an unranked game.” `0x001962e8` checks that flag before sending ranked match registration. The two-PC trace shows that this Quick Match reached ranked registration. Both clients later sent the short unregister form, followed by the 42-byte report form shared by played and aborted matches. That trace cannot establish a ranked result. The local trace is in `work/nba2k12/server.log` at 20:00:18 and 20:03:20.

## Match and record writes

All numeric fields are little-endian. The following layouts describe the head-to-head path with `*(mode + 0x50) == 0`. Other ranked modes enter `0x0018d3a0` and `0x0018e000`.

| Call | Wire fields and client behavior |
| --- | --- |
| `0x53` | `u64 clientMatchID, u16 0xe10, u16 playerCount (=1), u64 playerID, char[16] name`. `0x001eec08` retains the match ID for `0x54`. The `0xd3` dispatcher performs no work. |
| `0x55` subtype 2 | `u32 2, u64 clientMatchID, u16 0xe10, u16 playerCount (=1), u64 playerID, UTF-16LE name with NUL`. `0x001f15d8` retains the match ID for subtype 3. The `0x56` subtype-2 reader does not invoke a completion callback. |
| `0x54 → 0xd4` | `u64 clientMatchID, u32 client status, u32 reportByteLength, report bytes, u32 0`. `0x001eece8` writes the report entries described below. `0x001ea618` completes the callback as `(0, 0)` without reading the reply body. |
| `0x55` subtype 3 `→ 0x56` subtype 3 | `u32 3, u64 clientMatchID, u16 titleID, u64 teamAPlayerID, u64 teamBPlayerID, 3 × u32 report words`. In the populated branch the words are raw float32 bits, including inputs derived from the fraction of the game played. The unpopulated branch sends the two IDs and three zero words. `0x001eca08` expects just `u32 3` for success and clears the callback. |
| `0x51 → 0xd1` | `u16 updateCount`, then update entries. `0x001ee7e8` serializes `u16 updateType, u64 playerID, u32 scope, u32 0, u32 fieldCount`, followed by `u16 fieldID, u16 fieldType, u64 value` for each field of `0x8001` and `0x8003` entries. The `0xd1` handler reads one `u32` status. Status zero completes the “Updating user record” callback at `0x001f7320`. |

`0x54` uses length-delimited report data with consecutive typed entries and no separate encoded entry count. Types `0x8001` and `0x8003` use the same record-entry layout as `0x51`. `0x8005` is `u16 0x8005, u64 teamAPlayerID, u64 teamBPlayerID, u32 scope, 3 × u32 report words`. The title builds this entry and the same three report words for `0x55` subtype 3 at `0x00482d80`. It calls `0x00482570` to generate per-player `0x8003` record updates before appending the `0x8005` entry. Some Type 1 values are signed 32-bit deltas even though the value slot is eight bytes. For example, field 6 receives values from both sides of zero. Type 2 carries all 64 bits.

The host creates the client match ID using `0x001ef028`, which combines a local sequence with the host's player ID. `0x0018f9b0` sends it to the peer in UDP message type 6, and `0x00190170` reads it there. The client match ID is distinct from the server's advertisement ID. Track the pair of authenticated players after the `0x06` introduction independently from their advertisements. Bind the client match ID to that pair when both register within a short window. The introduction can contain more than one candidate, so the server should bind after mutually consistent evidence of who started.

### Completion and interrupted games

- `0x0018f648` identifies which ranked finishes should carry a populated report. Its score-comparison branch sets outcome 2 for the team with more points and outcome 3 for the other team. Other branches assign different outcomes or clear the reporting flag. `0x0018ff70` also reaches this code after its network-conditions message.
- `0x001963b8` uses the resulting report flag to choose the branch in `0x00483108`. The populated branch serializes statistics and float inputs. Depending on game progress and cause, an interruption can itself produce a forfeit report. The unpopulated branch sends a 20-byte `0x54` and a 42-byte subtype-3 body with the three report words zero. The opcode and subtype alone do not establish a win.
- `0x00190e78` issues `0x51` after qualifying outcomes and only writes the authenticated player's scope 11 snapshot. The observed writer uses `0x8001` for the snapshot, including values already present in memory. It shifts four 24-byte history slots and writes fields 18–29 as four groups of three 64-bit values. Each group holds a 16-byte ASCII opponent name and a packed word. The packed word has 28 low bits of the peer metadata, a four-bit outcome, and two 16-bit score fields at bits 32 and 48. Field 17 is another absolute 32-bit field supplied by the caller. This path should replace these fields as a snapshot. A resend should never increment counters again.
- The original backend’s rating formula remains unverified. The three report floats are inputs, and the player-card rating bytes are outputs. V.I.P. profile upload stores a title-owned file, and the player-card V.I.P. and stats UI checks values obtained from it. That file should stay separate from trusted standings.

## Reads

| Request and reply | Payload and retail consumer |
| --- | --- |
| `0x50 → 0xd0` | Preserve request order and echo `u32 rowCount`, followed by `u32 scope, u64 playerID, u32 fieldCount` per row and `u16 fieldID, u16 fieldType, u64 value` per field. Fill from server records. Missing fields remain zero. `0x001f7a28` indexes the returned fields by position. Existing requests cover scopes 1, 2, and 11. |
| `0x0f → 0x8e` | Request `u32 count` then `count × u64 playerID`. Reply `u32 rowCount` then `u64 playerID, 3 × u32 ranked counters, 2 × u8 ratings` per row. `0x001ec020` invokes the callback per row and once with an empty row at the end. `0x0017c910` counts all three buckets as total games and uses the first two as the wins numerator. It copies both rating bytes separately. |
| `0x1c → 0x8f` | Request `u64 playerID, u32 historyLimit`. Reply `12 × u32 counters, 2 × u8 rating bytes, u32 historyCount`. Each history row is a NUL-terminated UTF-16LE name, `u16 year, u8 month, u8 day`, then four more bytes. The retail ratings caller `0x001579d8` requests 15, and `0x001ec0f0` has room for up to 15 rows. `0x00157788` computes the wins numerator from counters 0 and 4 and adds counter 8 for the denominator. Clamp to 15 and encode the other counters and history bytes after confirming their semantics. |
| `0x52 → 0xd2` | Request `u32 scope, u64 anchorPlayerID, u32 start, u32 limit, u32 fieldCount`, then requested `u16 fieldID`s. The unanchored Top Five path uses scope 1, start 0, limit 5, and field ID 2. Reply `u32 total, u32 returnedRows`, then `NUL-terminated narrow name, u64 playerID` for each row, followed **within each row** by `u16 fieldType, u64 value` for every requested field in order. `0x001f7350` reads both counts and supplies field IDs from the request. `0x0015deb0` uses the total and requests 25 rows per page for the larger leaderboard. Use the same rank/tie criteria for the count and rows. |

The client also has a subtype-1 `0x55 → 0x56` leaderboard path at `0x001f14a0` and `0x001eca08`, selected by the `0x0014d178` content check. The observed no-content startup uses `0x52`.

## Server behavior

The server pairs the two authenticated sessions from a Quick Match introduction
when they both register the same retail match ID. PostgreSQL records one copy of
each report part per participant. Both clients must report the same winner and
scope with ordinary win/loss counters. Empty, conflicting, and one-sided results
leave the standings unchanged. Matching record deltas apply once, and validated
scope 11 snapshots update the reporting account’s history fields.

Player Card, detailed ratings and history, ordered record reads, and the
`0x52` leaderboard use persisted results. The displayed server rating is the
whole-number win percentage. Rankings sort by wins, then by fewer losses, then
by player ID. History returns up to 15 opponent names and dates. The alternate
content-selected leaderboard and the original 2K rating formula remain subjects
for verification.

Two encrypted test clients exercised a completed match, repeated packets, an
interrupted match, conflicting winners, and a restart with PostgreSQL. The
retail decoders accepted the populated player cards, detailed history, and
leaderboard rows. The next PCSX2 test can confirm the retail clients produce
the expected reports at the end of a full match.
