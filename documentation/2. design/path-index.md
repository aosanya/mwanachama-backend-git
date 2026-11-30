# head_file: a path index of the files at each live branch head

Hub issue G145, phase 11 of the 40 MB split ([split design](repository-file-split.md), "Decided 2026-11-27"). It follows [trees and commits](../3.%20implementation/trees-and-commits.md) and [index history files](../3.%20implementation/index-history-files.md). Built in the order at the end of this page. The three owner answers of section 9 (Q-65, Q-66, Q-67) are applied.

Code was read as committed at `072f79c`. Another change to graph query, keyword search, edge copy and the push path was uncommitted at that time. Points marked **Recheck** depend on it.

## 1. Tables

```sql
CREATE TABLE IF NOT EXISTS head_file_branch (
  branch_key     INTEGER PRIMARY KEY,
  branch_id      TEXT NOT NULL UNIQUE,
  head_commit_id TEXT NOT NULL,
  tree_sha       TEXT NOT NULL,
  row_count      INTEGER NOT NULL,
  bytes          INTEGER NOT NULL,
  no_room        INTEGER NOT NULL,
  fold_ready     INTEGER NOT NULL DEFAULT 0);

CREATE TABLE IF NOT EXISTS head_file (
  branch_key INTEGER NOT NULL,
  path       TEXT NOT NULL,
  blob_sha   BLOB NOT NULL,
  PRIMARY KEY (branch_key, path)) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS head_file_fold (
  branch_key INTEGER NOT NULL,
  folded     TEXT NOT NULL,
  path       TEXT NOT NULL,
  PRIMARY KEY (branch_key, folded, path)) WITHOUT ROWID;
```

| Column | Meaning |
|--------|---------|
| `branch_key` | A short integer for the branch (Q-67). `head_file` repeats it in every row instead of the branch id. |
| `path` | The full path from the root, `/` between names, bytes as git has them. Default `BINARY` order. This is the exact key, so two files whose names differ only in capitals are two rows. |
| `blob_sha` | 20 bytes. Blob rows hold hex text, so a join uses `lower(hex(blob_sha))`. |
| `head_commit_id`, `tree_sha` | The head and root tree that the rows describe |
| `bytes` | Estimate: 110 plus twice the path length for each row. The folded rows hold the path again. |
| `fold_ready` | The version of the folding rule that wrote the folded rows (section 2). It is 2 today. A list written by an older release has 0, or 1 for the first folding, and is not fresh. |
| `no_room` | 1 when the branch has no rows because the file is nearly full. `row_count` and `bytes` then keep the estimate the branch had. |

The folded copy, `head_file_fold`, answers a folder search without regard to capitals in every language (Q-65, Q-73). It is a second table, not an index, because SQLite `lower()` and `LIKE` change the letters A to Z only, so an accented, Greek or Cyrillic capital would still have to match in case. The folded text is made in Go and stored.

### The folding rule

`foldPath` (`head_file_fold.go`) does two things in this order (Q-73, Q-79). It composes the text to Unicode NFC, `norm.NFC` of `golang.org/x/text`, then applies full Unicode case folding, `cases.Fold()` of the same module (already in the module graph, now a direct requirement). A path made only of ASCII bytes takes the fast path, `strings.ToLower`, which gives the same answer. The rule is per character once composed, so a folded prefix is a prefix of every folded path that starts with the folded text.

| Search | Finds |
|--------|-------|
| `été/` | `Été/`, `ÉTÉ/`, `été/` |
| `ΟΔΌΣ/` or `οδός/` | every spelling of the Greek word, final sigma included (`ς` folds to `σ`) |
| `МОСКВА/` | `Москва/`, `москва/` |
| `STRASSE/` or `straße/` | `Straße/`, `strasse/`, `STRASSE/` (`ß` folds to `ss`) |

| `café/` typed with `e` and a combining accent | `café/` written with the single letter, and the reverse |
| `VIỆT/` | `việt/` written with the single letter, with `e`, a dot below and a circumflex, or with the two marks in the other order |

The exact key is not composed, so `café/` written both ways is two files and both are listed. A prefix may end in the middle of an expansion (`stras` finds `Straße/`). A prefix that ends on a letter whose combining mark was not typed yet does not find the composed letter: `cafe` does not find `café/`, because composing `café` makes `é` one character. Searching `cafe/` finds only a folder spelled `cafe/`.

### Which paths get a folded row

