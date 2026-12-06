# NBA 2K12 PS2 network flow

This is the initial static map for the US retail build (`SLUS-219.50`). Addresses
are Emotion Engine virtual addresses in the executable whose SHA-256 is recorded
in [build.json](build.json). Function names are intentionally descriptive here even
though the stripped binary still uses Ghidra's `FUN_` labels locally.

## Executive result

NBA 2K12 PS2 uses a Visual Concepts / 2K client-server protocol. The build
reuses the literal hostname `nba2k9.games.2ksports.com`, then separates traffic
into two transports:

| Purpose | Transport | Endpoint | Confidence |
| --- | --- | --- | --- |
| Service bootstrap and control | connected stream (TCP) | resolved host, port `3659` | high |
| NAT/peer coordination and gameplay | datagrams (UDP) | local port `23658`; remote endpoints supplied at runtime | high for transport/port, medium for exact role boundaries |
| DNAS | Sony DNAS library/image | standard platform flow before game login | high |

The TCP greeting and login cryptography were exercised directly against the
retail routines with synthetic inputs. Two stock PCSX2 clients created accounts,
entered Quick Match on the LAN, and reached live gameplay.

## Startup sequence

1. The game establishes the PS2 network configuration and runs DNAS.
2. `0x0018eaf0` displays `Locating Servers.` and drives an asynchronous resolver.
3. `0x0018e9e8` resolves the sole host pointer at `0x0098fe08`, which points to the
   UTF-16 string `nba2k9.games.2ksports.com` at `0x0090fac0`.
4. The first IPv4 result is retained at `0x0098fe20` and returned by `0x00192dd0`.
5. `0x00193af8` initializes the custom online stack with title ID `0x55be`
   (`21950`) and the resolved IPv4 address.
6. `0x001eb458` creates the connected stream and targets the resolved IPv4 at
   port `0x0e4b` (`3659`). The title ID is protocol metadata, not a port.
7. The server sends a 16-byte Blowfish-wrapped seed. The client then sends
   encrypted `0x01` for sign-in or `0x02` for account creation. Sign-in uses
   a `0x83` challenge and a `0x03` proof before `0x81` completion. The account
   form completes on `0x82`.
8. After service login, the client opens its independent UDP socket on local
   port `0x5c6a` (`23658`) through `0x00194f68` -> `0x001f6e50`.

## Control connection

The connected transport is implemented by a worker with separate transmit and
receive rings. Its setup path creates a stream-style socket, connects it to the
resolved address on TCP 3659, and services it with send/receive calls. Important
functions:

| Address | Role |
| --- | --- |
| `0x001eb458` | create and connect the control stream |
| `0x001eb518` | build and queue one framed request |
| `0x001ef858` | read the seed, initialize both streams, and split incoming frames |
| `0x001ec420` | dispatch control replies |
| `0x001ea618` | dispatch replies by opcode |
| `0x0050a960` | threaded stream I/O and ring-buffer pump |

### Eight-byte frame header

`0x001eb518` constructs the header before appending the serialized payload:

```text
byte 0       request opcode
bits 8..27   payload length
bits 28..31  frame flags
bytes 4..5   title/application ID (21950 / 0x55be)
byte 6       request token (matched by some reply handlers)
byte 7       payload checksum
```

Observed flag values include `0x20000000` and `0x40000000`. Payload writers encode
fixed-width integers, length-prefixed data, short strings, identifiers, and raw
blocks. This is not the Quazal PRUDP or RMC wire format.

### Request/reply convention

The reply dispatcher makes the convention visible: replies generally set the
high opcode bit. Confirmed pairs include:

```text
01 -> 81    02 -> 82    06 -> 86
10 -> 90    11 -> 91    12 -> 92
1b -> 9b    1e -> 9e    1f -> 9f
2f -> af    30 -> b0    33 -> b3    36 -> b6
40 -> c0    41 -> c1    42 -> c2    43 -> c3    44 -> c4
4a -> ca    4c -> cc    50 -> d0    51 -> d1    52 -> d2
54 -> d4    55 -> 56
```

