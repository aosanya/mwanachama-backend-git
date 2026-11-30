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
| Push into the shared database (`IndexPushedBranch`) | `git_impl_push.go`, `git_smarthttp_record.go` | The pushed old SHA, twice: before the push is accepted and again in the head move; a conflict refuses the push |
| Branch fetch (`runFetchBranch`) | `git_impl_fetchbranch.go`, `git_impl_fetchjoin.go` | The head it reads inside its transaction, empty or not; saves made meanwhile are made again on the fetched tip |

## A push into the shared database

Hub issue ISS-283. The bare clone of a shared database never receives commits made with the tools, so a client's tip can be older than the branch head the tools read. The push was accepted against the clone and then moved the head over the tool commit.

The push now meets the real head in two places:

- Before the push is accepted, `commandsOnMovedBranches` compares each pushed branch's old SHA with the branch row (`requireBranchAt`). A command that does not match is taken out of the request, so its ref is never moved, and the client gets the refusal for that ref. Other refs of the same push go on. A push whose every command is refused is answered at once.
- In the head move, `IndexPushedBranch` goes through `movePushedBranch`, the same compare the repository-folder push makes. A tool write that lands between the first check and the move makes the move fail with `errStalePush`; the ref is put back and the same refusal is sent.

A push that records a commit the branch already sits at passes the compare, so recording the same commit twice stays safe. A new branch has no row, or a row with no head, and an old SHA of all zeros, so it passes. A branch row made with the tools and holding a head is refused for a push that says the branch is new.

The client reads: "this branch was changed since you last fetched it and your push would overwrite that change; push your work to a new branch and merge it" (`pushBranchChanged`). The hub product owner chose refusing over sending tool commits to the clone (Q-70): a fetch cannot bring a tool commit, so the way on is a new branch and a merge. The sentence names nothing of how the repository is stored (hub decision D-35).

A repository folder does not have this fault.

## A branch fetch

Hub issue ISS-283. A branch that has no head yet is fetched in the background, and a file saved with the tools meanwhile makes a first commit holding only that file. The fetch used to move the head to the fetched tip without comparing it, so the saved commit left the branch although the saver was told it worked.

The hub product owner chose to accept the save and join it to the fetched history when the fetch ends (Q-71), not to refuse it. In the transaction that stores the fetched rows, `joinSavesToFetchedHead` (`git_impl_fetchjoin.go`):

1. reads the branch head and takes every commit on it, oldest first, as a save made since the fetch began (the branch had no head when the fetch started, so all of them are saves);
2. moves the head from that head to the fetched tip, with the compare of `moveBranchHeadFrom`;
3. makes each save again on top of the tip, one commit per save, through `writeOntoLatestHead`, with the saved content, message and author. A first commit is made again as the files it holds. A path changed by the fetch and by a save holds the content of the save, as for two tool writes, and the fetched content stays in the history. A delete whose file is not there is skipped.

The whole step is one transaction with the fetched rows, so a failure leaves the branch on the head it had. A head that moves between the read and the compare is a conflict, and the fetch stores its rows again, up to `writeAttemptsMax` times. The commits made again have new SHAs. The commits the saver was told about are no longer on the branch, and their messages, authors and content are. No file-written event is published for a commit made again.

The other order is covered: a fetch that lands while a write is being built is a conflict for the write, which is made again on the fetched head.

## A file saved before the fetch is requested

Hub issue ISS-283, hub question Q-74 (the owner answered yes). `FetchBranch` used to answer a completed job without fetching for any branch that had a head, so a stub branch (one the import listed and nobody fetched) that had a file saved with the tools never received its history.

`FetchBranch` now answers "already fetched" only for a branch whose status is fetched or fetching, and answers a completed job without fetching only for a branch with a head that is neither stub nor failed (`branchWaitsForItsHistory`), which is a branch made with the tools. A stub branch or a failed fetch that holds a head is fetched like one with no head: the saved commits are the head the fetch reads in its transaction, and `joinSavesToFetchedHead` moves the head to the fetched tip and makes each save again on top of it, exactly as for a save made during the fetch. The branch is then fetched, so a second request is refused with "already fetched".

A branch made with the tools (`CreateBranch`, status empty) is not fetched: its head holds the history of the branch it was made from, which would be made again on top of a fetched tip, and the source may not have a branch of that name.

## Still open

Nothing is open for the branch fetch.

## Tests

`repofile_head_race_test.go` holds a head move back, with a GORM callback, while another writer finishes: a real `git push` against a write, a delete and the first write of a branch; a second handle against a write, a delete and a merge into a default branch with no head; every attempt beaten, with the answer of the write route; and a branch fetch against a write. `git_impl_fetchbranch_saves_test.go` holds the other order: files saved while a fetch of the same branch runs, one save, several saves with a delete, and a save of a path the fetch also brings. `git_impl_fetchbranch_earlier_saves_test.go` does the same with the saves made before the fetch is requested, and a second request after it. `git_impl_delete_edges_test.go` refuses every head move and asserts a refused delete keeps the tags and references of the file, on the shared database manager and on a repository folder. `git_smarthttp_head_race_test.go` does the push case on the shared database manager. `git_smarthttp_shared_head_race_test.go` does the two shared-database cases of ISS-283: a push held back while a tool writes, and a push after a tool wrote; each accepts a refusal but not a lost tool commit. `git_smarthttp_shared_refusal_test.go` holds the wording, the unchanged advertised refs, a push of the same work to a new branch, and a push of one refused and one new branch.

Run: `go test -run 'HeadRace|AToolWriteThatMeetsAPush|SharedPush_A|WhileABranchIsFetched|BeforeABranchIsFetched|FetchedAfterASave' .`
