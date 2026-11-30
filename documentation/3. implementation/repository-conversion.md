# Converting a single-file repository into a folder

Hub issue G139, phase 6 of the 40 MB split ([design](../2.%20design/repository-file-split.md)). A repository kept in one `.db` file (the layout before [G137](repository-as-folder.md)) is read and written again as a repository folder: `repo.db` plus the numbered objects files. The old file is never changed or removed. The owner decides later whether it goes.

## The one rule: the folder is written by the module's own write path

The converter never copies a row of a commit, a tree or a blob from the old file into `repo.db`. It reads the old file as a git object source and hands that source to the same functions a push into a repository folder runs. Whatever a later phase changes in that path (G141 history files, G143 the commit index, a new tree shape) therefore reaches the converter with no change to the converter.

| Object | Written by | File |
|--------|------------|------|
| File bytes | `putBlobBytes`, the only place bytes enter the objects files (`ObjectStore.Put`) | `blobbytes.go` |
| Commit rows and their parents | `indexPushedObjects` (`walkNewCommits`, `linkCommitParents`) | `git_impl_push.go` |
| Tree rows | `upsertTreeIdempotent` → `pushedTreeRowID` → `storeTree` (one row per SHA, entries, raw bytes only when they do not regenerate) | `git_impl_push.go`, `treerows.go` |
| Blob rows (path, size, encoding) | `upsertBlobIdempotent`, then `storeBlobObject` with the facts of the bytes pass | `git_impl_push.go`, `git_smarthttp_file_store.go` |
| Commit fields, tree and repository of a commit | `storePushedObjects` (`commitDataToKeep`, so a commit keeps raw bytes only when its fields do not regenerate it) | `git_smarthttp_file_store.go` |
| A live branch head | `movePushedBranch` | `git_impl_push.go` |

Each ref is written in one `repo.db` transaction, under `takeWriteLock` and `withDB`, exactly as `recordFilePush` writes a pushed ref. The bytes go in before the transaction, as for a push, because `ObjectStore.Put` needs the write lock on `repo.db` itself.

The new `repo.db` is opened with `OpenRepoFile` on `<working folder>/repo.db`, so it gets the objects store, the file cap and whatever else a repository folder gets when it is opened.

## Reading the old file

The old file is opened read only (`mode=ro`) through a `gitManager` built on it with `withSingleRepository`, so its table names come from the same spec, and nothing is written to it: not a row, not a table, not its modified time.

| What | How it is read |
|------|----------------|
| Commits and trees | `newLazyStorage` over the old manager: the reader a clone of a repository uses (`storedCommitBytes`, `storedTreeBytes`). Old rows carry raw bytes (base64 in `data`). |
| Blobs | A reader of the old blob rows (`data` decoded from base64, or `content` when `data` is empty) behind the same `blobBytes` interface the objects store fills. |
| Refs | Branch rows (live and deleted), tag rows. |
| Work state | The repository row, merge requests, keywords, keyword tags, references, import and fetch jobs, setting overrides and their changes. |

Before anything is written, every commit, tree and blob of the old file is read and checked once.

### How a hash is checked

| Object | Check |
|--------|-------|
| Commit, tree | `plumbing.ComputeHash(kind, raw)` equals the row's SHA, raw being the decoded `data`. |
| Blob | The same, over the decoded `data`; if that fails or is empty, over `content`. |

A mismatch refuses the whole conversion before any folder exists. The answer names the object's SHA and nothing else: `object <sha>: stored content does not match its recorded hash`, found with `errors.Is(err, ErrContentTampered)`. A commit or tree with no bytes at all is refused the same way with `ErrObjectNotFound`. Old files written by tool writes and pushes always hold both; a repository built only by a fetch would be refused, and none of the local repositories is one.

### A stub stays a stub

A blob row with neither `data` nor `content` and a size above zero is a stub: a fetch recorded the file but never its bytes. Nothing is put in the objects files for it. Its blob row is still written by the push path, with the size of the old row, because the old-file reader answers its size and refuses its bytes. In the folder `ReadFile` finds no bytes for it and reads it from the repository's `bare_clone_path` (`loadBlobContentFromBareClone`), as it did before. The empty blob (size 0) has no bytes to store and is served from its row, as for a push.

