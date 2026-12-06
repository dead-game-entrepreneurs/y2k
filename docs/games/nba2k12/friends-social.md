# NBA 2K12 PS2 friends and social

The US retail client at `SLUS_219.50` keeps a friend roster in memory. The server sends the initial roster as part of sign-in and pushes changes over the same TCP control connection. Entering the Friends menu reads the local roster. `0x00158e88` calls `0x001f4190` and `0x001edcc0`, which returns ready without making another request. The server loads the roster for the signed-in account from PostgreSQL.

All fields below are little-endian. `utf16z` means a NUL-terminated UTF-16LE string.

| Request or push | Body and evidence |
| --- | --- |
| `0x41 → 0xc1` | Empty request after successful login or registration. Reply starts with `u32 count`. Each row is `u64 player ID`, `char[16]` NUL-padded account name, `u32 flags`, `u16 title ID`, `u64 presence value`, `u16 attachment size`, and attachment bytes. The initial request at `0x001e9e10` clears the local count before sending. The reader at `0x001ea618` appends rows. Keep the full roster at or below 100 entries and send a zero attachment length until the attachment path is verified. |
| `0xc2` push | `u64 player ID`, `utf16z name`, `u32 flags`. The client appends a row and sets the incoming-request indicator for flag `0x200000`. Send this once per new row. |
| `0xc3` push | `u64 player ID`, `u32 presence flags`, `u16 title ID`, `u64 presence value`, `u16 attachment size`, and attachment bytes. `0x001ea030` updates an existing row and retains its high relationship flags. `0x001ea370` uses bit `0x01` for online sorting. Use zero title ID offline and the active title ID online. An active game invitation sets the presence value to the private advertisement ID for its recipient. Ordinary presence uses zero. |
| `0x40` relationship request | `u32 action`, `u64 target player ID`. `0x001eb270` sends the frame with flag `2`. Action `0` proposes from the lobby (`0x001eddd8`), `1` declines (`0x001edf70`), `2` accepts (`0x001edfd0`), `7` cancels a proposal or removes a friend (`0x001edf28`), and `8` blocks the requester (`0x001edec8`). These writers pass a null callback. |
| `0x40` relationship push | `u32 action`, `u64 affected player ID`. `0x001ea0e0` removes the row for actions `1`, `7`, and `8`, and clears outgoing-pending flag `0x100000` for action `2`. The accepting client clears its own incoming-pending flag `0x200000` when it sends the acceptance. |
| `0x40` action `9` by name | `u32 9`, `u64 zero`, `utf16z account name`. The writer at `0x001ede00` installs the callback used by `0x00158030`. Reply with `0xc0` and `u32 status`. Status zero completes the dialog, and a nonzero status can be followed by a `utf16z` error message. Resolve the name from the title's account store and route the request through the same proposal transaction. |
| `0x2f → 0xaf` voice mute list | Empty request at login. `0x001ea2e8` reads `u32 count` followed by that many `u64 player ID` values. The mute and unmute writers at `0x001ef420` and `0x001ef510` send `0x2d` and `0x2e` with one `u64 player ID`, update the local list immediately, and wait for no reply. Limit the mute list to 100 entries. The separate friend block action is `0x40` action `8`. |

A pending proposal appears as `0x100000` for its sender and `0x200000` for the recipient. An accepted friend has neither bit set. Push `0xc2` to each online side of a new proposal. On accept, commit the relationship and send the original sender `0x40` action `2` with the recipient's ID. On decline, cancel, remove, or block, persist the transition before sending the appropriate remove event to the other side. The `0xc1` snapshot restores missed changes at the next login.

Native parser tests ran the original dispatcher with fixtures for the roster, incoming requests, acceptance, removal, presence, voice mutes, and a 160-byte voice offer. The harness adapted Emotion Engine register saves for Unicorn and stubbed roster sorting and peer teardown. It exercised the decoders and callback data without exercising the complete PCSX2 menu or audio flow.

## Voice invitations and public chat

The stock writer at `0x001f0948` emits `0x65` as `u16 route`, `u16 delivery`, `u32 kind`, a `u32 lobby ID` if route is 0, `u32 recipient count`, one `u64 player ID` per recipient, and `u16 body size` followed by the body. Text chat uses route 0, delivery 1, kind 1, and zero recipients. Outgoing voice invitations use delivery 0 and exactly one recipient. Route 0 is the lobby path and route 1 is the Friends path.

