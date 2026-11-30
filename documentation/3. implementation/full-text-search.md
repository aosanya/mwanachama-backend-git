# Full-text search over file text

Hub issue G144, phase 2b of the 40 MB split ([design](../2.%20design/repository-file-split.md), "Decided 2026-11-27"). Every objects file indexes its text objects, and a repository folder answers `SearchBlobs` from those indexes without Postgres. Builds on the [objects store](objects-store.md) and [file bytes](file-bytes.md).

## Files

| File | Holds |
|------|-------|
| `objectstore_text.go` | `object_fts`, which objects are text, the fit size of an object, writing an object and its index row together |
| `objectstore_search.go` | `ObjectStore.SearchText`: one ranked search over every objects file, merged in Go |
| `objectstore_query.go` | `queryEachBatch`, the batching under `QueryAll`, which lets a statement be built for each batch |
| `git_blobsearch_folder.go` | `RepositoryFolderSearcher`, the `BlobSearcher` for a repository folder |
| `git_impl_blobsearch.go` | `SearchBlobs`, which sends a request with a branch to the branch search, and one without a branch to the named repository when the searcher can search one |
| `git_blobsearch_head.go` | The search of the files at a branch head, for both storage shapes (G152) |
| `git_blobsearch_postgres.go` | `PostgresBlobSearcher`, the `BlobSearcher` for a shared database (ISS-289) |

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

`OpenRepoFile` uses it on its own when the file is `repo.db` and no searcher is given, so the routed manager and every repository folder search their own files. A caller can still pass another `BlobSearcher`, and a legacy single file with no searcher keeps answering an empty list.

`Search(ctx, query, limit)` does this:

1. It turns the query into a match expression with `plainTextMatch`. Text in double quotes is a phrase. Every other word is quoted on its own, and all the terms must be present, as in Postgres `plainto_tsquery`. A term with no letter or digit is dropped. Because every term is quoted, no input can be read as FTS5 syntax: `NEAR(`, `OR`, `*` and an unclosed quote are plain words or nothing. A query with no words gives an empty list.
2. It opens the objects store of the folder, searches blob objects only, and closes the store. Nothing is held open between searches, so the searcher needs no closing.
3. `resolveHitPaths` finds the paths of the hits, in batches of 500.
4. It gives one result for each path: the blob row's ID, path, name and extension, with the snippet and score of the best ranked matching content at that path. A hit with no blob row is skipped. The list stops at `limit` paths. When repeats of a path leave fewer than `limit`, it asks again for twice as many hits, until it has `limit` paths or there are no more hits. The default limit is 20, the same as Postgres.

### A search with a branch (G152, TD-7303)

`SearchBlobs` with a `BranchName` answers from the files at that branch's head: one result for each matching file, and nothing from older versions, deleted files or other branches. Before, the branch name was ignored, so one path came back once for each matching version (115 results on one real branch for a word that 27 files held).

| Step | What happens |
|------|--------------|
| Files | `filesAtNamedBranchHead` finds the repository and the branch by name and reads the head's files with `allBlobsAtCommit`, which also reads history files. A branch that is not there answers `ErrBranchNotFound`, a repository that is not there `ErrRepoNotInitialised`. A branch with no commit gives an empty list. |
| Repository folder | `searchFiles` ranks only the contents of those files: the FTS statement keeps the objects whose SHA is in the head's list (`textHitsAmongContentsFilter`). Paths come from the head's tree. The limit therefore counts files of the head. |
| Shared database with `PostgresBlobSearcher` | `searchFiles` sends the head's files to the database and ranks only the blob rows that have the content SHA and path of one of them (ISS-289). Each result carries the ID of the head's row, and the limit counts files of the head. |
| Any other searcher that is passed in | `searchEveryRowAndKeep` asks for as many results as there are blob rows, keeps those whose content SHA and path are a file at the head, gives each the ID of the head's row, and cuts to the limit after repeats are removed. This also keeps out the files of other repositories. |

Two files with the same content are two results. The result's ID is the ID `ReadFile` gives for that path. It is empty for a head file that has no blob row at its path, as it is for `ReadFile`.

### A search without a branch

It searches every stored version of every file, so a word that only an older version, a deleted file or another branch holds is still found. In a repository folder each path is listed once (G152). A result can then carry the ID and snippet of an older version, because the best ranked matching content stands for the path. On a shared database with `PostgresBlobSearcher` the search covers only the named repository, and each path is also listed once (see below). Any other searcher that is passed in is asked as it is: its answer is not filtered by repository or by path.

### A shared database (ISS-289)

