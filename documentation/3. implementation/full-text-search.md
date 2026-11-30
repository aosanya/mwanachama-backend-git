# Full-text search over file text

Hub issue G144, phase 2b of the 40 MB split ([design](../2.%20design/repository-file-split.md), "Decided 2026-11-27"). Every objects file indexes its text objects, and a repository folder answers `SearchBlobs` from those indexes without Postgres. Builds on the [objects store](objects-store.md) and [file bytes](file-bytes.md).

## Files

| File | Holds |
|------|-------|
| `objectstore_text.go` | `object_fts`, which objects are text, the fit size of an object, writing an object and its index row together |
| `objectstore_search.go` | `ObjectStore.SearchText`: one ranked search over every objects file, merged in Go |
| `objectstore_query.go` | `queryEachBatch`, the batching under `QueryAll`, which lets a statement be built for each batch |
| `git_blobsearch_folder.go` | `RepositoryFolderSearcher`, the `BlobSearcher` for a repository folder |

## The index

Each objects file has `object_fts`, an FTS5 table with `content='object'` and `content_rowid='id'`. The text is stored once, in `object.data`; the index holds only tokens and positions. The default `detail` is kept so phrase queries work. `contentless_delete` is not used: SQLite 3.41.2, the version the driver carries, does not have it.

The table is created with every new objects file. When a store opens a filling file made before this change, it creates the table there too. A sealed file is read only and is never changed; a sealed file without the table holds no index, and a search of it fails (see "Open points").

An object is text when it is valid UTF-8, has no NUL byte and is at most `objectTextMaxBytes` (1 MiB). This is the test `isBinaryBytes` already makes for `content`, plus the size limit. Every other object is stored and not indexed. The kind is not looked at: a commit object with a text message is indexed too. A blob search asks only for `kind = 'blob'`.

## Writing

`insertObject` writes the `object` row and its `object_fts` row in one transaction. A SHA already stored inserts nothing and indexes nothing.

The fit check counts a text object as `objectTextFootprintPercent` (135) percent of its size. The real size of the file is read after each write and saved on the segment row, as before. If SQLite answers "database or disk is full" from either insert, the transaction rolls back, so no object is left without its index row. The file is then sealed and the write is retried in the next file.

Measured in the tests: a file filled with 1,000,000-byte text objects holds 30 of them and stays under 40,000,000 bytes. The index adds a little under the 35% counted, so the estimate seals the file a little early. The file's real size decides.

## Searching one repository

`SearchText(match, limit)` takes an FTS5 match expression. For each batch of at most 10 attached files it runs one statement: for each file, the best `limit` hits, ranked by `bm25`, with the object's SHA and a `snippet` of 16 tokens. The batches are merged in Go by score, highest first, with ties going to the lower file number, and cut to `limit`. The score is `-bm25`, so a higher score is better. A file is attached once in each search.

`bm25` uses the statistics of its own file, so scores from two files are not exactly comparable. The design accepts this.

## The searcher for a repository folder

```go
searcher, err := NewRepositoryFolderSearcher(dir, spec)
rf, err := OpenRepoFile(filepath.Join(dir, "repo.db"), spec, pub, locker, searcher)
```

`Search(ctx, query, limit)` does this:

1. It turns the query into a match expression with `plainTextMatch`. Text in double quotes is a phrase. Every other word is quoted on its own, and all the terms must be present, as in Postgres `plainto_tsquery`. A term with no letter or digit is dropped. Because every term is quoted, no input can be read as FTS5 syntax: `NEAR(`, `OR`, `*` and an unclosed quote are plain words or nothing. A query with no words gives an empty list.
2. It opens the objects store of the folder, searches blob objects only, and closes the store. Nothing is held open between searches, so the searcher needs no closing.
3. `resolveHitPaths` finds the path of each hit.
4. It gives one result for each path of a hit: the blob row's ID, path, name and extension, with the hit's snippet and score. A hit with no blob row is skipped. The list stops at `limit`. The default limit is 20, the same as Postgres.

The `BranchName` of a request does not reach a `BlobSearcher`, so, as with Postgres, every version of every file in the repository is searched.

### The path of a hit: one function

`resolveHitPaths` is the only place a path is found. It reads the blob rows in `repo.db` by SHA. Deleted rows are skipped. The paths of one SHA come in path order, and for each path the oldest row is used. Phase 9 (G142) moves paths into tree entries. When that lands, this function changes to a tree walk and nothing else changes. When G144 was built, G142's tests were in the tree but its code had not landed, so the blob row is used.

## Errors a person sees

Hub decision D-35: no message a person or an agent sees may name `repo.db`, objects files, a size limit, a segment or a conversion. Every failure inside a search comes back as `ErrFileSearchFailed`, "the file search could not be completed". The cause can still be reached with `errors.Is`, for example `ErrObjectsFileMissing`, but it is not in the text.

## Open points

- **Wiring.** `OpenRepoFile` and `NewRoutedGitManager` still pass a nil searcher, so a repository folder answers an empty list until a caller passes `NewRepositoryFolderSearcher`. The fix is one line in `OpenRepoFile`: use the folder searcher when the file is `repo.db` and no searcher was given. It was left out because `repofile.go` was outside the files G144 could edit.
- **Older sealed files.** A sealed objects file written before G144 has no `object_fts`, and a search that attaches it fails. Phase 6 (G139) converts repositories and rewrites them. Each such repository needs that rewrite, or an index built once into a copy of the file.
- **Other G135 messages.** `ErrRepoDatabaseMissing`, `ErrObjectsFileMissing` and `ErrObjectTooLarge` in `objectstore.go`, and the path text added to them, still name `repo.db` and objects files. A write that fails (`WriteFile`, a push) can show them. They were left as they are.

## Tests

| Test file | Proves |
|-----------|--------|
| `objectstore_text_test.go` | A word and a phrase find a markdown file, and the same words out of order do not. A png-like binary, 2 MiB of text, text 1 byte over 1 MiB and invalid UTF-8 are stored and not indexed. Exactly 1 MiB is indexed. Files filled with 1 MB of text stay under 40,000,000 bytes, and the next file starts. A full answer while indexing seals the file and retries in the next. |
| `objectstore_search_test.go` | Twelve files: a rare word in files 2 and 11 finds both. A common word gives one hit from each of the 12 files, across batches of 10 and 2. `rare OR common` with limit 5 gives files 2, 11, 12, 10, 9 by score. Limit 1 gives the best hit. |
| `git_blobsearch_folder_test.go` | Through `RepoFile.SearchBlobs` on a folder: path, name, extension, ID, snippet and score; phrases; all words required; punctuation is never an error; binaries and commit messages are not hits; one text at two paths gives two results; the limit holds; a failure names nothing of how the repository is stored. |

Each was first run against a stub and failed by assertion, not by a missing symbol.

Run: `go test -run 'TestObject(Text|Search)_|TestRepositoryFolderSearch_' .`
