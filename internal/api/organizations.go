package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/store"
)

// Organizations (v1.0): session-only grouping above projects. API keys never
// reach these routes (authenticateSession rejects them), and org membership
// grants no project access — project_memberships still gate every project.

func orgJSON(o store.Organization) gin.H {
	return gin.H{"id": o.ID, "name": o.Name, "role": o.Role, "created_at": o.CreatedAt, "monthly_message_limit": o.MonthlyMessageLimit}
}

func (h *handlers) loadOrg(c *gin.Context) (store.Organization, bool) {
	org, err := h.store.OrganizationForUser(c.Request.Context(), userOf(c).ID, c.Param("orgId"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "organization_not_found", "No such organization.")
		return store.Organization{}, false
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load the organization. Try again shortly.")
		return store.Organization{}, false
	}
	return org, true
}

func (h *handlers) createOrganization(c *gin.Context) {
	var req struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON.")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len([]rune(req.Name)) > 120 {
		fail(c, http.StatusBadRequest, "invalid_request", "Name must be 1 to 120 characters.")
		return
	}
	org, err := h.store.CreateOrganization(c.Request.Context(), userOf(c).ID, req.Name)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the organization. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, orgJSON(org))
}

func (h *handlers) listOrganizations(c *gin.Context) {
	orgs, err := h.store.ListOrganizationsForUser(c.Request.Context(), userOf(c).ID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load your organizations. Try again shortly.")
		return
	}
	out := make([]gin.H, 0, len(orgs))
	for _, o := range orgs {
		out = append(out, orgJSON(o))
	}
	c.JSON(http.StatusOK, gin.H{"organizations": out})
}

func (h *handlers) getOrganization(c *gin.Context) {
	org, ok := h.loadOrg(c)
	if !ok {
		return
	}
	projects, err := h.store.ListOrganizationProjects(c.Request.Context(), userOf(c).ID, org.ID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load the organization. Try again shortly.")
		return
	}
	members, err := h.store.ListOrganizationMembers(c.Request.Context(), userOf(c).ID, org.ID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load the organization. Try again shortly.")
		return
	}
	body := orgJSON(org)
	plist := make([]gin.H, 0, len(projects))
	for _, p := range projects {
		plist = append(plist, gin.H{"id": p.ID, "slug": p.Slug, "name": p.Name, "created_at": p.CreatedAt})
	}
	body["projects"] = plist
	mlist := make([]gin.H, 0, len(members))
	for _, m := range members {
		mlist = append(mlist, gin.H{"user_id": m.UserID, "name": m.Name, "email": m.Email, "role": m.Role, "joined_at": m.JoinedAt})
	}
	body["members"] = mlist
	c.JSON(http.StatusOK, body)
}

