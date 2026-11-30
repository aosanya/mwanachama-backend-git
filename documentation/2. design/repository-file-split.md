# Splitting a repository over database files

Owner, 2026-11-27: every database file is at most 40 MB, because the repository folders are pushed to GitHub. The problem is not only where the bytes go; it is how files are indexed and queried. This page is the strategy. The work is the backlog "Git 40 MB repository files" (hub issues G133 to G143); the issue named on each line below carries the todos.

It changes decisions 1, 6, 12 and 13 of [One SQLite file per repository](per-repo-sqlite.md).

## What was measured (2026-11-27, `git-repositories/agy60384f75`)

| Finding | Numbers |
|---------|---------|
| A file's bytes are stored twice: `data` holds base64, `content` holds the text or the same base64. | Largest repository: 254 MB in those columns for 94 MB of files (87 MB compressed). |
| A tool or merge write adds one `tree_blob` row for every file on the branch, so a commit costs files x 272 bytes. | 256 files is about 70 KB a commit, so 40 MB lasts about 570 commits. A first estimate of 2,800 came from a small repository and was wrong for a large one. |
| A file's path lives on its blob row, and every query joins by row id through a recursive query (`BlobsAtCommit`, 20 call sites). | A join cannot be split over files. |
| That query stops 3 folders down. | 175 of 256, 71 of 122 and 57 of 100 files at the default head are invisible to the API. A tool write then commits a tree without them (reproduced, a clone loses them). Filed as G134. |
| `Log` with a path lists every file of every commit. | Cost is commits x files. |

## Principle: store what git stores

Three kinds of data, three homes.

| Kind | Examples | Home | Grows with |
|------|----------|------|------------|
| Objects: immutable, named by SHA | blobs, trees, commits | `objects-NNNN.db` files, 40 MB each | content |
| Refs and work state: mutable, small | repository, branches, tags, merge requests, keywords, keyword tags, references, jobs, settings | `repo.db` | activity |
| Derived: file lists, path history, search | none stored | computed by walking trees | nothing |

```
<agency>/<repo-id>/
  repo.db            refs, work state, commit index, segment table
  objects-0001.db    full, sealed, never written again
  objects-0002.db    full, sealed
  objects-0003.db    filling
```

## Objects

- A tree is one row: SHA and entries (name, mode, SHA). Its raw bytes are regenerated from the entries and checked against the SHA; raw bytes are kept only where regeneration differs. `tree_blob` and `tree_subtree` go away.
- A commit holds its tree SHA, parent SHAs, author, committer, times and message, regenerated the same way. A pushed commit with extra headers (signature, encoding) keeps its raw bytes.
- A blob holds bytes and size, no path. The path is in the tree entry that names it.
- An objects file holds `object(id, sha, kind, size, data)`: the bytes as they are, never compressed. `id` is an integer because full-text search needs a rowid; `sha` (20 bytes) has a unique index.
- A text object (valid UTF-8, no NUL byte, at most 1 MiB) also has a row in `object_fts`, an FTS5 table whose content is the `object` table, so the text is stored once. Other objects are stored and not indexed.
- Objects are placed one by one, not by table and not by commit. A commit's objects may sit in different files; each is found by SHA.

### Finding an object

`repo.db` keeps one row per objects file: number, object count, bytes, sealed, and a Bloom filter of its SHAs (about 10 bits an object, 1.25 MB for a million objects). A lookup asks the files whose filter says maybe, newest first.

| Considered | Why not |
|------------|---------|
| One row per object in `repo.db` (SHA to file) | About 30 bytes each, 30 MB for a million objects: it would reach the cap itself. |
| File chosen by SHA prefix | A full bucket must be split and rewritten, so sealed files would change and the backup and git would carry them again. |

### Writing

1. Check the bytes fit the active file; if not, seal it and start the next number.
2. Write the bytes (`INSERT OR IGNORE`, so a SHA already stored writes nothing).
3. Commit `repo.db`: the branch moves.

A crash between 2 and 3 leaves bytes nothing points at. They are harmless. No transaction spans two files. Every connection sets `max_page_count` to 9765 pages of 4096 bytes, so SQLite itself refuses a write that would pass 40,000,000 bytes. A single file is at most 32 MiB, so it always fits an empty file. A missing objects file is an error and is never created on a read.

