package marketing

import (
	"errors"
	"fmt"
	"strings"
)

// Sentinel errors returned by Store methods so handlers can branch with errors.Is
// instead of matching error-message substrings. Each handler keeps its own HTTP
// status/response mapping; only the classification moves out of the handlers.
var (
	// ErrDuplicate marks a write that failed on a UNIQUE constraint (duplicate
	// email, segment name, or mail slug).
	ErrDuplicate = errors.New("duplicate key")
	// ErrSegmentNotFound is returned when a segment does not exist in the tenant.
	ErrSegmentNotFound = errors.New("segment not found")
	// ErrContactNotFound is returned when a contact does not exist in the tenant.
	ErrContactNotFound = errors.New("contact not found")
	// ErrNotInSegment is returned when removing a contact that is not a member
	// of the segment. Flows treat it as a no-op; the admin API answers 404.
	ErrNotInSegment = errors.New("contact not in segment")
	// ErrMailNotFound is returned when a referenced mail does not exist in the tenant.
	ErrMailNotFound = errors.New("mail not found")
	// ErrCampaignNotDraft is returned when a mutation targets a non-draft campaign.
	ErrCampaignNotDraft = errors.New("campaign is not a draft")
	// ErrFlowActive is returned when deleting a flow that is still active.
	ErrFlowActive = errors.New("cannot delete active flow, pause it first")
	// ErrInvalidAttributes is returned when contact attributes break the limits
	// enforced by ValidateContactAttributes.
	ErrInvalidAttributes = errors.New("invalid contact attributes")
)

// asDuplicate wraps a SQLite UNIQUE constraint failure as ErrDuplicate. The
// original driver error is kept in the chain so its message (which still contains
// "UNIQUE") remains available to callers, such as tenant import, that match on it.
func asDuplicate(err error) error {
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return fmt.Errorf("%w: %w", ErrDuplicate, err)
	}
	return err
}