## Order

1. **Check.** The catalog is asked about the repository. An entry that already names a folder for it answers `ErrRepositoryUpToDate` ("the repository is already up to date; nothing was changed"), and nothing is touched. Every object of the old file is read and checked.
2. **Working folder.** `<agency>/.<name>.incoming` is made, after removing any left there by an earlier run. `<name>` is the old file name without `.db`. A leading dot makes it a name the catalog, the opener and the backup never take for a repository.
3. **Objects.** Every blob with bytes is put through `putBlobBytes`, each hash checked again as it is read.
4. **Work state rows.** The repository row (same id, name, default branch, clone path), merge requests, keywords, jobs, setting overrides and changes are inserted as they are. Each live branch row is inserted without a head.
5. **Refs.** For each live branch, in one transaction: `indexPushedObjects`, `storePushedObjects`, `movePushedBranch`, and the branch keeps its old `updated_at`. Then tags, deleted branch tips and any commit no ref reaches are written by the same two object functions, so every commit of the old file is in the folder. A tag, a deleted branch, a keyword tag and a reference then point at the new rows: a commit by SHA, a blob by SHA and path (`findRowIDBySHAAndPath`).
6. **Close and rename.** The new `repo.db` and objects files are closed and the working folder is renamed to `<agency>/<name>`. An unregistered `<name>` folder from an earlier run is removed first.
7. **Catalog entry.** Through `RepositoryCatalog`: the old file's entry is removed and the folder's entry registered, with the same id and name, the folder total as its size and the old last commit time. If the register fails, the old entry is registered again and the folder removed.

## What a crash leaves

| Stops during | Left behind | A rerun |
|--------------|-------------|---------|
| Steps 1 to 5 | A hidden working folder no entry names. The old file and its entry are as they were. | Removes the working folder and starts again. |
| Step 6, after the rename | An unregistered `<name>` folder. The old entry still names the old file. | Removes the unregistered folder and starts again. |
| Step 7, between remove and register | No entry for the repository. The old file is whole. | Finds no entry, converts again and registers the folder. |

A folder is never registered until it is whole, and the old file is never touched, so a rerun always starts from the same old file.

## What a caller sees

Hub decision D-35 applies: no answer names `repo.db`, an objects file, a segment, a size limit, `ATTACH`, the conversion or a path in the folder. Failures follow `repository_storage_error.go`: the cause with its paths goes to the operator's log, the caller reads a plain sentence.

| Failure | Plain answer | Found with |
|---------|--------------|------------|
| A hash does not match | `object <sha>: stored content does not match its recorded hash` | `ErrContentTampered` |
| A commit or tree has no bytes | `object <sha>: object is not stored` | `ErrObjectNotFound` |
| The catalog already names a folder for it | `the repository is already up to date; nothing was changed` | `ErrRepositoryUpToDate` |
| Any other step fails | `the repository could not be copied; the original is unchanged` | `ErrRepositoryCopyFailed` and the cause |
| A step fails on a lock | `ErrRepositoryBusy`, as everywhere else | `ErrRepositoryBusy` and the cause |

The command `cmd/repoconvert` is the operator's own tool, so it prints file names and sizes.

## Calls

```go
converted, err := ConvertRepositoryFile(ctx, oldPath, agencyFolder, catalog, spec)
plan, err := InspectRepositoryFile(ctx, oldPath, spec)
```

`InspectRepositoryFile` only reads: commits, trees, blobs with bytes, stubs, the bytes bound for the objects files, the number of objects files they should fill (each object counted with the store's own fit rule, `objectFootprint` of `fitBasisBytes`, against the 40,000,000-byte file limit) and every SHA whose hash fails.

## The command

```
repoconvert -spec <git spec> [-instance <prefix>] [-dry-run] <old file> <agency folder>
```

`-instance` defaults to the prefix of the old file's `<instance>_spec_table_names` table. A real run converts with an in-memory catalog seeded from the old file and prints the entry the hub must register, the folder made and the size of every file in it. `-dry-run` prints the plan. Neither ever deletes the old file.