## Queries

| Call | Today | After |
|------|-------|-------|
| ReadFile, ListDirectory | Recursive query over `tree_blob` and blob rows, 3 folders deep | Walk from the commit's root tree: one lookup per folder, any depth. A folder listing is one tree. |
| Diff | List every file of both commits, compare | Compare two trees from the top and skip every folder whose SHA is equal. Cost follows the change. |
| Log with a path | List every file of every commit | Compare the SHA at that path between a commit and its parents. One lookup per folder. |
| Merge, rebase | File maps from the recursive query | Three-tree comparison. The line-level resolver stays. |
| Graph neighbourhood, keyword search, graph query | Row ids from the recursive query | Stream the head tree for the files at the head, intersect with the small tag tables. |
| Clone, fetch | Base64 decode per object | Raw bytes by SHA; the hash check stays. |
| Branches, tags, merge requests, rollback | `repo.db` | Unchanged. |

A commit now adds only the trees it changed: about 4 trees of 10 entries for a file 3 folders deep, about 2.5 KB, whatever the file count.

## What stays in `repo.db`, and its ceiling

Refs and work state are bounded by activity. Ancestry walks (log, merge base, rebase, the nearest stored commit) need parents fast, so `commit_index` stays: SHA, parent SHAs, tree SHA, time, about 150 bytes a commit with its index. That is about 250,000 commits to 40 MB. `repo.db` warns at 30 MB and refuses writes at the cap with a plain error (G141) so a full file never crashes a write.

The ceiling is not removed. If a repository nears it, old `commit_index` rows move into sealed `history-NNNN.db` files and an ancestry walk crosses at a boundary SHA. Nothing on this page depends on that, and `commit_index` is read through one function so it can be added later. It is designed here and not built.

## Querying across files

SQL can read the whole repository, with one limit. A SQLite connection attaches at most 10 files; the driver the module uses (SQLite 3.41.2) refuses the 11th with `too many attached databases - max 10`. So one connection holds `repo.db` plus 10 objects files, which is 400 MB of objects.

| Question | Files it needs | Limit |
|----------|----------------|-------|
| List a folder, find a path, list every file under a folder | `repo.db` only | None. Paths and the directory walk never touch an objects file. |
| Sizes, file text, search in file text | `repo.db` and the objects files | 10 objects files per statement. |
| Anything across repositories | One connection per repository | A statement never spans two repositories. |

Reading the objects files together:

```sql
ATTACH 'objects-0001.db' AS o1;
ATTACH 'objects-0002.db' AS o2;

CREATE TEMP VIEW object_all AS
  SELECT sha, size, data FROM o1.object
  UNION ALL SELECT sha, size, data FROM o2.object;
```

A lookup by SHA probes each attached file by primary key. The module itself does not attach everything: it asks the Bloom filters which file holds a SHA and opens that file.

Folder listing, one level (`docs/design` on `main`):

```sql
WITH RECURSIVE
head(tree) AS (
  SELECT c.tree_sha FROM branch b
  JOIN commit_index c ON c.sha = b.head_sha
  WHERE b.name = 'main' AND NOT b.deleted),
seg(n, name) AS (VALUES (1, 'docs'), (2, 'design')),
walk(n, tree) AS (
  SELECT 0, tree FROM head
  UNION ALL
  SELECT walk.n + 1, e.child_sha
  FROM walk
  JOIN seg ON seg.n = walk.n + 1
  JOIN tree_entry e ON e.tree_sha = walk.tree AND e.name = seg.name AND e.mode = '040000')
SELECT e.name, e.mode, e.child_sha
FROM tree_entry e
WHERE e.tree_sha = (SELECT tree FROM walk ORDER BY n DESC LIMIT 1)
ORDER BY e.name;
```

Every file under the folder, any depth: start a second recursive part from the folder's tree, joining `tree_entry` on `tree_sha` and appending `name` to the path. Its cost follows the files under the folder.

This needs a directory entry to be one row (`tree_entry`: tree SHA, name, mode, child SHA), not a JSON list, so SQL can reach it. That is the shape phase 9 builds.

