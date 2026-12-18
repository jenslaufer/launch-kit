package marketing

import (
	"log"
	"strings"
	"sync"
)

// FlowTriggerHandler checks and enrolls contacts into matching flows.
type FlowTriggerHandler struct {
	store *Store

	// cascadeMu protects cascadeVisited during nested segment triggers.
	cascadeMu      sync.Mutex
	cascadeVisited map[string]bool
}

func NewFlowTriggerHandler(store *Store) *FlowTriggerHandler {
	return &FlowTriggerHandler{store: store}
}

// TriggerSegmentAdded is called when a contact is added to a segment.
// It finds active flows with a segment_added trigger matching the segment name,
// and enrolls the contact. Returns false if the trigger was skipped due to cycle detection.
//
// sourceChain is the journey chain of the enrollment that caused this trigger
// (empty for external triggers such as webhooks, lead-capture, or contact
// import). It threads through the cascade so mutually-triggering flows terminate
// under the same maxGotoDepth guard executeGoto uses (issue #300).
func (fth *FlowTriggerHandler) TriggerSegmentAdded(tenantID, contactID, segmentName, sourceChain string) bool {
	// Cycle detection: prevent re-triggering the same contact+segment within a cascade chain.
	key := contactID + ":" + segmentName
	fth.cascadeMu.Lock()
	if fth.cascadeVisited == nil {
		fth.cascadeVisited = make(map[string]bool)
	}
	if fth.cascadeVisited[key] {
		fth.cascadeMu.Unlock()
		log.Printf("[FlowTrigger] cycle detected: contact %s already triggered segment %q, skipping", contactID, segmentName)
		return false
	}
	fth.cascadeVisited[key] = true
	fth.cascadeMu.Unlock()

	store := fth.store.ForTenant(tenantID)
	triggerEvent := "segment_added:" + segmentName

	flows, err := store.GetActiveFlowsByTrigger(triggerEvent)
	if err != nil {
		log.Printf("[FlowTrigger] error finding flows for trigger %q: %v", triggerEvent, err)
		return false
	}

	for _, flow := range flows {
		// Check if contact is already enrolled in this flow
		enrollments, err := store.GetEnrollmentsByContact(contactID)
		if err != nil {
			log.Printf("[FlowTrigger] error checking enrollments: %v", err)
			continue
		}
		alreadyEnrolled := false
		for _, e := range enrollments {
			if e.FlowID == flow.ID && e.Status == "active" {
				alreadyEnrolled = true
				break
			}
		}
		if alreadyEnrolled {
			continue
		}

		// Chain-depth guard: mirrors executeGoto so mutually-triggering flows
		// terminate across ticks (issue #300). The per-tick cascadeVisited map
		// above blocks same-tick re-entry cheaply; this guard is the
		// correctness backstop when the cascade produces enrollments that run
		// on later ticks.
		//
		// Convention mirrors executeGoto: sourceChain is the list of flows
		// visited BEFORE the new enrollment (i.e. it already includes the
		// caller's own flow name), so the enrollment persists sourceChain
		// verbatim as JourneyChain. fullChain (with target appended) is used
		// only to measure depth and detect self-cycles.
		fullChain := buildCascadeChain(sourceChain, flow.Name)
		if fullChain == "" {
			// Self-cycle: source already contains this flow's name.
			log.Printf("[FlowTrigger] cycle detected: flow %q already in chain %q, skipping cascade enrollment for contact %s", flow.Name, sourceChain, contactID)
			continue
		}
		if depth := len(strings.Split(fullChain, ",")); depth > maxGotoDepth {
			log.Printf("[FlowTrigger] cascade depth limit %d exceeded in chain [%s], skipping cascade enrollment for contact %s into flow %q", maxGotoDepth, fullChain, contactID, flow.Name)
			continue
		}

		if _, err := store.EnrollContactForGoto(flow.ID, contactID, sourceChain); err != nil {
			log.Printf("[FlowTrigger] error enrolling contact %s in flow %s: %v", contactID, flow.ID, err)
		}
	}
	return true
}

// buildCascadeChain returns the prospective chain when target is appended to
// sourceChain. Returns "" if target is already present in sourceChain
// (self-cycle). An empty sourceChain yields the target alone.
func buildCascadeChain(sourceChain, target string) string {
	if sourceChain == "" {
		return target
	}
	for _, visited := range strings.Split(sourceChain, ",") {
		if visited == target {
			return ""
		}
	}
	return sourceChain + "," + target
}

// ResetCascadeTracking clears the visited set. Call after a top-level tick completes.
func (fth *FlowTriggerHandler) ResetCascadeTracking() {
	fth.cascadeMu.Lock()
	fth.cascadeVisited = nil
	fth.cascadeMu.Unlock()
}

// TriggerEvent is called for generic event-based triggers (signup, purchase, etc.).
// sourceChain is the journey chain of the caller (empty for external triggers).
func (fth *FlowTriggerHandler) TriggerEvent(tenantID, contactID, eventName, sourceChain string) {
	store := fth.store.ForTenant(tenantID)

	// Map event name to trigger type
	var triggerEvent string
	switch eventName {
	case "signup", "purchase", "win_back":
		triggerEvent = eventName
	default:
		triggerEvent = "custom:" + eventName
	}

	flows, err := store.GetActiveFlowsByTrigger(triggerEvent)
	if err != nil {
		log.Printf("[FlowTrigger] error finding flows for event %q: %v", eventName, err)
		return
	}

	for _, flow := range flows {
		enrollments, err := store.GetEnrollmentsByContact(contactID)
		if err != nil {
			log.Printf("[FlowTrigger] error checking enrollments: %v", err)
			continue
		}
		alreadyEnrolled := false
		for _, e := range enrollments {
			if e.FlowID == flow.ID && e.Status == "active" {
				alreadyEnrolled = true
				break
			}
		}
		if alreadyEnrolled {
			continue
		}

		// Convention mirrors executeGoto: sourceChain is the list of flows
		// visited BEFORE the new enrollment; the target enrollment persists
		// sourceChain verbatim as JourneyChain. fullChain (with target
		// appended) is used only for depth and self-cycle checks.
		fullChain := buildCascadeChain(sourceChain, flow.Name)
		if fullChain == "" {
			log.Printf("[FlowTrigger] cycle detected: flow %q already in chain %q, skipping event enrollment for contact %s", flow.Name, sourceChain, contactID)
			continue
		}
		if depth := len(strings.Split(fullChain, ",")); depth > maxGotoDepth {
			log.Printf("[FlowTrigger] cascade depth limit %d exceeded in chain [%s], skipping event enrollment for contact %s into flow %q", maxGotoDepth, fullChain, contactID, flow.Name)
			continue
		}

		if _, err := store.EnrollContactForGoto(flow.ID, contactID, sourceChain); err != nil {
			log.Printf("[FlowTrigger] error enrolling contact %s in flow %s: %v", contactID, flow.ID, err)
		}
	}
}
