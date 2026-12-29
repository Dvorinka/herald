package api

import (
	"crypto/sha256"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

// inviteTTL is how long an invite token stays acceptable.
const inviteTTL = 7 * 24 * time.Hour

type createInviteRequest struct {
	Email string `json:"email"`
	Role  string `json:"role"`
}

type acceptInviteRequest struct {
	Token    string `json:"token"`
	Name     string `json:"name"`
	Password string `json:"password"`
}

type updateMemberRoleRequest struct {
	Role string `json:"role"`
}

func validRole(role string) bool {
	switch role {
	case "owner", "admin", "developer", "viewer":
		return true
	}
	return false
}

// requireSessionMember stops API keys at the members routes. authenticate
// resolves both credential kinds to the same project principal, but a
// membership belongs to a person: managing one needs the signed-in
// session that ctxUser carries. Mutations additionally pass CSRF inside
// authenticate, and need(admin) narrows roles per route.
func requireSessionMember() gin.HandlerFunc {
	return func(c *gin.Context) {
		if userOf(c).ID == "" {
			fail(c, http.StatusForbidden, "forbidden", "Membership is managed from a signed-in dashboard session; API keys cannot do this.")
			return
		}
		c.Next()
	}
}

func memberJSON(m store.Member) gin.H {
	return gin.H{
		"id": m.UserID, "name": m.Name, "email": m.Email, "role": m.Role,
		"created_at": m.CreatedAt.Format(time.RFC3339),
	}
}

func inviteJSON(inv store.Invite, token string) gin.H {
	out := gin.H{
		"id": inv.ID, "email": inv.Email, "role": inv.Role,
		"expires_at": inv.ExpiresAt.Format(time.RFC3339),
		"created_at": inv.CreatedAt.Format(time.RFC3339),
	}
	if token != "" {
		out["token"] = token
	}
	return out
}

// callerRole is the signed-in user's role in the resolved project. The
// middleware scopes collapse admin and owner into the Admin scope, so the
// owner-only rules read the membership itself.
func (h *handlers) callerRole(c *gin.Context) (string, bool) {
	role, err := h.store.MembershipRole(c.Request.Context(), keyOf(c).ProjectID, userOf(c).ID)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusForbidden, "forbidden", "You are not a member of this project.")
		return "", false
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check your membership. Try again shortly.")
		return "", false
	}
	return role, true
}

// memberByID finds one member in the resolved project for responses and
// event data, or writes the 404 and reports false.
func (h *handlers) memberByID(c *gin.Context, projectID, userID string) (store.Member, bool) {
	members, err := h.store.ListMembers(c.Request.Context(), projectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the members. Try again shortly.")
		return store.Member{}, false
	}
	for _, m := range members {
		if m.UserID == userID {
			return m, true
		}
	}
	fail(c, http.StatusNotFound, "member_not_found", "There is no member with that id in this project.")
	return store.Member{}, false
}

