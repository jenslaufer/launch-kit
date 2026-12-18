package iam

import (
	"errors"
	"fmt"
)

// ErrDuplicate marks a store write that failed on a UNIQUE constraint (e.g. a
// duplicate email). Handlers branch on it with errors.Is instead of matching the
// driver's error-message substring, while keeping their own HTTP status/response.
var ErrDuplicate = errors.New("duplicate key")

// asDuplicate wraps a SQLite UNIQUE constraint failure, detected by driver
// code via isUniqueViolation, as ErrDuplicate. The original driver error stays
// in the chain. Any other error, even one whose message mentions UNIQUE, is
// returned unchanged (#359).
func asDuplicate(err error) error {
	if isUniqueViolation(err) {
		return fmt.Errorf("%w: %w", ErrDuplicate, err)
	}
	return err
}
