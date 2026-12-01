package handlers

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"platform-identity-service/internal/middleware"
	"platform-identity-service/internal/models"
	"platform-identity-service/internal/repository"
	"platform-identity-service/internal/service"
)

type UserHandler struct {
	svc            *service.UserService
	membershipSvc  *service.ShopMembershipService
	sessionRepo    *repository.SessionRepository
	revocationRepo *repository.TokenRevocationRepository
	subRepo        *repository.SubscriptionRepository
}

// SetSubscriptionRepository enables the per-user "products" field in
// ListAll. Optional so existing constructors/tests stay unchanged.
func (h *UserHandler) SetSubscriptionRepository(r *repository.SubscriptionRepository) {
	h.subRepo = r
}

type userProductResponse struct {
	ProductID   string `json:"product_id"`
	ProductName string `json:"product_name"`
	Subscripted bool   `json:"subscripted"`
	Renewed     bool   `json:"renewed"`
}

func NewUserHandler(svc *service.UserService, membershipSvc *service.ShopMembershipService, sessionRepo *repository.SessionRepository, revocationRepo *repository.TokenRevocationRepository) *UserHandler {
	return &UserHandler{svc: svc, membershipSvc: membershipSvc, sessionRepo: sessionRepo, revocationRepo: revocationRepo}
}

// Get godoc
// @Summary      Get a user
// @Description  Özünü, ya da (superadmin olarsa) istənilən useri görə bilər.
// @Tags         users
// @Produce      json
// @Security     BearerAuth
// @Param        id path string true "User ID"
// @Success      200 {object} userResponse
// @Failure      403 {object} map[string]string
// @Failure      404 {object} map[string]string
// @Router       /users/{id} [get]
func (h *UserHandler) Get(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	id := chi.URLParam(r, "id")
	u, err := h.svc.Get(r.Context(), caller, id)
	writeUserOrError(w, u, err)
}

// userWithShopsResponse extends userResponse with the shops the user
// belongs to — an empty slice, not omitted, for a user with no shop
// memberships, so the frontend never has to special-case a missing field.
type userWithShopsResponse struct {
	ID         string                `json:"id"`
	Name       string                `json:"name"`
	Username   string                `json:"username"`
	Email      string                `json:"email"`
	SystemRole string                `json:"system_role"`
	Status     string                `json:"status"`
	Shops      []memberResponse      `json:"shops"`
	Products   []userProductResponse `json:"products"`
}

// ListAll godoc
// @Summary      List every Teslahubs user, with their shop memberships
// @Description  Yalnız superadmin çağıra bilər.
// @Tags         users
// @Produce      json
// @Security     BearerAuth
// @Success      200 {array} userWithShopsResponse
// @Failure      403 {object} map[string]string
// @Router       /users [get]
func (h *UserHandler) ListAll(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	users, err := h.svc.ListAll(r.Context(), caller)
	if err != nil {
		writeUserServiceError(w, err)
		return
	}

	membershipsByUser, err := h.membershipSvc.ListAllGroupedByUser(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list shop memberships")
		return
	}

	productsByUser := map[string][]repository.UserProductLink{}
	if h.subRepo != nil {
		productsByUser, err = h.subRepo.ListAllGroupedByUser(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to list product subscriptions")
			return
		}
	}

	response := make([]userWithShopsResponse, len(users))
	for i, u := range users {
		shops := make([]memberResponse, 0, len(membershipsByUser[u.ID]))
		for _, m := range membershipsByUser[u.ID] {
			shops = append(shops, toMemberResponse(&m))
		}
		response[i] = userWithShopsResponse{
			ID: u.ID, Name: u.Name, Username: u.Username, Email: u.Email,
			SystemRole: u.SystemRoleName, Status: u.Status, Shops: shops,
			Products: make([]userProductResponse, 0, len(productsByUser[u.ID])),
		}
		for _, l := range productsByUser[u.ID] {
			response[i].Products = append(response[i].Products, userProductResponse{
				ProductID: l.ProductID, ProductName: l.ProductName, Subscripted: l.Subscripted, Renewed: l.Renewed,
			})
		}
	}
	writeJSON(w, http.StatusOK, response)
}

type userBasicResponse struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Username   string `json:"username"`
	Email      string `json:"email"`
	SystemRole string `json:"system_role"`
}

// ListBasic godoc
// @Summary      List every user, without shop-membership data
// @Description  Admin or superadmin.
// @Tags         users
// @Produce      json
// @Security     BearerAuth
// @Success      200 {array} userBasicResponse
// @Failure      403 {object} map[string]string
// @Router       /users/basic [get]
func (h *UserHandler) ListBasic(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	users, err := h.svc.ListBasic(r.Context(), caller)
	if err != nil {
		writeUserServiceError(w, err)
		return
	}

	response := make([]userBasicResponse, len(users))
	for i, u := range users {
		response[i] = userBasicResponse{ID: u.ID, Name: u.Name, Username: u.Username, Email: u.Email, SystemRole: u.SystemRoleName}
	}
	writeJSON(w, http.StatusOK, response)
}