A path that folding does not change (`docs/guide.md`) is its own folded text, so the exact key already answers a search for it. Only a path that folding changes (`Docs/Guide.md`, `Été/a.md`) gets a row in `head_file_fold`. A search takes the union of two ranges: the folded prefix on `head_file.path`, and the folded prefix on `head_file_fold.folded`. A path that starts with a folded prefix as written also starts with it once folded, so the first range never returns a wrong file. The exact key stays unchanged: two files that differ only in capitals are two rows of `head_file`, and both are listed.

### Space

Measured with the committed code on 18,388 paths of the local mwanachama folders (average length 79.7 bytes, 6,636 of them changed by folding), one branch, used bytes as in section 5:

| Rows | Bytes | A row |
|------|-------|-------|
| `head_file` alone | 2,506,752 | 136 |
| with the earlier index on `lower(path)`, every path | 6,393,856 | 347 |
| with `head_file_fold`, only the changed paths | 4,009,984 | 218 |

Composing before folding adds no column and no row to a path that is already composed. A path written with combining marks is changed by the rule, so it gets a folded row even when it holds no capital. The figures above were measured before composing, and the paths of the sample hold no combining marks, so they stand.

The folded rows add 1,503,232 bytes, 81 a row, a little over half of the list, when about a third of the paths hold a capital. Every path with a capital is a folded row, so a repository in which every path has one pays what the earlier index paid, 211 a row. The estimate in `bytes` is not changed: it stays below that worst case, as it did for the earlier index. The drop point of section 5 counts it as before.

### Lists written before this change

A `head_file_branch` row whose `fold_ready` is not the current version (0 before the first folding, 1 for the folding that did not compose) is not fresh, so a query answers from the trees (the files are filtered in Go by the same folding) and asks for a rebuild of the default branch. A head move on such a branch walks the new tree and writes the list again with the folded rows, as it does after a tree problem. Opening a repository adds the column when it is missing, creates `head_file_fold` and drops the earlier `head_file_folded` index; no tree is walked then.

A file is every entry that `isWalkedFile` accepts: not a folder and not a submodule. Mode is not stored.

A branch is **fresh** when its `head_file_branch` row has `no_room = 0` and the current `fold_ready` (2) and the same `head_commit_id` as the branch row. Any other state means "do not use the rows". This also catches a head moved by an older release that does not know the table.

### Where the tables are declared

| Choice | Result |
|--------|--------|
| In `git.blueprint.json`, with the per-repository prefix | Every domain spec must name two new roles. The shared database gets the tables. `spec.Migrate` has no `WITHOUT ROWID`. |
| Beside the blueprint, as fixed names, like `object_segment` and `history_segment` | **Chosen.** `repo.db` holds one repository, so no prefix is needed. |

They are created when a `RepoFile` on `repo.db` is opened, next to `createHistorySegmentTable`. The manager gets a nil-able handle, `headIndex`, as `m.history` is. The shared database and the old single-file layout have no tables and no index work.

The history move copies only commits, commit parents, trees and the two link tables, so `head_file` never leaves `repo.db`. Backup copies it inside `repo.db`.

## 2. Queries

### A folder is a range

`folders` means "path starts with this text, whatever the capitals". `docs/des` matches `docs/design/a.md` and `Docs/Design/a.md`, as today (Q-65).

| Prefix | Condition |
|--------|-----------|
| Empty (the root) | No path condition |
| Any other `p`, folded by the rule above | `path >= p AND path < upper(p)` on `head_file`, together with `folded >= p AND folded < upper(p)` on `head_file_fold` |
| `p` made only of `0xFF` bytes | `path >= p` and `folded >= p` |

`upper(p)`: remove trailing `0xFF` bytes, then add 1 to the last byte. SQLite compares these values byte by byte, so the result need not be valid UTF-8. Valid UTF-8 never holds `0xFF`, so for such a prefix it is one added to the last byte. `docs/design/` gives `docs/design0`.

Checked in a scratch SQLite test (not committed): 8,924 random paths and 3,009 prefixes, with accented letters, an emoji, `U+10FFFF`, bytes `0xFE` and `0xFF`, `%`, `_` and the empty prefix. No difference from `strings.HasPrefix`.

The query plan for each range is a `SEARCH` on the primary key of its table. For `LIKE` it was the branch only. An exact path is a `SEARCH` on the primary key of `head_file`.

