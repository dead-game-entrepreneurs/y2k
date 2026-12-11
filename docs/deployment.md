# Deployment

Y2K runs with Docker Compose: the `y2k` service on the host network and, by
default, a bundled PostgreSQL 18 container. The README's
[Running the server](../README.md#running-the-server) covers a first start.
This page covers the database modes, upgrades, backups and restores.
[Ports](ports.md) lists every port the stack opens.

## Bundled PostgreSQL (default)

`.env.example` sets `COMPOSE_PROFILES=postgres`, which starts the bundled
`postgres` service. It listens only on `127.0.0.1:${Y2K_PG_PORT}` (default
55437), keeps its data in the `postgres` Compose volume and creates the `y2k`
role and database with `Y2K_POSTGRES_PASSWORD`. Y2K connects with
`postgres://y2k@127.0.0.1:${Y2K_PG_PORT}/y2k?sslmode=disable` and reads the
password from `PGPASSWORD`, so it never appears in the URL.

### Upgrading an existing install

Before this change, the bundled database ran without a profile. An existing
`.env` without a `COMPOSE_PROFILES` line now leaves the `postgres` service out
of the project. A running database container keeps running and Y2K still
reaches it, but `docker compose exec postgres`, `ps` and `down` no longer see
it. Add this line to `.env` before upgrading:

```sh
COMPOSE_PROFILES=postgres
```

The default PostgreSQL port moved from 55434, which Rei Nation also uses, to
55437. An install that relied on the old default and wants to keep its port
sets `Y2K_PG_PORT=55434` in `.env`.

## Using an external PostgreSQL

Y2K can use a database on another PostgreSQL server instead, such as the
shared `revival-postgres` server (revival-infra `apps/postgres/`), which hosts
one database and login role per service. Y2K needs a role that owns its own
database; it never needs a superuser. Schema migrations run at startup and
record themselves in that database's `schema_migrations` table.

1. Create the role and database on the server. On revival-postgres, use its
   role script with the name `y2k`.
2. In `.env`, turn off the bundled database and point Y2K at the server:

   ```sh
   COMPOSE_PROFILES=
   Y2K_DATABASE_URL=postgres://y2k@127.0.0.1:55430/y2k?sslmode=disable
   Y2K_POSTGRES_PASSWORD=<the y2k role's password>
   ```

   Leave the password out of the URL. `Y2K_POSTGRES_PASSWORD` reaches Y2K and
   `pg-client` as `PGPASSWORD`. The `y2k` service uses host networking, so
   `127.0.0.1` is the Docker host.
3. Start the stack with `docker compose up -d --build --wait`.

To move an existing bundled database, stop Y2K, take a [backup](#backups),
switch `.env`, [restore](#restoring-an-external-database) into the empty
external database, then start Y2K. The `postgres` volume stays until you
remove it.

`scripts/compose-smoke` starts the stack in both modes, takes a backup and
restores it; CI runs it on every push.

## Backups

The `pg-client` service is a throwaway `postgres:18` client on the host
network. It reads the same `Y2K_DATABASE_URL` and password as Y2K, so the same
command backs up either mode without installing anything on the host or
putting the password on a command line:

```sh
umask 077
docker compose run --rm --no-deps -T pg-client \
  sh -c 'exec pg_dump -d "$Y2K_DATABASE_URL" -Fc' > "y2k-$(date +%F).dump"
```

Keep dumps private: they hold accounts and password verifiers.

### Daily backups

[`deploy/backup`](../deploy/backup) runs that command from cron. Install it in
its own private directory outside the checkout, so dumps never enter the
Docker build context:

```sh
install -d -m 0700 ~/y2k-backups
install -m 0700 deploy/backup ~/y2k-backups/backup
```

Each run writes `<UTC time>/y2k.dump` next to the installed script, checks it
with `pg_restore --list`, and keeps the 14 newest. Runs never overlap, and a
failed run leaves no partial directory behind. It reads `.env` from the checkout at
`~/y2k`; set `Y2K_CHECKOUT` for another path. A file in `/etc/cron.d`
schedules it, for example `/etc/cron.d/y2k-backup` (replace `<user>` with
the checkout's owner):

```
SHELL=/bin/bash
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
47 3 * * * <user> /home/<user>/y2k-backups/backup >>/home/<user>/y2k-backups/backup.log 2>&1
```

The installed copy does not update with the checkout. After a change to
`deploy/backup`, install it again.

## Restoring

Stop Y2K first so it holds no connections, and start it again afterwards:

```sh
docker compose stop y2k
# restore with the commands for your mode below
docker compose start y2k
```

### Restoring the bundled database

Decode the whole dump first, so a missing, truncated or unreadable file stops
the chain before the database is dropped. Then recreate the database and load
the dump:

```sh
docker compose exec -T postgres pg_restore -f /dev/null < y2k.dump &&
  docker compose exec -T postgres dropdb -U y2k --force y2k &&
  docker compose exec -T postgres createdb -U y2k y2k &&
  docker compose exec -T postgres pg_restore -U y2k -d y2k --no-owner --exit-on-error < y2k.dump
```

### Restoring an external database

The service role cannot drop or create its database. Instead, the client
first decodes the whole dump to SQL, stopping if the dump is unreadable. Then
one transaction drops everything the role owns, including tables a newer
migration added, and loads the dump:

```sh
docker compose run --rm --no-deps -T pg-client sh -ec '
  sql=$(mktemp)
  pg_restore --no-owner --no-acl -f "$sql"
  psql -1 -q -o /dev/null -v ON_ERROR_STOP=1 -d "$Y2K_DATABASE_URL" \
    -c "DROP OWNED BY CURRENT_USER;" -f "$sql"' < y2k.dump
```

If any statement fails, the transaction rolls back and the database is left
as it was.
