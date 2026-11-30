# The objects store

Hub issue G135, phase 2 of the 40 MB split ([design](../2.%20design/repository-file-split.md)). The store holds object bytes by SHA in numbered database files next to `repo.db`. Phase 3 (G136) wires the read and write paths of a repository folder through it: see [file bytes](file-bytes.md).

## Files

| File | Holds |
|------|-------|
| `objectstore.go` | `ObjectStore`, `OpenObjectStore`, `Close`, `Segments`, the errors, `ObjectsFilePath` |
| `objectstore_put.go` | `Put`, the fit check, sealing and starting the next file, Bloom growth |
| `objectstore_get.go` | `Get` and `Size`, the newest-first walk over files whose filter says maybe |
| `objectstore_query.go` | `QueryAll`, a query over every objects file, 10 attached at a time |
| `objectstore_file.go` | the `object` table, opening and creating one objects file |
| `objectstore_segments.go` | the `object_segment` table in `repo.db` |
| `objectstore_bloom.go` | the Bloom filter |
| `objectstore_sqlite.go` | URI and pragma building, size of an open file |
| `objectstore_text.go`, `objectstore_search.go` | the full-text index and search of G144: see [full-text search](full-text-search.md) |

## Calls

```go
store, err := OpenObjectStore(dir)
err = store.Put(sha, kind, data)
object, err := store.Get(sha)
size, err := store.Size(sha)
segments, err := store.Segments()
err = store.QueryAll(query, args, merge)
```

`dir` is the repository folder and must already hold `repo.db`. `sha` is 40 hex characters. `Put` takes a `kind` (`blob`, `tree`, `commit`) because the `object` table has the column; the store never reads it.

## What is stored

`objects-NNNN.db` holds `object(id integer primary key, sha blob unique, kind text, size integer, data blob)`. The bytes are written as given, never compressed, so text stays searchable. `id` is an integer and `sha` unique so the full-text table `object_fts` can use them ([full-text search](full-text-search.md)). A row is written once and never changed.

`repo.db` gets one table, `object_segment(number, object_count, bytes, sealed, bloom)`, created when the store opens. The module's own spec does not mention it; the store creates it with `CREATE TABLE IF NOT EXISTS`.

## Writing

1. A `Put` of a SHA already stored does nothing. The filters say which files might hold it; each of those is asked.
2. The active file is the last segment. The bytes must fit: used pages times page size, plus the object's size, plus 1/256 of it for overflow pages, plus 512 bytes for the row, must stay within the file limit (`repoFileMaxBytes` from `repofile_cap.go`, 40,000,000).
3. If they do not fit, the active file is sealed and the next number is created. If they do not fit an empty file, the answer is `ErrObjectTooLarge`.
4. The insert is `INSERT OR IGNORE`. Every objects connection sets `max_page_count`, so SQLite itself refuses a write that would pass the limit. If SQLite answers "database or disk is full" although the estimate said it fits, the file is sealed and the write goes to the next one.
5. The segment row (count, bytes, filter) is saved in `repo.db`.

Sealing writes one transaction in `repo.db`: the sealed row and the new row. The next file is created first, so a crash in between leaves an empty file nothing points at; the next roll-over reuses it. A crash between step 4 and step 5 leaves an object the filter does not know; it is unreachable and harmless, and the next `Put` of the same SHA stores it again in the filling file and records it.

A sealed file is opened `mode=ro` and never written again, so git and the backup carry it once.

## Several handles on one folder

Phase 3 made it ordinary for two handles to hold the same folder: a second `RepoFile` on the same `repo.db` opens its own store. Two things keep them from hiding each other's objects.

1. A store reads `PRAGMA data_version` on its `repo.db` connection before a `Put`, and reloads the segment table when another connection has committed since. A `Get` or `Size` that finds nothing reloads once and asks again, so an object another handle wrote a moment ago is found.
2. The segment row is saved inside `BEGIN IMMEDIATE`, and the Bloom filter saved is the stored one with the new SHA added (rebuilt from the file only when the count has outgrown its room), never the handle's own copy. Two handles writing at once therefore cannot save a filter that lacks the other's SHA. A `Put` never runs inside a `repo.db` transaction of the manager, because it needs the write lock on `repo.db` itself: see [file bytes](file-bytes.md).

## The Bloom filter

Ten bits an object and seven positions per SHA, taken from the SHA itself by double hashing, because a SHA is already uniform. A new file starts with room for 1,024 objects. When the count passes the room, the filter is rebuilt at twice the room from the SHAs in the file. A filter never answers no for an object that is in the file. Its false positive rate at full room is under 1%, and a false positive costs one lookup in a file that does not hold the SHA.

`repo.db` is rewritten with the whole filter after each `Put`, in one immediate transaction: a million-object file is 1.25 MB. If that proves too slow for a bulk import, the filter can be saved once per batch; that is a change to `recordWrite` only.

## A missing file is an error

`Get`, `Put`, `Segments` and `QueryAll` check that `repo.db` exists first and answer `ErrRepoDatabaseMissing` if not. A file a segment row names that is gone answers `ErrObjectsFileMissing`, even when its filter said maybe for the SHA asked. A SHA no filter claims is `ErrObjectNotFound`, whatever files are missing. Nothing creates a file except starting the next segment. See G119.

An open handle is not trusted for this: the path is checked with `stat` before each use, because an unlinked file can still be read through a handle opened earlier.

## Querying across files

`QueryAll` is the helper the design page calls batching. It lists the segments, checks that every file exists, then for each group of `objectsFileMaxAttached` (10) files:

1. opens `repo.db` read only and pins one connection;
2. attaches the files as `o1` to `o10`, each `mode=ro`;
3. creates the temporary view `object_all(segment, id, sha, kind, size, data)` over them;
4. runs the query with the arguments and gives the rows to `merge`;
5. drops the view and detaches.

The caller merges across batches in Go. `merge` is called once per batch, so a ranked query takes the top N inside the query and merges the batches itself. A statement cannot attach an 11th file: SQLite answers `too many attached databases - max 10`, which is why the batches exist. `repo.db` itself is the main database and does not count towards the 10.

## Tests

`objectstore_rollover_test.go`, `objectstore_missing_test.go`, `objectstore_query_test.go`, `objectstore_full_test.go` and `objectstore_handles_test.go` (two handles on one folder, `Size`), with helpers in `objectstore_helpers_test.go`. They use real SQLite files in `t.TempDir()` and 1 MB objects. Two unexported options exist for them: `withObjectFileLimit` makes a file hold one or two objects, so twelve files need twelve objects; `withObjectFootprint` makes the fit check say yes, so SQLite's own refusal is reached.

Run: `go test -run 'TestObject(Store|Bloom)_' .`