| Voice kind | Body and retail writer |
| --- | --- |
| `6` request | Exactly `0xa0` bytes of NBA player data, produced by `0x001a92c0` from `0x001974b8`. It contains the sender's player ID at offset `0x68`. `0x001a9818` uses that ID in the incoming lobby request queue. |
| `7` accept | Empty, from `0x001a9230`. |
| `8` decline | Empty, from `0x001a91c8`. |
| `9` revoke | Empty, from `0x001a9158`. The client may send both routes on this action. |

Send `0xe5` only to the addressed player for targeted delivery. Encode `u16 route`, `u32 kind`, `u64 authenticated sender ID`, `utf16z sender name`, `u32 metadata` zero, `u16 body size`, and the body. `0x001ebaa8` reads it and `0x00191668` dispatches to the route-specific callbacks. For route 0, verify both players' current membership in the named lobby. For route 1, use the authenticated session registry and the accepted relationship. Validate the embedded kind-6 sender ID, enforce exact sizes, reject self-targets and blocked pairs, and track short-lived offers so accept, decline, and revoke can resolve only the corresponding request. The PCSX2 test can verify peer audio after both screens receive the offer and answer.

The existing trace has one member in the lobby during the early test. The later `0x65` at `work/nba2k12/server.log:885` passed the public-text-only handler. The UI at `0x00167c10` and `0x00164840` returns immediately for a local-player selection. Reproduce voice with both PCs in the same lobby and select the remote player's row before checking for kind 6 on the trace.

## Friend game invitations and presence

“Send Game Invite” uses `0x0019ac20 → 0x0019b928 → 0x001f4030 → 0x001ee0f0`, which sends `0x40` action `3` with the selected friend's ID. The peer receives `0x40` action `3` with the inviter's ID, setting the invite flag `0x20000`. Decline sends action `4` and accept sends action `6`. The recipient-side dispatcher at `0x001ea0e0` applies decline/accept flags `0x80000` and `0x40000` on the inviter's record. The accepting client reads the inviter’s private match ID from `0xc3` through
`0x001edd90`. It then sends a mode-1 `0x33` lookup. After acceptance, the server
returns only the invited match and its `0xb0` bytes of options. The client takes
the IPv4 endpoint from the reply and starts its direct UDP handshake.
Action `5` cancels an invitation when it names a recipient. The zero-target
form handles matchmaking cleanup.

Generic presence flags arrive in `0x08` (`u32 flags`) and status data in `0x09` (`u16 size`, bytes), written by `0x001eb6d8`. `0x001ea618` sets flag `1` through `0x001f11e8` after successful login. Match setup at `0x00190650` sets flag `2` and `0x00190a68` clears it; the server counts it for the menu's **Playing** total ([player counts](network-flow.md#online-menu-player-counts)). Flag `8` follows the local voice check `0x001975c8`. The MVP can derive the online bit from authenticated sessions and push it before exposing other presence bits or status data. The eight-byte `0x35` seen on lobby entry comes from `0x001ed5f8` and has no registered completion callback. It is not needed to load the friend roster.

## Server behavior

PostgreSQL stores friend requests, accepted friendships, directional blocks,
and permanent voice mutes by title and account. The server sends roster and
presence updates over the existing control connection. Lobby and Friends
voice offers expire and resolve only for the intended pair. Game invitations
grant access to a single private advertisement after acceptance.

Encrypted two-client testing covered add by name, acceptance, presence on
disconnect, private match lookup, voice offer and answer on both routes,
restart persistence, and blocked requests. The retail decoders accepted the
roster and private match response.

## Friend messages

The Friend Message composer sends `0x10` with a recipient count and account
IDs, text message kind, reference, flags, content size, a client completion
cookie, and tagged content. Subject and text are UTF-16LE tags `0x0602`
and `0x06c4`. The server commits the message to PostgreSQL before returning
`0x90` with the original cookie and the new message ID.

The empty login request `0x12` returns inbox headers as `0x92`. Bit `0x10`
indicates a read message. The server pushes new headers on the same channel
to clients that already loaded their inbox. The recipient opens a message
with `0x11`, which returns the subject and text in `0x91` and persists the
read state. The recipient can delete a message with `0x13`, and the block action
also rejects future messages from the sender. Each inbox holds up to 125
messages, matching the retail inbox cache.

Two-client testing verified that a message sent to a signed-out friend
survived a server restart and appeared unread at login. Opening the message
preserved its read state across a second restart. Retail callback tests
loaded the unread inbox row, cleared the sender’s wait, and decoded the
stored subject and text.