`LIKE` ignores the case of ASCII letters only. It did not match `Été/a` for `été/%`; the folded ranges do (Q-73).

Several folders: fold every prefix, drop a prefix that starts with another prefix in the list, then take one `SELECT` per prefix joined by `UNION ALL`. No file comes twice and each part uses the key.

### Suffix and file_types

`file_types` is a suffix match on the path. It cannot use the key. Keep today's `path LIKE '%' || escaped ESCAPE '\'`, applied to the rows left by the branch and folder ranges. Today's answer does not change. With both filters, the folders are OR'ed, the types are OR'ed, and the two groups are AND'ed, as now.

## 3. Every place a head moves

"Tx" means: runs inside a `repo.db` transaction today.

| Function | File | What it does | Tx | Needed |
|----------|------|--------------|----|--------|
| `updateBranchHead`, behind `advanceBranchHead` and `moveBranchHeadFrom` | `git_impl_branch.go` | Moves a head. All the next six rows use it. | No | Becomes the transaction below and keeps its compare |
| ... from `writeFileLocked` (`WriteFile`, `DeleteFile`) | `git_impl_fileops.go` | New commit. Merge lock; moves only from the head it read and retries. | No | Covered by `updateBranchHead` |
| ... from `mergeIntoDefault` (two fast-forwards), `mergeIntoDefaultByFileMaps` | `git_impl_branch.go` | Default head moves. Merge lock. | No | Also drop the source rows |
| ... from `mergeIntoDefaultByTrees` | `git_impl_merge_trees.go` | Default head moves. Merge lock. | No | Also drop the source rows |
| ... from `rebaseOnto` (two places) | `git_impl_rebase.go` | Branch head moves. Merge lock. | No | Covered |
| ... from `indexPushedBranchFrom` (`IndexPushedBranch`) | `git_impl_push.go` | Push through the on-disk clone. No lock. | No | Covered |
| ... from `runFetchBranch` (fetch job) | `git_impl_fetchbranch.go` | Background job. No lock. Error ignored. | No | Covered |
| `moveBranchHeadIfUnmoved`, through `movePushedBranch`, from `recordFilePushRows` | `git_impl_push.go`, `git_smarthttp_file_record.go` | Push into a repository folder. No merge lock. | **Yes** | Call the index step in that transaction |
| The same, from `convertRun.moveRef` | `convert_rows.go` | Converter places a branch | **Yes** | The same |
| `CreateBranch` | `git_impl_branch.go` | New branch with the source head. No lock. | No | New transaction: branch row and copied rows |
| `mergeBranch`, also reached from `CompleteMergeRequest` | `git_impl_branch.go` | The source is merged, including "nothing to merge" | No | Drop the source rows unless it is the default |
| `DeleteBranch`, from the API, `deleteBranchesForRun` (rollback), `deleteBranchRow` (`git_smarthttp_file.go`), `deleteBranchRowForRef` (`git_smarthttp.go`) | `git_impl_branch.go` | Marks deleted | No | New transaction: mark and drop rows |
| `DeleteRepo`, `PurgeRepo` | `git_impl_repo.go` | Marks every branch deleted | No | New transaction: empty both tables |
| `InitRepo`, `findOrCreatePushedBranch` | `git_impl_repo.go`, `git_impl_push.go` | Branch with no head | Only inside a push | Nothing |
| `upsertStubBranchNamed` (import job) | `git_impl_import.go` | Sets `sha` of a stub, not `head_commit_id` | No | Nothing. Import is refused for repository folders. |
| `FetchBranch`, `updateBranchFetchStatus` | `git_impl_fetchbranch.go` | Status only | No | Nothing |
| `copyBranches`, `linkDeletedBranches` | `convert_rows.go` | Empty heads, then heads of deleted branches | No | Nothing: neither is a live head |

Rollback moves no head. It only deletes branches. Tags, tag push and merge request status move no branch head.

### Transaction rule

1. A live branch head changes, or a branch is deleted, only in a `repo.db` transaction that also changes `head_file` and `head_file_branch`.
2. The transaction takes the write lock first (`takeWriteLock`), then reads the branch row.
3. The index step goes from `head_file_branch.tree_sha` to the new root tree. It does not trust the caller's idea of the old head.
4. Every call inside uses `m.withDB(tx)`. The pool has one connection, so a call on the outer handle would hang.
5. `recordCommitInCatalog`, events and the history move stay outside.
6. Inside a push or the converter, the same function becomes a savepoint.

