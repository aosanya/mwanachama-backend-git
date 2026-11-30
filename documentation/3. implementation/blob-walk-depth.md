# The file walk follows folders to any depth

Hub issue G134. Fixed in v0.1.2.

## Cause

`BlobsAtCommit` in `queries.go` lists every file of a commit with one recursive query: start at the commit's root tree, follow `tree_subtrees` down, and collect the `tree_blobs` of every tree reached. The recursive part stopped at a depth of 3, so a file more than three folders below the root was not returned. The commit was indexed correctly, and a git clone of it had the file; only this query missed it.

Everything that needs the file list of a commit reads it through `allBlobsAtCommit`, which calls `BlobsAtCommit`: `ReadFile`, `ListDirectory`, `Diff`, the graph queries, keyword search, edge creation and merge. All of them reported a file at depth 4 or more as absent.

`WriteFile` builds the tree of the new commit from the same list. A tool write on a branch that held deep files therefore committed a tree without them. The history still held the files; the branch head did not.

## Fix

The depth counter is gone from the recursive query. It is now a plain `UNION` over tree ids, and `UNION` drops a row it has already produced, so a tree reached by two routes is visited once and a tree that lists itself ends the walk. `allBlobsAtCommitMaxDepth`, which nothing used, was removed.

## Tests

`git_deep_files_test.go` pushes files at 1, 3, 4 and 9 folders deep to a non-default branch through `GitHTTPHandler`, writes one more file with the tool, and checks that read, directory listing, diff, keyword search, graph query, merge and a fresh clone all see every file. `TestDeepFiles_AFolderThatListsItselfDoesNotLoopTheWalk` links a tree to itself and checks that the walk ends with the right files.

## Branches that already lost files

Checked on 2026-11-30 against the five repository databases in `git-repositories/agy60384f75`, read-only: one branch lost files, `iss-282-mrprobe` of hub-steward-flutter-app (deleted; 100 files to 31 in one tool write). No live branch lost files. The report is in the G134 Log.

## Separate defect found on the way

When the default branch holds a subfolder written by a tool `WriteFile`, a later push to another branch reuses that folder's tree row by sha and path (`upsertTreeIdempotent` in `git_impl_push.go`). `WriteFile` links blobs to the root tree only, so the reused row has no files and the folder reads as empty on the pushed branch, at any depth. It is not part of G134. It is fixed under G146, see [pushed-subfolder-tree-reuse.md](pushed-subfolder-tree-reuse.md).
