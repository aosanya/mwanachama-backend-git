# File size limits

Phase 1 of the 40 MB split (hub issue G133, strategy in [Splitting a repository over database files](../2.%20design/repository-file-split.md)). Two limits, decided by the owner on 2026-11-27: a database file is at most 40 MB, and a single file in a repository is at most 32 MiB.

## The database file: 40,000,000 bytes

`repoFileDSN` in `repofile_cap.go` adds `_pragma=max_page_count(9765)` to the DSN `OpenRepoFile` opens, so every connection the pool makes carries it. 9765 pages of 4096 bytes is 39,997,440 bytes, the largest whole number of pages under 40,000,000. SQLite itself refuses the write that would pass it with "database or disk is full".

`plainWriteError` turns that into `ErrRepositoryFull` ("this repository cannot take new changes right now", 507 on the route table). The text names no file, database, size or limit (D-35); `errors_plain_test.go` drives it through the write route and the push answer and checks the words. It is applied in `WriteFile` and file delete (`commitPathChange`), in `MergeBranch`, and in `pushFailureMessage`, which is what the git client reads after a push that could not be recorded. A write that fails this way rolls back: the branch stays where it was.

The pragma is not set on the connection `vacuumInto` opens for the nightly backup, and nobody should add it there: that connection only reads the source, and a source file already over the cap (an old repository) must still be copyable.

In a repository folder (a `repo.db` with its objects files) a file's bytes are stored once, raw, in the objects files, so `repo.db` no longer grows with file content and a file of any size up to 32 MiB fits: see [file bytes](file-bytes.md). The 40 MB cap still holds for `repo.db` and for each objects file. A `repo.db` outside a folder, and the shared-database manager, keep the bytes in the blob row as before.

## One file: 32 MiB

`WithMaxFileSize` sets it; with no option, or zero or less, it is 32 MiB (`defaultMaxFileBytes`). Every path that can bring a file into a repository checks it, and refuses with `ErrFileTooLarge` (413) and a message that names the file: "huge.txt is over the 32 MiB limit".

| Path | Where | What happens |
|------|-------|--------------|
| `WriteFile` | `checkFileSize`, before anything is read or stored | Measured after base64 decoding. Exactly 32 MiB is accepted. |
| Merge | `resolveOverlaps` in `git_impl_merge_content.go` | A file both branches changed is merged line by line, so the result can be larger than either side. A result over the limit is refused before `storeMergedBlobs`, so the default branch does not move. A path changed on one side only is not merged and cannot grow. |
| Push to the file handler and to the bare-clone handler | `bufferAllowedPack` in `git_smarthttp_file.go`, `packHoldsObjectOver` in `git_smarthttp_file_objectsize.go` | The pack is read (at most the push cap, 32 MiB) and every object is scanned before go-git unpacks it. A non-delta object declares its size in its header, so it is refused without inflating it. Any object is inflated into a counter that stops at the limit, so a pack that lies about a size is stopped there. A delta declares its result size in its first bytes, which are read from the inflated delta, so a few bytes that copy a base many times are refused before the result is built. The refusal is a receive-pack report: "a file in this push is over the 32 MiB limit; push smaller files". Nothing is stored and no branch moves. The bare-clone handler (`SmartHTTPHandler` on `gitManager`) runs the same `bufferAllowedPack` after decoding the command list, with the same push cap, so its pack is buffered and scanned before go-git unpacks it into the clone: no object is written and no ref moves. See "The bare-clone handler" below. |
| Import | `refuseOversizedDefaultBranch` in `git_impl_clone_filesize.go`, called from `runImport` | After the shallow clone and before the repository row, the default branch's tip tree is walked and each file's size is read from its object header. The import job fails with the message; no repository and no branch is created. The clone is one commit deep, so this check can only see the tip; older commits are checked by the automatic fetch of the default branch that the import starts (see Fetch). |
| Fetch | `refuseOversizedHistory`, called from `runFetchBranch` | Every commit reachable from the fetched branch's tip is walked before any row is written, and each file's size is read from its object header. The fetch job and the branch become failed with the message; the branch keeps no head. A file that was added and deleted again in an older commit is refused too. |

