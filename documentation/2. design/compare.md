# Compare two refs

`Compare` answers what changed between two refs of one repository, file by
file, with the changed lines when asked. It is what the `git.commit.diff`
operation (`GET /diff`, the hub's `forms_git_commit_diff`) calls. `Diff`
stays for the Go callers that want only paths and operations.

It was added for hub issue SW633: a Reviewer could see which files a branch
touched but not what changed in them, refs had to be ids or SHAs, and a
large branch answered thousands of entries at once.

## The request

| Field | Meaning |
|-------|---------|
| `repo` | the repository id or name; with it, `from` and `to` may be branch names |
| `from`, `to` | a branch name, a branch id or a commit SHA; `to` is the side whose changes are shown |
| `mode` | `files` (default): path, operation, lines added and removed. `patch`: also the unified diff per file |
| `path` | one file, or a folder: `docs` keeps `docs/...`, never `docs-old/...` |
| `base` | `merge-base` (default) or `tips` |
| `limit`, `offset` | page over the files; `limit` is 50 when left out and at most 500 |

A `mode` or `base` other than these is `ErrCompareChoice` (400).

## Why merge-base is the default

A review asks what a branch did, not how its tip differs from where the
target is now. Comparing the tips shows every change made on the target
after the branch was cut as if the branch had undone it. With `merge-base`
the comparison starts at the last commit both share (`mergeBase` in
`git_impl_merge3.go`), the same answer as `git diff from...to`. When the two
share no commit the tips are compared and `base` is empty. `tips` is there for
the plain two-tip question.

## The answer

`from`, `to` and `base` are commit SHAs; `total` counts every changed file
under `path`; `items` is the page. A side that is not text (not utf-8, a NUL
byte, or bytes not held) gives `binary: true` and no counts or patch.

The line diff is the longest common subsequence already used by merges
(`lcsTable`), after the shared first and last lines are set aside. When what
is left would need more than four million cells, the middle is shown as all
lines removed and then all lines added. Hunks carry three lines of context
and join when two changes are six or fewer lines apart. A last line with no
newline carries git's `\ No newline at end of file`.

## Tests

`compare_test.go` (names, ids, merge base, tips, counts, patches, path,
paging, unknown branch and repository, a merge request's branches),
`compare_lines_test.go` (hunk shape, joining, missing newline, deletion, the
size cut), `routes/compare_wire_test.go` (the HTTP address and the tool
fields).
