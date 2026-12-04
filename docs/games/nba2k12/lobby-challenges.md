# NBA 2K12 lobby challenges

Players in the Public Lobby can select another player and choose **Send Ranked
Challenge** or **Send Custom Challenge**. The menu is built by `0x00167c10`
and `0x00164840`. This path needs three requests that Quick Match does not use:
`0x35`, `0x36`, and the challenge kinds of `0x65`. The server implements them
in the [challenge adapter](../../../internal/games/nba2k12/challenge.go).
In-game testing with two clients is still pending.

## Probe registration (`0x35`)

Joining a lobby calls `0x001a5310`. It sends `0x35` from `0x001ed5f8` with one
little-endian `u64`, a client-chosen probe ID. The same routine then arms the
UDP probe responder with that ID through `0x001f6a18`. `0x001f66d0` answers a
kind 1 probe and `0x001f65c8` answers a TCP `0x06` notice only when the ID
matches. `0x35` has no reply. The server stores the ID per session.

## Player lookup (`0x36 → 0xb6`)

`0x001ed688` sends `0x36` with the target player's `u64` ID. Two callers use
it:

- Selecting a player in the lobby goes through `0x0016a068`. `0x00169820`
  waits for the reply, then probes the player with `0x001f6878`.
- Accepting a challenge goes through `0x00198da0` and `0x001a5370`. The
  accepting client takes the challenger's IPv4 for gameplay from the reply
  through `0x00196bf0`.

The `0xb6` reply echoes the request's header token. `0x001f51f0` uses the token
to choose between the two lookup slots.

| Offset | Content |
| --- | --- |
| `0` | `u32` status. Zero means found. Any other value clears the slot. |
| `4` | `u64` probe ID from the target's `0x35` |
| `12` | Target IPv4, four bytes |
| `16` | Eight unused bytes, zero |

After a lobby lookup, `0x001f6878` sends TCP `0x06` with the probe ID. The
server answers `0x86` with readiness 1 and sends the target the usual `0x06`
host notice with the probe ID and the requester's IPv4. The target's armed
responder then sends UDP toward the requester, as in Quick Match.

## Challenge messages (`0x65` kinds 2–5)

Challenges use the targeted `0x65` layout from
[Friends and social](friends-social.md) with route 0, delivery 0, the lobby ID
and exactly one recipient player ID. `0x00191668` dispatches kinds 2–5 only for
route 0. The server forwards each one as `0xe5` to the recipient.

| Kind | Sender | Body | Receiver |
| --- | --- | --- | --- |
| 2 offer | `0x00196910` via `0x00198ba8` | `0xb8` bytes: the `0xa0`-byte settings record from `0x001974b8`, padding, a build word at `0xb0` and a `u16` at `0xb4` | `0x00199540` adds the challenge to a five-entry list. A busy client declines with reason 7. A build word mismatch declines with reason 9. |
| 3 accept | `0x00198b70` | none | `0x001990c0` clears the outstanding challenge and enters the match through `0x001943f8`. |
| 4 decline | `0x00198ab0` | `u32` reason | `0x00199110` clears the outstanding challenge and keeps the reason. |
| 5 cancel | `0x00198af8` | none | `0x001993b8` removes the challenge from the receiver's list. |

The settings record carries the sender's player ID at offset `0x68`. The
receiver replies to that ID, so the server rejects an offer whose ID differs
from the authenticated sender.

The server tracks one outstanding offer per direction for five minutes. An
accept or decline needs an offer from the recipient, and a cancel needs an offer
from the sender. Both players must be in the lobby, and blocked pairs are
refused. Leaving the lobby sends a cancel to a cleared target, which the server
acknowledges without delivery.

An accepted challenge registers the pair for ranked results like a Quick Match
introduction. The server also sends the challenger a `0x06` notice with its own
probe ID and the accepting player's IPv4. The challenger's responder then opens
its NAT mapping toward the joining client.

## Other lobby requests

`0x001ef168` sends an empty `0x1e` after freeing the list buffer that `0x9e`
would fill, so the server sends no reply.

## Players behind one NAT

The `0x01` and `0x02` login requests end with two `u32` words. The first is
the console's interface IPv4 from `0x00509380`, packed as
`a<<24 | b<<16 | c<<8 | d`. When two players share a public IPv4 and both
reported private addresses, the server gives each the other's LAN address in
`0xb6`, in `0x06` host notices and in Quick Match `0xb3` rows. Otherwise it
uses the public address. The server log shows the reported address as `lan`
on each `account result`.

Two copies of the game on one PC report the same address and both need UDP
`23658`, so use separate PCs or consoles.

Undelivered challenge messages log `challenge not delivered` with the kind,
target and reason.
