# A repository is a folder

Hub issue G137, phase 4 of the 40 MB split ([design](../2.%20design/repository-file-split.md)). Owner decision, 2026-11-30: the database stays one per repository, split inside by kind (`repo.db` plus objects files). A repository is not split by the folders of its content.

It replaces two decisions of [One SQLite file per repository](../2.%20design/per-repo-sqlite.md), recorded here and not edited there:

| Decision | Was | Now |
|----------|-----|-----|
| 1 | Each repository is one SQLite file in the agency's folder. | Each repository is one folder in the agency's folder, holding `repo.db` and the numbered `objects-NNNN.db` files. |
| 12 | The catalog entry carries the file name, the file size and the last commit time. | The entry carries the folder name, the size of every file in the folder added together, and the last commit time. |

## Layout

```
<agency folder>/
  <repo-id>/
    repo.db
    objects-0001.db
    objects-0002.db
```

`<repo-id>` is the id `RepositoryFolder.Create` minted; it is also the folder name in the entry. `repo.db` is the file `OpenRepoFile` opens, so everything that worked on a file works on `repo.db` unchanged. The objects files belong to the objects store ([G135](objects-store.md)), which opens the folder.

## The catalog entry

`RepositoryCatalogEntry` has a new field, `FolderName`, beside `FileName`. The stored document names the place of the repository with exactly one of two keys:

```json
{"folder_name": "3f2a...", "size_bytes": 573440, "last_commit_at": "2026-11-30T09:30:00Z"}
{"file_name": "widgets.db", "size_bytes": 12288, "last_commit_at": "2026-11-13T10:00:00Z"}
```

| Rule | Why |
|------|-----|
| `file_name` is left out of a folder entry and `folder_name` out of a file entry, so a file entry's document is byte for byte what it was. | A catalog that already holds entries keeps parsing. |
| A document with both keys is refused (`ErrRepositoryEntryNamesFileAndFolder`). | An entry must say where the repository is, once. |
| Any other key is still refused. | As before. |
| `size_bytes` is the total of the regular files in the folder, `repo.db` and every objects file, journals included. | The 40 MB limit is per file; the total is what the owner pays for and pushes. |

`RepositoryCatalogEntry.StoreName()` is `FolderName` when set, else `FileName`. It is the one name the rest of the module passes around.

## Both layouts together

A single-file repository is still listed, its branches and repository row are read, and it can be deleted, but it cannot store or read file bytes (`ErrRepositoryMustBeConverted`, G136). It must be converted with `ConvertRepositoryFile` or `cmd/repoconvert` (G139, [repository conversion](repository-conversion.md)); the hub's own repositories were converted on 2026-11-30. Nothing here moves or rewrites one.

| Where | Single file (`x.db`) | Folder (`<id>`) |
|-------|----------------------|-----------------|
| Which kind a name is | Ends in `.db` | Does not end in `.db` |
| Path opened | `<agency>/<name>` | `<agency>/<name>/repo.db` |
| Plain name | No separator, no `..` | No separator, no `..`, not empty, no leading dot |
| Read of a missing file | `OpenRepoFile` creates it (as before) | `ErrRepoDatabaseMissing`; nothing is created |
| Delete | The file, then its `-journal` | The whole folder |
| Size in the entry | The file | Sum of the files in the folder |
| Create | Never: new repositories are folders | Always |

A name that is neither plain kind is refused with its own error, never mistaken for an unregistered one. Both kinds go through `RegisteredFileOpener`, `RepoFiles` and `RegistrationCheckFromCatalog`, which match an entry's `StoreName()`.

## Create

`RepositoryFolder.Create` lists the catalog and refuses a taken name, makes `<agency>/<id>/`, opens `<id>/repo.db`, runs `InitRepo`, closes it, adds up the folder's files and registers the entry. A failure after the folder was made removes the whole folder. If that removal fails too, both errors are returned and a stray folder stays; it has no entry, so decision 8 (catalog wins) ignores it.

## Delete and purge

`Delete` (and `Purge`, its alias) looks the entry up, refuses a name that is not plain (an entry naming `../x` removes nothing), evicts `repo.db` from the open-file cache and waits for its users, removes the folder with everything in it, then the entry. A failed removal keeps the entry, so a second call finishes the job. `RoutedGitManager` now gives its `RepositoryFolder` the `RepoFiles` cache, so a delete through the manager releases the handle (G118); before, it did not.

## The open-file cache

The cache key is the path of `repo.db` (or of the single file), so the limit counts repositories, not files: one repository holds one slot however many objects files its folder has. Eight repositories of four files each through a maximum of three keep at most three handles open. When the objects store is wired into a `RepoFile` (G136), the handles of its objects files close with that slot; the test for that belongs to G136.

## Size reporting

`RepositoryFolderAt(path)` returns the folder's name and its total. `RepositoryFileInFolder` uses it for a folder entry and `RepositoryFileAt` for a file entry, so the entry's size is updated after each commit as before. `registerInCatalog` (the `InitRepo` of a manager given a catalog) still writes the name it is given into `FileName`; the routed manager never uses it, because `RepositoryFolder.Create` registers the entry.

## Not done here

- Converting a single-file repository: done by G139, see [repository conversion](repository-conversion.md).
- Backup and restore of a folder: G138, see [backup of repository folders](repository-folder-backup.md).
- The objects store behind `RepoFile`: G136.

## Tests

| File | Shows |
|------|-------|
| `repository_folder_test.go`, `repository_folder_purge_test.go` | Create makes the folder and the entry, a failed create leaves nothing, delete and purge remove the whole folder, the handle and the entry |
| `repository_folder_names_test.go` | Path-like names are refused by the opener and by delete, a read creates nothing, a single-file repository still opens and deletes |
| `repository_catalog_folder_test.go` | The document shape, the total size, eight repositories of four files through a maximum of three |
| `routed_git_repository_test.go` | The manager end to end: folders, a stray folder ignored, the size equal to the folder total after a commit, a single-file and a folder repository side by side, the handle released on delete |

Run: `go test -run 'Test(RepositoryFolder|RepositoryCatalog|RepoFiles|RoutedGitManager)' .`