type setSystemRoleRequest struct {
	SystemRole string `json:"system_role"`
}

// SetSystemRole godoc
// @Summary      Change a user's system role
// @Description  Yalnız superadmin çağıra bilər.
// @Tags         users
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        id path string true "User ID"
// @Param        request body setSystemRoleRequest true "Role payload"
// @Success      200 {object} userResponse
// @Failure      403 {object} map[string]string
// @Router       /users/{id}/system-role [post]
func (h *UserHandler) SetSystemRole(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req setSystemRoleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.SystemRole != models.SystemRoleSuperadmin && req.SystemRole != models.SystemRoleAdmin && req.SystemRole != models.SystemRoleUser {
		writeError(w, http.StatusBadRequest, "system_role must be 'superadmin', 'admin', or 'user'")
		return
	}

	id := chi.URLParam(r, "id")
	u, err := h.svc.SetSystemRole(r.Context(), caller, id, req.SystemRole)
	writeUserOrError(w, u, err)
}

type setStatusRequest struct {
	Status string `json:"status"`
}

// SetStatus godoc
// @Summary      Activate or deactivate a user
// @Description  Yalnız superadmin çağıra bilər.
// @Tags         users
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        id path string true "User ID"
// @Param        request body setStatusRequest true "Status payload"
// @Success      200 {object} userResponse
// @Failure      403 {object} map[string]string
// @Router       /users/{id}/status [post]
func (h *UserHandler) SetStatus(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req setStatusRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Status != models.UserStatusActive && req.Status != models.UserStatusInActive {
		writeError(w, http.StatusBadRequest, "status must be 'ACTIVE' or 'IN_ACTIVE'")
		return
	}

	id := chi.URLParam(r, "id")
	u, err := h.svc.SetStatus(r.Context(), caller, id, req.Status)
	writeUserOrError(w, u, err)
}

type updateProfileRequest struct {
	Name     *string `json:"name"`
	Email    *string `json:"email"`
	Password *string `json:"password"`
}

// UpdateProfile godoc
// @Summary      Edit a user's name/email/password
// @Description  Özünü, ya da (superadmin olarsa) istənilən useri redaktə edə bilər. Bütün sahələr könüllüdür.
// @Tags         users
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        id path string true "User ID"
// @Param        request body updateProfileRequest true "Profile payload"
// @Success      200 {object} userResponse
// @Failure      403 {object} map[string]string
// @Router       /users/{id}/profile [post]
func (h *UserHandler) UpdateProfile(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req updateProfileRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	id := chi.URLParam(r, "id")
	u, err := h.svc.UpdateProfile(r.Context(), caller, id, service.ProfileUpdate{
		Name: req.Name, Email: req.Email, Password: req.Password,
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrUsernameTaken):
			writeError(w, http.StatusConflict, "username already registered")
		case errors.Is(err, service.ErrEmailTaken):
			writeError(w, http.StatusConflict, "email already registered")
		default:
			writeUserOrError(w, nil, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, userResponse{
		ID: u.ID, Name: u.Name, Username: u.Username, Email: u.Email, SystemRole: u.SystemRoleName, Status: u.Status,
	})
}

// ListMyShops godoc
// @Summary      List the shops a user belongs to
// @Description  Özünü, ya da (superadmin olarsa) istənilən useri görə bilər.
// @Tags         users
// @Produce      json
// @Security     BearerAuth
// @Param        id path string true "User ID"
// @Success      200 {array} memberResponse
// @Failure      403 {object} map[string]string
// @Router       /users/{id}/shops [get]
func (h *UserHandler) ListMyShops(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	userID := chi.URLParam(r, "id")
	if caller.UserID != userID && caller.SystemRole != models.SystemRoleSuperadmin {
		writeError(w, http.StatusForbidden, "self or superadmin required")
		return
	}

	memberships, err := h.membershipSvc.ListMyShops(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list shops")
		return
	}

	response := make([]memberResponse, len(memberships))
	for i := range memberships {
		response[i] = toMemberResponse(&memberships[i])
	}
	writeJSON(w, http.StatusOK, response)
}

type plainPasswordResponse struct {
	UserID   string `json:"user_id"`
	Password string `json:"password"`
}

// GetPlainPassword godoc
// @Summary      View a user's stored plain-text password
// @Description  Admin or superadmin only. Empty string if the password predates this feature.
// @Tags         users
// @Produce      json
// @Security     BearerAuth
// @Param        id path string true "User ID"
// @Success      200 {object} plainPasswordResponse
// @Failure      403 {object} map[string]string
// @Router       /users/{id}/password [get]
func (h *UserHandler) GetPlainPassword(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	id := chi.URLParam(r, "id")
	password, err := h.svc.GetPlainPassword(r.Context(), caller, id)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrForbidden):
			writeError(w, http.StatusForbidden, "admin or superadmin role required")
		case errors.Is(err, repository.ErrUserNotFound):
			writeError(w, http.StatusNotFound, "user not found")
		default:
			writeError(w, http.StatusInternalServerError, "failed to get password")
		}
		return
	}
	writeJSON(w, http.StatusOK, plainPasswordResponse{UserID: id, Password: password})
}

