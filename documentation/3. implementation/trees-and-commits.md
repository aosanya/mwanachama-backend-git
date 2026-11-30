# Trees and commits as entries and fields

Hub issue G142, phase 9 of the 40 MB split ([design](../2.%20design/repository-file-split.md)). In a repository folder a tree is one row holding its entries and a commit is one row holding its fields. Their raw bytes are rebuilt from those rows and checked against the SHA. A path is found by walking trees from the commit's root, one tree per folder, at any depth.

## Which repositories

| Repository | Trees and commits | Reads |
|------------|-------------------|-------|
| A `RepoFile` on `repo.db` (a repository folder) | Stored as entries and fields, as on this page | Walk trees |
| A `RepoFile` on any other file name (old single-file layout, not yet converted by G139) | Written as before: one tree row per path with raw bytes | Walk trees, since its rows carry raw bytes. Reading file bytes still answers `ErrRepositoryMustBeConverted` (G136) |
| The shared-database manager (`NewGitManager` with no `RepoFile`) | Unchanged | Unchanged: the recursive query `BlobsAtCommit` |

`treesAsEntries()` (the bytes live in the objects store) chooses how trees and commits are written. `readsByWalking()` (any `RepoFile`) chooses how they are read. The blueprint is unchanged. The shared-database manager still needs `tree_blob`, `tree_subtree`, `data` and the tree row's `path`.

## What a row holds

| Object | Row in a repository folder | Raw bytes kept when |
|--------|----------------------------|---------------------|
| Tree | One row per SHA: `sha`, `entries` (JSON list of name, mode, SHA), `size`. No `path`. | The entries, written in their stored order, do not give back the same bytes. Examples are a mode written `040000` instead of `40000`, or entries out of git's order. |
| Commit | `sha`, tree (`tree_id`), parents (`commit_parent`), author and committer name, email and time, message, `size` | The fields do not regenerate the SHA: a `gpgsig`, `encoding` or `mergetag` header, a time zone other than UTC, or an empty pushed author |
| Blob | As in G136: a row per write or per pushed path, with its path. Bytes are in the objects files. | Never |

Entry modes are stored as six octal digits (`100644`, `040000`). The reader accepts every spelling G136 wrote (`100644`, `0100644`, `040000`, `0040000`, `40000`).

| File | Holds |
|------|-------|
| `treeentries.go` | Entry rows, mode parsing, encoding entries to bytes, `treeRegenerates`, git's tree order |
| `commitfields.go` | `regeneratedCommitBytes`, `commitRegenerates` |
| `treerows.go` | `storeTree`, `loadTree`, `storedTreeBytes` |
| `treewalk.go` | `treeAt`, `fileAt`, `filesUnder`, `replaceAt` |
| `treereads.go` | `rootTreeOf`, the walked `ReadFile`, `ListDirectory` and file list of a commit |
| `commitrows.go` | `commitLinksOf` (tree and parent SHAs in batches), `storedCommitBytes`, the `Log` check |
| `folderwrites.go` | The folder route of `WriteFile`, merge and rebase; `storeCommit`, `storeTreesOfFiles`, the root links |

## Writing

| Path | What happens |
|------|--------------|
| `WriteFile`, `DeleteFile` | `replaceAt` loads the trees on the path, changes one entry, and stores only those trees. A file three folders deep adds four trees whatever the file count. A rewritten file keeps its mode. A folder left empty is dropped. Deleting the last file leaves the empty tree as root. |
| Merge, rebase | `storeTreesOfFiles` builds the trees of the merged file map and stores each tree once by SHA. The merge algorithm is unchanged (G143). |
| Push, tag push, fetch | Each tree read from the pack is stored once by SHA (`pushedTreeRowID`, `fetchedTreeRowID`). A pushed commit keeps raw bytes only when its fields do not regenerate it (`commitDataToKeep`). |

A commit counts as recorded when its row has raw bytes or a size (`commitObjectRecorded`). Without this, a second push would walk the whole history again.

New trees are sorted in git's own order, where a folder compares as its name plus `/`. go-git's `Tree.Encode` sorts by plain name and puts a folder `a` before `a.txt`, which `git fsck` rejects. The shared manager's `buildNestedTrees` keeps its own order.