The client contains request builders across opcodes `0x01` through `0x7e`.
Static callers and UI state establish service families for accounts/login,
online news and downloadable rosters, lobbies and user lists, challenges and
matchmaking, player/profile data, leaderboards/statistics, and session closure.
Exact opcode names remain provisional until request payloads and replies are
validated together.

The initial request builder at `0x001e9c08` includes protocol constant
`0x20040615`, NUL-terminated account fields, and two client-context words.
The greeting key (`0x00916792`) and password salt (`0x009166fc`) are UTF-16
strings in the retail ELF: `12345678901234567890123456789012` and `NETMARE2`.
The control stream uses independent send and receive states initialized by
`0x001e9a68`. The client decrypts its password challenge at `0x001e97d0` using a
native-word SHA-1 variant and replies with the MD5 of the clear challenge
(`0x001f32c0`). Native execution with synthetic values supplied the fixtures for
the Go block codec, password derivation, and stream tests.

## Post-login records and rating

The PCSX2 session finished the `0x4c → 0xcc` VIP download, then sent a 128-byte
`0x50` query while displaying **Retrieving User Records**. The client stays in
that screen until the reply reaches the callback polled at `0x00195f50`.

`0x00170ca8` drives the following startup reads after VIP. The table uses
decimal scope and field IDs except for the explicitly hexadecimal IDs.

| Request | Retail caller | Requested data |
| --- | --- | --- |
| `0x50 → 0xd0` | `0x00191c58` | Scope 1. Type 1 IDs 1–6 and 9, type 2 ID `0xfffe`, then type 1 ID `0xffff`. |
| `0x50 → 0xd0` | `0x00192150` | Scope 2. Type 1 IDs 1–6, type 2 ID `0xfffe`, then type 1 ID `0xffff`. |
| `0x50 → 0xd0` | `0x001960d0` | Scope 11. Type 1 IDs 1–17 followed by type 2 IDs 18–29. |
| `0x0f → 0x8e` | `0x001f0ee8`, then `0x001ec020` | Player IDs for **Getting 2K Rating**. The reply starts with a 32-bit row count. Each row has a player ID, three 32-bit counters, and two one-byte rating fields. A zero count still invokes the completion callback. |
| `0x52 → 0xd2` | `0x0014d178`, then `0x001f7350` | Top-five query when the local `0x10001` content check falls through. The reply starts with two 32-bit counts. Both are zero for an empty leaderboard. |
| `0x7e → 0xfe` | `0x001eb698`, `0x001ef1f8`, and `0x001ec420` | Empty keepalive and acknowledgement on the control stream. |

The `0x50` writer at `0x001eea10` and the `0xd0` reader at `0x001ea618` use
the same little-endian layout.

```text
u32 row_count
repeat row_count:
    u32 scope
    u64 player_id
    u32 field_count
    repeat field_count:
        u16 field_id
        u16 field_type
        u64 value
```

The client writes all ones in the query value slots. It reads back values by
row and field position through `0x001f7a28`. Send the requested rows and keys
in order, with zeros for a fresh account. Type 1 reads the low 32 bits. Type 2
uses all 64 bits, and scope 11 includes packed game-history values.

For persistence, use the stable account ID as the owner of the title-specific
VIP blob and key each record value by
`(title_id, player_id, scope, field_id, field_type)`. Retain the full value bits.
Keep rated-game results as match records so rating totals and leaderboard
counts can be derived from the same history. Startup reads need no database
rows for fresh accounts. The match path at `0x00190e78` builds an `0x51`
update with scope 11 and bytes for the packed history. The server stores that
snapshot separately from corroborated ranked results.

## Online menu player counts

The online main menu draws **Online: %d** and **Playing: %d** at `0x0016aaa8`
from the words at `0x0098aaac` and `0x0098aab0`. `0x00197438` requests them
with `0x0c` from the online menu entry at `0x00170ca8`, so the client asks
each time it reaches that menu: after login, after a match and after leaving
a lobby. Nothing polls them on a timer.

| Request and reply | Little-endian body |
| --- | --- |
| `0x0c → 0x8c` | A 16-bit row count, then 10-byte rows: `u8 type`, `u8 counter`, `u32 titleID`, `u32 value`. The client sends two rows of type 1 with counter 0 (online) and 1 (playing), its title ID `21950` and a zero value. The reply echoes the rows with the count in the value word. |

