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
| Commits and trees | `newLazyStorage` over the old manager: the reader a clone of a repository uses (`storedCommitBytes`, `storedTreeBytes`). Old rows carry raw bytes (base64 in `data`). `HEAD` of that reader points at the repository's default branch, because go-git refuses a storer with none. |
| Blobs | `oldFileBytes` (`convert_old.go`), behind the same `blobBytes` interface the objects store fills. Per SHA it tries `data` decoded from base64, then `content` as text, then `content` decoded from base64, and takes the first that hashes to the SHA. One blob row is loaded at a time. |
| Refs | Branch rows (live and deleted), tag rows. |
| Work state | The repository row, merge requests, keywords, keyword tags, references, import and fetch jobs, setting overrides and their changes. |

Before anything is written, every commit, tree and distinct blob SHA of the old file is read and checked once (`hashFailures`). The same check serves the dry run, which collects the failures instead of stopping at the first.

### How a hash is checked

| Object | Check |
|--------|-------|
| Commit, tree | `plumbing.ComputeHash(kind, raw)` equals the row's SHA, raw being the decoded `data`. |
| Blob | The same, over the decoded `data`; if that fails or is empty, over `content`. |

A mismatch refuses the whole conversion before any folder exists. The answer names the object's SHA and nothing else: `object <sha>: stored content does not match its recorded hash`, found with `errors.Is(err, ErrContentTampered)`. A commit or tree with no bytes at all is refused the same way with `ErrObjectNotFound`. Old files written by tool writes and pushes always hold both; a repository built only by a fetch would be refused, and none of the local repositories is one.

### A stub stays a stub

A SHA none of whose blob rows holds `data` or `content`, other than the empty blob, is a stub: a fetch recorded the file but never its bytes. Nothing is put in the objects files for it. The old-file reader (`oldFileStorage`) hands the push path a blob of the row's recorded size and no bytes, so `upsertBlobIdempotent` writes the blob row with that size and `storePushedBlob` sees zero bytes and stores nothing. In the folder `ReadFile` finds no bytes for it and reads it from the repository's `bare_clone_path` (`loadBlobContentFromBareClone`), as it did before.

The empty blob has no bytes to store whatever its rows say, so it is neither a stub nor a hash failure. The dry run over the local repositories first reported it as a failure; `TestConvertRepositoryFile_AnEmptyFileIsNeitherAHashFailureNorAStubAndClonesAsEmpty` fails on the code before that fix. It is served from its blob row, as for a push (`emptyBlobIndexed`).

## Order

