# LENA — Backup, Restore, Retention, and Rollback

This runbook covers the production PostgreSQL database for
`lenaskitchen.app`. It is intentionally manual first: prove the commands,
then decide whether schedule automation is appropriate.

## 1. Protection model

Backups use this shape:

```text
pg_dump custom format
  -> in-memory pipe
  -> age public-key encryption
  -> lena2-YYYYMMDD-HHMMSS.dump.age
```

Properties:

- `pg_dump` uses Postgres custom format with compression.
- Backup artifact names use UTC timestamps.
- The plaintext dump is never written to the host filesystem. It exists only
  in the Docker exec/pipe channel while encryption runs.
- The age package is provisioned once into a small Docker volume without any
  database or key material mounted. Encryption and decryption then run in
  networkless, read-only containers.
- The server needs only the age **public** key.
- The age **private** key belongs offline: password manager, offline USB, or
  another protected non-server location.
- Restore drills target an isolated scratch Postgres container and volume.
  They never connect to or overwrite the live database.
- Object privileges are preserved so the `lena_app` application role keeps
  its table and sequence access after restore. PostgreSQL roles themselves
  are cluster-global and are not included in a database `pg_dump`; the
  restore tooling creates the expected application role in scratch storage
  before validating the dump.

The scripts are:

| Script | Purpose |
|---|---|
| `scripts/backup-db.sh` | create an encrypted custom-format database backup |
| `scripts/restore-db.sh` | verify a backup by restoring into isolated scratch storage |
| `scripts/prune-backups.sh` | apply backup retention |
| `scripts/test-backup-restore.sh` | end-to-end drill used locally and in CI |

## 2. One-time key generation

Generate the keypair on an operator workstation, not as a persistent VPS
secret. If `age-keygen` is installed locally:

```bash
age-keygen -o lena2-backup-key.txt
```

If it is not installed, a throwaway container can generate the file in the
current directory:

```bash
docker run --rm -v "$PWD:/out" \
  alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf \
  sh -c 'apk add --no-cache age=1.3.2-r1 >/dev/null && age-keygen -o /out/lena2-backup-key.txt'
```

The file contains a public-key comment and one `AGE-SECRET-KEY-...` line.
Extract the public key before removing the generated file:

```bash
sed -n 's/^# public key: //p' lena2-backup-key.txt > lena2-backup-public-key.txt
cat lena2-backup-public-key.txt
```

Copy the private key into offline secure storage, then remove
`lena2-backup-key.txt` from the workstation. Never commit either key file.

Put **only the public key** on the VPS, for example:

```bash
sudo install -m 0644 /dev/null /opt/lena2/backup-public-key.txt
# edit the file so it contains exactly one line:
# age1...
sudo install -d -m 0700 /opt/lena2/backups
sudo chown "$(id -u):$(id -g)" /opt/lena2/backups
```

The public key is not secret. Mode `0644` is acceptable. The backup directory
holds ciphertext but should still be operator-only because backups are high
value operational artifacts.

## 3. Take a manual backup

Run from the repository checkout on the VPS while the production `db`
container is running:

```bash
LENA_COMPOSE_PROJECT=lena2 \
LENA_BACKUP_PUBLIC_KEY_FILE=/opt/lena2/backup-public-key.txt \
LENA_BACKUP_DIR=/opt/lena2/backups \
  bash scripts/backup-db.sh
```

`LENA_COMPOSE_PROJECT` must match the Compose project used to start the
deployment. The production commands in this repository use `-p lena2`, so the
value above is correct for the standard VPS shape. If a drill uses a different
project, change it. The database container can also be named directly:

```bash
LENA_DB_CONTAINER=<container-name-or-id> \
LENA_BACKUP_PUBLIC_KEY_FILE=/opt/lena2/backup-public-key.txt \
LENA_BACKUP_DIR=/opt/lena2/backups \
  bash scripts/backup-db.sh
```

A successful run ends with the ciphertext path, byte count, and SHA-256. The
artifact must start with the age header:

```bash
head -c 18 /opt/lena2/backups/lena2-*.dump.age | head -1
# expected: age-encryption.org
```

## 4. Restore drill

Restore requires the offline private key. Bring it onto the machine only for
the drill or a real recovery, use a path outside the repository, and remove
that copy afterward.

```bash
LENA_BACKUP_PRIVATE_KEY_FILE=/secure/offline/path/lena2-backup-key.txt \
  bash scripts/restore-db.sh /opt/lena2/backups/lena2-YYYYMMDD-HHMMSS.dump.age
```

The restore script:

1. starts a scratch Postgres container with `--network none` and no host
   ports;
2. creates an isolated scratch Docker volume;
3. creates the expected `lena_app` role so dumped grants resolve;
4. decrypts the artifact in memory;
5. restores with `pg_restore`;
6. verifies a clean `schema_migrations` row;
7. prints representative row counts for identity, inventory, recipes, and
   meal plans;
8. removes the scratch container and volume unless told otherwise.

For a drill with known fixture data, require an exact boolean check:

```bash
LENA_BACKUP_PRIVATE_KEY_FILE=/secure/offline/path/lena2-backup-key.txt \
LENA_RESTORE_VERIFY_SQL="SELECT count(*) = 1 FROM identity.users WHERE email = 'drill@example.invalid'" \
  bash scripts/restore-db.sh /opt/lena2/backups/lena2-YYYYMMDD-HHMMSS.dump.age
```

To keep the networkless scratch database for manual inspection:

