package surface

import "strings"

// IsDestructive reports whether the operation deletes or erases state and
// therefore needs an explicit --yes / confirm before it runs.
func IsDestructive(op *Operation) bool {
	if op == nil {
		return false
	}
	if op.Method == "DELETE" {
		return true
	}
	id := strings.ToLower(op.ID)
	for _, word := range []string{"delete", "remove", "revoke", "erase", "clear", "disable"} {
		if strings.Contains(id, word) {
			return true
		}
	}
	return false
}

// IsRisky reports whether the operation can delete state, send to real
// people, spend money, or trigger outbound provider/webhook traffic. Both
// CLI and MCP require an explicit confirmation and return a preview first.
func IsRisky(op *Operation) bool {
	if IsDestructive(op) {
		return true
	}
	if op == nil {
		return false
	}
	id := strings.ToLower(op.ID)
	if strings.HasPrefix(id, "send") ||
		strings.HasPrefix(id, "resendsend") ||
		strings.HasPrefix(id, "resendemail") ||
		strings.HasPrefix(id, "resendsmsmessage") ||
		strings.Contains(id, "testsend") {
		return true
	}
	risky := []string{
		"startbroadcast", "resumebroadcast", "testbroadcast",
		"createvoicecall", "createverification", "requestcontactoptin",
		"replaywebhook", "testwebhook", "testprovider", "testsms", "testpush",
		"rotate", "clearsandbox", "publish",
	}
	for _, word := range risky {
		if strings.Contains(id, word) {
			return true
		}
	}
	return false
}

// IsSentByAgent reports whether this operation is an agent-originated write
// that must appear in the audit log with the token identity. All mutating
// operations (anything but GET/HEAD/OPTIONS) executed through the CLI/MCP
// surfaces carry the agent marker header and are audited server-side.
func IsMutating(op *Operation) bool {
	if op == nil {
		return false
	}
	switch op.Method {
	case "GET", "HEAD", "OPTIONS":
		return false
	}
	return true
}
