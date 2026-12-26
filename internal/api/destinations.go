package api

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// destinationAllowed reports whether number matches at least one allowed
// E.164 prefix. An empty allowlist allows every valid E.164 number.
func destinationAllowed(prefixes []string, number string) bool {
	if len(prefixes) == 0 {
		return true
	}
	for _, p := range prefixes {
		if strings.HasPrefix(number, p) {
			return true
		}
	}
	return false
}

// requireDestinationAllowed answers 422 and returns false when the instance
// allowlist (HERALD_ALLOWED_DESTINATION_PREFIXES) rejects the number.
func (h *handlers) requireDestinationAllowed(c *gin.Context, number string) bool {
	if destinationAllowed(h.allowedDestPrefixes, number) {
		return true
	}
	fail(c, http.StatusUnprocessableEntity, "destination_not_allowed", "Destination is blocked by this instance's HERALD_ALLOWED_DESTINATION_PREFIXES setting.")
	return false
}

const smsDailyCapMessage = "This project reached its daily SMS cap (HERALD_SMS_DAILY_CAP). Try again after 00:00 UTC or raise the cap."
const voiceDailyCapMessage = "This project reached its daily voice call cap (HERALD_VOICE_DAILY_CAP). Try again after 00:00 UTC or raise the cap."
