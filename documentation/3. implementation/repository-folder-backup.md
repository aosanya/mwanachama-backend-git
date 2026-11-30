# Backup of repository folders

Hub issue G138, phase 5 of the 40 MB split ([design](../2.%20design/repository-file-split.md)). It extends the nightly backup of [G63](../2.%20design/per-repo-sqlite.md) (section "Nightly backup (G63)") to the folder layout of [G137](repository-as-folder.md). The command, the environment variables, the status file fields and the `VACUUM INTO` copy of one file are unchanged and stay described there.

## Why it changed

`BackupRepositoryFolder` used to copy the `.db` files directly in the folder and skip subfolders. A repository is now a subfolder, so the old walk copied nothing and still reported success. Two further rules come from the files being several:

| Rule | Why |
|------|-----|
| `repo.db` is copied first, the history files after it, the objects files last. | `repo.db` records which objects each file holds. Objects are stored before the segment row that counts them is saved, so an objects file read after `repo.db` holds at least what that copy of `repo.db` names. The other order can give a `repo.db` that points at bytes the copy of the objects file lacks. A history file only gains rows, and a row is written there before `repo.db` loses it, so a history file copied after `repo.db` holds every row that copy of `repo.db` has lost ([index history files](index-history-files.md), section 8). |
| The lists of history files and of objects files are read after `repo.db` was copied. | A file the copied `repo.db` names exists by then. |

## The walk

`BackupRepositoryFolder(ctx, srcDir, dstDir, now)` reads `srcDir` once and handles each entry in the order the directory lists them.

| Entry | What happens |
|-------|--------------|
| A regular file ending in `.db` | A single-file repository not yet converted (G139). Copied with `VACUUM INTO`, listed in the status under its name. |
| A subfolder holding `repo.db` | A repository folder. Copied as below. |
| A subfolder holding `objects-NNNN.db` files and no `repo.db` | The run fails, naming the folder and how many database files were left. Nothing in it is copied. |
| A subfolder with neither (`lost+found`, a stray folder) | Skipped. |
| Anything else | Skipped, as before. |

A failure on one repository does not stop the others. A walk that copies nothing because every folder was damaged is a failed run, never a success with an empty `files` list.

## One repository folder

1. `repo.db` is copied with `VACUUM INTO` into `<backup>/<folder>/repo.db`, through a temporary file and a rename.
2. The copy of `repo.db` is opened read only and its `history_segment` rows are read: the number of each history file, whether it is sealed and whether a move into it is pending. A `repo.db` with no such table (a repository that never moved rows) names no history files.
3. The history files of the source folder (`history-NNNN.db`) are listed and copied in name order.
4. Its `object_segment` rows are read the same way, and the objects files are listed and copied in name order.
5. Every file a segment row names must now exist in the copy. One that does not fails the run and names the file.

| History or objects file | How it is copied |
|-------------------------|------------------|
| Not sealed (the one still filling), or a history file with a move into it pending | `VACUUM INTO`, like `repo.db`. A pending move is finished when the restored folder is opened, so the copy needs to be a whole database, not skipped. |
| Sealed, with no `-journal` beside it | Its bytes, through a temporary file and a rename. A sealed file is opened read only and never written again ([objects store](objects-store.md)), so its bytes are whole. If the copy already holds the same bytes (equal SHA-256), nothing is written. |
| Sealed, with a `-journal` beside it | `VACUUM INTO`. A journal means a write was cut off, so the plain bytes are not trusted. |

So after the first night only the filling file and `repo.db` are written; the sealed files stay as they were. A damaged copy of a sealed file differs from the source and is replaced.

## The status file

`files` holds one entry for every file copied or found identical, in the order they were handled. A name inside a folder is `<folder>/<file>`, for example `3f2a.../repo.db`, so two repositories never share a name. A single-file repository keeps its bare name. `repo.db` of a folder comes before that folder's history files, and they come before its objects files.

## Restore

Restoring a repository is putting back its whole folder. Stop the process that owns the files, copy `<backup>/<folder>/` over `<repository folder>/<folder>/`, and start the process. Remove from the repository folder every `history-NNNN.db` and `objects-NNNN.db` the backup does not hold, and a `-journal` file of any file of the folder that was left behind by the damaged copy, because a journal from another file's history would be rolled into the restored one. The scripts of the local deployment do this ([git-backup](../../../mwanachama-deployment/documentation/3.%20implementation/git-backup.md)). Single-file repositories restore as before: copy `<name>.db`.

## Not done here

- Nothing prunes a folder deleted from the repository folder; its last copy stays on the backup volume.
- Converting single-file repositories: done by G139, see [repository conversion](repository-conversion.md).
- `cmd/repobackup` is unchanged: it prints the status JSON the walk returns.

## Tests

`repofile_backup_folder_test.go`, nine tests on real folders in `t.TempDir()`: every file of every folder copied and the copy opens through `OpenObjectStore` and `OpenRepoFile`; `repo.db` first in the status and in time; a copy taken while objects are written holds every file its `repo.db` names; an identical sealed copy is not rewritten and the filling file is; a damaged sealed copy is replaced; a folder with objects files and no `repo.db` fails the run while the others are copied; a segment naming a missing file fails the run; single-file repositories and a stray folder; file names in the status carry the folder.

`repofile_backup_history_test.go` adds history files (hub issue G141, TD-7271): a folder with sealed and pending history files is backed up and restored with every file present and every sealed file byte-identical; the order in the status and in time is `repo.db`, history files, objects files; an identical sealed history file is not rewritten and a damaged copy is replaced; a pending history file is copied as a whole database; a segment naming a missing history file fails the run. The check that a backup of a repository with moved rows restores and reads every old commit is skipped until the move and the reads of history files land (TD-7268, TD-7269).

Run: `go test -run 'TestFolderBackup_|TestRepoFileBackup_' .`
