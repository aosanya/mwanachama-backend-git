# Index history files: old index rows move out of `repo.db`

Hub issue G141, phase 8 of the 40 MB split ([design](../2.%20design/repository-file-split.md)). This page is the design of todo TD-7001, brought in line with the build of todos TD-7267 to TD-7269 (files `historyfile.go`, `historyfile_move.go`, `historyfile_read.go`) and of hub issue G149 (todos TD-7298 and TD-7299). Where the build differs from the first design, this page says what was built.

What the owner decided:

| Code | Decision |
|------|----------|
| D-35 | The split is internal. No answer to a person or agent checking in work names `repo.db`, objects or history files, sizes, limits, segments or conversion. |
| Q-53 | `tree_blob` link rows stayed in repository folders until G143 rebuilt graph neighbourhood from trees. G143 (TD-7008) stopped writing them; rows already there stay and are moved like the others. |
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

The "folder layout" columns are a copy with the blob `data` and `content` columns emptied and then `VACUUM`ed. That is what `repo.db` holds once G139 has converted the file: the 254 MB of file bytes (127.7 MB of base64 in `data`, 126.5 MB in `content`) go to the objects files. The largest repository has 12 commits and the second 66, so both are far from the cap today.

Cost of one row on the pages, measured:

| Row | Bytes |
|-----|------:|
| `tree_blob` link | 230 to 272 |
| `tree_subtree` link | 245 to 300 |
| tree row in G142's shape (entries JSON, no raw bytes when they regenerate) | about 900 |
| commit row in G142's shape (fields, no raw bytes when they regenerate) | about 1,000 |
| `commit_parent` row | about 250 |
| blob row without bytes | 440 to 510 |

A tool write in a repository folder with 256 files, before G143 stopped the links: 256 links (69.6 KB), about 4 changed trees (3.6 KB), the commit and its parent row (1.3 KB) and the new blob row (0.5 KB). That is about 75 KB a commit, and 93% of it is links. From 1 MB, `repo.db` reaches 30 MB after about 390 such commits. After G143 stops the links, a commit costs about 5.4 KB, so 30 MB comes after about 5,400 commits.

## 2. Which rows move, and in what order

Five tables can move. They are the only ones that grow with commits.

| Stage | Rows | Why this order |
|-------|------|----------------|
| 1 | `tree_blob` and `tree_subtree` link rows of trees that no protected commit reaches | 93% of the growth before G143 stopped the tool-write links. No read at a branch head needs them: the graph reads only the head ([graph branch scope](../2.%20design/graph-branch-scope.md)), and ReadFile and ListDirectory walk tree entries. |
| 2 | Tree rows that no protected commit reaches | Next largest. A tree is found by SHA or id through the read views below. |
| 3 | Commit rows that are not protected, with their `commit_parent` rows (the rows where the moved commit is the child) | Smallest per commit. Moved last so ancestry walks stay in `repo.db` as long as possible. |

A move takes stage 1 rows until `repo.db` would be under the lower mark, and goes on to stage 2 and 3 only if stage 1 is not enough. Inside a stage, rows go oldest first by `created_at`, then by `id`.