func (h *handlers) listMembers(c *gin.Context) {
	members, err := h.store.ListMembers(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the members. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, m := range members {
		data = append(data, memberJSON(m))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h *handlers) listInvites(c *gin.Context) {
	invites, err := h.store.ListPendingInvites(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the invites. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, inv := range invites {
		data = append(data, inviteJSON(inv, ""))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h *handlers) createInvite(c *gin.Context) {
	var req createInviteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON.")
		return
	}
	email, emailOK := normalizeEmail(req.Email)
	if !emailOK || !validRole(req.Role) {
		fail(c, http.StatusBadRequest, "invalid_request", "A valid email and a role (owner, admin, developer or viewer) are required.")
		return
	}
	caller, ok := h.callerRole(c)
	if !ok {
		return
	}
	if req.Role == "owner" && caller != "owner" {
		fail(c, http.StatusForbidden, "forbidden", "Only owners can invite owners.")
		return
	}
	if _, isMember, err := h.store.ProjectMemberByEmail(c.Request.Context(), keyOf(c).ProjectID, email); err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the project members. Try again shortly.")
		return
	} else if isMember {
		fail(c, http.StatusConflict, "already_member", "That email is already a member of this project.")
		return
	}
	token, hash, err := newToken()
	if err != nil {
		fail(c, http.StatusInternalServerError, "internal_error", "Could not create the invite token.")
		return
	}
	inv, err := h.store.CreateInvite(c.Request.Context(), keyOf(c).ProjectID, email, req.Role, userOf(c).ID, hash, time.Now().Add(inviteTTL), actorOf(c))
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "invite_exists", "That email already has a pending invite. Revoke it first, or let it expire.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the invite. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, inviteJSON(inv, token))
}

func (h *handlers) revokeInvite(c *gin.Context) {
	if _, err := h.store.RevokeInvite(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), actorOf(c)); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusNotFound, "invite_not_found", "There is no pending invite with that id in this project.")
			return
		}
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not revoke the invite. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handlers) updateMemberRole(c *gin.Context) {
	var req updateMemberRoleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON.")
		return
	}
	if !validRole(req.Role) {
		fail(c, http.StatusBadRequest, "invalid_request", "A role (owner, admin, developer or viewer) is required.")
		return
	}
	projectID := keyOf(c).ProjectID
	targetID := c.Param("userId")
	target, ok := h.memberByID(c, projectID, targetID)
	if !ok {
		return
	}
	if targetID == userOf(c).ID {
		fail(c, http.StatusBadRequest, "cannot_change_own_role", "You cannot change your own role; ask another owner or admin.")
		return
	}
	caller, ok := h.callerRole(c)
	if !ok {
		return
	}
	if (target.Role == "owner" || req.Role == "owner") && caller != "owner" {
		fail(c, http.StatusForbidden, "forbidden", "Only owners can grant the owner role or change an owner's role.")
		return
	}
	err := h.store.SetMemberRole(c.Request.Context(), projectID, targetID, target.Email, req.Role, actorOf(c))
	if errors.Is(err, store.ErrLastOwner) {
		fail(c, http.StatusConflict, "last_owner", "This project would be left without an owner.")
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "member_not_found", "There is no member with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not change the member's role. Try again shortly.")
		return
	}
	updated, ok := h.memberByID(c, projectID, targetID)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, memberJSON(updated))
}

