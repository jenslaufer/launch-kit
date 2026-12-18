package marketing

import (
	"database/sql"
	"fmt"
)

// BackfillSegmentTenantIDs populates contact_segments.tenant_id and
// campaign_segments.tenant_id from their parent segment for rows written before
// the join tables were tenant-scoped (issue #260).
//
// Idempotent: only rows whose tenant_id is still empty are updated, so it is
// safe to run on every boot. The EXISTS guard avoids writing a NULL tenant_id
// (which the NOT NULL column would reject) for orphaned join rows.
func BackfillSegmentTenantIDs(db *sql.DB) error {
	stmts := []string{
		`UPDATE contact_segments
		    SET tenant_id = (SELECT s.tenant_id FROM segments s WHERE s.id = contact_segments.segment_id)
		  WHERE tenant_id = ''
		    AND EXISTS (SELECT 1 FROM segments s WHERE s.id = contact_segments.segment_id)`,
		`UPDATE campaign_segments
		    SET tenant_id = (SELECT s.tenant_id FROM segments s WHERE s.id = campaign_segments.segment_id)
		  WHERE tenant_id = ''
		    AND EXISTS (SELECT 1 FROM segments s WHERE s.id = campaign_segments.segment_id)`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("backfill segment tenant ids: %w", err)
		}
	}
	return nil
}