For more than 10 objects files, attach 10 at a time, run the query on each batch and merge in Go, as the routed manager's `eachFile` does across repositories. For a ranked result such as full-text search, take the top N from each batch and merge. A repository over 400 MB of objects works the same way; the limit is on one statement, not on repository size.

### Decided 2026-11-27: a path index and searchable text

**`head_file`.** A pattern search over paths cannot use an index on a directory walk, so a derived table is kept in `repo.db`:

```sql
CREATE TABLE head_file (
  branch_id TEXT NOT NULL, path TEXT NOT NULL, blob_sha BLOB NOT NULL,
  PRIMARY KEY (branch_id, path)) WITHOUT ROWID;
```

- A folder is a range on the primary key: `path >= 'docs/design/' AND path < 'docs/design0'` (`0` is the character after `/`). `LIKE` is case-insensitive in SQLite and would not use the index.
- It is updated in the same `repo.db` transaction that moves a branch head, by applying the difference between the old and the new head. A new branch copies the rows of its source.
- It is derived: `rebuild` recreates it from the trees, so losing it loses nothing. It grows with files x live branches, not with commits.
- Rows are kept for the default branch and for branches that are not merged or deleted, and are dropped when a branch is merged or deleted. At about 120 bytes a row, 256 files on 20 branches is 600 KB; 100,000 files on 3 branches is 36 MB, which would reach the cap. A repository that large needs `head_file` for the default branch only, and that is a later decision.

**Text is stored uncompressed and indexed.** Measured on the local repositories (text objects, deduplicated by SHA):

| Repository | Text | Index with the default FTS5 settings | Index with `detail=column` |
|------------|------|---------------------------------------|----------------------------|
| 5262cb97 | 4.2 MB | adds 29% | adds 10% |
| 81ae0dda | 2.3 MB | adds 31% | adds 10% |
| 0899ffea | 2.2 MB | adds 29% | adds 11% |

The default settings are used, so phrase queries work (`detail=column` has no positions). The index grows the file, so a text object counts as about 1.35 times its size when checking that it fits, and the file's real size is checked after each write. If SQLite refuses a write because the file is full (`max_page_count`), the file is sealed and the write is retried in the next file.

A search over a repository asks each objects file (10 attached at a time) and merges the best hits of each. `bm25` scores come from each file's own statistics, so a merge across files is an approximation; that is accepted.

Compressed binary formats are left as they are: pdf and png are already compressed, and compression is not offered for any object.

## Change of meaning: tags follow content

Keyword tags and references attach to a blob row id today: one row per path and version. After this change they attach to the blob SHA. Two files with identical content share tags; a changed file is a new blob and starts with none, as today. Owner question filed with G143.

## Conversion

`cmd/repoconvert` reads an old file and writes a new folder in a temporary place: bytes into objects files by SHA with each hash checked, the rest into `repo.db`, then the catalog entry. The old file stays until the owner agrees. A blob whose bytes were never stored (a stub from a fetch) stays a stub. A conversion runs twice in the plan: once for phase 3's layout, again for the object model of phase 10.

## Backup

Copy `repo.db` first, then the objects files. A copy of `repo.db` that points at bytes the copy of the objects files lacks would be unreadable. A sealed objects file that already has an identical copy may be skipped. The current backup skips subfolders and would report success having copied nothing, so it changes in the same release as the folder (G138).

## Order of work

| Phase | Issue | What |
|-------|-------|------|
| 0 | G134 | Deep files vanish. Independent, first. |
| 1 | G133 | 40 MB cap and 32 MiB file limit. |
| 2 | G135 | Objects store. |
| 2b | G144 | Full-text search over file text in every objects file. |
| 3 | G136 | Bytes through it. |
| 4 | G137 | A repository is a folder. |
| 5 | G138 | Backup and restore. |
| 6 | G139 | Convert old repositories. |
| 7 | G140 | Release, hub, documentation. |
| 8 | G141 | `repo.db` warning and refusal. |
| 9 | G142 | Trees as entries; a path found by walking. |
| 10 | G143 | Diff, log, merge, graph by trees; commit index; conversion again. |
| 11 | G145 | `head_file`, a path index of each live branch head. |

The acceptance set for phases 9 and 10 is the existing feature suite (`repofile_features_*_test.go`, 51 operations) plus nested-path tests written first in G142.