`0x001ebd10` decodes `0x8c` and calls the callback at `0x001917e0` for each
row and then once with no row. The callback stores the value when the type
is 1: counter 0 into **Online** and counter 1 into **Playing**. The callback
stays installed in slot `0x24` of the table at `0x009b1248`, so the server
pushes a new `0x8c` whenever either count changes and the open menu updates
in place.

The adapter counts each logged-in player as online. A player is playing while
their last `0x08` presence word has bit `0x2` set. Match setup at
`0x00190650` sets that bit and `0x00190a68` clears it. Bit `0x1` is the
online flag set after login. Bit `0x8` follows the local voice check
`0x001975c8`, which the online frame loop at `0x001932c8` polls; the lobby
player menu offers **Request Voice Chat** only when that check passes.

## Lobby browser and membership

The PCSX2 lobby browser sends `0x64` with a four-byte selector of zero.
`0x0016a438` starts the request, `0x001eb988` decodes `0xe4`, and
`0x0016a1c8` inserts each row into the browser's groups. This is separate
from the login-time `0x41` request.

| Request and reply | Little-endian body |
| --- | --- |
| `0x64 → 0xe4` | The reply starts with a 32-bit row count. Each row has four 32-bit words (lobby ID, group ID, another group field, flags), two UTF-16LE strings (name and description), three 16-bit words (population, capacity, restriction data length), and the restriction data. |
| `0x60 → 0xe0` | Join sends a 32-bit lobby ID, a UTF-16LE password, and a 16-bit length followed by member information. The open lobby uses an empty password and the client sends 44 bytes of member information. The success reply is the request opcode byte followed by a 32-bit zero. |
| `0x63 → 0xe3` | Request is the 32-bit lobby ID. Reply starts with a 32-bit row count, followed by an eight-byte player ID, UTF-16LE player name, two 32-bit words, a 16-bit length, and the member data for each player. |
| `0x61 → 0xe0` | Empty leave request. It completes through the same acknowledgement handler as join. |
| `0xeb` push | Lobby event, decoded at `0x001ebb90`: a 32-bit event, then for event 0 (joined) one member row in the `0xe3` layout, for event 1 (left) the 64-bit player ID, and for event 2 the player ID, a 16-bit length and new member data. The lobby screen installs the join, leave and update callbacks with its `0x63` request at `0x001f0630`. The server sends events 0 and 1 to the other members. `0xe6`, `0xe7`, `0xe8` and `0xea` have empty handlers. |
| `0x65 → 0xe5` | A public chat send has 16-bit route and delivery words (0 and 1), 32-bit message kind (1), lobby ID, and recipient count (0), then a 16-bit byte length and UTF-16LE text. Delivery contains the route, kind, sender ID, UTF-16LE sender name, a 32-bit metadata word, and the length and text. Each member receives the broadcast, including the sender. |

Strings in the table include a UTF-16LE NUL terminator. The title adapter
advertises one open Public Lobby and tracks membership for authenticated
players until they leave or disconnect.

The startup handler at `0x00193af8` registers `0x00191668` for delivery.
Route 0 and kind 1 call the lobby chat renderer at `0x00169690`.
Voice invitations use separate targeted kinds on the same transport. The
lobby player action menu at `0x00167c10` exits early for the local player.

### Matchmaking discovery

The client registers a match candidate with `0x30` from `0x001ed128`. The
request has three context words, an attribute count and byte length, and typed
attributes for the host, version, rating, and match settings. `0xb0` returns
a 32-bit status and, on success, the new 64-bit match ID.

`0x33` from `0x001ed220` searches for candidates. Public modes 2 and 3 use
the version and player information, with mode 3 adding games-played and
rating filters. A successful `0xb3` reply has a status and a count whose high
bit signals the final batch. Each public row has a 24-byte header starting
with the match ID and IPv4 address, followed by four 64-bit rating and
filter values. `0x31` or disconnect removes the advertisement.