Commits, trees and blobs are still written before the transaction, as today. A crash leaves unused rows, never a wrong index.

Rule 3 matters. A push into a repository folder does not take the merge lock, so it can land while a write is being built. The write then loses the compare on the head and is made again on the new head (G150, see [Moving a branch head](../3.%20implementation/branch-head-moves.md)). The index stays equal to the head that wins.

### The cases

| Case | Index step, one function for all |
|------|----------------------------------|
| Branch has a row | Apply the difference from its tree to the new tree |
| No row (new branch, pushed branch, merged branch written again) | Copy the rows of an indexed branch: the source for `CreateBranch`, else the default. Then apply the difference. |
| No row and nothing to copy | Leave it unindexed. After the commit, rebuild the default branch if it has no rows. |
| Merged or deleted | Delete its rows and its row |

Copying 18,388 rows took 16 to 30 ms, against 288 ms to walk the tree.

## 4. The difference between old and new

Use the phase 10 comparison: a `treeReader` and the walk of `diffTrees` (`treecompare.go`). It opens only folders whose SHA differs. A one-file change opens one tree per folder level on each side.

`diffTrees` returns `FileDiff`, which has no SHA. Give the walk a callback with path, old SHA and new SHA, and let `Diff` and the index share it. Apply deletes first, then `INSERT OR REPLACE`. A mode-only change writes nothing.

`git_impl_merge_trees.go` already knows which folders a merge changed, but the index does not use its plan. One path for every head move is simpler and gives the same rows.

| Situation | What happens |
|-----------|--------------|
| A tree row moved to a history file | `loadTree` finds it there. Head trees are never moved, but the old indexed tree may have been. Same result, one more file read. |
| The old tree cannot be loaded (`errTreeNotStored`, missing history file) | Delete the branch rows and write the whole new tree |
| The new tree has a stub (`errTreeNotStored`: fetch stub, some converted rows) | Delete the branch's rows and its row. Queries use today's file reader. The index step never rebuilds or stores trees. |
| A tree fails its hash check | The same as a stub. The head move succeeds. Reads report the fault as today. |

An index step that fails for any of these reasons never fails the head move.

The step opens the trees of the changed path again, on the old side and on the new side. A one-file write in a folder two levels down opens four more trees than before; the number does not grow with the files in the repository (`graph_head_files_test.go` holds the bounds).

## 5. Size

### Measured

Committed code, scratch folder, real repository folders with trees and blob rows made by the module. Paths are the file paths of the local mwanachama repositories, average 57.5 bytes. Used bytes are pages less free pages.

| Measure | 256 files | 18,388 files |
|---------|-----------|--------------|
| `head_file`, one branch | 36,864 B, 144 a row | 2,519,040 B, 137 a row |
| `head_file`, three branches | 110,592 B, 144 a row | 7,606,272 B, 138 a row |
| Rows inserted in random order | 128 a row | 139 a row |
| SHA stored as hex text | 160 to 181 a row | 160 a row |
| Integer branch key instead of the UUID | 96 a row | 96 to 97 a row |
| Ordinary rowid table | 240 to 245 a row | 243 to 244 a row |
| Blob rows with their indexes, a file | 400 B | 394 B |
| All head trees | 114,688 B | 2,560,000 B |
| Walk the head tree | 9 ms | 288 ms |
| Insert one branch | 1 ms | 55 ms |
| Folder range, 9,766 rows (`LIKE`) | | 0.6 ms (2.1 ms) |
| Suffix filter over one branch | | 2.9 ms |

The design page's estimates were low. 256 files on 20 branches is about 740 KB, not 600 KB. 100,000 files on 3 branches is about 41 MB, not 36 MB.

### What large means

`repo.db` stops at 40,000,000 bytes. The history move starts at 30,000,000 and aims for 20,000,000. It cannot move blob rows, head trees or `head_file`.

| Per file | Bytes |
|----------|-------|
| Blob rows (one for each version of each path, so edits add more) | about 395 |
| Head trees | about 140 |
| `head_file`, each indexed branch | about 140 |

At 18,388 files `repo.db` was 10.4 MB before any index. Four indexed branches pass 20 MB. Eight pass 30 MB. At 100,000 files the blob rows alone are 39 MB, so such a repository does not fit with or without the index.

Measured with rows the move cannot take, standing in for a large index, and 150 commits of history:

