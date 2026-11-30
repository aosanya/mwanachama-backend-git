# A push no longer reuses a subfolder tree row that has no files

Hub issue G146. Found while testing G134 (see [blob-walk-depth.md](blob-walk-depth.md)).

## Cause

`WriteFile` stores one tree row per folder but links every blob to the root tree only, and links no `tree_subtrees` at all. The folder rows it leaves behind exist and have no entries.

`upsertTreeIdempotent` in `git_impl_push.go` looks a tree up by sha and path and, when a row exists, returned it without looking at its entries. A push to another branch that left a folder untouched (the folder keeps its sha) therefore linked the pushed root to the folder row `WriteFile` had left empty. The file walk reached the folder and found nothing in it, so the folder's files were unreadable on the pushed branch, at any depth.

A push that adds a file inside the same folder was never affected: the folder's sha changes, so a fresh row is built with its entries.

## The choice

Two ways were open: make `WriteFile` link the folder rows properly, or make the push refuse to reuse a row whose entries are not linked. The push side was chosen.

- It repairs data already written. A fix in `WriteFile` would only help new writes, and rows left by earlier writes would stay empty and keep being reused.
- `WriteFile` makes a new row for every folder on every write, so more than one row can share a sha and path. A lookup by sha and path picks any of them, so the push has to cope with an empty one whatever `WriteFile` does.
- `WriteFile` keeps the flat wiring that the earlier work relies on.

A reused row is now checked with `treeEntriesAreLinked`: every entry of the git tree must have a matching linked blob or subtree row, by sha and path. A row that passes is returned as before, so a push of an unchanged tree still costs two queries per folder and creates nothing. A row that fails is filled in by `linkTreeEntries`, the same walk that fills a new row, which links the blobs, recurses into the folders and links the subtrees. Every link is written with `DoNothing` on conflict, so repeating it is safe.

Because the row is filled in rather than replaced, every branch that already points at it is repaired the next time any push walks that folder.

## Held back

A folder holding a submodule entry can never match, since a submodule has no blob or subtree row, so such a folder is walked on every push. That costs queries only.

## Tests

`git_subfolder_tree_reuse_test.go` writes a folder with `WriteFile` on the default branch, pushes a branch through `GitHTTPHandler`, and reads every file on the pushed branch, with the folder at depth 1 and at depth 4. Two cases push a file at the root and leave the folder untouched; they failed before the fix with `file not found`. Two cases push a sibling inside the folder; they passed before and stay as a guard.