Writing through a file (`top.txt/inside`) or onto a folder (`a/b` when `a/b` is a folder) is refused with a plain error. Before G142, such a write made a tree with two entries of the same name.

### `tree_blob` is no longer written in a repository folder (G143, TD-7008)

Graph neighbourhood used to reach a file through its tree by `tree_blob` rows (`has_blob` edges). The owner answered Q-53 with option A: G142 kept writing those rows until this issue rebuilt neighbourhood from trees, and this issue then stops them.

- A tool write, merge or rebase no longer links its root tree to the rows of its files (`linkRootToEveryFile` and the `linkRootToBlobs` calls are gone; `storeFolderCommit` still takes the blob ids so its callers compile, and ignores them).
- A push or fetch into a folder still creates the blob rows and the `tree_subtree` links but writes no `tree_blob` row (`linkTreeEntries`, `upsertTreeMetadataWithEdges`). The test "is this tree already indexed" (`treeEntriesAreLinked`) asks the blob table for the entry's SHA and path in a folder, where it asked the link table.
- The shared-database manager keeps writing both link tables, and `TestNoTreeLinks_TheSharedDatabaseManagerStillFillsBothTables` pins that.
- A folder that was written earlier keeps its old `tree_blob` rows. Nothing reads them in a folder: `neighborhoodEdges` leaves the table out of the queries on `repo.db` and on every history file. They are the same rows G141 moves into history files, and they stop growing.

`TestGraphHeadFiles_AFolderWritesNoTreeBlobRows` counts the rows after tool writes, a push and two merges and wants none.

## Graph, keyword search and edge copy read the files at a head (G143, TD-7008)

`headFilesOf` (`graph_head_files.go`) streams the head commit's tree once per call (`walkedHead`, one `treeReader`, the blob rows looked up by SHA and path through `blobsForFiles`) and keeps the root tree id, the files, the SHA of every folder, and two maps between a blob row id and its content SHA. The graph reads below take it as their only reading of the head. A stub commit (`errTreeNotStored`) and the shared-database manager use `allBlobsAtCommit`, as before.

| Call | Before | Now, in a repository folder |
|------|--------|-----------------------------|
| `GetNeighborhood` | `has_blob` edges from every `tree_blob` row of the frontier, one per commit that held the file | `has_blob` edges are made from the head's files (below). `neighborhoodEdges` runs the other shapes as before on `repo.db` and on the history files, without `tree_blob` and `blob_keyword_tag`; the tag and reference edges come from `headBlobEdges` |
| `SearchByKeywords` | Tagged blob ids intersected with the head's blob ids | Tagged blob ids become the head files with the same SHA, then are intersected with the head |
| `QueryGraph` | The tag table joined on the blob id | Joined on the blob SHA: `tagMatchesBlob` matches a tag row to every blob row that has the SHA of the row it names. Reference edges are given between every pair of result files with those contents |
| Edge copy on merge, delete of a branch | The blob ids of `allBlobsAtCommit` | `contentRowIDsAtCommit`: the SHAs of the streamed tree, then every blob row with one of them |

