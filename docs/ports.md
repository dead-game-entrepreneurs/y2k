# Ports

The game ports are the ones the retail client has built in and cannot be
renumbered for a stock client. The HTTP and PostgreSQL ports are Y2K's own
choices, kept clear of the game ports and of the operator's other services.

| Port | Protocol | Use | Setting |
| --- | --- | --- | --- |
| 3659 | TCP | NBA 2K12 accounts, lobbies, matchmaking, friends and statistics (Visual Concepts framing) | `Y2K_PORT` (stock clients need 3659) |
| 23658 | UDP | NBA 2K12 peer-to-peer gameplay, and the relay when `Y2K_RELAY` is `forced` or `adaptive` | fixed |
| 18110 | TCP, loopback | HTTP: `/healthz` and the public stats document `/api/v1/stats` ([stats API](stats-api.md)). Do not publish it through a public web server location | `Y2K_HTTP_BIND`, `Y2K_HTTP_PORT` (`0` turns it off) |
| 55437 | TCP, loopback | Bundled PostgreSQL (Compose `postgres` profile) | `Y2K_PG_PORT` |

`scripts/compose-smoke` uses its own ports (55737, 55738, 18737 and 13737 by
default) so it can run beside a local stack.

## Other services on the same host

Known neighbours from the operator's other projects (defaults): Tubisoft uses
TCP and UDP 30000-30099, UDP 32000-32599, TCP 18080 and 8081 and PostgreSQL
55440; Quetzal TCP 8082 and PostgreSQL 55441; AngelWare 3074, 3075, 2273-2274,
a relay pool at 20000-20199, TCP 18100 and PostgreSQL 55433; Rei Nation
3658-3659, 9999, 18040-18073, a relay pool at 20000-20255, health 8086 and PostgreSQL 55434;
Sol health 18090 and PostgreSQL 55442; the shared revival-postgres server
55430.

Rei Nation's 3659 is UDP (NASCAR's race relay), so it does not collide with
Y2K's TCP 3659. Y2K's PostgreSQL default was 55434 until it collided with Rei
Nation's; it is now 55437.
