package api

import (
	"errors"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

var warmupDomain = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

type directWarmupRequest struct {
	Scope          *string `json:"scope"`
	Target         *string `json:"target"`
	StartDate      *string `json:"start_date"`
	InitialCap     *int    `json:"initial_cap"`
	DailyIncrement *int    `json:"daily_increment"`
	MaxCap         *int    `json:"max_cap"`
	Enabled        *bool   `json:"enabled"`
}

func normalizeWarmupTarget(scope, target string) (string, *requestError) {
	scope = strings.ToLower(strings.TrimSpace(scope))
	target = strings.TrimSpace(target)
	switch scope {
	case "ip":
		ip := net.ParseIP(strings.Trim(target, "[]"))
		if ip == nil {
			return "", badRequest("invalid_request", "target must be an IPv4 or IPv6 address when scope is ip.")
		}
		return ip.String(), nil
	case "domain":
		domain := strings.ToLower(strings.TrimSuffix(target, "."))
		if !warmupDomain.MatchString(domain) {
			return "", badRequest("invalid_request", "target must be a lowercase DNS domain when scope is domain.")
		}
		return domain, nil
	default:
		return "", badRequest("invalid_request", "scope must be ip or domain.")
	}
}

func parseWarmupStart(raw string) (time.Time, *requestError) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		now := time.Now().UTC()
		return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC), nil
	}
	t, err := time.Parse(time.DateOnly, raw)
	if err != nil {
		return time.Time{}, badRequest("invalid_request", "start_date must be YYYY-MM-DD.")
	}
	return t, nil
}

func validateWarmupValues(initialCap, dailyIncrement, maxCap int) *requestError {
	if initialCap < 0 {
		return badRequest("invalid_request", "initial_cap must be 0 or greater.")
	}
	if dailyIncrement < 0 {
		return badRequest("invalid_request", "daily_increment must be 0 or greater.")
	}
	if maxCap < 1 {
		return badRequest("invalid_request", "max_cap must be 1 or greater.")
	}
	if maxCap < initialCap {
		return badRequest("invalid_request", "max_cap must be at least initial_cap.")
	}
	return nil
}

func directWarmupJSON(s store.DirectWarmupSchedule, usedToday map[string]int, now time.Time) gin.H {
	return gin.H{
		"id": s.ID, "scope": s.Scope, "target": s.Target,
		"start_date":      s.StartDate.UTC().Format(time.DateOnly),
		"initial_cap":     s.InitialCap,
		"daily_increment": s.DailyIncrement,
		"max_cap":         s.MaxCap,
		"enabled":         s.Enabled,
		"today_used":      usedToday[s.ID],
		"today_cap":       store.DirectWarmupEffectiveCap(s, now),
		"created_at":      s.CreatedAt,
		"updated_at":      s.UpdatedAt,
	}
}

func (h *handlers) listDirectWarmupSchedules(c *gin.Context) {
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	items, err := h.store.ListDirectWarmupSchedules(ctx, projectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list warm-up schedules. Try again shortly.")
		return
	}
	now := time.Now().UTC()
	used, err := h.store.DirectWarmupUsageForDay(ctx, projectID, now)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list warm-up schedules. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, s := range items {
		data = append(data, directWarmupJSON(s, used, now))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h *handlers) getDirectWarmupSchedule(c *gin.Context) {
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	s, err := h.store.GetDirectWarmupSchedule(ctx, projectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no warm-up schedule with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the warm-up schedule. Try again shortly.")
		return
	}
	now := time.Now().UTC()
	used, err := h.store.DirectWarmupUsageForDay(ctx, projectID, now)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the warm-up schedule. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, directWarmupJSON(s, used, now))
}

func (h *handlers) createDirectWarmupSchedule(c *gin.Context) {
	var req directWarmupRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid warm-up schedule JSON.")
		return
	}
	if req.Scope == nil || req.Target == nil {
		fail(c, http.StatusBadRequest, "invalid_request", "scope and target are required.")
		return
	}
	scope := strings.ToLower(strings.TrimSpace(*req.Scope))
	target, rerr := normalizeWarmupTarget(scope, *req.Target)
	if rerr != nil {
		fail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	startDate, rerr := parseWarmupStartValue(req.StartDate)
	if rerr != nil {
		fail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	initialCap, dailyIncrement, maxCap := 1, 1, 1
	if req.InitialCap != nil {
		initialCap = *req.InitialCap
	}
	if req.DailyIncrement != nil {
		dailyIncrement = *req.DailyIncrement
	}
	if req.MaxCap != nil {
		maxCap = *req.MaxCap
	} else if initialCap > 1 {
		maxCap = initialCap
	}
	if rerr := validateWarmupValues(initialCap, dailyIncrement, maxCap); rerr != nil {
		fail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	s, err := h.store.CreateDirectWarmupSchedule(c.Request.Context(), keyOf(c).ProjectID, scope, target, startDate, initialCap, dailyIncrement, maxCap, enabled)
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "warmup_schedule_exists", "A warm-up schedule for that scope and target already exists in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the warm-up schedule. Try again shortly.")
		return
	}
	now := time.Now().UTC()
	used, _ := h.store.DirectWarmupUsageForDay(c.Request.Context(), keyOf(c).ProjectID, now)
	c.JSON(http.StatusCreated, directWarmupJSON(s, used, now))
}