Each head file has one `has_blob` edge, from its holder: the nearest folder tree above it that the walk may visit (the head's root tree and every tree linked under it by `tree_subtree`), and the root when there is none. This gives the answers the link rows gave:

| Head commit | Linked folder trees | Edges | So from a file |
|-------------|---------------------|-------|----------------|
| Tool write, merge, rebase | None, only the root | Root to every file | Every file of the head is two steps away, which `TestRepoFileFeatures_GetNeighborhood` pins |
| Push, fetch | Every folder | Each folder to its own files | The neighbourhood follows the folders: three steps from `a/b/c/f3.txt` reach `a/b/c/d/f4.txt` and not `top.txt` |

A reference or tag row that ends on something other than a file (a commit, for example) keeps that end as it is.

One case differs from the link rows. A commit the hub writes whose root tree is byte for byte a tree that was pushed before (content put back exactly) shares that tree's row and its `tree_subtree` links, so its neighbourhood follows the folders, where the link rows also joined the root to every file.

### Tags and references follow the blob SHA (Q-40)

Decided by the owner on 2026-11-27: two files with identical content share their keyword tags and their references, and an edited file is a new blob and starts with none. In a repository folder a tag row and a reference row still name a blob row id, and what they mean is the SHA of that row:

- A read takes every row that names any blob row of the SHA, whatever the path, and gives the tag or reference to each head file with that SHA.
- `CreateEdge` writes one row for the id it is given. `DeleteEdge` removes the rows of every blob row with the SHA of the `from` (and of the `to`, for a reference).
- Writing an old content back gives its tags back. Writing new content gives none.
- `DeleteFile` removes the tag and reference rows of the content only after the branch head has moved to the delete, and only when no file of that new head has the content. A delete that is refused, or beaten on every attempt, leaves the file with its tags and references. The content is the one the delete removed: the file at the head the delete was finally built on, which after a retry may differ from the one first read.
- The merge copies the rows of every blob row of every SHA at the source head, so a file with the same content on the default branch gets the tags at once.
- No column was added. The blueprint is unchanged, so the converter and existing repository files need no change. A row keys the SHA through its blob row, and the shared-database manager keeps keying by row id, since its blob rows are shared across repositories.

The row ids stay in the wire answers (a node's id is the id of the head's blob row).

### The edge copy after a merge

`replicateDocEdges` and `deleteDocEdgesForBranch` first ask whether the branch has any tag or reference row (`branchHasDocEdges`, one row at most from each table) and return when it has none. A merge of a branch with no tags or references then opens only the trees of the merge itself. With a tag on the branch they stream the head once (`contentRowIDsAtCommit`: the files' SHAs, then every blob row with one of them), which opens each folder of the head once.

`TestGraphHeadFiles_AMerge*` count the trees a whole `MergeBranch` opens, with one file changed on each side and 16 folders (the layout of `opensDuringMerge`):

| Whole `MergeBranch` call | Trees opened |
|--------------------------|--------------|
| No tag or reference on the branch, 16 files | 4 |
| No tag or reference on the branch, 256 files | 4 |
| One tag on the branch, 16 files | 21 |
| One tag on the branch, 256 files | 21 |

Before, every merge streamed the head: the call opened 9 trees at 16 files and 21 at 256 files in the layout of the merge section above, 4 of them the merge itself.

The edge copy takes `tagged_with` rows and `references` rows and never `referenced_by` or another name, as before. `MigrateDocEdges` (re-pointing edges on a rename) is still not wired to any operation. The tagged call still reads every folder of the head, 16 here, because a tag row names a blob and the only way to know it is at the head is the head's files. It follows the number of folders, not files, and the 16 files case has one file in each folder.

### Measured

`TestGraphHeadFiles_NeighborhoodCostFollowsTheHeadFilesNotFilesTimesCommits`: 10 head files after 22 commits of tool writes.

| Neighbourhood to depth 3 from one file | Before | Now |
|----------------------------------------|--------|-----|
| Queries of the `tree_blob` table | 3 (one per level) | 0 |
| `tree_blob` rows in the file | 175, files times commits | 0 |
| Blob rows read | 21 | 31, about 3 per head file; the test bounds it at 4 |

| `tree_blob` rows after | Before | Now |
|------------------------|--------|-----|
| Three tool writes | 6 | 0 |
| A push, a tool write and two merges | 35 | 0 |

With the linking gone, a tool write no longer walks every file of the new commit. `TestGraphHeadFiles_AWriteAndADeleteOpenOnlyTheTreesOnTheirPath`, 16 folders:

| Trees opened | Before | Now, at 32 and at 256 files |
|--------------|--------|-----------------------------|
| A one-file write | 22 (every folder) | 5 |
| A delete | 22 to 24 | 7 |

## Reading

| Call | How |
|------|-----|
| `ReadFile`, `DeleteFile` lookup | `fileAt` walks from the root tree. A missing name, a folder or a path through a file answers `ErrFileNotFound`, as before. |
| `ListDirectory` | The entries of the one tree of the folder. A missing folder or a file answers `ErrFileNotFound`. An empty repository lists nothing. |
| `allBlobsAtCommit` (the shared manager's graph, merge and rebase, and stubs) | `filesUnder` the root. The graph reads walk the head through `headFilesOf` (above). |
| `Diff` | Compares the two root trees and descends only into folders whose SHA differs (below). |
| `Log` by path | Compares the path's folders between a commit and each parent and stops at the first equal SHA (below). |
| Clone and fetch serving | `storedTreeBytes` and `storedCommitBytes`: raw bytes when the row has them, otherwise rebuilt from the row. An object whose bytes do not hash to its SHA is not served. |
| `Log` | Every commit kept as fields is rebuilt and checked, using two batched queries per call. A mismatch answers `ErrContentTampered`. |

A file is matched to its blob row by SHA and path. Rows are fetched in batches of 500, and the newest row (highest rowid) wins. A tree entry with no blob row is answered from the entry, with its size taken from the objects store. Blob rows keep their path in this phase, so `resolveHitPaths` of full-text search (G144) is unchanged.

`loadTree` checks every tree it reads. Forged entries or forged raw bytes answer `ErrContentTampered` on a read, and are not served to a clone.

## Log lists each commit once, in git's order (G152, TD-7302)

`Log` lists every commit a branch head reaches once, in the order `git log` gives on a clone. This holds for a repository folder, with or without history files, and for the shared-database manager. Before, a commit reached by paths of different lengths was listed once for each length (458 entries for 66 commits on one real branch).

The walk is git's default one (`gitLogOrder`, `commitorder.go`):

1. The head waits alone.
2. The waiting commit with the newest committer time is taken and listed. Times are compared to the second, whatever their time zone. Among equal times, the one that has waited longest goes first.
3. Its parents that have never waited start waiting, in parent order.

So a parent with a later time than its child is not moved above the child, as in git. A commit stored in two rows (one SHA) is listed once, and the parents of both rows are walked. A parent with no stored row is left out. The limit counts listed commits, so it applies after repeats are removed.

| Step | Where the repository has no history file | Where it has history files |
|------|------------------------------------------|----------------------------|
| The parent links of every ancestor (`ancestryOf`) | One recursive query, each commit once (`ancestorParentLinks`) | Level by level through `parentLinksOf`, each commit once (`walkedAncestry`) |
| Times and SHAs (`datedCommitsByID`) | `lookupRows` in batches | `lookupRows`, which also reads the history files |

The merge base does not use this order. `ancestorIDsByDepth` gives it the ancestors nearest first, as before.

With a path, the order is walked in full and the commits are read in batches of `rowsPerLookup`. The path filter runs first: the limit counts commits that changed the path (`logCommits`), and the walk stops at the limit, so `Log` lists as many commits as `git log -n` on the same path, or all of them when there are fewer. `git_log_path_limit_test.go` compares the two on a clone, for limits from 1 to more than the path has.

`log_order_test.go` pushes a history with uneven merges, equal times, a parent newer than its child, another time zone and a merge of three branches, and compares `Log` with `git log` on a clone, with every limit, on both storage shapes and after rows have moved to a history file. `log_order_postgres_test.go` (the `integration` tag) checks on Postgres that each save of a merged history is listed once.

## Diff and Log by path compare trees (G143, TD-7006)

`treecompare.go` holds the comparison. A `treeReader` is made per call and keeps every tree and every commit root it has loaded, so one call opens a tree SHA at most once. Trees are opened through `loadTree`, which goes through `treesBySHA` and so also finds rows moved into history files. Roots go through `rootTreeOf`, which uses `commitsByID` and `treesByID`.

| Call | Rule | Cost |
|------|------|------|
| `Diff` | `diffTrees` stops at two equal SHAs. A name that is a folder on both sides is compared by its two trees. Any other name (a file, a folder against a file, a name on one side only) is expanded to the files under it and compared by path and file SHA, as `diffBlobs` does. The answer is sorted by path. | Two trees for each folder that changed, one per side. A commit against itself opens none. |
| `Log` by path | `pathDiffers` compares the root of a commit with the root of a parent, then the folder at each segment, and answers at the first equal SHA. A commit with parents is listed when the path differs from every parent. A commit with none is listed when the path holds a file. | One tree per folder of the path per commit at most, and only the roots when the commit left the path's top folder alone |

The state at a path is the file SHA, or absent. A folder at the path, a path through a file and a submodule all count as absent, as before. A mode change with the same file SHA is not a difference, as before. A tree row that has no entries (a fetch stub) sends that call back to the old file-list comparison. The shared-database manager keeps the old comparison. `commitTouchesPath` and `diffBlobs` stay for those two cases.

The cost is measured in `trees_compared_test.go` by a callback on the database connection that records the SHA of every query for tree rows by SHA.

| Measured | Before | After |
|----------|--------|-------|
| `Diff`, one file changed in a folder of a repository with six folders of files | 14 trees | 4 |
| `Diff`, one file changed among 16 files (4 folders) | 10 trees | 4 |
| `Diff`, one file changed among 256 files (16 folders) | 34 trees | 4 |
| `Log` by path, 13 commits that leave `a/` alone, path 4 folders deep | 100 trees | 16 |
| `Log` by path, 12 commits, path 4 folders deep, half of them change it | 92 trees | at most 48 |

## Merge and rebase compare three trees (G143, TD-7007)

`git_impl_merge_trees.go` holds the comparison. It uses the same `treeReader` as `Diff`, so a tree SHA is opened once per call and rows moved into history files are found.

`planMerge` takes the folder SHA of the merge base, the default head and the source head, and decides the whole folder before it opens anything.

| Folders | Result | Trees opened |
|---------|--------|--------------|
| default and source equal, or source equal to base | The default folder | None |
| default equal to base | The source folder | None |
| All three differ | Each name is decided on its own: a file by the rule of `mergeTrees` (default equal to base takes source, source equal to base takes default, both equal takes it, else an overlap), a folder by planning its three folders | The three trees |

An overlap is kept with its three file states and is not decided by the walk. A name that is a file on one side and a folder on another is decided as a file and as a folder, as the two file maps did. A mode is kept from the side that is chosen. A folder left empty is dropped.

A merge then runs these steps in this order, and nothing is written before the last check.

1. Plan the three roots.
2. Read the three versions of each overlap through `blobsForFiles` and give them to `mergeLines`, which is unchanged. A conflict or a file over the size limit stops here with nothing written.
3. Store the resolved texts as blobs.
4. `treeBuilder` computes the SHA of every changed folder from the bottom up, and keeps only the trees that no loaded tree already has. Only the folders on a path that changed are new.
5. Store those trees, then the merge commit with its two parents and the root tree.

A rebase plans every commit the same way with the commit's own parent as the base, and the tip so far as the default side. Each step puts its new trees in the reader before the next step, so a tree is read once. Any overlap refuses the rebase with the sorted paths, as before. All commits are planned before the first row is written, as before; the trees and the commit of a step are written when that step is written.

A repository that keeps its trees as entries uses this path. The shared-database manager, and a commit whose tree row has no entries (a fetch stub, `errTreeNotStored`), use the file-map comparison as before: `mergeTreeAt`, `mergeTrees`, `resolveOverlaps` and `writeMergeCommit` stay for them. The decision is taken before anything is written, so the fallback never repeats a write.

The two paths give the same files. The one difference: the new path keeps the mode of a file (an executable stays executable), where the file maps wrote every file as a regular file.

Trees opened, counted by `merge_trees_compared_test.go` from the start of the call to the first commit row written:

| Measured | Before | After |
|----------|--------|-------|
| Merge, one file changed on each side in different folders, 16 files | 20 | 4 |
| Merge, the same, 256 files | 68 | 4 |
| Merge, both changes in one folder, 16 files | 20 | 8 |
| Merge, the same, 256 files | 68 | 8 |
| Rebase of two commits onto a changed target, 16 files | 30 | 5 |
| Rebase of two commits onto a changed target, 256 files | 102 | 5 |

The count of a whole merge call is 9 at 16 files and 21 at 256. The trees opened after the merge commit belong to the edge copy that follows a merge (`replicateDocEdges`, TD-7008), not to the merge.

## Listing a folder and the files under it in SQL (G143, TD-7012)

Two queries answer from `repo.db` alone, over the stored shape: a tree row's `entries` JSON list read with `json_each`, a branch's `head_commit_id`, a commit's `tree_id`. They need no objects file and no history file, so the limit of 10 attached files never applies. A tree is found by its SHA, so a head tree that was written once is found whatever commit or branch holds it. Head trees are never moved into history files (G141), so the answer does not change when old rows move.

The text below is written once as constants in `sqlquery_text_test.go`, and `TestSQLQueryPage_` reads this page and wants both texts here verbatim. Three names are filled in per repository, as the code does from its table set: `{branches}`, `{commits}` and `{trees}` stand for the per-repository names of the branch, commit and tree tables. Every name is qualified with `main.`, so a history file is never read by mistake. The first `?` is the branch id and the second is the folder as a JSON list of names (`[]` for the root, `["d1","d2"]` for `d1/d2`).

Folder listing, one level. A folder that does not exist, and a path that names a file, give no row.

```sql
WITH RECURSIVE
head(tree) AS (
  SELECT t.sha FROM main.{commits} c
  JOIN main.{trees} t ON t.id = c.tree_id
  WHERE c.id = (SELECT b.head_commit_id FROM main.{branches} b WHERE b.id = ? AND NOT b.deleted)),
seg(n, name) AS (SELECT j.key + 1, j.value FROM json_each(?) j),
walk(n, tree) AS (
  SELECT 0, tree FROM head
  UNION ALL
  SELECT walk.n + 1, json_extract(e.value, '$.sha')
  FROM walk
  JOIN seg ON seg.n = walk.n + 1
  JOIN main.{trees} t ON t.sha = walk.tree AND NOT t.deleted
  JOIN json_each(t.entries) e ON json_extract(e.value, '$.name') = seg.name AND json_extract(e.value, '$.mode') = '040000'),
folder(tree) AS (SELECT tree FROM walk WHERE n = (SELECT count(*) FROM seg))
SELECT json_extract(e.value, '$.name') AS name, json_extract(e.value, '$.mode') AS mode, json_extract(e.value, '$.sha') AS sha
FROM folder
JOIN main.{trees} t ON t.sha = folder.tree AND NOT t.deleted
JOIN json_each(t.entries) e
ORDER BY name;
```

Every file under a folder, any depth, paths relative to the folder. A file is any entry that is not a folder (mode `040000`).

```sql
WITH RECURSIVE
head(tree) AS (
  SELECT t.sha FROM main.{commits} c
  JOIN main.{trees} t ON t.id = c.tree_id
  WHERE c.id = (SELECT b.head_commit_id FROM main.{branches} b WHERE b.id = ? AND NOT b.deleted)),
seg(n, name) AS (SELECT j.key + 1, j.value FROM json_each(?) j),
walk(n, tree) AS (
  SELECT 0, tree FROM head
  UNION ALL
  SELECT walk.n + 1, json_extract(e.value, '$.sha')
  FROM walk
  JOIN seg ON seg.n = walk.n + 1
  JOIN main.{trees} t ON t.sha = walk.tree AND NOT t.deleted
  JOIN json_each(t.entries) e ON json_extract(e.value, '$.name') = seg.name AND json_extract(e.value, '$.mode') = '040000'),
under(tree, path) AS (
  SELECT tree, '' FROM walk WHERE n = (SELECT count(*) FROM seg)
  UNION ALL
  SELECT json_extract(e.value, '$.sha'), under.path || json_extract(e.value, '$.name') || '/'
  FROM under
  JOIN main.{trees} t ON t.sha = under.tree AND NOT t.deleted
  JOIN json_each(t.entries) e ON json_extract(e.value, '$.mode') = '040000')
SELECT under.path || json_extract(e.value, '$.name') AS path, json_extract(e.value, '$.mode') AS mode, json_extract(e.value, '$.sha') AS sha
FROM under
JOIN main.{trees} t ON t.sha = under.tree AND NOT t.deleted
JOIN json_each(t.entries) e ON json_extract(e.value, '$.mode') <> '040000'
ORDER BY path;
```

`TestSQLQuery_*` runs both on a repository with files 1, 4 and 9 folders deep, written by tool and by push, and compares each answer with `ListDirectory`, walked down folder by folder, and with `git ls-tree` and `git ls-tree -r` in a real clone, name, mode and SHA. A path through a file or a missing folder lists nothing in SQL and is `ErrFileNotFound` in `ListDirectory`. A fill past the move mark is checked in `TestSQLQuery_BothQueriesStillAgreeAfterOldTreesMovePastTheMoveMark`: it fills `repo.db` with rows the move cannot take, so every older tree leaves `repo.db` while the head's trees stay.

## Rows written by G136, before G142

A repository folder written before G142 has one tree row per path, holding raw bytes, entries in the old spellings and a path. It also has a `tree_blob` link for every file of every tool-written commit, and a commit row with raw bytes for each commit.

| Old row | Meaning now |
|---------|-------------|
| Tree row with raw bytes | Read as it is. Its raw bytes are hashed and used, and its entries column is ignored. It is never rewritten. A new tree with the same SHA reuses it. |
| Duplicate tree rows of one SHA at different paths | Any one of them serves. The paths are ignored. |
| Tree row with neither raw bytes nor entries (a fetch stub) | A read of that commit uses the old recursive query over the link rows. A write on top rebuilds the trees from those links and fills the stub (`walkableRootOf`). |
| Commit row with raw bytes | Served and checked by its raw bytes, as before |
| `tree_blob`, `tree_subtree` rows | Kept. A read in a folder uses `tree_blob` rows only to read a stub commit's files. Nothing writes new ones in a folder. |

`TestG136Rows_*` rebuilds that shape and checks that reads, Log, a clone and a tool write on top all keep working.

## Acceptance set

The 2. design page names the acceptance set as the feature suite plus nested-path tests written first in G142. Those tests are listed here, since that page is not edited from this phase.

| Test | Pins |
|------|------|
| `repofile_features_*_test.go` (51 operations, `TestRepoFileFeatures_Inventory`) | Every operation on a repository folder |
| `acceptance_nested_paths_test.go` | Read, refusal, listing, diff, Log by path, merge and clone at depths 1 to 9, on the shared manager and on a folder |
| `acceptance_commit_bytes_test.go` | Signed, encoded, +0530 and UTC commits pushed and cloned byte-identical, with a tool write on top |
| `acceptance_g136_rows_test.go` | A folder in the G136 shape reads, clones and takes a tool write |

## Tests

| Test | Proves |
|------|--------|
| `trees_changed_only_test.go` | A write adds only the trees on its path (4 for a file 3 deep, 1 at the root). A delete adds 3. |
| `tree_commit_rows_test.go` | After a tool write, a merge or a push, there is one row per tree SHA with entries and no raw bytes, and a commit with no raw bytes unless it has extra headers or another time zone. A zero-padded tree keeps its raw bytes and clones identical. |
| `no_tree_links_test.go` | Reads, a write, Diff and a clone work with both link tables dropped. The shared manager still fills `tree_blob`. |
| `graph_head_files_test.go` | A folder writes no `tree_blob` row. Neighbourhood, keyword search, graph query and the edge copy read none and reach the same files from the head tree. Identical content shares tags and references, an edited file starts with none and the old content gets them back. The merge copies the tags of every file with the content, and a merge with no tags opens only its own trees. |
| `graph_head_answers_test.go` | Answers pinned on the code before the graph change: the neighbourhood of a pushed head follows the folders, of a tool-written head reaches every file through the root, a reference ending on a commit is walked from both ends, and a result with no edges has an empty list. |
| `tampered_trees_test.go` | A forged tree entry is refused on read and not served to a clone. A forged commit message fails Log. A forged author is not served, and the clone stops at the parent through the nearest-stored-commit rule. |
| `commitrows_test.go` | A commit listed twice, in two batches of 500, keeps its parents once. `Log` of a long history with merges lists a commit more than once, and a doubled parent list made a good merge commit look forged. `TestRepoFileConcurrency_ManyAgentsMergeIntoOneRepositoryFile` found it. |
| `clone_regenerated_test.go` | Trees and commits without raw bytes clone byte-identical. A commit with no tree is not served. |
| `trees_compared_test.go` | `Diff` and `Log` by path give the answers they gave, and open only the trees of what changed: no tree of an equal folder, none for a commit against itself, 4 trees for one changed file at 16 and at 256 files, at most one tree per folder of the path per commit |
| `merge_trees_compared_test.go` | Merge and rebase give the files, conflicts and history they gave (clean line merges in nested folders, deletes on one side, a conflict on a delete, a refused rebase), open no tree of a folder equal in base, ours and theirs, and open the same number of trees at 16 and at 256 files |
| `sqlquery_*_test.go` | The folder listing and the recursive listing of the section above give the files of `ListDirectory` and of a clone at 1, 4 and 9 folders deep, after a fill past the move mark, and the page holds their text verbatim |
| `treeentries_test.go`, `commitfields_test.go`, `treerows_test.go`, `treewalk_test.go`, `folderwrites_test.go` | The parts on their own |

The red tests were first shown failing on main by assertion, before the code that makes them pass. The order is in the issue's Log.
