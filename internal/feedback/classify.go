// Package feedback turns provider delivery reports — SES notifications
// over SNS and DSNs arriving through inbound — into the email.* events and
// suppressions of ROADMAP §4.7. Status only moves forward; every report is
// stored as an event regardless.
package feedback

import (
	"strconv"
	"strings"
)

// Class is the bounce taxonomy of ROADMAP §4.7: hard and block suppress
// immediately, soft counts toward the threshold, unknown is recorded only.
type Class string

const (
	ClassHard    Class = "hard"
	ClassSoft    Class = "soft"
	ClassBlock   Class = "block"
	ClassUnknown Class = "unknown"
)

// ClassifyEnhanced maps an RFC 3463 enhanced status ("5.1.1", "4.4.1") to a
// class. 5.7.x policy/security failures are blocks; other 5.x.x are hard,
// 4.x.x are soft. X.0.0 and anything unparsable is unknown.
func ClassifyEnhanced(status string) Class {
	parts := strings.Split(strings.TrimSpace(status), ".")
	if len(parts) < 2 {
		return ClassUnknown
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return ClassUnknown
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil {
		return ClassUnknown
	}
	switch major {
	case 5:
		if minor == 7 {
			return ClassBlock
		}
		return ClassHard
	case 4:
		return ClassSoft
	}
	return ClassUnknown
}

// ClassifyDiagnostic is the fallback when a DSN carries no usable Status:
// an embedded enhanced code decides first, then a bare smtp reply (4xx is
// transient, 5xx permanent).
func ClassifyDiagnostic(diagnostic string) Class {
	if c := ClassifyEnhanced(extractEnhanced(diagnostic)); c != ClassUnknown {
		return c
	}
	lower := strings.ToLower(diagnostic)
	for i := 0; i+2 < len(lower); i++ {
		if lower[i] < '0' || lower[i] > '5' || lower[i+1] < '0' || lower[i+1] > '9' || lower[i+2] < '0' || lower[i+2] > '9' {
			continue
		}
		switch lower[i] {
		case '4':
			return ClassSoft
		case '5':
			return ClassHard
		}
	}
	return ClassUnknown
}

func extractEnhanced(s string) string {
	// Find a "X.Y.Z" triple inside free text.
	for i := 0; i+5 <= len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' && s[i+1] == '.' &&
			s[i+2] >= '0' && s[i+2] <= '9' && s[i+3] == '.' &&
			s[i+4] >= '0' && s[i+4] <= '9' {
			return s[i : i+5]
		}
	}
	return ""
}

// ClassifySESBounce maps SES bounce types: Permanent is a hard bounce,
// Transient a soft one, Undetermined unknown — and the suppression-list
// family (OnAccountSuppressionList and friends) is a block.
func ClassifySESBounce(bounceType, bounceSubType string) Class {
	joined := strings.ToLower(bounceType + " " + bounceSubType)
	if strings.Contains(joined, "suppress") {
		return ClassBlock
	}
	switch strings.ToLower(bounceType) {
	case "permanent":
		return ClassHard
	case "transient":
		return ClassSoft
	}
	return ClassUnknown
}

// botUAMarkers matches obvious automation user agents: mail scanners, link
// previewers, monitoring and privacy proxies. It is intentionally a
// heuristic, never an absolute human/bot verdict.
var botUAMarkers = []string{
	"bot", "crawler", "spider", "preview", "scanner", "headless",
	"monitor", "pingdom", "uptimerobot", "googleimageproxy", "yandex",
}

// MachineKind classifies obvious automation using Mailgun-style vocabulary:
// "apple" (Mail Privacy Protection's stripped Mozilla/5.0 UA), "gmail"
// (GoogleImageProxy), "generic" (other bots or a missing UA), or "" for a
// presumed human.
func MachineKind(ua string) string {
	trimmed := strings.TrimSpace(ua)
	if trimmed == "" {
		return "generic"
	}
	lower := strings.ToLower(trimmed)
	if strings.Contains(lower, "googleimageproxy") || strings.Contains(lower, "ggpht.com") {
		return "gmail"
	}
	if strings.EqualFold(trimmed, "Mozilla/5.0") {
		return "apple"
	}
	for _, m := range botUAMarkers {
		if strings.Contains(lower, m) {
			return "generic"
		}
	}
	return ""
}

func machineHintKind(hint any) string {
	switch v := hint.(type) {
	case string:
		switch s := strings.ToLower(strings.TrimSpace(v)); s {
		case "", "false", "no", "none", "0":
			return ""
		case "true", "yes", "1":
			return "generic"
		case "apple", "gmail", "generic":
			return s
		default:
			return "generic"
		}
	case bool:
		if v {
			return "generic"
		}
	}
	return ""
}

// MarkProviderMachine stores the unified machine-open classification on
// provider feedback event data: an explicit provider flag wins, otherwise a
// present user agent is classified. Unlike the tracking pixel, a missing
// user agent alone is not treated as a bot because providers sometimes omit
// it on genuine opens.
func MarkProviderMachine(data map[string]any, ua string, hint any) {
	kind := machineHintKind(hint)
	ua = strings.TrimSpace(ua)
	if kind == "" && ua != "" {
		kind = MachineKind(ua)
	}
	data["bot"] = kind != ""
	if kind != "" {
		data["machine_kind"] = kind
	}
}
