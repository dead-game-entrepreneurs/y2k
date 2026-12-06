# NBA 2K12 PS2 NAT and relay

## Verified retail behavior

Quick Match has two transports. TCP `3659` publishes and searches for games and introduces peers. The clients use UDP `23658` for their own probes and gameplay. The two-PC LAN trace shows `0x30` and `0x33`, a 64-byte `0xb3` with one candidate, then `0x06` from the searcher, `0x86` to the searcher, and `0x06` to the host. Both clients then withdrew their advertisements with `0x31` and entered the game. This confirms the LAN path through the stock clients. The match ran with a TCP-only server and both PCs on one LAN. The local control trace starts at 20:00:14 in `work/nba2k12/server.log`. [Match adapter](../../../internal/games/nba2k12/match.go)

| Message | Wire and client behavior |
| --- | --- |
| TCP search reply `0xb3` | Each public row has a 24-byte header beginning with a little-endian `u64` advertisement ID and four IPv4 address bytes, then four little-endian `u64` attributes. `0x001f6878` initializes the candidate port to `23658`. |
| TCP host notice `0x06` | `u64` host advertisement ID and four IPv4 bytes for the searcher. `0x001ea268` and `0x001f65c8` check the host's current advertisement, then send UDP kind 2 to the supplied IPv4 at `23658` with nonce zero. |
| TCP searcher reply `0x86` | `u64` candidate ID and `u32` readiness. `0x001f6658` enables that candidate for up to ten probe sends when ready. A zero flag completes it as unavailable. |
| UDP probe kinds 1 and 2 | Exact 29-byte frame `u32le(27), u8(kind), u64le(sender player ID), u64le(advertisement ID), u64le(probe timestamp)`. Kind 1 is emitted by `0x001f63e8` through `0x0018ed40`. The receiver checks its own advertisement ID at `0x001f66d0` and returns kind 2 through `0x0018edf0`, echoing the last 16 bytes. |
| UDP kind 2 processing | `0x001f6760` matches both the candidate ID and source IPv4, remembers the returned source port, and counts the latency sample when the timestamp is nonzero. A nonce-zero punch trains the candidate probe port but contributes no latency sample. |
| Selected-game UDP | `0x00196bf0` initializes the gameplay port back to `23658` from the selected candidate IPv4. In an eligible handshake state `0x00190170` kind 0 adopts the packet's source IPv4 and port. Gameplay kind 4 checks that IPv4 and can refresh the port. |

An offline harness ran the retail callbacks and verified the 29-byte nonce echo, wrong-ID rejection, source IPv4 matching, and learned source port. It also ran the real `0xb3` parser and `0x001a4720` selection with two rows and controlled RTT summaries. The client picked the first eligible row at 170 ms even with a later 30 ms row, and picked the second row when the first had no reply or exceeded 200 ms. This validates the parser and selection behavior under those inputs. A stock-client blocked-direct relay trial remains pending.

## Forced relay (implemented)

`Y2K_RELAY=forced` enables the [relay adapter](../../../internal/games/nba2k12/relay.go).
It listens on UDP `23658` at the bind address and needs that port open. The
server gives every client the relay's IPv4 (`Y2K_RELAY_IP`, default the bind
address) wherever it would give a peer address: Quick Match `0xb3` rows, `0x06`
host notices, private match rows and lobby `0xb6` records. Both clients then
send their stock datagrams to the relay.

- Each introduction links the two players: a Quick Match `0x06`, a private
  match search, a lobby probe or an accepted challenge. A player can hold up
  to 16 links, so a searcher can probe every candidate and lobby members can
  be introduced to each other. Separate pairs play side by side.
- Every peer address a relayed client holds is the same relay IPv4, and only
  probes name their target (the armed ID in kind 1). Kind 0 handshakes, kind 7
  session data, kind 8 voice, kind 4 input and acknowledgements follow the
  player's selected link: the one the server locked (an accepted challenge, a
  private match search or an accepted voice request), the one non-probe data
  already crossed, or otherwise the one candidate whose probes the relay
  answers. Answering a single candidate means the client can only pick the
  link its data will follow. Data for a player locked to another link is
  dropped, so a candidate the client did not pick cannot reach it. A new
  introduction releases a selection that has been quiet for 5 seconds.
- `0x00190170` reads a `u64` sender player ID after the kind byte for every kind
  except gameplay input (kind 4). The relay accepts a source address for a
  player only when that ID belongs to a current pairing and the source IPv4
  equals the player's authenticated TCP address. Header-only acknowledgements
  (bit 31) and kind 4 follow the learned addresses.
- Datagrams are forwarded unchanged from the relay's port `23658`, which the
  clients expect as the peer port. Advertisement IDs, sender IDs and gameplay
  payloads pass through.
- The relay answers kind 1 probes itself once the partner's endpoint is
  known, echoing the advertisement ID and timestamp in kind 2 with the
  partner's player ID. `0x001a4720` drops candidates whose probe round trip
  exceeds 200 ms, and a relayed probe would cross both players' paths. In the
  first hosted test the paths were 106 ms and 221 ms, so both clients
  rejected each other.
- When the relay proves an endpoint, it sends that client a kind 1 probe for
  each ID its responder may be armed with: the Quick Match advertisement ID
  and the lobby probe ID from `0x35`. The responder (`0x001f66d0`) echoes the
  tagged timestamp, which gives the UDP round trip to the relay. Probe answers
  then advance the echoed timestamp by 75% of that round trip, in the title's
  9.216 MHz ticks. A zero timestamp, which marks a punch, is unchanged, and
  nothing is credited before a measurement. An earlier version used the TCP
  round trip, which read 601 ms for a PS2 whose ping was 221 ms and pushed the
  timestamp past the reply.