// Delete godoc
// @Summary      Permanently delete a user
// @Description  Yalnız superadmin çağıra bilər, öz hesabını silə bilməz. Mehsulların admin-sorğu tarixçəsində iştirak edirsə (subject/requester/decider) 409 qaytarır.
// @Tags         users
// @Security     BearerAuth
// @Param        id path string true "User ID"
// @Success      204
// @Failure      403 {object} map[string]string
// @Failure      404 {object} map[string]string
// @Failure      409 {object} map[string]string
// @Router       /users/{id} [delete]
func (h *UserHandler) Delete(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	id := chi.URLParam(r, "id")
	err := h.svc.Delete(r.Context(), caller, id)
	if err != nil {
		switch {
		case errors.Is(err, repository.ErrUserNotFound):
			writeError(w, http.StatusNotFound, "user not found")
		case errors.Is(err, repository.ErrUserHasAdminRequests):
			writeError(w, http.StatusConflict, "user has product admin request history and cannot be deleted")
		case errors.Is(err, service.ErrCannotDeleteSelf):
			writeError(w, http.StatusBadRequest, "cannot delete your own account")
		default:
			writeUserServiceError(w, err)
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type sessionResponse struct {
	JTI       string `json:"jti"`
	CreatedAt string `json:"created_at"`
	ExpiresAt string `json:"expires_at"`
	IPAddress string `json:"ip_address"`
	UserAgent string `json:"user_agent"`
	Revoked   bool   `json:"revoked"`
}

// ListSessions godoc
// @Summary      List a user's login session history
// @Description  Özünü, ya da (admin/superadmin olarsa) istənilən useri görə bilər.
// @Tags         users
// @Produce      json
// @Security     BearerAuth
// @Param        id path string true "User ID"
// @Success      200 {array} sessionResponse
// @Failure      403 {object} map[string]string
// @Router       /users/{id}/sessions [get]
func (h *UserHandler) ListSessions(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	userID := chi.URLParam(r, "id")
	isAdminOrAbove := caller.SystemRole == models.SystemRoleAdmin || caller.SystemRole == models.SystemRoleSuperadmin
	if caller.UserID != userID && !isAdminOrAbove {
		writeError(w, http.StatusForbidden, "self or admin required")
		return
	}

	sessions, err := h.sessionRepo.ListByUser(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list sessions")
		return
	}

	response := make([]sessionResponse, len(sessions))
	for i, s := range sessions {
		response[i] = sessionResponse{
			JTI:       s.JTI,
			CreatedAt: s.CreatedAt.UTC().Format(timeFormat),
			ExpiresAt: s.ExpiresAt.UTC().Format(timeFormat),
			IPAddress: s.IPAddress,
			UserAgent: s.UserAgent,
			Revoked:   s.Revoked,
		}
	}
	writeJSON(w, http.StatusOK, response)
}

// RevokeSession godoc
// @Summary      Revoke one of a user's login sessions (admin)
// @Description  Admin/superadmin only — ends the target session immediately (same effect as that device's own /auth/logout), without touching that user's other active sessions.
// @Tags         users
// @Security     BearerAuth
// @Param        id path string true "User ID"
// @Param        jti path string true "Session JTI"
// @Success      204
// @Failure      403 {object} map[string]string
// @Failure      404 {object} map[string]string
// @Router       /users/{id}/sessions/{jti} [delete]
func (h *UserHandler) RevokeSession(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if caller.SystemRole != models.SystemRoleAdmin && caller.SystemRole != models.SystemRoleSuperadmin {
		writeError(w, http.StatusForbidden, "admin or superadmin role required")
		return
	}

	userID := chi.URLParam(r, "id")
	jti := chi.URLParam(r, "jti")

	session, err := h.sessionRepo.GetByJTI(r.Context(), jti)
	if errors.Is(err, repository.ErrSessionNotFound) {
		writeError(w, http.StatusNotFound, "session not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to look up session")
		return
	}
	// The jti must actually belong to the user named in the URL — otherwise
	// an admin with a jti copy-pasted from a DIFFERENT user's session list
	// (e.g. a stale browser tab) could revoke a session on the wrong
	// account while believing they'd scoped the action to userID.
	if session.UserID != userID {
		writeError(w, http.StatusNotFound, "session not found")
		return
	}

	if err := h.revocationRepo.Revoke(r.Context(), jti, session.ExpiresAt); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to revoke session")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeUserServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrForbidden):
		writeError(w, http.StatusForbidden, "admin or superadmin role required")
	case errors.Is(err, service.ErrInvalidSystemRole), errors.Is(err, service.ErrInvalidStatus):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "failed to process request")
	}
}

func writeUserOrError(w http.ResponseWriter, u *models.User, err error) {
	if err != nil {
		switch {
		case errors.Is(err, repository.ErrUserNotFound):
			writeError(w, http.StatusNotFound, "user not found")
		default:
			writeUserServiceError(w, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, userResponse{
		ID: u.ID, Name: u.Name, Username: u.Username, Email: u.Email, SystemRole: u.SystemRoleName, Status: u.Status,
	})
}
