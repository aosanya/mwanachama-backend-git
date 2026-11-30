# File bytes in the objects files

Hub issue G136, phase 3 of the 40 MB split ([design](../2.%20design/repository-file-split.md)). In a repository folder every file's bytes are written once, raw, into the objects files ([objects store](objects-store.md)) and read from there. `repo.db` keeps the blob row with its path, name, extension, size and encoding, and nothing else of the content. Trees and commits are rows of entries and fields since G142: see [trees and commits](trees-and-commits.md).

## Which repositories

| Repository | Where bytes live |
|------------|------------------|
| A `RepoFile` opened on a file named `repo.db` (a repository folder, contract with G137) | The objects files in the directory of `repo.db`. `OpenRepoFile` opens an `ObjectStore` on `filepath.Dir(path)` and `Close` closes it. |
| A `RepoFile` on any other file name (the old single-file layout, to be converted with `ConvertRepositoryFile`, G139) | Nowhere. Any call that must store or read file bytes answers `ErrRepositoryMustBeConverted`, whose text is "the repository could not be read" and names no file, folder or conversion (D-35); it is in no route's error table, so a route answers "internal error". Calls that need no bytes (log, branches, tags, merge requests, keywords) work. No objects file is created beside such a file. |
| The shared-database manager (`NewGitManager` with no `RepoFile`) | The blob row, as before. It has no objects store and is untouched. |

## The columns stay

`git.blueprint.json` still declares the blob's `content` and `data` columns. The shared-database manager is built from the same blueprint, has no objects store, and is a live mount when `GIT_REPOSITORY_FOLDER` is unset; its Postgres full-text index (`BlobFTSExpr`) and blob search read `content`. Dropping the columns from the blueprint would leave that manager nowhere to keep file bytes. The owner decided on 2026-11-30 that they stay until the manager is retired and that a repository folder leaves them empty. The clean-up is that later change.

## One function stores, one reads

`blobbytes.go` holds both. The manager has an optional `blobBytes` (put, get, size); it is nil for the shared-database manager.

| Function | Does |
|----------|------|
| `putBlobBytes(sha, raw)` | The only place bytes enter the objects files. |
| `storeBlobBytes(row, raw)` | Used by `WriteFile` and merge. With no `blobBytes` it fills the row's `content` and `data` as before; otherwise it calls `putBlobBytes` and leaves them empty. |
| `fillBlobContent(blob)` | Used by every reader. With a `blobBytes` and an empty `content` it takes the bytes from the store and turns them into the `content` and `encoding` the caller always got. A SHA the store does not hold leaves `content` empty: a stub, which `ReadFile` then reads from the bare clone as before. |

## Write paths

| Path | What changed |
|------|--------------|
| `WriteFile` (`createBlobRow`) | `putBlobBytes` first, then the blob row, the trees, the commit, the branch move. A failure after the first step leaves bytes nothing points at. |
| Merge (`storeMergedBlob`) | The merged text goes through `storeBlobBytes`. |
| Push and tag push through the file handler (`GitHTTPHandler`) | `storePushedBlobBytes` walks the commits and trees the push adds and puts every blob's bytes in the store, before the `repo.db` transaction opens. The transaction then records commits, trees and the size and encoding of each blob row (`storeBlobObject`). |
| Import and fetch | They wrote no file bytes before and write none now. Their blob rows are stubs; the bytes are read from the bare clone on demand. Import is refused on a `RepoFile` (`ErrImportNeedsRepositoryFile`). |

Why the push stores bytes before its transaction: `Put` writes the segment row in `repo.db` through the store's own connection. While the manager's transaction holds the write lock on `repo.db`, that write waits for the busy timeout and fails. So bytes go in first and `repo.db` commits after, which is the order the design asks for.

A base64 file written through `WriteFile` keeps its behaviour exactly: the git object, and so the bytes in the store, is the base64 text, and its SHA is the hash of that text. Nothing decodes it. `contentOfBlobBytes` gives back `content` and `encoding "base64"` unchanged.

## Read paths

| Path | What changed |
|------|--------------|
| `ReadFile` | `fillBlobContent`, then the existing stub fallback, then `verifyBlobContent`. The integrity check runs over the bytes from the store, so an altered object is refused with `ErrContentTampered`. A row naming the empty blob (`emptyBlobSHA`) has no bytes to fetch, so it skips the stub fallback and reads as an empty file in every kind of repository (hub issue G153, tests in `git_empty_file_test.go`). |
| Merge (`loadMergeSide`) | `fillBlobContent` before the mergeable-text test. |
| Graph results (`GetNeighborhood`, `SearchByKeywords`, `QueryGraph`) | `fillBlobContent` on each blob node, so `content` is in the result as before. |
| Clone and fetch serving (`git_smarthttp_file_lazy.go`) | `blobOnDemand` asks the store for the size; `lazyBlob.Reader` returns the raw bytes through the same hash-checking reader. No base64 decoding. A blob the store lacks is not served, except the empty blob that a row of size 0 names. |
| Blob search | `SearchBlobs` calls the configured `BlobSearcher`. A repository folder searches its objects files with `RepositoryFolderSearcher`: see [full-text search](full-text-search.md). |

`content` is rebuilt from raw bytes like this: bytes with a NUL byte or invalid UTF-8 become base64 text with encoding `base64`; any other bytes become the text, keeping encoding `base64` when the row says so (the base64 text of a `WriteFile` binary) and `utf-8` otherwise.

## Changes to the objects store

Phase 3 made two handles on one folder ordinary, and added `Size`. See [Several handles on one folder](objects-store.md#several-handles-on-one-folder).

## Tests

| Test | Proves |
|------|--------|
| `TestFileBytesExistOnceRawInTheObjectsFilesAndNowhereInRepoDB` (`repofile_objects_test.go`) | A pushed text file, a pushed binary of 12,288 random bytes and a written text file each have exactly one raw copy in the objects files, and probes of their bytes, raw or base64, are not in `repo.db`. Both read back unchanged. |
| `TestAWriteThatStopsBeforeRepoDBCommitsLeavesTheRepositoryReadable` | A trigger on the commit table stops a write after its bytes are stored. The bytes are in the objects files, the branch has not moved, earlier files read, a clone has them, and after the trigger is dropped the retry succeeds. |
| `TestAMergedFileIsStoredOnceRawInTheObjectsFiles` | A merged file is in the objects files once and its text is not in `repo.db`. |
| `TestARepositoryNotNamedRepoDBMustBeConvertedBeforeItStoresOrReadsBytes` | The plain error on write and read, `Log` still working, no objects file created. |
| `TestATamperedObjectIsRefusedOnReadAndOnClone` | A forged object is `ErrContentTampered` on read and a clone of it fails. |
| `TestGraphResultsCarryTheTextOfFilesKeptInTheObjectsFiles` | A graph query returns the file text. |
| `objectstore_handles_test.go` | Two handles see each other's objects; `Size`. |

The first two were written first and failed on main for the stated reason (no objects file held the bytes; `repo.db` held them). Tests of repository files now use a file named `repo.db` in a folder of their own, and the helper that copies a repository file copies the whole folder; the backup tests link a `repo.db` into the flat folder the current backup still reads, until G138 changes it.
