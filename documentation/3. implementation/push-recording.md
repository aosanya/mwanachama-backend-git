# Recording a push

A push has two halves: git stores the objects and moves the ref, then `IndexPushedBranch` writes the rows (commits, trees, files, branch head) the tools read. This page covers what happens when the second half fails, and the tree row that made it fail on a shared Postgres database (hub issue ISS-290).

## The tree row

`entries` of a tree row is a `json` column, which Postgres stores as `jsonb`. A push writes the row first and links its files and folders afterwards, so the row carries no entries yet. It was written with the empty string, which is not valid JSON: SQLite stores any text, Postgres refuses it with `invalid input syntax for type json`. The first tree of the push failed, so no commit got a tree, no branch head moved, and the repository listed nothing.

`models.Tree.Entries` now uses the `null_when_empty` serializer (`models/nullwhenempty.go`). An empty string is written as NULL, and a NULL reads back as the empty string, so every reader that tests `Entries != ""` is unchanged. Rows already stored with `''` on SQLite still read the same.

## A push that is not recorded is rejected

The ref is moved by go-git before the rows are written, so a failure used to leave a pushed ref with no rows and a client told "ok". Now, for the shared-database handler (`git_smarthttp.go`, `git_smarthttp_record.go`):

- The ref values are read before the push is applied.
- Each pushed ref is recorded. If recording fails, the failure is logged with its cause and the ref is put back to its earlier value, or removed if it was new.
- The report to the client gives that ref the status "the hub could not record this push; push again", which `git push` prints as `[remote rejected]`. The cause is never sent, because it names tables and columns.
- Other refs of the same push keep their own status. Pushing again is safe: recording is idempotent per commit, tree and file.

Three steps used to log and carry on after a failure and now fail the record: setting the head commit's tree, linking a file to its tree and linking a folder to its tree. A push whose links are missing would otherwise list a tree with no files.

The handler for a repository kept in its own file already answered a recording failure in the report (`pushFailureMessage`) and is unchanged.

## A push over a changed branch is refused

Before the push is accepted, a pushed branch whose old SHA is not the branch row's SHA is refused with `pushBranchChanged` and its ref is not moved; the head move checks the same SHA again, and that failure puts the ref back and gives the same answer instead of "push again". See [Moving a branch head](branch-head-moves.md#a-push-into-the-shared-database).

## Tests

- `git_smarthttp_shared_push_postgres_test.go` (integration tag, needs `POSTGRES_URL`): a push with folders, then a second push, lists every commit and file.
- `git_smarthttp_record_failure_test.go`: with a write to the tree rows, the file links, the folder links or the commit's tree refused, the push is rejected without the cause, the remote still advertises the old tip, and the same push works once the write is allowed.