Every pack is scanned, whatever refs it updates.

### The bare-clone handler

Hub issue G147. The wakala-api hub mounts `SmartHTTPHandler` at `/git/<agency>/...` through `GitRoute`. With `GIT_REPOSITORY_FOLDER` set, the agency's manager is a `RoutedGitManager`, whose `SmartHTTPHandler` hands every request to the file handler. With it unset, the manager is the shared-database `gitManager`, whose handler pushes into a bare clone on disk. That second case is a live mount, so the handler has the limit rather than being declared unused.

`receivePack` in `git_smarthttp.go` now does what the file handler does: it refuses a body over the push cap (`pushLimit`, 32 MiB unless `WithMaxPushSize` says otherwise), decodes the command list, answers a delete-only push as before, then buffers the pack through `bufferAllowedPack` and scans it with `packHoldsObjectOver`. A refusal is the same receive-pack report as on the file handler, so the git client prints "a file in this push is over the 32 MiB limit; push smaller files". Capping the body was a consequence of buffering: an unbounded body cannot be held in memory to scan. A push larger than the cap on this path now gets "this push is over the 32 MiB limit; push fewer files at a time".

### History of an import or fetch

Hub issue G147. A fetch clones the branch with its full history, and a file over the limit in an older commit would otherwise be left in the clone and in every later read of that commit, with only the 40 MB database cap standing between it and the repository file, and an error that names the database. `refuseOversizedHistory` in `git_impl_clone_filesize.go` walks every commit reachable from the tip (`repo.Log`) and checks the entries of each commit tree. Two sets, one of tree hashes and one of blob hashes, make each tree and each blob be looked at once however many commits share it, so the cost is the number of distinct objects, not commits times files. The size of a blob is read from its object header (`EncodedObjectSize`) and the blob is never inflated. The import clone is one commit deep and a walk of its history would fail on the missing parent, so `refuseOversizedDefaultBranch` checks the tip tree only; the history of the default branch is checked by the fetch the import starts straight after, which leaves the default branch `fetch_failed` with the message while the import job itself is completed.

### Not covered

- A delta is refused by the result size it declares. The scan does not apply the delta, so a delta that declares less than it produces is left to go-git, which refuses a result that does not match its declared size.

## Tests

| Test file | Proves |
|-----------|--------|
| `repofile_database_cap_test.go` | The pragma reads 9765, a direct insert past the cap is refused, and 48 MiB of writes into a repository folder roll over into a second objects file, read back whole, and leave every `.db` at most 40,000,000 bytes. |
| `repofile_file_limit_test.go` | `WriteFile` over 32 MiB is refused with the branch unchanged, exactly 32 MiB is accepted, and a merge that would produce 36 MiB is refused with the default branch unchanged. |
| `repofile_file_limit_transport_test.go` | A real `git push` of a 33 MiB file in a small pack is refused with the message and no branch row or blob row; import with the file on the default branch fails with nothing created; fetch of a branch holding it fails and keeps no head. |
| `repofile_file_limit_pack_test.go` | A hand-built pack whose delta grows a 10-byte blob to 40 MB is refused. `git` itself never makes a delta larger than twice its base, so the pack is built by hand. The helper also builds the variant that carries the base blob in the pack, which the bare-clone handler needs: go-git cannot resolve a thin delta against an object already in the clone and answers 500 "reference delta not found". |
| `repofile_file_limit_history_test.go` | A fetch of a branch whose older commit held a 33 MiB file that a later commit deleted fails with the file name and keeps no head, and so does the automatic fetch of an import's default branch. |
| `git_smarthttp_bare_file_limit_test.go` | Through `SmartHTTPHandler` on the bare clone: a real `git push` of a 33 MiB file in a small pack and a self-contained delta pack that grows a blob to 40 MB are refused, with no branch row and no ref in the clone; a push under the limit is accepted. |

The existing tests that store files over about 14 MiB (the 20 MiB and 32 MiB pushes, the 60 MB memory tests) lift the page cap through `liftDatabaseCap` in `repofile_database_cap_test.go`, because they test the transport and not the cap.
