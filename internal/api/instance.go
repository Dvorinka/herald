package api

import (
	"net/http"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald"
	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/changelog"
)

const (
	defaultVersion     = "dev"
	defaultReleasesURL = "https://github.com/Dvorinka/herald/releases"
)

var (
	changelogOnce     sync.Once
	embeddedChangelog []changelog.Release
)

func parsedChangelog() []changelog.Release {
	changelogOnce.Do(func() {
		embeddedChangelog = changelog.Parse(herald.ChangelogMarkdown)
		if embeddedChangelog == nil {
			embeddedChangelog = []changelog.Release{}
		}
	})
	return embeddedChangelog
}

// instanceHealth reports the serving process's workers and version plus the
// caller's project due queue (see GET /v1/instance/health in the spec).
// Workers come from Deps: the counts cmd/herald started in this process.
func (h *handlers) getInstanceHealth(c *gin.Context) {
	depth, oldest, err := h.store.QueueDue(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "read instance health queue", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the queue. Try again shortly.")
		return
	}
	status := "down"
	switch {
	case h.workersTotal > 0 && h.workersRunning >= h.workersTotal:
		status = "healthy"
	case h.workersRunning > 0:
		status = "degraded"
	}
	version := h.version
	if version == "" {
		version = defaultVersion
	}
	c.JSON(http.StatusOK, gin.H{
		"status":             status,
		"version":            version,
		"workers":            gin.H{"running": h.workersRunning, "total": h.workersTotal},
		"queue_depth":        depth,
		"oldest_job_seconds": oldest,
	})
}

func (h *handlers) getInstanceChangelog(c *gin.Context) {
	version := h.version
	if version == "" {
		version = defaultVersion
	}
	c.JSON(http.StatusOK, gin.H{
		"current_version": version,
		"releases_url":    defaultReleasesURL,
		"releases":        parsedChangelog(),
	})
}

func (h *handlers) registerInstanceRoutes(v1 *gin.RouterGroup) {
	v1.GET("/instance/health", need(apikey.InstanceRead), h.getInstanceHealth)
	v1.GET("/instance/posture", need(apikey.InstanceRead), h.getInstancePosture)
	v1.GET("/instance/changelog", need(apikey.InstanceRead), h.getInstanceChangelog)
}