- A link with no forwarded datagram for 60 seconds is removed, and a
  disconnect removes the player's links at once. Each endpoint may send 400
  datagrams a second (burst 800); gameplay uses about 60 and voice about 17.
  The relay tracks at most 4,096 players and logs `relay stats` every five
  minutes with forwarded, answered and dropped counts.
- The relay parses kind 4 input the way `0x00130738` does: the first frame's
  low seven bits, then records of `5 + 6 × max(1, popcount(pad mask))` bytes
  plus a timing byte when bit 5 is set. It pairs both players' markers by
  frame and logs `relay desync` at the first checked frame that differs,
  `relay sync markers agree again` after 64 agreeing frames, a summary every
  900 compared frames and `relay match ended` with totals.
- `Y2K_RELAY_SYNC=mask` zeroes the markers in forwarded records. `0x0012fdc0`
  skips zero markers, so neither client ends the match on a desync. The relay
  still records the real markers, which shows whether a divergence persists.
- `Y2K_RELAY_CAPTURE_DIR` receives `relay-<time>-<players>-frames.csv` (both
  markers per frame) and `-datagrams.ndjson` (every forwarded datagram, before
  masking, with millisecond offsets) for each match. The server
  logs `relay pair`, `relay endpoint` and `relay pair closed` with datagram
  counts.

A source is trusted when its datagram carries a linked player's ID and comes
from that player's authenticated TCP address; the relay does not issue its
own nonce challenge. One relay IPv4 cannot give a client two gameplay peers at
once, because the client sees every relayed peer at the same address.

## Adaptive relay (implemented)

`Y2K_RELAY=adaptive` introduces players with each other's own addresses and
relays a pair only after a direct attempt fails:

- Players behind one public address get each other's LAN address when both
  reported distinct private LAN addresses at login, as real consoles do.
  Emulators in sockets mode report the virtual address of their own network
  (`192.0.2.100` in PCSX2 and ARMSX2), so such pairs are relayed at once
  instead of relying on the router's hairpin NAT.
- Quick Match introductions, private match searches and accepted challenges
  record a direct attempt for both players.
- If either player searches (`0x33`) or sends a challenge again between 3 and
  90 seconds later without having set the in-match presence bit (`0x08` bit
  `0x2`), the attempt failed. The pair is relayed for an hour, and every
  address the server gives either of them for the other is the relay's.
- A player who fails with two different opponents is relayed with everyone
  for an hour.
- Setting the in-match bit clears the pending attempt.

The first attempt between players whose direct path is blocked fails, and the
client's next search reaches the opponent through the relay.

## First relay slice

Use an opt-in forced relay in a test instance, then add adaptive mode after a full match passes. A reachable relay IPv4 must accept UDP `23658`. The checked control messages supply IPv4 only, and the first selected-game datagram uses the fixed destination port. Reuse the service boundary, authenticated pair leases, bounded buffers and rates, forwarding metrics, and disconnect drain from Quetzal and AngelWare. Adapt endpoint proof and port allocation to the retail protocol. See Quetzal’s `docs/architecture.md` connectivity section and AngelWare’s `internal/connectivity/stun/adaptive.go`.

1. For forced mode, substitute the relay IPv4 in the host's `0xb3` candidate and the searcher's address in the host `0x06` notice. Keep the real host advertisement ID. Admit the exact authenticated searcher and host sessions when the searcher requests that candidate in `0x06`. Both clients will send native UDP to the relay from their gameplay sockets.
2. Match initial kind 1 or 2 packets to the pending pair by expected role, player and advertisement IDs, and the authenticated TCP peer IPv4. Treat that datagram's source tuple as provisional. Send a rate-limited native kind 1 challenge from the same listener with the receiver's current advertisement ID and a random `u64` nonce. Confirm the exact source IPv4 and port only after the kind 2 response echoes that nonce with the expected player and advertisement IDs. Each stock Quick Match participant has an advertisement before introduction.
3. Reserve one pending or active relay pairing per authenticated session for the first implementation. Require distinct source tuples for the two participants. Once both endpoints are proved, forward each packet from the advertised listener, preserving sender ID, game payload, ACKs, and sequencing. Retain proven pair state when play withdraws both advertisements via `0x31`. Use a bounded postgame drain, idle expiry, and session-generation cleanup. Check source tuple on each datagram. Forward only between the two proved endpoints.
4. Run two stock clients with direct UDP blocked in an isolated network. Verify both mappings, kind 0 gameplay handshake, selection/team exchange, sustained gameplay and teardown traffic. Then run distinct and shared public IP NAT configurations and verify the direct mode with forwarding disabled. Record success using gameplay packet counts and both clients reaching the court.

## Adaptive experiment considered before

Offer a direct row followed by a relay row for the same host. Give the relay row a separate temporary advertisement ID scoped to this searcher and host generations, keep its filters identical, and respect the retail 25-row storage limit. `0x001f6658` updates only the first entry for an ID, so duplicating the real advertisement ID cannot make two independently selectable candidates. Keep direct introduction immediate, and delay readiness of the relay row by a short measured direct window. Use the stock match-start frames as confirmation that a pairing moved into play separately from TCP keepalive.

The host still needs its real advertisement ID in `0x06` and incoming kind 1 packets. For the relay row, translate only the ID in kind 1 from the temporary ID to the host's real ID on the way to the host, then translate the echoed ID back to the temporary ID in kind 2 on the way to the searcher. Preserve the players’ IDs and gameplay data. Relaying the first eligible kind 0 after proof selects the gameplay route. The client does not expose a verified safe route switch once gameplay is established. If stock testing shows the relay row loses its state or racing introductions choose conflicting peers, keep forced relay available and test relay on a fresh search after a failed direct attempt.
