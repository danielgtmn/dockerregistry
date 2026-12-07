package store

import (
	"errors"
	"fmt"
)

var (
	// ErrNotFound marks a missing user, token, repository or other row.
	ErrNotFound = errors.New("not found")
	// ErrInvalid marks errors caused by the caller's input, as opposed to
	// storage failures.
	ErrInvalid = errors.New("invalid input")
	// ErrConflict marks requests that are fine in themselves but clash with
	// the current data (a name taken, an upload changed at the same time).
	ErrConflict = errors.New("conflict")
)

// kindError keeps a human-readable message unchanged while still matching
// one of the sentinel errors above.
type kindError struct {
	kind error
	msg  string
}

func (e *kindError) Error() string        { return e.msg }
func (e *kindError) Is(target error) bool { return target == e.kind }

func invalidf(format string, args ...any) error {
	return &kindError{ErrInvalid, fmt.Sprintf(format, args...)}
}

func notFoundf(format string, args ...any) error {
	return &kindError{ErrNotFound, fmt.Sprintf(format, args...)}
}

func conflictf(format string, args ...any) error {
	return &kindError{ErrConflict, fmt.Sprintf(format, args...)}
}