1. **Check.** The catalog is listed. An entry that already names a folder for the repository answers `ErrRepositoryUpToDate`, and nothing is touched. An entry of another repository that holds the folder name is refused. Every object of the old file is read and checked. Then the agency folder is taken ([below](#one-run-and-one-folder-per-repository)), every other repository folder in it is read for its repository id and a folder that holds this repository refuses the run with `ErrRepositoryUpToDate`. Then `<agency>/<name>` is looked at: unless nothing is there, or only what a stopped run left ([below](#finished-or-half-done)), the run is refused and nothing is touched.
2. **Working folder.** `<agency>/.<name>.incoming` is made after removing what an earlier run left, there or unfinished at `<agency>/<name>`. `<name>` is the old file name without `.db`, or the repository's id when that is not a plain folder name, so every run of one old file asks for the same folder. A leading dot keeps the working folder from being taken for a repository by the catalog, the opener and the backup.
3. **Objects.** The new `repo.db` is opened with `OpenRepoFile`, then every distinct blob with bytes is put through `putBlobBytes`. A test hook, `afterObjects`, runs here.
4. **Work state rows.** The repository row, keywords, merge requests, import and fetch jobs and the setting tables are inserted as they are, with their ids. Each branch row is inserted without a head: `unplacedBranch`.
5. **Refs.** For each live branch, `moveRef` does what `recordFilePush` does for a pushed ref, in this order: `storePushedBlobBytes`, then in one transaction under `takeWriteLock` `indexPushedObjects`, `storePushedObjects` and `movePushedBranch`; the branch then gets its old `updated_at` back. After the branches, every commit of the old file that is still missing (a deleted branch's, a tag's, one no ref reaches) goes through the same two object functions without a branch. Because a recorded commit stops the walk of the next ref, the whole history is walked about once.
6. **Links.** Each blob row gets back the encoding its old row had: the push path derives it from the bytes, and a file written as base64 text through `WriteFile` is text to it, so without this `ReadFile` would answer `utf-8` where the old file answered `base64`. Tags are inserted with the new id of their commit. A deleted branch row gets the new id of its old head commit. Keyword tags and references follow their blob from the old row to its `(sha, path)` and from there to the new row (`findRowIDBySHAAndPath`); one whose blob was in no commit is left out.
7. **Close, mark and rename.** The folder's `repo.db` is vacuumed and the files are closed. The folder is measured, the file `unfinished` is written into it and synced, and the working folder is renamed to `<agency>/<name>` in one step. The rename never replaces a folder that is there.
8. **Catalog entry.** Through `RepositoryCatalog`: the old file's entry is removed and the folder's entry registered, with the same id and name, the folder total as its size and the old last commit time. If the register fails the old entry is registered again and the folder removed (renamed back to the working folder first, then deleted).
9. **Finished.** `unfinished` is removed. Only then does the run report success. If it cannot be removed, the old entry is registered again and the run fails.

Commit ids and blob row ids are new, because the push path mints them; branch, tag, keyword and merge request ids are the old ones.

## Finished or half done

A conversion is finished once its folder is registered and the file `unfinished` is gone from it. The mark is written before the folder gets its name, so a folder this converter made is never at `<agency>/<name>` half built and without it.

`unfinished` lists the SHA-256 and the name of every other file of the folder, as they were when it was made. A later run may replace the folder only when the mark is there and the list still matches the files: nothing has been saved into it since, so building it again from the old file loses nothing, and picks up whatever reached the old file in between.

| What is at `<agency>/<name>` | A run |
|------------------------------|-------|
| Nothing | Converts. |
| A folder with `unfinished` whose list matches | Removes it and converts again. |
| A folder with `repo.db` and no `unfinished`: a finished one | Refused with `ErrRepositoryUpToDate`. |
| A folder with `repo.db` and `unfinished` whose list does not match: it has been used | Refused with `ErrRepositoryUpToDate`. |
| Anything else: a file, an empty folder, a folder without `repo.db` | Refused with `ErrRepositoryCopyFailed`. |

A refusal changes nothing, in the folder or in the catalog. The folder is checked even when the catalog does not name it, because `cmd/repoconvert` brings an in-memory catalog that only knows the old file.

A folder converted before the mark existed has none, so it counts as finished. That includes one an earlier run of that converter renamed and never registered. Whoever knows it is unused removes it by hand and runs again.

A backup copies only the database files, so a restored copy of a marked folder has no mark and counts as finished.

## What a crash leaves

| Stops during | Left behind | A rerun |
|--------------|-------------|---------|
| Steps 1 to 7, before the rename | Nothing visible: a failed run removes its working folder, and one that was killed leaves a hidden folder no entry names. The old file and its entry are as they were. | Removes the working folder and starts again. |
| Step 7, after the rename | A marked `<name>` folder. The old entry still names the old file. | Replaces the folder and finishes. |
| Step 8, between remove and register | No entry for the repository. A marked folder. The old file is whole. | Replaces the folder, finds no entry and registers it. |
| Step 8, after the register | A marked folder that the catalog names. | With that catalog, refused at step 1. With a catalog that does not know it, the folder is replaced while nothing has been saved into it, and refused from the first save on. |
| Discarding a folder | A hidden working folder. | Removes it. |

A folder is never registered until it is whole, and the old file is never changed, so a rerun that builds again starts from the old file.

## One run and one folder per repository

Two guards, both before anything is written, so a refusal changes nothing.

| Guard | What it does | Answer |
|-------|--------------|--------|
| One run per agency folder | A run takes an exclusive, non-blocking lock on a hidden file in the agency folder (`.copying.lock`, `flock`) after the hash check and before it looks at the folder. A run that cannot take it is refused at once and does not wait. The lock is released, and its file removed, when the run ends, however it ends; a run that is killed leaves the file and the system frees the lock, so the next run takes it. After taking the lock a run checks that the file is still the one at that path, so a run that released at that moment cannot leave two holders. | `ErrAnotherCopyRunning` |
| One folder per repository | Every other plain-named folder of the agency folder that has a `repo.db` is opened read only and asked for its repository id. A folder that holds the id of the repository being converted refuses the run, whatever the old file is called and whatever the catalog knows. A folder that cannot be read is skipped and named in the operator's log. | `ErrRepositoryUpToDate` |

The second guard is what stops a copy of an old file (`widgets-copy.db` of a repository already converted as `widgets`) from becoming a second folder: the folder name comes from the file name, so the check on `<agency>/<name>` never sees the first folder, and the in-memory catalog of `cmd/repoconvert` only knows the file being converted. A folder of this repository that is still marked `unfinished` refuses the run the same way, and is removed by hand or finished by running its own old file again.

The two refusals are plain sentences: `another copy into the same place is running; wait for it to finish and try again; nothing was changed` and `the repository is already up to date; nothing was changed`. Neither names a file, a folder or how the repository is kept (D-35).

## What a caller sees

Hub decision D-35 applies: no answer names `repo.db`, an objects file, a segment, a size limit, `ATTACH`, the conversion or a path in the folder. Failures follow `repository_storage_error.go`: the cause with its paths goes to the operator's log, the caller reads a plain sentence.

| Failure | Plain answer | Found with |
|---------|--------------|------------|
| A hash does not match | `object <sha>: stored content does not match its recorded hash` | `ErrContentTampered` |
| A commit or tree has no bytes | `object <sha>: object is not stored` | `ErrObjectNotFound` |
| The catalog already names a folder for it, or the folder is there and finished or used, or another folder of the agency holds the repository | `the repository is already up to date; nothing was changed` | `ErrRepositoryUpToDate` |
| Another run holds the agency folder | `another copy into the same place is running; wait for it to finish and try again; nothing was changed` | `ErrAnotherCopyRunning` |
| Something that is not a repository folder is where the folder would go, any other step fails, or `afterObjects` stops the run | `the repository could not be copied; the original is unchanged` | `ErrRepositoryCopyFailed` and the cause |
| A step fails on a lock | `ErrRepositoryBusy`, as everywhere else | `ErrRepositoryBusy` and the cause |

A folder that is left as it is is named in the operator's log. The command `cmd/repoconvert` is the operator's own tool, so it prints file names and sizes, and names the old file and the agency folder with a failure.

## Calls

```go
converted, err := ConvertRepositoryFile(ctx, oldPath, agencyFolder, catalog, spec)
plan, err := InspectRepositoryFile(ctx, oldPath, spec)
```

`spec` is the spec the old file was written with, with its instance prefix: an old file's table names come from it. `InspectRepositoryFile` only reads: commits, trees, distinct blobs with bytes, stubs, the bytes bound for the objects files, the number of objects files they should fill and every SHA whose hash fails. The number of files is an estimate: each object is counted with the store's own fit rule (`objectFootprint` of `fitBasisBytes`) against the 40,000,000-byte limit, from the size of an empty objects file.

## The command

```
repoconvert -spec <git spec> [-instance <prefix>] [-dry-run] <old file> <agency folder>
```

`-instance` defaults to the prefix found in the old file's `<instance>_spec_table_names` table. A real run converts with an in-memory catalog seeded from the old file and prints the folder made, the size of every file in it and the entry the hub must register. A second run into the same agency folder, with the same old file or a copy of it, exits 1 and prints no entry: that catalog cannot know what the hub registered, so the folders themselves are what is checked. `-dry-run` prints the plan. Neither ever changes or deletes the old file. The old files in `git-repositories/agy60384f75` use the physical table names of `spec/examples/engineering.git.json`, so that spec with the file's own prefix opens them.

## Tests

| File | Shows |
|------|-------|
| `convert_test.go` | Every file reads back with the encoding, size and content it had in the old file; every branch clones from the folder with the same commits, trees and file bytes as the old file; repository, branches, tag, merge request, keyword and links survive; a blob changed by hand is refused naming only its SHA; a stub stays a stub and is read from the clone; an empty file converts |
| `convert_large_test.go` | About 100 MB in 1 MB objects splits into objects files of at most 40,000,000 bytes and a small `repo.db`, and every byte reads back |
| `convert_crash_test.go` | A run stopped after the objects registers nothing and a second run succeeds; a repository already registered as a folder is refused plainly; the old file's bytes and modified time never change |
| `convert_guard_test.go` | A copy of an old file of an already converted repository is refused with `ErrRepositoryUpToDate`, makes no second folder and leaves the catalog as it was; a run started while another holds the agency folder is refused with `ErrAnotherCopyRunning`, the first run finishes, one folder is made and the lock file is gone |
| `convert_rerun_test.go` | A second run over a finished folder is refused and keeps what was saved into it, whatever the catalog says; a file, an empty folder or another folder in the way is left alone; a run stopped before the registration is finished by the next one; one stopped after it keeps what is saved afterwards; a failed registration or a mark that cannot be removed leaves the old entry |
| `convert_fixture_test.go` | The old-format fixture generator, kept: it builds a single-file repository with the code of the single-file layout (branches, a merge, a file four folders deep, a binary file, a tag, a merge request, a keyword, a tag link and a reference) |
| `cmd/repoconvert/main_test.go` | The command on a temporary file, its refusal of a second run into the same agency folder, and its refusal of a copy of an old file already converted: exit 1, no entry printed, one folder |

## Local repositories

Dry run, 2026-11-30, with `repoconvert -dry-run` over copies of the files of `git-repositories/agy60384f75` made in a scratch folder. The originals were not opened for writing, and the stray `a023293d-88c4-4d7d-8fe1-9b13b1806431 copy.db` was not copied or read. Objects are commits, trees and distinct non-empty blobs; bytes are the blobs' raw bytes.

| Repository | Old file (bytes) | Commits | Trees | Blobs | Stubs | Objects | Bytes | Objects files | Hash failures |
|------------|------------------|---------|-------|-------|-------|---------|-------|---------------|---------------|
| repository A (`0899ffea`) | 255,528,960 | 12 | 112 | 251 | 0 | 375 | 94,321,640 | 3 | 0 |
| repository B (`5262cb97`) | 24,064,000 | 66 | 312 | 254 | 0 | 632 | 7,366,966 | 1 | 0 |
| repository C (`81ae0dda`) | 7,950,336 | 13 | 97 | 119 | 0 | 229 | 2,429,509 | 1 | 0 |
| repository D (`a023293d`) | 6,164,480 | 25 | 125 | 124 | 0 | 274 | 2,201,729 | 1 | 0 |
| repository E (`eaba9042`) | 643,072 | 11 | 25 | 16 | 0 | 52 | 5,422 | 1 | 0 |

The largest repository comes out as three objects files, as the issue expected. As a check, the real conversion was also run on scratch copies of three of them, never on the originals:

| Repository | `repo.db` | Objects files | Time |
|------------|-----------|---------------|------|
| repository A | 942,080 | 36,171,776 + 39,981,056 + 19,329,024 | 3.3 s |
| repository C | 835,584 | 3,334,144 | 0.4 s |
| repository E | 630,784 | 49,152 | 0.3 s |

No file is over 40,000,000 bytes. The conversion of the real repositories (TD-7281) waits for G141 and G143 and for the owner's answers about stopping the hub, `.gitignore`, `hub-steward-repos` and the stray `copy.db`; a clone of every converted repository is checked then.
