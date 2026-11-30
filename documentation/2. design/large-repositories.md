# Large repositories: about 100,000 files with no database file over 40 MB

Hub issue G151, todo TD-7295. It follows [head_file](path-index.md) (G145) and [index history files](../3.%20implementation/index-history-files.md) (G141), phases of the 40 MB split. Decision D-35 holds: no push, API or tool answer names `repo.db`, objects, history files, sizes, limits, shards or conversion. This page is internal and may name them.

Every figure is marked **measured** (a saved measurement or a committed page) or **calculated** (arithmetic from measured sizes). Nothing here was benchmarked for this page. A run at 100,000 files was tried earlier and did not finish, so no figure at 100,000 files is measured.

## 1. The problem

`repo.db` stops at 40,000,000 bytes (`max_page_count`). The history move starts at 30,000,000 and aims for 20,000,000, and it cannot move four things: blob rows, the trees of live heads, `head_file`, and the small tables of refs and settings.

Sizes per file of the repository, from [head_file section 5](path-index.md) and [index history files section 1](../3.%20implementation/index-history-files.md) (**measured** at 18,388 files):

| Rows | Bytes per file | At 100,000 files, one version of each file (**calculated**) |
|------|---------------:|------------------------------------------------------------:|
| Blob rows with their indexes, one per version of each path | about 395 | 39,500,000 |
| Head trees (trees and their entries for the live heads) | about 140 | 14,000,000 |
| `head_file`, each indexed branch | about 140 | 14,000,000 for each branch |
| Everything else (branches, tags, jobs, settings, empty tables) | | about 500,000 (measured, one repository) |

The blob table is what fills the main file. A blob row holds `id`, `sha`, `path`, `name`, `extension`, `size`, `encoding`, `created_at`, `deleted`, with an index on the path and one on the SHA. It is written for every write and for every path of a push (`createBlobRow`, `recordFilePushRows`), so an edit adds a row and the old row stays. At 100,000 files with one version each the blob rows are 39.5 MB: already above the 30 MB mark, and 0.5 MB under the cap by themselves.

| Case at 100,000 files (**calculated**) | Main file |
|----------------------------------------|----------:|
| Blob rows, head trees, other; no `head_file` | 54.0 MB |
| The same with `head_file` for one branch | 68.0 MB |
| The same for three branches | 96.0 MB (the G145 page says about 41 MB for the lists alone) |
| Check against a measurement: 18,388 files scaled up by 100,000 / 18,388 | 56.6 MB, from 10.4 MB before any index |

So the file passes the cap before any index is added. The history move cannot help: it works from the oldest rows that no protected commit reaches, and every blob row of a file at a head is needed. In a scratch test (**measured**, G145), a main file that stays over 30 MB after a move makes every write run the move again and take 0.5 to 0.76 s against 5 to 105 ms. The repository is then refused with `ErrRepositoryFull` at the cap.

Push time (**measured**, `logs/batch.log`, three pushes into one repository, no file count recorded): 10.5 s, 24.2 s and 61.7 s, leaving `repo.db` at 3.4, 6.7 and 10.2 MB. The sizes imply about 6,000, 12,000 and 18,000 files (**calculated**). Time grew faster than the size, so a push of 100,000 files is not predictable from these; the earlier attempt did not finish.

## 2. Options for where the file lines go

A "file line" is a blob row. All three options keep a file's bytes in the objects files as today.

### Option A: file lines only in trees; the list is computed from trees

The blob table stops being written for a path and a version. A tree entry already holds name, mode and SHA, and a head tree already costs about 140 bytes a file. What a blob row also holds (`size`, `encoding`, `extension`, `deleted`) is derived from the path, or looked up by SHA in the objects files.

| | |
|-|-|
| Size | Main file at 100,000 files: head trees 14.0 + other 0.5 = 14.5 MB with no `head_file`, 28.5 MB with one branch's list (**calculated**). Growth by edits falls to the trees, which the history move already takes. |
| Speed | Listing the files at a head walks trees: 288 ms at 18,388 files (**measured**), about 1.6 s at 100,000 (**calculated**, linear). The list in `head_file` brings it back to a range read (0.6 ms for 9,766 rows, **measured**). A write no longer inserts a blob row. |
| Risk | High. Keyword links (`BlobKeywordTags` points at a blob row id), blob search (`blobRowsBySHA`, `resolveHitPaths`), the graph and the `deleted` flag all read blob rows today. Each moves to a key of SHA and path. The same SHA at two paths, and a path that came back after a delete, must keep the answers they give now. |
| Conversion | `convertRun.linkBlobRows` and `newBlobID` look a row up by SHA and path (`findRowIDBySHAAndPath`) and copy keyword links by blob id. They would carry links by SHA and path, and the converted file would hold no blob rows. Existing repository files keep theirs until converted; reads must serve both shapes for as long as both exist. |
| `head_file` | Its join to blob rows (`b.sha = lower(hex(h.blob_sha)) AND b.path = h.path AND b.deleted = false`) goes. The list answers alone, and `head_file` gets simpler. |

### Option B: file lines in numbered files, filled to a mark and sealed