| Unmovable rows put `repo.db` at | Result |
|---------------------------------|--------|
| Under 30 MB after one move | First move 8.3 s, down to 26.3 MB at protected depth 0. Later calls under 10 µs. |
| Over 30 MB after the move | First move 5.5 s. Then every write ran the move, logged a warning and took 0.5 to 0.76 s, against 5 to 105 ms. Recent history left `repo.db`. |

By the code (not measured here), a write at the 40 MB cap answers `ErrRepositoryFull`.

A full database cannot be survived with a savepoint. In a scratch test, a loop of inserts that hit the page cap rolled back the whole transaction, with the head update made before the savepoint. A single large statement rolled back only itself. So the index must stay inside a budget, and a full error must be retried without it.

### Rules considered

| Rule | How | For | Against |
|------|-----|-----|---------|
| A. Budget, default branch first | At most 6,000,000 estimated bytes, about 42,000 rows. A branch is wholly in or out. | Predictable. The default stays fast. | Some branches of a large repository are slower to search |
| B. Default branch only, past a file count | Above a set number of files, only the default is indexed | Very simple | Slow for every other branch, even with room. A huge default still fills the file. |
| C. No budget, drop when full | Index everything; drop it all on a full error or a failed move | No number to choose | Repeated drop and rebuild. The move runs on every write first. |
| D. A separate file for the index | Its own 40 MB | No pressure on `repo.db` | No single transaction with the head. Against the decided design. |

### Decided: rule C, with a rebuild point well below the drop point (Q-66)

Every live branch keeps its list until the main file is nearly full. Then no branch keeps it.

1. **Drop point.** Before the index step writes, it adds its estimated change to the used bytes of `repo.db` (pages less free pages). Past 30,000,000, the step deletes every list and marks every branch `no_room`. The branch being moved keeps its row, with the estimate.
2. **Rebuild point.** A branch marked `no_room` is tried again only at a later head move of its own, when used bytes plus its estimate are under 20,000,000. The gap of 10,000,000 stops a build and drop loop.
3. **The lists leave first.** Before the history move lowers the protected depth below 50, it deletes every list and marks every branch `no_room`, so the drop always comes before the move.

If a transaction that moves a head answers "database is full", it is run again with the index step replaced by "delete every list". The history move that the caller runs on a second full answer then finds room, because the lists are gone. `ErrRepositoryFull` is answered only when it would be answered without the index.

A branch that has no row, whose head is not empty and for which no fresh list can be copied, stays unindexed until the default branch is rebuilt (section 6).

The move running on every write because of blob rows alone exists today. This phase does not fix it. It must only not cause it.

## 6. Rebuild

For one branch:

1. Read the head and its root tree SHA. No lock.
2. Walk the tree into memory. No lock and no transaction. Trees are named by their content, so they cannot change under the walk. A row the move takes meanwhile is found in the history file.
3. Take the merge lock and open a transaction.
4. Read the branch again. If it is deleted, stop.
5. Check the budget. Replace the branch's rows with the walked rows.
6. If the head moved, apply the difference from the walked tree to the current tree. This is the ordinary index step, so there is no retry loop and no move is missed.
7. Write `head_file_branch`. Commit.

The lock covers the insert (55 ms for 18,388 files) and a small difference, not the walk. In the code (`rebuildHeadFiles`) the transaction of step 3 is the write lock of the repository file, which every head move takes first, so the rebuild does not take the merge lock at all; that also lets a caller that already holds the merge lock start a rebuild. A push does not take the merge lock; the write lock of step 3 and the re-read of step 4 cover it.

| When | What runs |
|------|-----------|
| Converter | After `linkRows`, before `VACUUM`: every live branch, default first | (`rebuildEveryHeadFileList`)
| Opening a repository, older ones included | Create the tables. Delete rows of branches that are gone. No tree is walked. |
| After a head move, the default branch has no fresh rows and is not marked `no_room` | Rebuild the default branch, outside the move's transaction (`ensureDefaultHeadFiles`, called after `updateBranchHead` and after a push into a repository folder) |
| A query finds the default branch missing or stale | Answer from the walk, then store the walked rows if the budget allows. A failure is logged only. |
| A head move on a branch with a stale row | The ordinary step repairs it, since it starts from the stored tree |
| Merged branch | Not rebuilt unless it is written again |

A query never builds another branch. A merged branch that is only read would get its rows back, which the decided design drops, and telling a merged branch apart needs an ancestry walk. Other branches gain rows at their next head move.

