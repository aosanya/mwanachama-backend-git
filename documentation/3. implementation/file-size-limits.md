# File size limits

Phase 1 of the 40 MB split (hub issue G133, strategy in [Splitting a repository over database files](../2.%20design/repository-file-split.md)). Two limits, decided by the owner on 2026-11-27: a database file is at most 40 MB, and a single file in a repository is at most 32 MiB.

## The database file: 40,000,000 bytes

`repoFileDSN` in `repofile_cap.go` adds `_pragma=max_page_count(9765)` to the DSN `OpenRepoFile` opens, so every connection the pool makes carries it. 9765 pages of 4096 bytes is 39,997,440 bytes, the largest whole number of pages under 40,000,000. SQLite itself refuses the write that would pass it with "database or disk is full".

`plainWriteError` turns that into `ErrRepositoryFull` ("the repository is full: its database file has reached the 40 MB limit", 507 on the route table). It is applied in `WriteFile` and file delete (`commitPathChange`), in `MergeBranch`, and in `pushFailureMessage`, which is what the git client reads after a push that could not be recorded. A write that fails this way rolls back: the branch stays where it was.

The pragma is not set on the connection `vacuumInto` opens for the nightly backup: that connection only reads the source, and a source file already over the cap (an old repository) must still be copyable.

While a file's bytes are stored twice (`data` as base64 and `content`), a file of about 14 MiB or more does not fit in one repository file. Phase 3 (G136) stores bytes once and lifts that.

## One file: 32 MiB

`WithMaxFileSize` sets it; with no option, or zero or less, it is 32 MiB (`defaultMaxFileBytes`). Every path that can bring a file into a repository checks it, and refuses with `ErrFileTooLarge` (413) and a message that names the file: "huge.txt is over the 32 MiB limit".

| Path | Where | What happens |
|------|-------|--------------|
| `WriteFile` | `checkFileSize`, before anything is read or stored | Measured after base64 decoding. Exactly 32 MiB is accepted. |
| Merge | `resolveOverlaps` in `git_impl_merge_content.go` | A file both branches changed is merged line by line, so the result can be larger than either side. A result over the limit is refused before `storeMergedBlobs`, so the default branch does not move. A path changed on one side only is not merged and cannot grow. |
| Push to the file handler | `bufferAllowedPack` in `git_smarthttp_file.go`, `packHoldsObjectOver` in `git_smarthttp_file_objectsize.go` | The pack is read (at most the push cap, 32 MiB) and every object is scanned before go-git unpacks it. A non-delta object declares its size in its header, so it is refused without inflating it. Any object is inflated into a counter that stops at the limit, so a pack that lies about a size is stopped there. A delta declares its result size in its first bytes, which are read from the inflated delta, so a few bytes that copy a base many times are refused before the result is built. The refusal is a receive-pack report: "a file in this push is over the 32 MiB limit; push smaller files". Nothing is stored and no branch moves. |
| Import | `refuseOversizedDefaultBranch` in `git_impl_clone_filesize.go`, called from `runImport` | After the shallow clone and before the repository row, the default branch's tip tree is walked and each file's size is read from its object header. The import job fails with the message; no repository and no branch is created. |
| Fetch | `refuseOversizedFiles`, called from `runFetchBranch` | The same walk on the fetched branch's tip before any row is written. The fetch job and the branch become failed with the message; the branch keeps no head. |

Every pack is scanned, whatever refs it updates.

### Not covered

- The older push path (`SmartHTTPHandler` on `gitManager`, `IndexPushedBranch`, a bare clone on disk) accepts the pack into the clone before the hub sees it and logs an indexing failure. The hub's router uses the file handler, so this path is not on the live route and has no limit.
- Only the tip tree of an imported or fetched branch is checked, because only it is indexed. Older commits are not.
- A delta is refused by the result size it declares. The scan does not apply the delta, so a delta that declares less than it produces is left to go-git, which refuses a result that does not match its declared size.

## Tests

| Test file | Proves |
|-----------|--------|
| `repofile_database_cap_test.go` | The pragma reads 9765, a direct insert past the cap is refused, and 48 MiB of writes leave every `.db` at most 40,000,000 bytes with `ErrRepositoryFull` for the refused writes. |
| `repofile_file_limit_test.go` | `WriteFile` over 32 MiB is refused with the branch unchanged, exactly 32 MiB is accepted, and a merge that would produce 36 MiB is refused with the default branch unchanged. |
| `repofile_file_limit_transport_test.go` | A real `git push` of a 33 MiB file in a small pack is refused with the message and no branch row or blob row; import with the file on the default branch fails with nothing created; fetch of a branch holding it fails and keeps no head. |
| `repofile_file_limit_pack_test.go` | A hand-built pack whose delta grows a 10-byte blob to 40 MB is refused. `git` itself never makes a delta larger than twice its base, so the pack is built by hand. |

The existing tests that store files over about 14 MiB (the 20 MiB and 32 MiB pushes, the 60 MB memory tests) lift the page cap through `liftDatabaseCap` in `repofile_database_cap_test.go`, because they test the transport and not the cap.
