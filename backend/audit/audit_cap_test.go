package audit

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// Actor and target can come straight from an anonymous request (a failed
// login's email). Record caps every free-text field, so one request cannot
// store megabytes in a table nothing purges.
func TestRecord_CapsFreeTextFields(t *testing.T) {
	l, db := newTestLog(t)
	huge := strings.Repeat("x", 1<<20)
	if err := l.Record(Entry{TenantID: "t1", Actor: huge, ActorID: huge, Action: ActionLoginFailed, Target: huge, TargetID: huge, Result: ResultFailure, Detail: huge}); err != nil {
		t.Fatal(err)
	}
	var actor, actorID, target, targetID, detail string
	if err := db.QueryRow("SELECT actor, actor_id, target, target_id, detail FROM audit_logs").Scan(&actor, &actorID, &target, &targetID, &detail); err != nil {
		t.Fatal(err)
	}
	for name, v := range map[string]string{"actor": actor, "actor_id": actorID, "target": target, "target_id": targetID} {
		if len(v) > maxFieldLen {
			t.Errorf("%s stored %d bytes, want at most %d", name, len(v), maxFieldLen)
		}
	}
	if len(detail) > maxDetailLen {
		t.Errorf("detail stored %d bytes, want at most %d", len(detail), maxDetailLen)
	}
}

func TestRecord_KeepsShortFieldsAndValidUTF8(t *testing.T) {
	l, db := newTestLog(t)
	actor := strings.Repeat("ä", maxFieldLen) // 2 bytes per rune: the cut falls inside a rune
	if err := l.Record(Entry{TenantID: "t1", Actor: actor, Action: ActionLoginFailed, Target: "admin@test.com", Result: ResultFailure}); err != nil {
		t.Fatal(err)
	}
	var gotActor, gotTarget string
	if err := db.QueryRow("SELECT actor, target FROM audit_logs").Scan(&gotActor, &gotTarget); err != nil {
		t.Fatal(err)
	}
	if gotTarget != "admin@test.com" {
		t.Errorf("target = %q, want unchanged", gotTarget)
	}
	if !utf8.ValidString(gotActor) || len(gotActor) > maxFieldLen || !strings.HasPrefix(actor, gotActor) {
		t.Errorf("actor cut badly: %d bytes, valid=%v", len(gotActor), utf8.ValidString(gotActor))
	}
}

// An invalid byte early in an overlong value must not wipe the whole field.
func TestRecord_CapKeepsPrefixDespiteEarlyInvalidByte(t *testing.T) {
	l, db := newTestLog(t)
	actor := "\xff" + strings.Repeat("a", maxFieldLen*2)
	if err := l.Record(Entry{TenantID: "t1", Actor: actor, Action: ActionLoginFailed, Result: ResultFailure}); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := db.QueryRow("SELECT actor FROM audit_logs").Scan(&got); err != nil {
		t.Fatal(err)
	}
	if len(got) < maxFieldLen-utf8.UTFMax || len(got) > maxFieldLen {
		t.Errorf("actor stored %d bytes, want close to %d", len(got), maxFieldLen)
	}
}