func parseWarmupStartValue(raw *string) (time.Time, *requestError) {
	value := ""
	if raw != nil {
		value = *raw
	}
	return parseWarmupStart(value)
}

func (h *handlers) updateDirectWarmupSchedule(c *gin.Context) {
	var req directWarmupRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid warm-up schedule JSON.")
		return
	}
	if req.Scope == nil && req.Target == nil && req.StartDate == nil && req.InitialCap == nil && req.DailyIncrement == nil && req.MaxCap == nil && req.Enabled == nil {
		fail(c, http.StatusBadRequest, "invalid_request", "Send at least one schedule field to update.")
		return
	}
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	cur, err := h.store.GetDirectWarmupSchedule(ctx, projectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no warm-up schedule with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the warm-up schedule. Try again shortly.")
		return
	}
	scope, target := cur.Scope, cur.Target
	if req.Scope != nil {
		scope = strings.ToLower(strings.TrimSpace(*req.Scope))
	}
	if req.Scope != nil || req.Target != nil {
		rawTarget := target
		if req.Target != nil {
			rawTarget = *req.Target
		}
		var rerr *requestError
		target, rerr = normalizeWarmupTarget(scope, rawTarget)
		if rerr != nil {
			fail(c, rerr.status, rerr.code, rerr.msg)
			return
		}
	}
	startDate := cur.StartDate
	if req.StartDate != nil {
		var rerr *requestError
		startDate, rerr = parseWarmupStart(*req.StartDate)
		if rerr != nil {
			fail(c, rerr.status, rerr.code, rerr.msg)
			return
		}
	}
	initialCap, dailyIncrement, maxCap := cur.InitialCap, cur.DailyIncrement, cur.MaxCap
	if req.InitialCap != nil {
		initialCap = *req.InitialCap
	}
	if req.DailyIncrement != nil {
		dailyIncrement = *req.DailyIncrement
	}
	if req.MaxCap != nil {
		maxCap = *req.MaxCap
	} else if req.InitialCap != nil && initialCap > maxCap {
		maxCap = initialCap
	}
	if rerr := validateWarmupValues(initialCap, dailyIncrement, maxCap); rerr != nil {
		fail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	enabled := cur.Enabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	s, err := h.store.UpdateDirectWarmupSchedule(ctx, projectID, cur.ID, scope, target, startDate, initialCap, dailyIncrement, maxCap, enabled)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no warm-up schedule with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "warmup_schedule_exists", "A warm-up schedule for that scope and target already exists in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the warm-up schedule. Try again shortly.")
		return
	}
	now := time.Now().UTC()
	used, _ := h.store.DirectWarmupUsageForDay(ctx, projectID, now)
	c.JSON(http.StatusOK, directWarmupJSON(s, used, now))
}

func (h *handlers) deleteDirectWarmupSchedule(c *gin.Context) {
	err := h.store.DeleteDirectWarmupSchedule(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no warm-up schedule with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the warm-up schedule. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handlers) registerDirectWarmupRoutes(v1 *gin.RouterGroup) {
	v1.GET("/direct-warmup-schedules", need(apikey.ProvidersRead), h.listDirectWarmupSchedules)
	v1.POST("/direct-warmup-schedules", need(apikey.ProvidersAdmin), h.createDirectWarmupSchedule)
	v1.GET("/direct-warmup-schedules/:id", need(apikey.ProvidersRead), h.getDirectWarmupSchedule)
	v1.PATCH("/direct-warmup-schedules/:id", need(apikey.ProvidersAdmin), h.updateDirectWarmupSchedule)
	v1.DELETE("/direct-warmup-schedules/:id", need(apikey.ProvidersAdmin), h.deleteDirectWarmupSchedule)
}