The room browser lists rooms and players. The matchmaking screen consumes
the candidate results and requests peer probes with `0x06`, a 32-bit count
followed by 64-bit match IDs. The server introduces each eligible candidate
with a `0x06` notification to the host containing its match ID and the
searcher's IPv4 address. The searcher gets `0x86` with a 64-bit match ID
and 32-bit readiness flag. This starts the direct UDP probes on port
`23658`. Private invitations use a separate path.

Two players who start Quick Match in the same second each find the other's
advertisement and both send `0x06`. In a hosted test both then withdrew and
searched again. The server accepts only the first introduction of a pair for
30 seconds and answers the reverse request with readiness 0, so the second
player stays host.

The version attribute (tag 3) comes from `0x00195c08`. Bits 0–15 hold `0x27`
and bits 16–30 hold `(int)(1.0 / frame time)`, with `0x8000000` set by
`0x001a7118`. The frame time is `1.0 / 60` from the video mode table at
`0x004d9588`, so the value records float division rounding rather than the
display: a PS2 reports 60 (`0x3c0027`) and PCSX2 reports 59 (`0x3b0027`) unless
its EE division rounding is set to Chop. The server does not filter Quick Match
on this attribute. Lobby challenges still compare it in the client
(`0x00199540`, decline reason 9).

## UDP and peer path

`0x00194f68` creates one datagram worker bound to local UDP `23658`.
`0x0050b4a0` uses explicit send-to and receive-from operations and retains the
source IPv4/port with each received datagram. `0x001f7210` wraps outbound payloads
with a four-byte datagram header:

- a 16-bit payload-length component;
- a `0x40000000` reliability/sequence flag when requested;
- a 14-bit rolling sequence value for flagged packets.

The central control stack installs callbacks at `0x0018ed40` and `0x0018edf0`.
Those callbacks serialize small UDP probes and send them to IPv4/port endpoints
provided by the control service. The gameplay-side receive callback at
`0x00190170` dispatches datagram types `0` through `10`, including endpoint
handshake, reliable traffic, game payloads, profile/VIP data, and teardown state.
These labels are architectural groupings, not yet final message names.

The likely flow is therefore:

```text
control server --TCP 3659--> account/lobby/session state
control server --endpoint data--> each client
client A <--UDP 23658 / NAT mapping--> client B
```

Whether the original backend ever relayed gameplay has not been established.
The stock client clearly has direct endpoint-aware UDP code, so a replacement
must implement peer introduction before considering a relay fallback.

## Quick Match lifecycle

| Phase | Control stream | Peer traffic and title behavior |
| --- | --- | --- |
| Find a match | `0x30 → 0xb0` advertises. `0x33 → 0xb3` returns candidates. `0x06` sends the host an introduction, and `0x86` completes the searcher’s control request. | UDP `23658` probes measure reachability and latency. The game selects a reachable candidate and exchanges its opening peer handshake. |
| Enter gameplay | Each client sends `0x31` to withdraw its advertisement. The next `0x40` subtype 5 clears its search state. | `0x001ed520` supplies a null completion callback for this `0x40` call. |
| Register gameplay | `0x53` sends the match ID, a duration field, and the local participant. `0x55` subtype 2 sends corresponding match and participant data with a UTF-16LE name. | `0x001962e8` sends both at entry to state 4 in `0x001943f8`. Neither blocks gameplay. |
| Play | `0x7e → 0xfe` keeps the TCP session open. `0x08` and `0x09` update status without a reply. `0x08` bit `0x2` marks a player in a match. | `0x00190170` handles peer datagrams, including session state, gameplay, and teardown. The LAN server trace contains TCP control messages. |
| End a match or disconnect | `0x54 → 0xd4` clears the unregister callback. `0x55` subtype 3 → `0x56` subtype 3 completes match reporting. | `0x00483108` submits a report on both completion and interruption. The interrupted LAN match produced a 20-byte `0x54` and a 42-byte `0x55` from each client. It had no `0x51` record update. |
| Send V.I.P. profile | `0x4a → 0xca` accepts one full profile. On subsequent login `0x4c → 0xcc` retrieves the saved copy in chunks. | `0x00190a68` can invoke `0x001a8a60` during teardown, which sends profile data via `0x001f0458`. |