func (h *handlers) removeMember(c *gin.Context) {
	projectID := keyOf(c).ProjectID
	targetID := c.Param("userId")
	if targetID == userOf(c).ID {
		fail(c, http.StatusBadRequest, "cannot_remove_self", "You cannot remove yourself; ask another owner or admin to remove you.")
		return
	}
	target, ok := h.memberByID(c, projectID, targetID)
	if !ok {
		return
	}
	caller, ok := h.callerRole(c)
	if !ok {
		return
	}
	if target.Role == "owner" && caller != "owner" {
		fail(c, http.StatusForbidden, "forbidden", "Only owners can remove an owner.")
		return
	}
	err := h.store.RemoveMember(c.Request.Context(), projectID, targetID, target.Email, actorOf(c))
	if errors.Is(err, store.ErrLastOwner) {
		fail(c, http.StatusConflict, "last_owner", "This project would be left without an owner.")
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "member_not_found", "There is no member with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not remove the member. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

func invalidInvite(c *gin.Context) {
	fail(c, http.StatusBadRequest, "invalid_invite", "This invite link is not valid or has expired.")
}

// acceptInvite settles a pending invite named by its token. The token is
// the credential when no session is signed in: name plus password create
// the account and start a session. A signed-in session for the same email
// joins the existing account instead, and needs CSRF like every other
// session mutation.
func (h *handlers) acceptInvite(c *gin.Context) {
	var req acceptInviteRequest
	if !h.allowAttemptSurface(c, "invite:"+c.ClientIP(), loginIPLimit, "invite") {
		return
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON.")
		return
	}
	if req.Token == "" || utf8.RuneCountInString(req.Token) > 256 {
		fail(c, http.StatusBadRequest, "invalid_request", "An invite token is required.")
		return
	}
	sum := sha256.Sum256([]byte(req.Token))
	inv, err := h.store.InviteByTokenHash(c.Request.Context(), sum[:])
	if errors.Is(err, store.ErrNotFound) {
		invalidInvite(c)
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the invite. Try again shortly.")
		return
	}
	if inv.AcceptedAt != nil || inv.RevokedAt != nil || !inv.ExpiresAt.After(time.Now()) {
		invalidInvite(c)
		return
	}

	// A signed-in caller joins their existing account. A stale or absent
	// cookie falls through to account creation; a live session must pass
	// CSRF and own the invited email, or the accept fails closed.
	if _, cookieErr := c.Cookie(sessionCookieName); cookieErr == nil {
		sess, u, serr := sessionFromCookie(c, h.store)
		if serr != nil && !errors.Is(serr, store.ErrNotFound) {
			h.log.ErrorContext(c.Request.Context(), "accept invite session check", "error", serr, "request_id", c.GetString(ctxRequestID))
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check your session. Try again shortly.")
			return
		}
		if serr == nil {
			if !checkCSRFWithMetrics(c, sess, h.metrics) {
				return
			}
			if !strings.EqualFold(u.Email, inv.Email) {
				fail(c, http.StatusForbidden, "invite_email_mismatch", "This invite is for "+inv.Email+". Sign in as that user to accept it.")
				return
			}
			if _, err := h.store.AcceptInvite(c.Request.Context(), inv.ID, u.ID, nil, peerIP(c)); err != nil {
				if errors.Is(err, store.ErrNotFound) {
					invalidInvite(c)
					return
				}
				fail(c, http.StatusServiceUnavailable, "unavailable", "Could not accept the invite. Try again shortly.")
				return
			}
			body, ok := h.meFor(c, u)
			if !ok {
				return
			}
			c.JSON(http.StatusOK, body)
			return
		}
	}

	name := strings.TrimSpace(req.Name)
	passwordRunes := utf8.RuneCountInString(req.Password)
	if name == "" || utf8.RuneCountInString(name) > 120 || passwordRunes < 12 || passwordRunes > 1024 {
		fail(c, http.StatusBadRequest, "invalid_request", "A name and a password of 12 to 1024 characters are required to create your account, or sign in as the invited user.")
		return
	}
	hash, err := hashPassword(req.Password)
	if err != nil {
		fail(c, http.StatusInternalServerError, "internal_error", "Could not hash the password.")
		return
	}
	u, err := h.store.AcceptInvite(c.Request.Context(), inv.ID, "", &store.User{
		Name: name, Email: inv.Email, PasswordHash: hash,
	}, peerIP(c))
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "email_taken", "An account with this email already exists. Sign in as that account and accept the invite again.")
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		invalidInvite(c)
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not accept the invite. Try again shortly.")
		return
	}
	if _, _, err := h.openSession(c, u.ID); err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not start a session. Try again shortly.")
		return
	}
	body, ok := h.meFor(c, u)
	if !ok {
		return
	}
	c.JSON(http.StatusCreated, body)
}

func (h *handlers) registerMemberRoutes(r *gin.Engine, v1 *gin.RouterGroup) {
	session := requireSessionMember()
	admin := need(apikey.MembersAdmin)
	v1.GET("/members", session, h.listMembers)
	v1.PATCH("/members/:userId", session, admin, h.updateMemberRole)
	v1.DELETE("/members/:userId", session, admin, h.removeMember)
	v1.GET("/invites", session, admin, h.listInvites)
	v1.POST("/invites", session, admin, h.createInvite)
	v1.DELETE("/invites/:id", session, admin, h.revokeInvite)
	// Accept is unauthenticated: the invite token is the credential, and
	// the handler optionally joins a signed-in session for the same email.
	r.POST("/v1/invites/accept", noStore(), bodySizeLimit(2<<20, 2<<20), h.acceptInvite)
}