Only complete rows move, with one exception for commits. A commit moves whether or not its `tree_id`, `repository_id` and bytes are recorded: a commit that came by fetch has none of them (hub issue ISS-292, owner answer Q-75, option A), and no write has the commit to fill after the fact, because a push or fetch writes its rows in one transaction and a move runs only before or after one. A tree moves only when it has entries or raw bytes (`treeRowIsStored`), and its links move only then. The writes that update a row in place (`storeTree` filling an unstored tree, the push and fetch setting a commit's `tree_id`, `storePushedObjects` filling a commit) touch only incomplete rows. So a row in a history file is never written again, except that `storePushedObjects` can no longer fill a commit that has moved (see the cost under section 5).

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

The depth starts at 50. If moving every unprotected row would still leave `repo.db` above the lower mark, the depth halves (25, 12, 6, 3, 1, 0) and the rows are chosen again in the same move. At 0, only the ref heads and their trees are protected. A move may run while an import or fetch job is under way (section 5, "Import and fetch jobs").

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
| `historyProtectedDepth` | 50 | The starting depth of section 3. |
| `historyMoveAgainAfterBytes` | 2,000,000 | After a move that left `repo.db` at or above the move mark, the size has to grow by this before the mark starts another one. |

`repo.db`'s size is `page_count` times `page_size`. It is read before and after each tool write, merge, rebase, push and fetch, which costs microseconds. Free pages need not be subtracted, because every move ends with `VACUUM`.

Why these numbers:

- 30 MB leaves 10 MB under the cap for one large write: a push of about 130 commits at 75 KB each, or a merge, before the next check.
- Moving down to 20 MB frees about 10 MB a move. That is about 140 tool commits between moves with the links, and about 1,900 now that G143 has stopped them. The move's cost (section 5) is paid that rarely.
- Ten MB a move fills a 40 MB history file in about four moves. Each file then holds about 530 commits at 75 KB, or about 7,400 after G143, and the number of files has no limit (Q-63).
- A lower mark much lower (10 MB) would move rows that recent reads need. A mark much higher (25 MB) would move twice as often and rewrite a 25 MB file under git each time.

## 5. The move, and what a crash leaves

The move runs inside the write that crosses the threshold (Q-64), under `WithMergeLock`: before the write when `repo.db` is already at the mark, after it when the write took it there, and once more when SQLite refused the write as full, after which the write is tried again (section 9). It runs on one connection taken from the pool, so a caller that wants the database meanwhile waits for it. It is synchronous. Writes by tool, merge, rebase and push run it, and so do import and fetch jobs.

### A move that stays over the mark

Rows the move cannot take can keep `repo.db` at or above the mark: protected rows, incomplete rows, blob rows and ref state. A move that finds little to take still costs the whole choosing step at every depth, 0.5 to 0.76 s against 5 to 105 ms for the write itself.

| Rule | Where |
|------|-------|
| Every move that ends at or above the mark records the size it left. | `noteSizeAfterMove`, kept in memory on the open repository |
| The mark starts the next move only when `repo.db` has grown by `historyMoveAgainAfterBytes` past that size. | `moveIsDue` |
| A size under the mark clears the record, so the next crossing runs a move at once. | `moveIsDue` |
| A write refused as full always runs a move, whatever was recorded. | `writeWithMove`, `retryAfterMove` |
| Closing and opening the repository forgets the record, so one more move runs. | |

Rows the move can take appear as writes add them, and the growth rule picks them up. Rows that become takeable without the file growing (a deleted branch or tag) wait for the next growth step or the next full refusal.

### Import and fetch jobs

A fetch writes all its rows in one transaction (`storeFetchedBranch`, `writeFetchedRows`): the path of the fresh clone, the commits and their parent links, the tip commit's trees, blob rows and links, the tip commit's tree, the branch head and the saves made on the branch meanwhile, made again on top of it ([Moving a branch head](branch-head-moves.md#a-branch-fetch)), the branch status and the job status. A failure in any of them rolls all back, the job and the branch are marked failed, and the branch can be fetched again.

The clone of a fetch lives in its own folder under the temporary folder, named by repository, fetch job and branch (`fetchCopyName`), so two repositories or two processes fetching branches of the same name never meet in one folder. A full clone is used instead of deepening the shallow one because go-git v5 has no reliable unshallow: fetching into a shallow repository where the tip already exists answers "already up to date" without fetching the parents. The copy is removed when the job fails, whether the clone itself failed or a later step did (`removeFetchCopy`). When the job completes the copy stays, because the repository row records it as the place where file bytes are read from on demand (`loadBlobContentFromBareClone`).

A repository has one such place, so a later fetch of another branch must not leave the earlier branch's files outside it. Before the new fetch stores its rows, it takes a lock held per repository (`lockRepositoryFetch`), reads the folder the row records and copies every object file the new copy lacks into it (`copyMissingObjects`, in `git_impl_fetchcopy.go`). The new copy then holds the objects of every branch fetched before it, and the row records it. Once the rows are stored, the older folder is removed (`removeSupersededCopy`), because nothing reads from it any more. The lock covers the copy, the stored rows and the removal, so two fetches of the same repository never record or delete each other's folder. A fetch that fails removes only its own new copy and leaves the recorded one as it was. Only a folder directly under the clone root is removed; a repository whose recorded folder is somewhere else, such as one created by a push, keeps it. A read that has already opened the older folder when it is removed fails with the same "content not available" answer and succeeds on a retry. The tests are in `git_impl_fetchbranch_copy_test.go` and `git_impl_fetchbranch_reads_test.go`.

| Moment | What runs |
|--------|-----------|
| Before the transaction | A move, under the merge lock, when `repo.db` is at or above the mark. |
| The transaction | Without the merge lock, as a push records its rows (`inWriteTransaction`). |
| The transaction is refused as full | A move under the merge lock, then the transaction once more (`retryAfterMove`). |
| After it | A move, under the merge lock, when `repo.db` is at or above the mark. |

`retryAfterMove` also carries the other writes of a job: the fetch job row with the branch status, the job status changes, the failure record, the import job row, the repository row and each stub branch. They take the merge lock only when one of them is refused as full.

An import looks every branch up by repository and name, never by name alone: the stub branch of each ref (`upsertStubBranchNamed`) and the default branch it then fetches. On a shared database two repositories can hold a branch of the same name, and a lookup by name alone would rewrite the other repository's branch (its sha, status and source) and leave the imported repository without one. `TestImport_SharedDatabase_BranchOfAnotherRepositoryStaysUntouched` holds this.

The repository's database has one connection, so every other read and write on that repository, a job status poll included, waits while the fetch transaction runs. No move runs in the middle of it for the same reason.

Measured on 2026-11-30 (hub issue ISS-292, TD-7341) on temporary folders, with a status check, a file read and a save on another branch repeated every 5 ms while the fetch ran. Most of a fetch is the clone, which holds nothing; only the transaction that records the rows makes the others wait, and it grows with the number of commits, about 52 µs a commit:

| Fetched branch | Whole fetch | Longest wait of a status check, read or save | Failed |
|----------------|------------:|---------------------------------------------:|-------:|
| 3,000 commits, 400 files | 1.7 s | 0.15 s | 0 |
| 10,000 commits, 3,000 files | 7.8 s | 0.56 s | 0 |
| 20,000 commits, 3,000 files | 15.2 s | 1.05 s | 0 |

So reads and status checks were not changed (TD-7342 not needed). A branch of about 190,000 commits would hold the repository for the 10 s busy timeout, after which a save is answered as busy. `TestWhileALargeFetchIsRecordedReadsSavesAndStatusChecksStillAnswer` (`git_impl_fetchbranch_hold_test.go`) runs the first row and fails if any of them fails or waits over 2 s.

A commit that came by fetch has no repository id, no recorded bytes and, but for the tip, no tree. Its row moves like any other commit row once no live ref reaches it within the protected depth (section 2), so the commit rows of earlier fetches free room for the next fetch. A fetch whose own commit rows do not fit in the room a move can free is still refused: the rows of one fetch are written in one transaction.

The accepted cost (owner answer Q-75, option A): the update of `storePushedObjects` finds no row in `repo.db` for a commit that has moved. A later push on top of fetched history therefore does not fill the trees and bytes of those old commits, and walks that history again on every push. Files at an old fetched commit that a push has not filled stay unreadable, as they were before the push. Commits still in `repo.db` are filled by a push as before. `TestHistoryFetch_FetchesOneAfterTheOtherAreEachTakenWhenTheirCommitRowsPassTheRoomTheMoveFrees` holds the rule.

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

A history file `history-NNNN.db` holds the five tables with the same physical names and the same DDL as `repo.db`, copied from its `sqlite_master`, so a read names the same table in whichever file it asks.

| Step | What happens | A crash here leaves |
|------|--------------|---------------------|
| 0 | Finish any half-done move (below). | — |
| 1 | Choose the rows (section 3) into a TEMP table of keys: tree ids for stages 1 and 2, commit ids for stage 3. Read only. | Nothing changed. |
| 2 | If there is no filling history file, create `history-NNNN.db` with the five tables, then save its `history_segment` row. File first, row second, as for objects files. | An empty file no row names. The next move reuses its number. |
| 3 | Set `pending = 1` on the filling file's row and commit `repo.db`. | `pending` with nothing copied. The next open deletes nothing and clears it. |
| 4 | Attach the filling file read-write. In one transaction on that file: `INSERT OR IGNORE INTO h.<table> SELECT * FROM main.<table> WHERE` key in the chosen set, for each table. Commit with `synchronous=FULL`. If SQLite answers that the file is full, roll back, seal it (`sealed = 1`, counts saved) and start the next number at step 2. | A hot journal in the history file. Opening it read-write rolls the partial insert back, so this is the same as step 3. |
| 5 | One `BEGIN IMMEDIATE` transaction on `repo.db`: delete from the five tables every row whose key the history file holds, update `row_count` and `bytes`, set `pending = 0` and `vacuum_due = 1`. | A hot journal in `repo.db`, rolled back on open. `pending` is still 1, so step 5 runs again. |
| 6 | `VACUUM` `repo.db`, then set `vacuum_due = 0`. | `VACUUM` is one transaction and rolls back whole. `vacuum_due` is still 1, so the next open vacuums. |
| 7 | Read the new size. If it is still above the lower mark, run steps 1 to 6 again for the same stage, eight rounds at most, then the next stage, then the next protected depth (section 3). Write the log line (section 9). | Rounds already done stay done. |

The history file is written and committed before any row leaves `repo.db`. For a moment a row is in both files. The reads (section 6) return it once, so readers never see a duplicate or a gap.

**A half-done move is found** by `pending = 1` or `vacuum_due = 1` on any `history_segment` row. `OpenRepoFile` checks this on every repository folder before it serves anything, and every move checks it at step 0. Finishing means: open that history file read-write (rolling back a hot journal), delete from `repo.db` every row of the five tables whose key that file holds (a primary key probe per row), clear `pending`, then `VACUUM`. Step 5 and the recovery are the same statement: delete every key the file holds. That is right for both, because a row in a history file is never needed in `repo.db`, and it needs no chosen set, which dies with a crash. The size of one round is estimated from a row's cost (230 bytes a link, 900 a tree, 1,250 a commit) with 20% added, and the next round measures again.

**Why not one transaction over both files.** SQLite can commit two attached files atomically in rollback-journal mode, through a super-journal. It is not used. The module's rule is that no transaction spans two files ([objects store](objects-store.md)). A crash would leave a super-journal and two hot journals, and a backup or a git push taken then would carry a pair that is only whole with those journals beside it. The two-step move with a finish on open needs no journal outside one file.

**Reclaiming space: full `VACUUM`, not incremental.** Measured with the module's own driver (modernc SQLite 3.41.2) on a 29.7 MB file of 130,000 link rows, moving 45,000 of them:

| Part | Time | Size |
|------|-----:|------|
| Copy into a new attached file | 123 ms | history file 10.2 MB |
| Delete from the main file | 394 ms | pages in use fell only from 29.7 MB to 25.4 MB |
| `VACUUM` | 111 ms | 18.3 MB |

Rows are keyed by random UUIDs, so deleting the oldest leaves holes across every page rather than whole free pages. Incremental vacuum only returns whole free pages: on the same pattern it reclaimed nothing, and switching a file to `auto_vacuum=incremental` needs a full `VACUUM` anyway. A full `VACUUM` costs about 0.1 s at 30 MB, needs free disk for one temporary copy of the file, and waits for readers through the busy timeout. Nothing in `repo.db` reads an implicit rowid (the full-text index is in the objects files), so its renumbering is harmless.

A whole move at 30 MB is about 0.6 s plus choosing the rows. With the links, one write in about 140 paid it; since G143 stopped them, about one in 1,900 does.

## 6. How reads find moved rows

Look in `repo.db` first, then in the history files, newest first. There is no view and no `ATTACH` on the connection the manager reads through. Each history file has its own read-only connection (`historyFiles.readers` in `historyfile.go`), opened on first use and kept. The list of files comes from `history_segment` and is asked only after a lookup missed in `repo.db`, so a read that `repo.db` can answer costs nothing more than before.

Because every file is read on its own connection, SQLite's limit of 10 attached files does not apply, and neither does any limit of ours (Q-63): twelve history files are read the same way as one. Nothing is ever read from a file twice for one key, because a key found in `repo.db` or in a newer file is not asked of an older one.

`historyfile_read.go` holds the one place that knows this:

| Helper | What it does |
|--------|--------------|
| `lookupRows` | Rows of one table for a list of keys, in chunks of 500: `repo.db` first, then, for the keys still missing, each history file from the newest. A row in both files (the moment between the copy and the delete) is returned once, from `repo.db`. |
| `commitsByID`, `commitByID`, `commitsBySHA`, `commitBySHA`, `liveCommitsByID` | Commit rows. The `ByID` and `BySHA` single-row forms answer `gorm.ErrRecordNotFound` as `First` did. |
| `treesByID`, `treesBySHA`, `liveTreesByID`, `treeIDsAndSHAs` | Tree rows. |
| `parentLinksOf`, `commitParentIDs` | `commit_parent` rows in `parent_index` order. A commit with no parent asks the history files once. |
| `blobLinksOf`, `subtreeLinksOf`, `subtreeIDsOf` | `tree_blob` and `tree_subtree` rows by tree. |
| `commitChainIDs` | Ancestors, newest first. With no history file it is the recursive query of `CommitChainIDs`. With history files it walks one level at a time in Go: each level's parents are read through `parentLinksOf`, so a walk crosses from `repo.db` to any history file and back. |
| `blobsAtCommit` | Files at a commit through links, for repositories whose trees are still linked. Same split: the recursive query, or a walk by level through the link helpers. |
| `commitIDsOfRepository`, `resolveNodeType`, `neighborhoodEdges` | The graph's reads: commit ids of the repository, which table an id is in, and the edges of the five moved tables from every history file. |

Reads that use them (listed from the code after G142):

| Read | Where | How it finds moved rows |
|------|-------|-------------------------|
| Log, with or without a path | `walkCommitChain`, `commitLinksOf`, `commitFieldChecker` in `git_impl_fileops.go`, `commitrows.go` | `commitChainIDs`, then commits, parent links and tree SHAs through the helpers. |
| Diff, ReadFile or ListDirectory at an old commit | `resolveRef`, `rootTreeOf`, `loadTree`, `findBlobAtCommit` | Commit by id or SHA and tree by id or SHA through the helpers. |
| Clone and fetch | `storedCommitBytes`, `storedTreeBytes`, `commitObjectStored`, `git_smarthttp_file_snapshot.go` | Commit rows by SHA, tree rows by SHA and parent links through the helpers. |
| Graph neighbourhood, graph query | `nodesAtBranchHead`, `traverseNeighborhood`, `resolveEntityID`, `hydrateNodes` | `commitIDsOfRepository`, `neighborhoodEdges`, `resolveNodeType` and the live-row helpers. |
| Rebase, merge, merge base, tags | `ownCommits`, the rebase and merge commit writers, `mergeBase`, `CreateTag`, the push tag paths | Commit rows and chains through the helpers. |
| Push and fetch deciding what is new | `commitRowExists`, `linkCommitParents`, `storePushedObjects`, `IndexPushedBranch` | Commit by SHA through the helpers, so a moved commit is never stored a second time. |

Writes keep the table names and write to `repo.db` only. A tree whose rows moved is found by `storeTree` through the helpers, so a write that needs it again does not store a second row.

**Another handle on the same folder** needs no callback. A second `RepoFile` asks `history_segment` on its own connection when a lookup misses, and opens the files it names. A file that is in `history_segment` and missing on disk is `ErrHistoryFileMissing`, answered as "the repository could not be read" (G148), and no read creates a file.

## 7. History files and the objects files

| | Objects files | History files |
|---|---|---|
| Name | `objects-NNNN.db` | `history-NNNN.db` |
| Holds | object bytes by SHA, and the full-text index | rows of the five index tables, same physical names |
| Table in `repo.db` | `object_segment` | `history_segment` |
| Filled by | every `Put` | a move |
| Cap | 40,000,000 bytes, `max_page_count` | the same |
| Sealed | when the next object does not fit; opened `mode=ro`, never written again | when the next move does not fit; the same |
| Read by | `Get` (Bloom filter, newest first) and `QueryAll` (own connection, 10 a batch) | the helpers of `historyfile_read.go`, one read-only connection per file |

Shared with the objects store:

- `openObjectstoreDatabase` and `objectstoreURI`: page size, `max_page_count`, busy timeout, `mode=ro` for a sealed file;
- `repoFileMaxBytes`, `repoFilePageBytes`, `usedDatabaseBytes`, `databaseIsFull`;
- the roll-over order: create the next file first, then save its row;
- the missing-file rule: `stat` before use, a missing file named by a row is an error (a new `ErrHistoryFileMissing`, shown as "the repository could not be read" through `repositoryUnreadable`, G148), and nothing creates a file on a read;
- in backup, `copySealedFile`, `sameFileContent` and the `-journal` rule.

New:

- `history_segment`, with `pending` and `vacuum_due` for the move's finish on open;
- choosing the rows, the move steps and the finish (`historyfile*.go`);
- the read helpers and their one read-only connection per history file (`historyfile_read.go`), which the read sites of section 6 call in place of reading the five tables directly.

Not reused:

- The Bloom filter. A lookup finds a key through each file's primary key, so a filter would save one index probe per file and cost a filter rewrite in `repo.db` on every move.
- The fit check (`objectFootprint`). The copy is one bulk `INSERT ... SELECT`, and SQLite's own `max_page_count` refusal decides that a file is full.
- `QueryAll`. It merges rows of one kind in batches of 10 attached files. The history reads need single keys and ancestry walks, so each file has its own connection and nothing is attached.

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

The operator's log may name the mechanism (D-35). The lines begin with `[history-move]`:

| Level | When | Fields |
|-------|------|--------|
| info | a move finished: "repository index rows moved to a history file" | folder, rows moved per table, `repo.db` bytes before and after, protected depth, duration |
| warn | the same line, when `repo.db` is still at or above 30 MB after the move, or the protected depth fell below 50 | the same |
| warn | a half-done move was finished on open | folder, history file number |
| error | a move failed | the cause with its path |

The catalog entry's `SizeBytes` stays the folder's total (`repositoryFolderBytes`): `repo.db`, history files and objects files. A move changes it only by what `VACUUM` returns.

**Last resort.** `ErrRepositoryFull` stays, still answers 507, and is returned only when a write is refused as full, a move then runs, and the write is refused again: the move failed or found nothing it may move. Its text names no file and no limit:

```go
var ErrRepositoryFull = errors.New("this repository cannot take new changes right now")
```

The push's rejected-ref status (`pushFailureMessage`) uses the same text. The cause goes to the operator's log at error level through `hiddenStorageFailure`. The tests of G133 that expect the old text change with it.

What an import or fetch job answers (job error, branch error, `FetchBranch`, `ImportRepo`, `CancelImport` and the import-failed event):

| Cause | Text the caller reads | Where |
|-------|-----------------------|-------|
| A row refused as full after the move | the `ErrRepositoryFull` text | `plainStoreError` |
| The repository is locked by another write | the `ErrRepositoryBusy` text, "the repository is busy right now; try again" | `plainStoreError` |
| Any other failure to store rows | "the repository could not be read" | `plainStoreError` |
| A read that fails in `FetchBranch`, `ImportRepo`, `GetImportStatus` or `GetFetchBranchStatus` (decision D-35) | the same two texts, by the same rule; the cause goes to the operator's log only | `plainStoreError` |
| A clone step that failed on a local file or on a full disk | "the repository could not be read", after the step's name where the job had one | `plainCloneError` |
| Any other clone failure (the source cannot be reached or refuses), a file over 32 MiB | the cause, as before | `plainCloneError` |

If even the failure record cannot be written, the job keeps its last status and the operator's log says so with the job id.

## 10. Decided points and what stays open

Decided by the owner on 2026-11-30:

1. **Past 10 history files** (Q-63): there is no limit. Moves never stop at 10 files. Reads open each history file on its own connection (section 6), so any number of files is read the same way.
2. **Old link rows** (Q-62): they move like the other rows. They are not deleted.
3. **The move runs inside the write** that crosses 30 MB (Q-64), so about one write in 1,900 waits about 0.6 s more (one in about 140 before G143 stopped the links).

Taken as proposed:

4. **Blob rows stay** in `repo.db`, about 500 bytes per tool write. After G143 they are about a tenth of the growth. They are left to G143 or a later issue.
5. **The catalog shows the folder total only.** The `repo.db` size goes in the log line, because a separate size on the catalog entry would change its JSON document, which refuses unknown fields.
6. **Backup scripts in other repositories.** `projects/hub-steward-deployment` and `mwanachama-deployment` change in the same release as section 8 (TD-7271).

Tests of the moves around a refusal and of the jobs:

| File | What it holds |
|------|---------------|
| `historyfile_retry_test.go` | A tool write and a push refused as full under the move mark are taken on the second try. |
| `historyfile_fetch_test.go` | A fetch short of room or at the cap moves old rows and completes; the merge lock is not held over the walk; a refused row fails the whole fetch in plain words. |
| `historyfile_import_test.go` | The same for an import and the fetch of its default branch. |
| `historyfile_repeat_test.go` | A move that stayed over the mark is not run on every write, and runs again after enough growth, on a full refusal and at the next crossing. |

## Files the build touches

`historyfile.go`, `historyfile_move.go`, `historyfile_read.go` (new); `repofile_cap.go` (constants); `repofile.go` (history handle, finish on open); `queries.go` (the edge shapes split so history files reuse them); the read sites of section 6; the write paths of tool writes, merge, rebase and push, and of import and fetch jobs (`git_impl_fetchbranch.go`, `git_impl_import.go`) (the move); `errors.go` (`ErrRepositoryFull` text); `repofile_backup_folder.go`; `git.operations.json` (507 stays).
