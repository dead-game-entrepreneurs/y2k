# NBA 2K12 on PCSX2

Use the US PS2 disc (`SLUS-219.50`) with a working PS2 network profile and DNAS route. The game runs DNAS before it looks up the 2K hostname.

## Server

Start the [PostgreSQL-backed server](../../../README.md#running-the-server) on TCP 3659.
Create a different account on each client with the in-game form. The server
stores the account name, permanent player ID, and the title's password verifier
in PostgreSQL. Use a password unique to this test server.

To import existing local test profiles, set `Y2K_TEST_ACCOUNT` and
`Y2K_TEST_PASSWORD` for the first profile and `Y2K_PEER_ACCOUNT` and
`Y2K_PEER_PASSWORD` for the second. Startup adds missing seeds with IDs 1 and
2. Accounts created in the game get their own IDs. The V.I.P. download returns
the signed-in player’s saved profile if present and a fresh one otherwise.

## PCSX2

1. Open NBA 2K12's game properties and enable the network adapter with the **Sockets** device type and your LAN adapter.
2. Under the network adapter's **Hosts** list, enable an entry for `nba2k9.games.2ksports.com` pointing at the server's LAN IPv4. If you use a manual DNS server, add the equivalent A record there. The [revive-dns example](../../../configs/nba2k12.dns.yaml) shows the exact name.
3. Boot the disc and open **Online**. After DNAS succeeds, fill out the new account form with an unused username. Use **Existing Account** for later sign-ins.
4. Watch the server terminal. The existing-account path logs the `0x01` request, `0x83` challenge, `0x03` proof, and accepted account result. The form uses `0x02` and `0x82`. Startup should show `0x22` → `0xa2` and the V.I.P. `0x4c` request followed by a series of `0xcc` chunks.
5. After V.I.P., look for three `0x50` → `0xd0` record reads, the `0x0f` → `0x8e` rating lookup, and the `0x52` → `0xd2` top-five query when the client selects that path. A fresh account starts with zero record values and no rated matches.

See the [PCSX2 network settings source](https://github.com/PCSX2/pcsx2/blob/master/pcsx2-qt/Settings/DEV9SettingsWidget.cpp) for the host-entry controls.

## Interpreting the result

| Observation | Check |
| --- | --- |
| DNAS error and no TCP connection | Check the separate DNAS setup and record the on-screen error code. |
| DNAS succeeds but the listener sees no connection | Check the hostname override, LAN address, and reachability of TCP 3659. |
| Listener connects but sees no decoded request | Record the on-screen message and the server's connection/close lines. |
| Account accepted and a menu stalls | Record the last logged opcode and the menu name. |

The lobby browser should show **Public Lobby**. Join it and look for the
`0x60 → 0xe0` acknowledgement and the `0x63 → 0xe3` roster. Use separate
accounts to test matchmaking discovery, since public searches exclude the
requesting account. Look for `0x30 → 0xb0` when a candidate publishes and
`0x33 → 0xb3` when the other account searches. A candidate leads to a
`0x06` introduction to the host and a `0x86` response to the searcher.
The PCs then probe each other directly on UDP `23658`. Logs show opcode,
title, and payload size.

## Quick Match teardown

1. Play a Quick Match with two accounts and record whether it finishes or drops
   out early. For an interruption, note which client first displays **Waiting
   For Opponent** or a network error and the approximate game clock. On a
   participating PC, capture timestamps, UDP endpoint pairs, lengths, and the
   first six UDP payload bytes on port `23658`. A four-byte peer ACK sets bit 31
   of the little-endian header. For a gameplay message with byte 4 equal to 4,
   byte 5 carries the input frame index in its low seven bits. Compare index
   progression in both directions with the timestamp of the first TCP `0x54`.
2. Look for `0x54 → 0xd4`, `0x55` subtype 3 → `0x56`, and then `0x4a → 0xca`
   if the client uploads its V.I.P. profile. These calls complete the retail
   postgame screens. For a complete ranked game look for `0x51 → 0xd1` when the
   client submits its record snapshot, plus `ranked result finalized` in the log.
3. Sign in again and check the V.I.P. profile. A saved upload should come back
   in the `0x4c → 0xcc` download.

## Lobby challenge

1. Join **Public Lobby** on both PCs. Each join should log `0x35`.
2. On one PC, select the other player. Look for `0x36 → 0xb6`, then `0x06`
   and `0x86`, and a `0x06` notice on the other player's connection.
3. Choose **Send Custom Challenge**. The challenger sends `0x65` and the other
   player receives `0xe5`. Accept it. The accepting PC sends `0x36` again and
   then `0x65`. The challenger receives a `0x06` notice and `0xe5`.
4. Check that both PCs load the match. Repeat with a decline and with the
   challenger cancelling.

See [Lobby challenges](lobby-challenges.md) for the message layouts.

## Rankings and Friends

1. Finish a ranked Quick Match on both PCs. Then open Player Card, 2K Rating,
   and Top Five. Check one win and one loss across the two accounts. A fresh
   account or a match that ended early may still show empty standings.
2. In Friends, add the other account by name. Accept on the other PC and check
   that both rosters update. Sign out and back in to check the saved roster and
   online status.
3. To test a private game, send a game invite from Friends and accept it on
   the other PC. The accepted invite should lead to a mode-1 search for the
   private match.
4. Join the same lobby, select the other player, and send a voice request.
   Check the offer and answer on both screens before testing peer audio.

## Friend Message

1. Sign the recipient out while leaving the sender online. Compose a Friend
   Message on the sender, then check for `0x10 → 0x90`.
2. Sign the recipient back in and check the friend’s **View Messages** menu.
   The login `0x12 → 0x92` should show the message as unread.
3. Open the message to check its subject and text through `0x11 → 0x91`.
   Sign in again to confirm the message stays in the inbox as read.
