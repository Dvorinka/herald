package store

// SimulatedEvent is one outcome event a sandbox simulation emits after the
// email.test acceptance event.
type SimulatedEvent struct {
	Type   string
	Detail string
}

// SimulatedOutcomePlan maps a sandbox simulation outcome to the email status
// it lands in and the provider-style events it emits. The events are ordered
// oldest first and each is written with data.simulated=true and
// data.outcome=<outcome>. No provider, suppression write or outbox claim is
// involved.
func SimulatedOutcomePlan(outcome string) (status string, events []SimulatedEvent, ok bool) {
	switch outcome {
	case "delivered":
		return "delivered", []SimulatedEvent{
			{"email.sent", "Simulated provider handoff accepted (sandbox); no provider was called"},
			{"email.delivered", "Simulated delivery confirmation (sandbox)"},
		}, true
	case "delayed":
		return "delayed", []SimulatedEvent{
			{"email.sent", "Simulated provider handoff accepted (sandbox); no provider was called"},
			{"email.delayed", "Simulated soft bounce; a live send would retry later"},
		}, true
	case "bounced":
		return "bounced", []SimulatedEvent{
			{"email.sent", "Simulated provider handoff accepted (sandbox); no provider was called"},
			{"email.bounced", "Simulated hard bounce (sandbox); no suppression row was added"},
		}, true
	case "complained":
		return "complained", []SimulatedEvent{
			{"email.sent", "Simulated provider handoff accepted (sandbox); no provider was called"},
			{"email.delivered", "Simulated delivery confirmation (sandbox)"},
			{"email.complained", "Simulated spam complaint (sandbox); no suppression row was added"},
		}, true
	case "failed":
		return "failed", []SimulatedEvent{
			{"email.failed", "Simulated provider failure (sandbox); no provider was called"},
		}, true
	case "suppressed":
		return "suppressed", []SimulatedEvent{
			{"email.suppressed", "Simulated suppression (sandbox); no suppression row was added"},
		}, true
	default:
		return "", nil, false
	}
}
