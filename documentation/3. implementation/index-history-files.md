# Index history files: old index rows move out of `repo.db`

Hub issue G141, phase 8 of the 40 MB split ([design](../2.%20design/repository-file-split.md)). This page is the design of todo TD-7001. The build waits until G142 is in Review, because G142 is still changing the tree and commit rows and the write paths. Code names below are as of commit `04178d7`.

What the owner decided:

| Code | Decision |
|------|----------|
| D-35 | The split is internal. No answer to a person or agent checking in work names `repo.db`, objects or history files, sizes, limits, segments or conversion. |
| Q-53 | `tree_blob` link rows stay in repository folders until G143 rebuilds graph neighbourhood from trees. |
| Q-54, option B | Old index rows move out of `repo.db` into sealed history files now, so `repo.db` never reaches its 40,000,000-byte cap and no writer is refused. |

## 1. What `repo.db` is made of

Measured on 2026-11-30 on copies in the scratchpad, never the originals.

Every local repository is still the old single-file layout. `git-repositories/agy60384f75` holds six `.db` files and no folder. The largest is `0899ffea….db`, 255,528,960 bytes.

Bytes per table, from `dbstat` (sqlite3 3.43), table and its indexes together. The measured file's domain spells the roles `files`, `tree_files`, `tree_subtrees`; the code calls them blob, `tree_blob`, `tree_subtree`.

| Table | Largest file as it is | Largest, folder layout | Second file, folder layout |
|-------|----------------------:|-----------------------:|---------------------------:|
| blob (`files`) | 254,668,800 | 139,264 | 118,784 |
| tree | 159,744 | 159,744 | 344,064 |
| `tree_blob` | 102,400 | 98,304 | 192,512 |
| `tree_subtree` | 61,440 | 57,344 | 159,744 |
| commit | 32,768 | 32,768 | 106,496 |
| `commit_parent` | 12,288 | 12,288 | 28,672 |
| everything else (branches, tags, merge requests, keywords, jobs, settings, one page per empty table and index) | 491,520 | 491,520 | 491,520 |
| **Total** | **255,528,960** | **991,232** | **1,441,792** |

The "folder layout" columns are a copy with the blob `data` and `content` columns emptied and then `VACUUM`ed. That is what `repo.db` holds once G139 converts the file: the 254 MB of file bytes (127.7 MB of base64 in `data`, 126.5 MB in `content`) go to the objects files. The largest repository has 12 commits and the second 66, so both are far from the cap today.

Cost of one row on the pages, measured:

| Row | Bytes |
|-----|------:|
| `tree_blob` link | 230 to 272 |
| `tree_subtree` link | 245 to 300 |
| tree row in G142's shape (entries JSON, no raw bytes when they regenerate) | about 900 |
| commit row in G142's shape (fields, no raw bytes when they regenerate) | about 1,000 |
| `commit_parent` row | about 250 |
| blob row without bytes | 440 to 510 |

A tool write in a repository folder with 256 files, while Q-53 keeps the links: 256 links (69.6 KB), about 4 changed trees (3.6 KB), the commit and its parent row (1.3 KB) and the new blob row (0.5 KB). That is about 75 KB a commit, and 93% of it is links. From 1 MB, `repo.db` reaches 30 MB after about 390 such commits. After G143 stops the links, a commit costs about 5.4 KB, so 30 MB comes after about 5,400 commits.

## 2. Which rows move, and in what order

Five tables can move. They are the only ones that grow with commits.

| Stage | Rows | Why this order |
|-------|------|----------------|
| 1 | `tree_blob` and `tree_subtree` link rows of trees that no protected commit reaches | 93% of the growth while Q-53 holds. No read at a branch head needs them: the graph reads only the head ([graph branch scope](../2.%20design/graph-branch-scope.md)), and ReadFile and ListDirectory walk tree entries. |
| 2 | Tree rows that no protected commit reaches | Next largest. A tree is found by SHA or id through the read views below. |
| 3 | Commit rows that are not protected, with their `commit_parent` rows (the rows where the moved commit is the child) | Smallest per commit. Moved last so ancestry walks stay in `repo.db` as long as possible. |

