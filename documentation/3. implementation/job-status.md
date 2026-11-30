# A job whose end cannot be recorded

Hub issue ISS-283. A fetch job or an import job that fails writes its failure, with a plain sentence, to its row. When that write is refused, the row stayed "running" for ever and only the operator log said so.

`recordFetchFailure` and `closeImportJob` now keep the status and the sentence in memory (`rememberUnrecordedClosure`, `git_impl_unrecorded.go`) when the write fails. `GetFetchBranchStatus` and `GetImportStatus` answer that status in place of a stored "pending" or "running" (`applyUnrecordedClosure`), and forget it as soon as the stored row holds an end status. The sentence is the one the job failed with, which names nothing of how the repository is stored (hub decision D-35).

At most 1,000 notes are kept (`unrecordedClosuresMax`); a new one past that drops the oldest, and deleting a repository drops the notes of its fetch jobs. An import job has no repository, so its note is bounded by the cap alone. Tests: `git_impl_unrecorded_bound_test.go`.

The note lives as long as the process. A job whose process ended before it could record anything still reads as running; that case is not covered here.

Tests: `git_impl_unrecorded_failure_test.go` refuses the write of the failure record with a GORM callback and reads the status of a fetch job and of an import job. Run: `go test -run 'FailureRecordCannotBeWritten' .`

## The push

The push half of the same finding, `linkTreeEntries` logging and ignoring a refused link write, was fixed for the shared database by 29d79f0: it returns the error and the push is refused. The repository-folder push (`git_impl_push.go`, `git_smarthttp_record.go`) writes no link rows and returns every record error, which refuses the push; it needed no change.