```bash
LENA_BACKUP_PRIVATE_KEY_FILE=/secure/offline/path/lena2-backup-key.txt \
LENA_RESTORE_KEEP_SCRATCH=1 \
  bash scripts/restore-db.sh /opt/lena2/backups/lena2-YYYYMMDD-HHMMSS.dump.age
```

The script prints the exact `docker rm` and `docker volume rm` cleanup
command for that mode.

## 5. Retention

Retention policy:

- newest artifact for each UTC date in the 7-day daily window — the
  current date plus the preceding six dates;
- newest artifact taken on the first day of each UTC month in the 12-month
  monthly window — the current month plus the preceding eleven months;
- future-dated or unparsable filenames are kept and reported for manual
  review rather than automatically deleted;
- everything else in the explicit backup directory matching
  `lena2-*.dump.age` is deleted.

With one backup per day, the steady state is at most 7 daily plus 12 monthly
artifacts. A first-of-month backup can count toward both windows while it is
still inside the daily window, so the total can be lower, never higher.

Preview first:

```bash
LENA_BACKUP_DIR=/opt/lena2/backups DRY_RUN=1 \
  bash scripts/prune-backups.sh
```

Apply:

```bash
LENA_BACKUP_DIR=/opt/lena2/backups \
  bash scripts/prune-backups.sh
```

Do not enable a schedule until at least one manual backup and one isolated
restore drill have succeeded. After that proof exists, an `/etc/crontab`-style
entry can chain backup and pruning, for example:

```cron
17 4 * * * lena cd /opt/lena2/app && LENA_COMPOSE_PROJECT=lena2 LENA_BACKUP_PUBLIC_KEY_FILE=/opt/lena2/backup-public-key.txt LENA_BACKUP_DIR=/opt/lena2/backups bash scripts/backup-db.sh >> /opt/lena2/backups/backup.log 2>&1 && LENA_BACKUP_DIR=/opt/lena2/backups bash scripts/prune-backups.sh >> /opt/lena2/backups/backup.log 2>&1
```

Adjust the working directory and user to the real VPS checkout. Scheduling is
an operator decision, not something this repository enables automatically.

## 6. Off-site copies

The ciphertext is safe to copy because it is useless without the private key.
Keep at least one copy outside the VPS failure domain, for example another
machine, object storage, or encrypted operator-controlled storage.

Recommended rules:

- copy only `*.dump.age` artifacts;
- never copy the private key to the same location as the ciphertext archive;
- record the artifact SHA-256 printed by the backup script;
- after changing the copy method, restore one copied artifact in isolation;
- keep the private key in at least two physically independent offline
  locations if the household data would be painful to lose.

## 7. Pre-deployment backup gate

Before every production deployment or rollback, create a fresh backup and
record its artifact name and SHA-256:

```bash
LENA_COMPOSE_PROJECT=lena2 \
LENA_BACKUP_PUBLIC_KEY_FILE=/opt/lena2/backup-public-key.txt \
LENA_BACKUP_DIR=/opt/lena2/backups \
  bash scripts/backup-db.sh
```

Do not migrate or replace application images until that command succeeds. If
the deployment fails before database migrations run, application rollback is
usually enough. If migrations ran, database recovery is a deliberate restore
decision — never an automatic part of application rollback.

## 8. Application rollback

Before an upgrade, record the exact image references currently running:

```bash
docker inspect lena2-api-1 --format '{{.Image}}'
docker inspect lena2-web-1 --format '{{.Image}}'
```

Prefer digest-pinned references in `.env`. The first production rehearsal
runtime targets published for commit `8844acf` are:

```env
LENA_API_IMAGE=ghcr.io/jradams472/lena2-api@sha256:a21a3de26932e9e402b539f12be8756402dac83e2fb656a97569552a54a09c9b
LENA_WEB_IMAGE=ghcr.io/jradams472/lena2-web@sha256:b7526f38c5174ebba411ac8a65ca59d446bef0c37eea89eb0fb4a614320d8851
```

For a later deployment, replace those values with the exact digests that were
running before the upgrade. Application rollback is then:

```bash
# 1. Take the pre-rollback backup in §7.
# 2. Edit .env so LENA_API_IMAGE and LENA_WEB_IMAGE are the recorded good
#    image references — not latest.
docker compose -p lena2 --env-file .env \
  -f docker-compose.yml -f docker-compose.prod.yml -f docker-compose.apple.yml \
  up -d api web caddy
```

Rollback-triggering examples include failed healthchecks, broken login,
broken refresh cookies, wrong client-IP behavior, or core GraphQL failures.

## 9. Database recovery and promotion warning

`restore-db.sh` proves that an artifact can be decrypted and restored, but it
intentionally does not promote data into the live database. A real database
recovery is destructive and must be an explicit operator decision:

1. restore the chosen artifact into isolated scratch storage and verify it;
2. take a backup of the current live database, even if it appears broken;
3. stop application writers before touching the live database;
4. choose a promotion method appropriate to the disaster — fresh volume,
   logical restore, or volume replacement;
5. verify migrations, representative rows, application health, and sign-in
   before reopening traffic;
6. preserve the pre-recovery backup until the recovered system is accepted.

Never overwrite the live database merely because an application rollback
failed. Image rollback and database recovery are separate decisions.

Role recovery detail: database-level `pg_dump` artifacts do not contain
cluster roles. If recovery uses anything other than `restore-db.sh` scratch
promotion, create `lena_app` before the logical restore or the dumped grants
cannot resolve. Do not rely on migration 0024 to create it during recovery;
`schema_migrations` in the restored backup already marks that migration as
applied. Once the role exists, the normal `db-grant` compose step can still
set the production application password before API startup.
