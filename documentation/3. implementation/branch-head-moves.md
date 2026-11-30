# Moving a branch head

A branch head may move while another writer is still building its commit. Hub issue G150: `WriteFile` and `DeleteFile` moved the head without comparing it, so a push that landed between the read and the move had answered success and was then dropped from the branch.

## The rule

A new commit is built on the head that was read, and the head moves only if it still is that head. Three functions in `git_impl_branch.go` do the move; each is one conditional `UPDATE`.

| Function | Compares |
|----------|----------|
| `moveBranchHeadFrom(branch, new, seen)` | Always. An empty `seen` means "the branch still has no head" (`COALESCE(head_commit_id, '') = ''`). |
| `advanceBranchHead(branch, new, expected)` | Only when `expected` is not empty. An empty value moves the head whatever it is. |
| `updateBranchHead` | The shared update behind both. A compare that matches no row is `ErrMergeConcurrencyConflict`. |

A caller that read a head uses `moveBranchHeadFrom`, because the head it read may be empty.

## Writes and deletes

The merge lock (`RefLocker`) lines up writes made through one handle. It does not stop a push into a repository folder, which records without it, a second handle on the same repository, which has a lock of its own, or a branch fetch.

`writeOntoLatestHead` (`git_impl_fileops.go`) therefore runs `writeFileLocked` again when the move reports a conflict. Each attempt reads the branch again and builds its trees and commit on the new head, so both commits stay on the branch. A path changed by both writers holds the content of the later write, and the earlier content stays in the history. A delete whose file the other writer removed answers "file not found". `DeleteFile` removes the tags and references of the file only after its head move has succeeded (`deleteDocEdgesOfRemovedFile`), from the file at the head the delete was built on, so a refused delete leaves them.

There are at most `writeAttemptsMax` (10) attempts. When all of them are beaten, nothing of this write is on the branch and the caller reads "this branch changed while your change was being saved; try again". `errors.Is` finds `ErrMergeConcurrencyConflict`, so the routes answer 409 and the tools answer in the same words. The sentence names nothing of how the repository is stored (hub decision D-35, [What a caller sees](objects-store.md#what-a-caller-sees)).

A beaten attempt leaves its blob, tree, commit and parent rows behind. No branch points at them, no event is published for them and the repository catalog is not told.

## Every mover

| Mover | File | Compares |
|-------|------|----------|
| `WriteFile`, `DeleteFile` | `git_impl_fileops.go` | The head it read, empty or not; retries |
| Merge, both fast-forwards and both merge commits | `git_impl_branch.go`, `git_impl_merge_trees.go` | The default head it read, empty or not; a conflict is returned to the caller |
| Rebase | `git_impl_rebase.go` | The branch head it read, which is never empty; a conflict is returned |
| Push into a repository folder | `git_impl_push.go` | The pushed old SHA, inside the record transaction; a conflict refuses the push |
| Push into the shared database (`IndexPushedBranch`) | `git_impl_push.go` | Nothing |
| Branch fetch (`runFetchBranch`) | `git_impl_fetchbranch.go` | Nothing |

## Still open

Both were reproduced with tests under G150 and were not changed there.

| Case | What is lost | What a fix has to settle |
|------|--------------|--------------------------|
| Shared database: a push that meets a tool write, or any push after one | The tool commit leaves the branch | The bare clone never receives tool commits, so the client's push is accepted against an older tip. The ref is updated before `IndexPushedBranch` runs and a failure there is only logged, so a compare alone would not tell the client. A repository folder does not have this fault. |
| A tool write on a branch while its fetch runs | The tool commit leaves the branch | A write on a branch that has no head yet makes a first commit holding only that file. A compare in the fetch would keep it and leave the fetched history off the branch. By reading the code, `FetchBranch` also treats any branch with a head as already fetched. |

The other order is covered: a fetch that lands while a write is being built is a conflict for the write, which is made again on the fetched head.

## Tests

`repofile_head_race_test.go` holds a head move back, with a GORM callback, while another writer finishes: a real `git push` against a write, a delete and the first write of a branch; a second handle against a write, a delete and a merge into a default branch with no head; every attempt beaten, with the answer of the write route; and a branch fetch against a write. `git_impl_delete_edges_test.go` refuses every head move and asserts a refused delete keeps the tags and references of the file, on the shared database manager and on a repository folder. `git_smarthttp_head_race_test.go` does the push case on the shared database manager.

Run: `go test -run 'HeadRace|AToolWriteThatMeetsAPush' .`