// updateOrganizationQuota sets the org's monthly live-message
// limit (0 = unlimited). Owner/admin only; any member may read it
// back via the organization GET.
func (h *handlers) updateOrganizationQuota(c *gin.Context) {
	org, ok := h.loadOrg(c)
	if !ok {
		return
	}
	if org.Role != "owner" && org.Role != "admin" {
		fail(c, http.StatusForbidden, "forbidden", "Only organization owners and admins may change the monthly message limit.")
		return
	}
	var req struct {
		MonthlyMessageLimit *int `json:"monthly_message_limit"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.MonthlyMessageLimit == nil || *req.MonthlyMessageLimit < 0 || *req.MonthlyMessageLimit > 100000000 {
		fail(c, http.StatusBadRequest, "invalid_request", "monthly_message_limit must be an integer between 0 and 100000000.")
		return
	}
	if err := h.store.SetOrganizationMonthlyLimit(c.Request.Context(), org.ID, *req.MonthlyMessageLimit); err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the monthly message limit. Try again shortly.")
		return
	}
	org.MonthlyMessageLimit = *req.MonthlyMessageLimit
	c.JSON(http.StatusOK, orgJSON(org))
}

func (h *handlers) addOrganizationMember(c *gin.Context) {
	org, ok := h.loadOrg(c)
	if !ok {
		return
	}
	if org.Role == "member" {
		fail(c, http.StatusForbidden, "forbidden", "Only organization owners and admins may add members.")
		return
	}
	var req struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON.")
		return
	}
	req.Role = strings.ToLower(strings.TrimSpace(req.Role))
	if req.Role == "" {
		req.Role = "member"
	}
	if req.Role != "admin" && req.Role != "member" && req.Role != "owner" {
		fail(c, http.StatusBadRequest, "invalid_request", "Role must be owner, admin, or member.")
		return
	}
	if req.Role == "owner" && org.Role != "owner" {
		fail(c, http.StatusForbidden, "forbidden", "Only an owner may grant the owner role.")
		return
	}
	email, valid := normalizeEmail(req.Email)
	if !valid {
		fail(c, http.StatusBadRequest, "invalid_request", "A valid email is required.")
		return
	}
	if !h.allowAttemptSurface(c, "org_member:"+userOf(c).ID, loginIPLimit, "org_member") {
		return
	}
	target, err := h.store.UserByEmail(c.Request.Context(), email)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "user_not_found", "No account with that email.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not add the member. Try again shortly.")
		return
	}
	if err := h.store.AddOrganizationMember(c.Request.Context(), org.ID, userOf(c).ID, org.Role, target.ID, req.Role); errors.Is(err, store.ErrLastOwner) {
		fail(c, http.StatusConflict, "last_owner", "The organization must keep an owner.")
		return
	} else if errors.Is(err, store.ErrOrgForbidden) {
		h.orgForbidden(c, "Only an owner may demote or grant the owner role.")
		return
	} else if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not add the member. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"user_id": target.ID, "email": target.Email, "name": target.Name, "role": req.Role})
}

// orgForbidden answers 403, unless the caller's own membership was removed
// concurrently after loadOrg ran (the org is no longer visible to them), in
// which case it answers 404 like any other non-member.
func (h *handlers) orgForbidden(c *gin.Context, msg string) {
	if _, err := h.store.OrganizationForUser(c.Request.Context(), userOf(c).ID, c.Param("orgId")); errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "organization_not_found", "No such organization.")
		return
	}
	fail(c, http.StatusForbidden, "forbidden", msg)
}

func (h *handlers) removeOrganizationMember(c *gin.Context) {
	org, ok := h.loadOrg(c)
	if !ok {
		return
	}
	if org.Role == "member" {
		fail(c, http.StatusForbidden, "forbidden", "Only organization owners and admins may remove members.")
		return
	}
	targetID := c.Param("userId")
	// The store locks the org's memberships and enforces the last-owner
	// and owner-only rules atomically (see RemoveOrganizationMember).
	if err := h.store.RemoveOrganizationMember(c.Request.Context(), org.ID, userOf(c).ID, org.Role, targetID); errors.Is(err, store.ErrLastOwner) {
		fail(c, http.StatusConflict, "last_owner", "The organization must keep an owner.")
		return
	} else if errors.Is(err, store.ErrOrgForbidden) {
		h.orgForbidden(c, "Only an owner may remove an owner.")
		return
	} else if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "member_not_found", "No such member in this organization.")
		return
	} else if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not remove the member. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handlers) assignOrganizationProject(c *gin.Context) {
	org, ok := h.loadOrg(c)
	if !ok {
		return
	}
	if org.Role == "member" {
		fail(c, http.StatusForbidden, "forbidden", "Only organization owners and admins may group projects.")
		return
	}
	var req struct {
		ProjectID string `json:"project_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.ProjectID) == "" {
		fail(c, http.StatusBadRequest, "invalid_request", "project_id is required.")
		return
	}
	if err := h.store.AssignProjectToOrganization(c.Request.Context(), userOf(c).ID, org.ID, req.ProjectID); errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "project_not_found", "No such project, or it is not yours to group.")
		return
	} else if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not group the project. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handlers) unassignOrganizationProject(c *gin.Context) {
	org, ok := h.loadOrg(c)
	if !ok {
		return
	}
	if org.Role == "member" {
		fail(c, http.StatusForbidden, "forbidden", "Only organization owners and admins may group projects.")
		return
	}
	if err := h.store.UnassignProjectFromOrganization(c.Request.Context(), userOf(c).ID, org.ID, c.Param("projectId")); errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "project_not_found", "That project is not grouped in this organization.")
		return
	} else if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not ungroup the project. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}