A wrong row under a matching head cannot be detected. The tests compare the table with a full walk, and deleting a `head_file_branch` row forces a rebuild.

## 7. QueryGraph

**Recheck** all of this section after the uncommitted graph work lands. It replaces the reachable set with a files-at-head reader (`graph_head_files.go`), matches tags by content, and changes how reference edges are found.

| Branch | Path of the query |
|--------|-------------------|
| Fresh | One statement: `head_file` ranges and suffixes, joined to blob rows, then today's keyword, signal, order and limit |
| Missing, stale, `no_room`, shared database | Today's path: read the head files, then filter their blob rows |

- The freshness test is part of the same statement (join `head_file_branch` to the branch row on `head_commit_id`), so a push between two statements cannot mix heads. An empty answer is then checked once: if the branch is not fresh, take the other path.
- Join blob rows on `b.sha = lower(hex(h.blob_sha)) AND b.path = h.path AND b.deleted = false`. With `NOT b.deleted` the plan scanned the blob table. With `b.deleted = false` it used the path index.
- Several blob rows can share a SHA and path. Keep the newest, as `blobsForFiles` does. A file with no blob row is not a result, as now.
- The join also avoids binding one parameter for every file on the branch, as the committed query does.
- Both paths must give the same answer. They use one filter builder, so the folder range also applies to `b.path` in the fallback.
- The fallback may skip folders that no prefix can match.
- Reference edges are found only among the returned files. **Recheck** how the new reader finds other rows with the same content; `head_file` has no index by SHA.

Acceptance (TD-7088): in a repository of 20,000 files, a folder filter on a fresh branch opens no tree.

### As built

`QueryGraph` (`git_impl_graph.go`) runs `queryGraphFromHeadFiles` first on a repository folder. The blob rows of the files come from a subquery on `head_file` joined to the blob rows on content and path, grouped by path, taking the highest row number (the newest row, as `blobsForFiles` does). The subquery also names the freshness test, so a branch that is not fresh matches no row. An empty answer is then checked once with `freshHeadFilesOf`; if the branch is not fresh, the query goes on to today's path, which reads the head files and filters their blob rows. A query on the default branch that took today's path asks for a rebuild of the default branch afterwards.

The suffix condition of both paths is `graphSuffixCondition`, a `LIKE`. A folder is the pair of ranges of section 2 on the fresh path, a `UNION` inside `h.path IN (...)`; the path from the trees keeps the files whose folded path starts with a folded prefix (`blobIDsUnder`). Prefixes that start with another prefix are dropped in both. The reference edges need only the content hash of each returned blob, so the fresh path reads no tree for them. `head_file_graph_test.go` holds the count of tree opens, the equality of the two paths and the case-blind folders.

## 8. What a person sees

Decision D-35: no push, API or tool answer names `repo.db`, objects, history files, size limits, segments, ATTACH, conversion or folder paths.

| Event | What the person sees |
|-------|----------------------|
| The index cannot be kept (size, stub, failed hash check, full error that the retry solves) | Nothing. The push or write succeeds. A search gives the same answer, perhaps more slowly. |
| The repository is full even without the index | Today's `ErrRepositoryFull`: "this repository cannot take new changes right now" |
| A tree cannot be read during a fallback query | Today's plain read error |

There is no new error, field or message. Log lines for the operator may name the table and sizes.

## 9. Open points for the owner

| # | Question | Answer |
|---|----------|--------|
| 1 (Q-65, Q-73) | Someone searches the folder `Docs/` but it is written `docs/`. What should they get? | The files, as today, and the same for every language, not only A to Z. The exact key stays, so two files that differ only in capitals are both listed. A folded copy answers the search. |
| 2 (Q-66) | Which branches keep the quick list in a very large repository? | All, until the main file is nearly full, then none. The rebuild point is well below the drop point and the drop comes before the history move. |
| 3 (Q-67) | May the list use a short number for each branch? | Yes, a short integer. |
| 4 | A repository of about 100,000 files does not fit today, with or without the list. Must we support it now? | Not answered. The page recommends: not now, and record the limit. |

## Order of build

| Todo | Covers |
|------|--------|
| TD-7085 | Red tests: the table equals a walk after each row of section 3; ranges equal a directory walk; budget and full-file cases |
| TD-7086 | Tables, one head-move transaction, the index step, the three guards |
| TD-7087 | Rebuild and the converter |
| TD-7088 | QueryGraph |
