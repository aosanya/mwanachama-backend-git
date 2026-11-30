package mwanachamagit

import "sync"

type unrecordedClosure struct {
	status  string
	message string
}

var unrecordedClosures sync.Map

func rememberUnrecordedClosure(jobID, status, message string) {
	unrecordedClosures.Store(jobID, unrecordedClosure{status: status, message: message})
}

func applyUnrecordedClosure(jobID string, status, message *string) {
	if *status != fetchJobStatusPending && *status != fetchJobStatusRunning {
		unrecordedClosures.Delete(jobID)
		return
	}
	if closure, ok := unrecordedClosures.Load(jobID); ok {
		*status = closure.(unrecordedClosure).status
		*message = closure.(unrecordedClosure).message
	}
}