A move takes stage 1 rows until `repo.db` would be under the lower mark, and goes on to stage 2 and 3 only if stage 1 is not enough. Inside a stage, rows go oldest first by `created_at`, then by `id`.

Only complete rows move. A commit moves only when its `tree_id` and `repository_id` are set and its bytes are recorded (`commitObjectRecorded`). A tree moves only when it has entries or raw bytes (`treeRowIsStored`), and its links move only then. The writes that update a row in place (`storeTree` filling an unstored tree, the push and fetch setting a commit's `tree_id`, `storePushedObjects` filling a commit) touch only incomplete rows. So a row in a history file is never written again.

Never moves:

- refs and work state: repositories, branches, tags, merge requests, keywords, keyword tags, references, import and fetch jobs, settings, the catalog entry;
- blob rows (see open point 3);
- `object_segment` and the new `history_segment`;
- the head commit of every live ref, its root tree, every tree under it, and their links.

## 3. Which rows are old

A row is old when no commit within the protected depth of a live ref reaches it.

- Live refs: every branch that is not deleted and has a head, and every tag.
- Protected commits: every commit at most `historyProtectedDepth` parent steps (any parent, not only the first) from a live ref. Computed by one recursive query in `repo.db`, stopped at that depth.
- Protected trees: every tree reached by walking entries from the root tree of a protected commit.
- Protected links: the links of a protected tree.

The depth starts at 50. If moving every unprotected row would still leave `repo.db` above the lower mark, the depth halves (25, 12, 6, 3, 1, 0) and the rows are chosen again in the same move. At 0, only the ref heads and their trees are protected. No move runs while an import or fetch job is running.

Why depth from the refs, and not time:

| Considered | Why not |
|------------|---------|
| Rows older than a date | The cap is about bytes, and bytes come from commits, not days. An agent loop can write 390 commits in one day, and a time rule would protect all of them. |
| Commit time | Pushed commits carry times from other machines, rebases rewrite them, and a parent can be newer than its child. |
| The last N commits of the default branch only | A live feature branch would lose its own recent history to a history file. |

Why 50: the reads a person makes most (the first pages of a log, the diff of recent changes, a graph neighbourhood of depth 3 at most, the merge base of a fresh branch) stay in `repo.db`. At 75 KB a commit, 50 commits of one line of history are 3.75 MB, so four live branches with 50 commits of their own each fit under the lower mark. After G143 the same 50 commits are 270 KB.

Moving a row never changes an answer, because every read also finds moved rows (section 6). The depth decides only which rows stay in the file that is read first.

A head can still point into a history file later: a new branch or tag at an old commit, or a rollback. Reads find it there. Writes on top of it read the parent's trees through the views, and a tree the write needs again is found by SHA and not stored twice.

## 4. Thresholds

Named constants in `repofile_cap.go`, next to `repoFileMaxBytes`:

| Constant | Value | Meaning |
|----------|------:|---------|
| `repoDatabaseMoveAtBytes` | 30,000,000 | A write that leaves `repo.db` at or above this runs a move. |
| `repoDatabaseMoveDownToBytes` | 20,000,000 | A move goes on until `repo.db` is at or under this. |
| `historyFileMaxBytes` | `repoFileMaxBytes` (40,000,000) | The cap of one history file, through `max_page_count` as for every file. |
| `historyFilesMaxAttached` | 10 | SQLite's attach limit, the same as `objectsFileMaxAttached`. |
| `historyProtectedDepth` | 50 | The starting depth of section 3. |

`repo.db`'s size is `page_count` times `page_size`. It is read after each locked write, which costs microseconds. Free pages need not be subtracted, because every move ends with `VACUUM`.

Why these numbers:

- 30 MB leaves 10 MB under the cap for one large write: a push of about 130 commits at 75 KB each, or a merge, before the next check.
- Moving down to 20 MB frees about 10 MB a move. That is about 140 tool commits between moves while Q-53 holds, and about 1,900 after G143. The move's cost (section 5) is paid that rarely.
- Ten MB a move fills a 40 MB history file in about four moves. Ten attached files then hold 400 MB of moved rows: about 5,700 commits at 75 KB, or about 75,000 after G143.
- A lower mark much lower (10 MB) would move rows that recent reads need. A mark much higher (25 MB) would move twice as often and rewrite a 25 MB file under git each time.

## 5. The move, and what a crash leaves

The move runs inside `WithMergeLock`, at the end of the write that crossed the threshold, on its own connection to `repo.db`. It is synchronous. It also runs on a write that SQLite refused as full: the move runs, then the write is tried once more (section 9).

New table in `repo.db`, created like `object_segment`:

```sql
CREATE TABLE IF NOT EXISTS history_segment (
  number INTEGER PRIMARY KEY,
  row_count INTEGER NOT NULL,
  bytes INTEGER NOT NULL,
  sealed INTEGER NOT NULL,
  pending INTEGER NOT NULL,
  vacuum_due INTEGER NOT NULL)
```

A history file `history-NNNN.db` holds the five tables with the same physical names and the same DDL as `repo.db`, copied from its `sqlite_master`, so a read can name `hN.<table>` without mapping.

| Step | What happens | A crash here leaves |
|------|--------------|---------------------|
| 0 | Finish any half-done move (below). | — |
| 1 | Choose the rows (section 3) into a TEMP table of keys per table. Read only. | Nothing changed. |
| 2 | If there is no filling history file, create `history-NNNN.db` with the five tables, then save its `history_segment` row. File first, row second, as for objects files. | An empty file no row names. The next move reuses its number. |
| 3 | Set `pending = 1` on the filling file's row and commit `repo.db`. | `pending` with nothing copied. The next open deletes nothing and clears it. |
| 4 | Attach the filling file read-write. In one transaction on that file: `INSERT OR IGNORE INTO h.<table> SELECT * FROM main.<table> WHERE` key in the chosen set, for each table. Commit with `synchronous=FULL`. If SQLite answers that the file is full, roll back, seal it (`sealed = 1`, counts saved) and start the next number at step 2. | A hot journal in the history file. Opening it read-write rolls the partial insert back, so this is the same as step 3. |
| 5 | One `BEGIN IMMEDIATE` transaction on `repo.db`: delete the chosen keys from the five tables where the history file holds them, update `row_count` and `bytes`, set `pending = 0` and `vacuum_due = 1`. | A hot journal in `repo.db`, rolled back on open. `pending` is still 1, so step 5 runs again. |
| 6 | `VACUUM` `repo.db`, then set `vacuum_due = 0`. | `VACUUM` is one transaction and rolls back whole. `vacuum_due` is still 1, so the next open vacuums. |
| 7 | Read the new size. If it is still above the lower mark and rows can move, run steps 1 to 6 once more, three rounds at most. Write the log line (section 9). | Rounds already done stay done. |

The history file is written and committed before any row leaves `repo.db`. For a moment a row is in both files. The read views (section 6) return it once, so readers never see a duplicate or a gap.

**A half-done move is found** by `pending = 1` or `vacuum_due = 1` on any `history_segment` row. `OpenRepoFile` checks this on every repository folder before it serves anything, and every move checks it at step 0. Finishing means: open that history file read-write (rolling back a hot journal), delete from `repo.db` every row of the five tables whose key that file holds (a primary key probe per row), clear `pending`, then `VACUUM`. Step 5 deletes only the chosen keys. Recovery deletes every key the file holds, because the chosen set died with the crash. Both are right, because a row in a history file is never needed in `repo.db`.

**Why not one transaction over both files.** SQLite can commit two attached files atomically in rollback-journal mode, through a super-journal. It is not used. The module's rule is that no transaction spans two files ([objects store](objects-store.md)). A crash would leave a super-journal and two hot journals, and a backup or a git push taken then would carry a pair that is only whole with those journals beside it. The two-step move with a finish on open needs no journal outside one file.

**Reclaiming space: full `VACUUM`, not incremental.** Measured with the module's own driver (modernc SQLite 3.41.2) on a 29.7 MB file of 130,000 link rows, moving 45,000 of them:

| Part | Time | Size |
|------|-----:|------|
| Copy into a new attached file | 123 ms | history file 10.2 MB |
| Delete from the main file | 394 ms | pages in use fell only from 29.7 MB to 25.4 MB |
| `VACUUM` | 111 ms | 18.3 MB |

Rows are keyed by random UUIDs, so deleting the oldest leaves holes across every page rather than whole free pages. Incremental vacuum only returns whole free pages: on the same pattern it reclaimed nothing, and switching a file to `auto_vacuum=incremental` needs a full `VACUUM` anyway. A full `VACUUM` costs about 0.1 s at 30 MB, needs free disk for one temporary copy of the file, and waits for readers through the busy timeout. Nothing in `repo.db` reads an implicit rowid (the full-text index is in the objects files), so its renumbering is harmless.

A whole move at 30 MB is about 0.6 s plus choosing the rows. One write in about 140 pays it while Q-53 holds.

## 6. How reads find moved rows

Look in `repo.db` first, then in the history files, through SQL views on the connection the manager already uses.

`OpenRepoFile` sets `SetMaxOpenConns(1)`, so the manager has one connection to `repo.db`, and an `ATTACH` on it lasts across calls. On open, and whenever the history files change:

1. Attach every history file read-only (`mode=ro`) as `h1` to `h10`.
2. For each of the five tables, create a TEMP view (a TEMP view may name attached files):

```sql
CREATE TEMP VIEW history_read_<table> AS
  SELECT * FROM main.<table>
  UNION ALL
  SELECT * FROM h1.<table> x
    WHERE NOT EXISTS (SELECT 1 FROM main.<table> m WHERE m.<key> = x.<key>)
  UNION ALL
  ...
```

3. The table set gets read names next to the write names. A repository folder always reads through the views, with no history file a view has only its first arm. Writes keep the table names.

Every read of the five tables uses the read names: about 40 calls in 17 files (`git_impl_fileops.go`, `git_impl_push.go`, `git_impl_rebase.go`, `git_impl_merge_commit.go`, `git_impl_fetchbranch.go`, `git_impl_graph.go`, `git_impl_graph_scope.go`, `git_impl_tag.go`, `git_impl_branch.go`, `git_impl_push_tag.go`, the `git_smarthttp_file_*.go` files, `treerows.go`, `treereads.go`, `commitrows.go`, `folderwrites.go`) and the query helpers of `queries.go` (`CommitChainIDs`, `CommitParentIDs`, `BlobsAtCommit`, `TreeBlobIDs`, `TreeSubtreeIDs`, `ResolveNodeType`, `NeighborhoodEdges`). The build lists them again after G142 is in Review.

| Read | What it reads | How it finds moved rows |
|------|---------------|-------------------------|
| Log, with or without a path | `CommitChainIDs`, commit rows by id, then trees per commit for a path | The recursive query runs over the `commit_parent` view. Commits and trees by id through the views. |
| Diff, ReadFile or ListDirectory at an old commit | `resolveRef`, `rootTreeOf`, `loadTree` | Commit by id or SHA, tree by id or SHA, through the views. |
| Clone and fetch | `storedCommitBytes`, `storedTreeBytes`, `commitLinksOf` | Commit and parent rows, tree rows by SHA, through the views. |
| Graph neighbourhood, graph query, keyword search | `nodesAtBranchHead`, `NeighborhoodEdges`, `hydrateNodes`, `ResolveNodeType` | Head-scoped already. Commit ids of the repository and edges come through the views. |
| Rebase, merge, merge base | commit chains, commit rows, trees | Through the views. |
| Push and fetch deciding what is new | commit by SHA, tree by SHA and path | Through the views, so a moved commit or tree is never stored a second time. |

Measured with sqlite3 3.43:

- A lookup by key through a view uses each arm's primary key index (`SEARCH ... USING INDEX`), a few microseconds per attached file.
- An ancestry walk of 100,000 commits, 80,000 of them in an attached file, took 153 ms through the view against 17 ms with all of them in one file. SQLite reads the view once per statement and builds an automatic index on it.

**Another handle on the same folder.** A second `RepoFile` on the same `repo.db` has its own connection and its own attachments. A callback registered on the handle's gorm query, row and raw chains reads `PRAGMA data_version` before each statement, which costs nothing when no other connection has committed. When it changed, it compares a move counter in `history_segment` with the one it attached for, and re-attaches and rebuilds the views when they differ. The attached set is noted in a TEMP table, so a connection that `database/sql` reopened is noticed too. A transaction cannot `ATTACH`, so a statement inside a transaction that finds the history files changed answers `ErrRepositoryBusy`. The person is told to try again (the 409 of G148). That needs a move by another handle between that transaction's start and its first read.

**More than 10 history files** cannot be attached to one connection. That is 400 MB of moved rows (section 4). G141 does not read past it: a move that would need an 11th history file does not run, and the operator is told at error level when the 9th file is sealed. See open point 1.

## 7. History files and the objects files

| | Objects files | History files |
|---|---|---|
| Name | `objects-NNNN.db` | `history-NNNN.db` |
| Holds | object bytes by SHA, and the full-text index | rows of the five index tables, same physical names |
| Table in `repo.db` | `object_segment` | `history_segment` |
| Filled by | every `Put` | a move |
| Cap | 40,000,000 bytes, `max_page_count` | the same |
| Sealed | when the next object does not fit; opened `mode=ro`, never written again | when the next move does not fit; the same |
| Read by | `Get` (Bloom filter, newest first) and `QueryAll` (own connection, 10 a batch) | the read views on the manager's connection |

Shared with the objects store:

- `openObjectstoreDatabase` and `objectstoreURI`: page size, `max_page_count`, busy timeout, `mode=ro` for a sealed file;
- `repoFileMaxBytes`, `repoFilePageBytes`, `usedDatabaseBytes`, `databaseIsFull`;
- the roll-over order: create the next file first, then save its row;
- the missing-file rule: `stat` before use, a missing file named by a row is an error (a new `ErrHistoryFileMissing`, shown as "the repository could not be read" through `repositoryUnreadable`, G148), and nothing creates a file on a read;
- in backup, `copySealedFile`, `sameFileContent` and the `-journal` rule.

New:

- `history_segment`, with `pending` and `vacuum_due` for the move's finish on open;
- choosing the rows, the move steps and the finish (`historyfile*.go`);
- the attachments and views on the manager's connection, the read names, and the callback for other handles.

Not reused:

- The Bloom filter. The views find a key through each file's primary key, so a filter would save one index probe per file and cost a filter rewrite in `repo.db` on every move. It is kept for the case past 10 files, where it can choose which files to attach for a lookup by key.
- The fit check (`objectFootprint`). The copy is one bulk `INSERT ... SELECT`, and SQLite's own `max_page_count` refusal decides that a file is full.
- `QueryAll`. Its separate connection would mean rewriting the 40 reads away from the manager's connection.

If G143 later stores trees and commits as objects in the objects files, stage 2 and 3 shrink to the index rows G143 keeps in `repo.db`. The move does not change.

## 8. Backup and restore

`repo.db` first, then the history files, then the objects files ([backup of repository folders](repository-folder-backup.md)).

A history file only gains rows, and a row is written there before `repo.db` loses it. So a history file copied after `repo.db` holds at least every row that copy of `repo.db` has lost. The other order could give a `repo.db` without rows that the history copy lacks too.

| Case in the copy | What happens on open |
|------------------|----------------------|
| `repo.db` copied before step 5, history file after step 4 | Rows in both. The views return them once, and `pending = 1` makes the open delete them from `repo.db`. |
| `repo.db` copied after step 5 | The rows are only in the history file, which was copied later and holds them. |
| `repo.db` copied with `vacuum_due = 1` | The open vacuums. |

Changes to `repofile_backup_folder.go`:

- `isRepositoryDatabaseName` also matches `history-[0-9][0-9][0-9][0-9].db`.
- `readBackupSegments` also reads `history_segment` from the copied `repo.db`, when the table exists.
- A sealed history file without a `-journal` is copied by its bytes and skipped when the copy is identical; the filling one, or one with a journal, by `VACUUM INTO`.
- Every history file the copied `repo.db` names must exist in the copy, or the run fails and names the file.

The local scripts in `projects/hub-steward-deployment/local/scripts` need the same: `backup-git.sh` checks the `history_segment` rows as it checks `object_segment`, and `restore-git.sh` also removes target `history-NNNN.db` files the backup does not hold. The cluster's [git-backup](../../../mwanachama-deployment/documentation/3.%20implementation/git-backup.md) page names the new files.

## 9. What the operator sees, and the last resort

The operator's log (`slog`) may name the mechanism (D-35):

| Level | When | Fields |
|-------|------|--------|
| Info | a move finished: "repository index rows moved to a history file" | repository id, folder, history file number, rows moved per table, `repo.db` bytes before and after, protected depth, duration |
| Warn | `repo.db` is still above 30 MB after a move, or the protected depth fell below 50 | the same |
| Warn | a half-done move was finished on open | repository id, folder, history file number |
| Error | a move failed, or the 9th history file was sealed | the cause with its path |

The catalog entry's `SizeBytes` stays the folder's total (`repositoryFolderBytes`): `repo.db`, history files and objects files. A move changes it only by what `VACUUM` returns.

**Last resort.** `ErrRepositoryFull` stays, still answers 507, and is returned only when a write is refused as full, a move then runs, and the write is refused again: the move failed or found nothing it may move. Its text names no file and no limit:

```go
var ErrRepositoryFull = errors.New("this repository cannot take new changes right now")
```

The push's rejected-ref status (`pushFailureMessage`) uses the same text. The cause goes to the operator's log at error level through `hiddenStorageFailure`. The tests of G133 that expect the old text change with it.

## 10. Open points

1. **Past 10 history files** (400 MB of moved rows, about 5,700 commits while Q-53 holds). G141 stops moving there and refuses at the cap. Reading further means attaching by Bloom filter for lookups by key and walking ancestry across batches in Go. Proposed: accept the limit in G141, since G143 removes 93% of the growth.
2. **Link rows could be deleted rather than moved.** Every tree whose links move has its entries, and the graph reads only heads. Deleting saves history space and the copy step for stage 1. The issue says move, so this page moves them. Proposed: keep the move unless the owner prefers deleting.
3. **Blob rows stay.** About 500 bytes per tool write. After G143 they are about a tenth of the growth. Proposed: leave them to G143 or a later issue.
4. **The move is synchronous** inside the write lock: one write in about 140 waits about 0.6 s more. Proposed: synchronous, because a move in the background needs its own lock and its own crash rules.
5. **The catalog shows the folder total only.** A separate `repo.db` size on the catalog entry would change its JSON document, which refuses unknown fields. Proposed: the log line is enough.
6. **Backup scripts in other repositories.** `projects/hub-steward-deployment` and `mwanachama-deployment` need the changes of section 8 in the same release.

## Files the build touches

`historyfile.go`, `historyfile_move.go`, `historyfile_read.go` (new); `repofile_cap.go` (constants, move after a full write); `repofile.go` (finish on open, attach, callback); `store.go` (read names); the read calls listed in section 6; `errors.go` (`ErrRepositoryFull` text); `git_smarthttp_file_record.go`; `repofile_backup_folder.go`; `git.operations.json` (507 stays).