Blob rows carry no repository, and one row, tree or commit can serve several repositories. `PostgresBlobSearcher` therefore follows the links, in one statement:

| Step | Rows |
|------|------|
| Commits | Those that carry the repository's ID, the head of each of its branches and the commit of each of its tags, deleted branch and tag rows included, and every parent of these |
| Trees | The tree of each of those commits, and every subtree |
| Files | The blob rows linked to those trees that are not deleted and match the query |

The branches and tags are needed because a commit row can carry no repository, or another repository's: an indexed push writes its commit rows without one, and never writes a second row for a commit that is already stored.

Only these rows are ranked. Both searches then keep the best ranked row of each path, the newest when two rank the same, order the paths by score and then by path, apply the limit, and make a snippet for the rows that are left.

`SearchBlobs` without a branch finds the repository by name. A name that is not there, or no name, answers `ErrRepoNotInitialised`, as a repository folder behind the routed manager does. A search that the database cannot run answers `ErrFileSearchFailed`.

`PostgresBlobSearcher.Search`, called on its own, has no repository to go by. It still answers one result for each matching blob row of the whole database. `SearchBlobs` does not call it. A `BlobSearcher` that wraps `PostgresBlobSearcher` hides the two searches above, so it gets the answer of any other searcher.

### The path of a hit

Without a branch, `resolveHitPaths` is the only place a path is found. It reads the blob rows in `repo.db` by SHA. Deleted rows are skipped. The paths of one SHA come in path order, and for each path the oldest row is used. With a branch the paths come from the head's tree (above).

## Errors a person sees

Hub decision D-35: no message a person or an agent sees may name `repo.db`, objects files, a size limit, a segment or a conversion. Every failure inside a search comes back as `ErrFileSearchFailed`, "the file search could not be completed". The cause can still be reached with `errors.Is`, for example `ErrObjectsFileMissing`, but it is not in the text.

The other objects store errors follow the same rule since G148: see [what a caller sees](objects-store.md#what-a-caller-sees).

## Open points

- **Pushes into a shared Postgres database.** Indexing a push fails when it creates a tree row: the row's empty `entries` value is not valid JSON for Postgres. The push is accepted, but its branch and files do not reach the database, so no search finds them. `upsertBlobIdempotent` also saves a pushed blob row without `content`, so only the name of such a file would be searched. Neither is changed here.
- **Older sealed files.** A sealed objects file written before G144 has no `object_fts`, and a search that attaches it fails. Conversion (G139) writes new objects files for single-file repositories and does not rewrite such a folder. Each such repository needs a rewrite, or an index built once into a copy of the file.

## Tests

| Test file | Proves |
|-----------|--------|
| `objectstore_text_test.go` | A word and a phrase find a markdown file, and the same words out of order do not. A png-like binary, 2 MiB of text, text 1 byte over 1 MiB and invalid UTF-8 are stored and not indexed. Exactly 1 MiB is indexed. Files filled with 1 MB of text stay under 40,000,000 bytes, and the next file starts. A full answer while indexing seals the file and retries in the next. |
| `objectstore_search_test.go` | Twelve files: a rare word in files 2 and 11 finds both. A common word gives one hit from each of the 12 files, across batches of 10 and 2. `rare OR common` with limit 5 gives files 2, 11, 12, 10, 9 by score. Limit 1 gives the best hit. |
| `git_blobsearch_folder_test.go` | Through `RepoFile.SearchBlobs` on a folder: path, name, extension, ID, snippet and score; phrases; all words required; punctuation is never an error; binaries and commit messages are not hits; one text at two paths gives two results; the limit holds; a failure names nothing of how the repository is stored. |

Each was first run against a stub and failed by assertion, not by a missing symbol.

`search_repository_postgres_test.go` (ISS-289, `integration` tag) puts two repositories in one Postgres database. It pins that a search without a branch lists only the named repository's files, each path once, with the limit counting paths; that commits with no repository are found through branches and tags; that a name that is not there is refused; that a branch search ranks no more rows than the branch has matching files; and that a failed search names nothing of how the repository is stored.

`search_head_test.go` (G152) pins both searches on a repository folder (tool writes, a push, rows moved to a history file) and on a shared database in SQLite; `search_head_postgres_test.go` runs the branch search with the Postgres searcher under the `integration` tag.

Run: `go test -run 'TestObject(Text|Search)_|TestRepositoryFolderSearch_|TestSearchHead_' .`

The Postgres tests need `POSTGRES_URL` set to a throwaway local database: `go test -tags=integration -run 'TestSearchRepository_|TestSearchHead_|TestPostgresBlobSearch' .`