The blob table is spread over numbered files next to `repo.db`, one table definition, the way old index rows already live in history files (`historyfile.go`, `historyfile_read.go`: each file opened on its own connection, a segment table in `repo.db`). New rows go to the newest file until it reaches 20 MB (a mark below the 30 MB history mark, so the file is sealed before it can be refused), then a new file starts. A lookup of a SHA and a path asks the files from newest to oldest. The model stays: a blob row is still a row.

| | |
|-|-|
| Size | At 100,000 files the blob rows are 39.5 MB: two files of about 20 MB each (**calculated**). Main file: head trees 14.0 + other 0.5 = 14.5 MB with no list, 28.5 MB with one branch's list. The blob part has no limit but disk. |
| Speed | A lookup costs one probe a file; two files at 100,000 files, more later. A join of `head_file` to blob rows becomes a probe a file for each of 100,000 rows. This is **not measured**; the build measures it first at 18,388 files with the table split in two, before any other step. A write inserts into the newest file only. |
| Risk | Medium. Reads, search and keyword links need no change in meaning, only a different way to reach a table, and the history files already prove the route (open each file on its own connection, never one `ATTACH` of an unbounded number: SQLite allows 10 by default). The risk is one more crash window: a write that spans the newest file and `repo.db` must fail whole or not at all. The history move solved the same window with a segment row and a rule for what a crash leaves; this reuses it. |
| Conversion | The converter writes blob rows through the new writer, so a 100,000-file repository converts to the main file and two blob files. `findRowIDBySHAAndPath` asks every file. Ids stay as they are, so keyword links need no change. Backup and restore (section 8 of the history-file page) copy the new files with the history files. |
| `head_file` | Keeps its join but resolves it per file. To avoid a probe in every file, a row of `head_file` may carry the number of the file that holds its blob row: about 1 byte a row, about 0.1 MB at 100,000 files (**calculated**). Decided at build, after the measurement above. |

### Option C: old versions move to history files, and `head_file` for the default branch only

Two small changes that need no new kind of file. The history move takes blob rows that no live head reaches (the rows of replaced and deleted versions), and `head_file` is kept for the default branch alone.

| | |
|-|-|
| Size | Fixes growth by edits. It does not touch the base: at 100,000 files the rows at the head are 39.5 MB and none is old. Main file with one list: 39.5 + 14.0 + 14.0 + 0.5 = 68.0 MB (**calculated**). It fails. |
| Speed | Unchanged for a head, slower for old versions. |
| Risk | Low, and it does not reach the goal. |
| Conversion | None beyond the move. |
| `head_file` | Default branch only (G145 section 5 rule C already drops lists when the file is nearly full). |

Option C is a necessary part of any answer and no answer alone. Shrinking the blob row to about half (an integer id instead of a UUID, `name` and `extension` computed from the path) was considered: 100,000 × about 200 bytes is 20 MB (**calculated**), and with the trees and one list the file is 48.5 MB. It does not reach the goal either, and it changes the blueprint.

## 3. Recommendation

Take **option B, with `head_file` kept for the default branch only** (the part of C that costs nothing).

- It keeps the meaning of every blob row, so keyword links, search and the converter's id copy are unchanged, and it reuses the route that history files already prove.
- It removes the largest table from the 40 MB limit for good, where A removes it only by changing what every read means.
- At 100,000 files the main file is 28.5 MB (**calculated**): head trees 14.0, the default branch's list 14.0, other 0.5. That is under the 30 MB history mark by 1.5 MB.

The ceiling must be said plainly. The main file cannot move head trees or the list, so it passes 30 MB at about (30,000,000 - 500,000) / 280 = 105,000 files and the cap at about 141,000 files (**calculated**). Past 105,000 files every write would run the history move again, as in the measured 0.5 to 0.76 s case. Option A together with B would lift this later by taking the list out of the main file, or the list can simply be dropped at that size and the tree walk used (1.6 s, **calculated**). Neither is needed for 100,000 files.

Order of build, each step one commit with a test that fails without it:

1. Measure, at 18,388 files, the join of the head list to blob rows with the table split in two; write the figure on this page.
2. The segment row and the numbered-file writer for blob rows, with the mark and the seal.
3. Reads and lookups through the files: write, `ReadFile`, search, keyword links.
4. The converter's blob-row copy and `findRowIDBySHAAndPath` across the files.
5. `head_file` for the default branch only, and the join per file.
6. Backup and restore of the new files.
7. One walk at 100,000 files at the end, run once, as a single push with a time cap, never a benchmark loop.

## 4. Open points for the owner

1. Someone pushes a repository of 100,000 files. Must it work now, or is a smaller number (for example 50,000) the largest we promise for the first release?
2. The same person opens a branch other than the main one and lists a folder or searches in it. Is a wait of about two seconds acceptable, or must every branch answer at once even in a very large repository?
3. The first push of that repository: how long may the person wait, in minutes, before we call it too slow? A push of about 18,000 files took 62 seconds and the time grew faster than the file count.
4. If a repository grows past about 105,000 files, what should the person see? We can keep it working with slower lists, or we can stop taking new files and say the repository is full in plain words.
5. A repository this size is later stored in more than one place on disk. Is it acceptable that a backup copy of it is several files and not one?
