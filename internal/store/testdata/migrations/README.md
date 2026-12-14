# Migration fixtures

One SQLite database per schema version a released fss wrote. `TestMigrationFromReleasedSchemas`
copies each, opens it with the current build and compares the result with what the seed must
read as after migrating (`wantAfterMigration`).

| File | Schema | Written by | Releases at this schema |
|---|---|---|---|
| `schema0.db` | 0 (no `schema_version` table) | v1.8.0 store code | v1.0.0 – v1.8.0 |
| `schema1.db` | 1 | v1.23.0 store code | v1.9.0 – v1.23.0 |
| `schema2.db` | 2 | v1.28.1 store code | v1.24.0 – v1.28.1 |
| `schema9.db` | 9 | v1.34.0 `fss import` | v1.29.0 – v1.34.0 |
| `schema11.db` | 11 | v1.36.0 `fss import` | v1.35.0 – v1.36.0 |

Schemas 3–8, 10, 12 and 13 were never the newest schema of a release. No released schema had
`scrape_runs` (migration 12), so no fixture holds run history.

## Seed

`seed/` holds four studio files, imported in this order: `a.json`, `b.json`, `c-old.json`,
`c-new.json`.

- `a.json`: a canonical URL; scene `a1` with performers, tags, a category, an external ID, two
  price snapshots (with currency) and every scalar field set; `a2` soft-deleted.
- `b.json`: `HTTP://Example.COM:80/studio-b/`, which migration 9 canonicalises.
- `c-old.json` / `c-new.json`: scene `c1` under `http://…/studio-c` (older) and
  `https://…/studio-c//` (newer), with different performers, tags, external IDs and prices.
  v1.34.0 stores the second as `…/studio-c/`, which only migration 10 canonicalises.
  `schema0.db` and `schema1.db` lack `c-old.json`: their scene key has no studio URL, so the
  two rows cannot both exist.

## How each was made

Each tag was extracted with `git archive <tag>` and built offline
(`GOFLAGS=-mod=mod GOPROXY=off`), with `XDG_CONFIG_HOME`, `XDG_CONFIG_DIRS` and `XDG_DATA_HOME`
pointed at empty scratch directories.

- v1.34.0 and v1.36.0: the tag's binary, `fss import --db=<file> a.json b.json c-old.json c-new.json`.
- v1.8.0, v1.23.0 and v1.28.1 have no `fss import`. A small `main` package added to the
  extracted tree calls that tag's own `store.NewSQLite`, `Save` (all scenes of a file under
  its `studioUrl`) and `UpsertStudio` (`AddedAt` = earliest `firstSeenAt`, `LastScrapedAt` =
  the file's `scrapedAt`), as v1.34.0's import does. v1.8.0's `modernc.org/sqlite` v1.50.0
  is not in the module cache, so it was built with v1.23.0's `go.mod`/`go.sum`
  (`modernc.org/sqlite` v1.53.0); the store code is v1.8.0's.

Then, for each file: `sqlite3 <file> 'PRAGMA journal_mode=DELETE; VACUUM; PRAGMA page_size=1024; VACUUM;'`,
leaving no `-wal` or `-shm`.

Do not regenerate these with a newer build: each must stay what its release wrote.
