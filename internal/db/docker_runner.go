package db

import (
	"errors"
	"strings"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// DockerRunnerAdmissionDenied reports whether SQLite rejected a new Turn on an unavailable
// managed Docker Runner.
func DockerRunnerAdmissionDenied(err error) bool {
	cause, ok := errors.AsType[*sqlite.Error](err)
	return ok && cause.Code() == sqlite3.SQLITE_CONSTRAINT_TRIGGER &&
		(strings.Contains(cause.Error(), "managed Docker Runner is unavailable") ||
			strings.Contains(cause.Error(), "Task Runner Session is not authorized"))
}