The original LAN run passed the opening handshake and later entered the
interrupted-match path. Both control sessions exchanged keepalives during
that transition. The missing `0xd4` and `0x56` left the postgame callbacks
waiting.

The retail gameplay loop at `0x00132840` waits for the next peer input frame
through `0x00130968`. When peer input stalls, `0x00194948` displays **Waiting
For Opponent**, counts down 20 seconds (10 in state 6), and tracks repeated
and cumulative waits. Exceeding its thresholds can enter `0x0018ff70` or
`0x00194d40`, then ranked teardown at `0x001963b8`. This path can begin
before either postgame request and while TCP keepalives continue. The exact
trigger in the original run remains unobserved because the trace captured
control traffic only.

`0x001ef858` drives the `0x7e` keepalive and polls status for `0x08` and
`0x09`. The apparent 1,800-second match refresh from `0x001932c8` calls the
empty stub at `0x001f7de0` in this build.

The Go adapter now sends an empty `0xd4` and a four-byte little-endian
subtype `3` in `0x56`. The client dispatches `0xd4` at `0x001ea618` and
`0x56` at `0x001eca08`. An isolated TCP test fed the actual server replies
through those retail functions and saw both callbacks fire. These replies
complete the UI flow. Ranked record storage uses matching reports from both clients and separate player
snapshots. [Stats and rankings](stats-rankings.md)

The V.I.P. write is `u32 0x10000`, ASCII `VIP` and a NUL, `u32 0x8078`, then
the `0x8078` profile bytes. It exceeds the retail client’s `0x5400` inbound
frame buffer. The Go server accepts client payloads up to `0xf000`, matching
the allocation used by `0x001f0458`, and continues to cap replies at `0x5400`
bytes including the header. It stores the profile under the authenticated
account and title in PostgreSQL. The existing download falls back to a fresh
profile when the account has no saved data. The upload and subsequent
download were verified across a restart of an isolated PostgreSQL-backed
Go listener.

## Feature surface visible in the retail client

The executable contains active UI and network paths for:

- existing-account sign-in and new-account creation;
- online news, roster and skin-package downloads;
- lobby browsing, lobby membership and user lists;
- ranked challenges, quick match and private matches;
- leaderboards, user statistics, rank and last-online state;
- online VIP/profile upload and retrieval;
- leagues, schedules and team lineups;
- match start, rematch, close and disconnect handling.

Presence of a menu string alone is not proof that the final shipped server
enabled every feature. Each family needs a caller-to-codec map and trace.

## Evidence inventory

| Evidence | Result |
| --- | --- |
| Disc volume | `NBA2K12`, Take-Two Interactive, August 2011 |
| Main executable | 12,153,860-byte stripped MIPS/Emotion Engine ELF |
| Bootstrap host | `nba2k9.games.2ksports.com` (UTF-16 literal) |
| Control port | TCP `3659` |
| Title ID in frame | `21950` / `0x55be` |
| Peer socket | UDP local `23658` / `0x5c6a` |
| Control framing | 8-byte header plus typed payload |
| Datagram framing | 4-byte header plus payload, optional sequence bit |

Decompiler types are approximate. The checked-in conclusions use call structure,
constants, and data flow rather than inferred C types alone.

## Protocol notes and verification

- [Simulation map](sim-map.md) traces one in-game frame to the gameplay world update and ranks its subsystems, float decisions and RNG draws.
- [Gameplay lockstep](lockstep.md) covers the input record, kind 4 datagrams, input delay, and desync detection.
- [NAT and relay](nat-relay.md) covers stock endpoint proof, a forced-relay test, and candidate ordering for adaptive mode.
- [Stats and rankings](stats-rankings.md) covers match reports, player record writes, ranking reads, and the PostgreSQL design.
- [Lobby challenges](lobby-challenges.md) covers probe registration, player lookup, and challenge offers, accepts, declines, and cancels.
- [Friends and social](friends-social.md) covers the login roster, friend requests, presence, mutes, and targeted voice signaling.
- [PCSX2 testing](testing.md) covers two-client match setup and the postgame calls to check.
