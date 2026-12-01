package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"platform-identity-service/internal/middleware"
	"platform-identity-service/internal/models"
	"platform-identity-service/internal/repository"
	"platform-identity-service/internal/service"
)

// clientIP prefers the first hop in X-Forwarded-For (set by Caddy's own
// reverse_proxy in front of this service — see deploy/) over
// r.RemoteAddr, which would otherwise always read as Caddy's own
// loopback address, not the real visitor.
func clientIP(r *http.Request) string {
	if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
		first, _, _ := strings.Cut(fwd, ",")
		return strings.TrimSpace(first)
	}
	return r.RemoteAddr
}

type AuthHandler struct {
	svc            *service.AuthService
	revocationRepo *repository.TokenRevocationRepository
}

func NewAuthHandler(svc *service.AuthService, revocationRepo *repository.TokenRevocationRepository) *AuthHandler {
	return &AuthHandler{svc: svc, revocationRepo: revocationRepo}
}

type registerRequest struct {
	Name     string `json:"name"`
	Username string `json:"username"`
	Email    string `json:"email"`
	Password string `json:"password"`
}

type userResponse struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Username   string `json:"username"`
	Email      string `json:"email"`
	SystemRole string `json:"system_role"`
	Status     string `json:"status"`
}

// Register godoc
// @Summary      Register a Teslahubs account
// @Description  Always creates system role 'user' with no shop membership — shop_role sahəsi qəbul edilmir.
// @Tags         auth
// @Accept       json
// @Produce      json
// @Param        request body registerRequest true "Register payload"
// @Success      201 {object} userResponse
// @Failure      400 {object} map[string]string
// @Failure      409 {object} map[string]string
// @Router       /auth/register [post]
func (h *AuthHandler) Register(w http.ResponseWriter, r *http.Request) {
	var req registerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Username == "" || req.Email == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "username, email and password are required")
		return
	}

	u, err := h.svc.Register(r.Context(), service.RegisterInput{
		Name: req.Name, Username: req.Username, Email: req.Email, Password: req.Password,
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrUsernameTaken):
			writeError(w, http.StatusConflict, "username already registered")
		case errors.Is(err, service.ErrEmailTaken):
			writeError(w, http.StatusConflict, "email already registered")
		default:
			writeError(w, http.StatusInternalServerError, "failed to register user")
		}
		return
	}

	writeJSON(w, http.StatusCreated, userResponse{
		ID: u.ID, Name: u.Name, Username: u.Username, Email: u.Email,
		SystemRole: u.SystemRoleName, Status: u.Status,
	})
}

type createUserRequest struct {
	Name       string `json:"name"`
	Username   string `json:"username"`
	Email      string `json:"email"`
	Password   string `json:"password"`
	SystemRole string `json:"system_role"`
}

// CreateUser godoc
// @Summary      Create a Teslahubs account with a chosen system role
// @Description  Yalnız superadmin çağıra bilər. Adi /auth/register-dən fərqli olaraq, system_role sahəsini qəbul edir.
// @Tags         users
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        request body createUserRequest true "User payload"
// @Success      201 {object} userResponse
// @Failure      400 {object} map[string]string
// @Failure      403 {object} map[string]string
// @Failure      409 {object} map[string]string
// @Router       /users [post]
func (h *AuthHandler) CreateUser(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if caller.SystemRole != models.SystemRoleSuperadmin {
		writeError(w, http.StatusForbidden, "superadmin role required")
		return
	}

	var req createUserRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Username == "" || req.Email == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "username, email and password are required")
		return
	}
	if req.SystemRole != models.SystemRoleSuperadmin && req.SystemRole != models.SystemRoleAdmin && req.SystemRole != models.SystemRoleUser {
		writeError(w, http.StatusBadRequest, "system_role must be 'superadmin', 'admin', or 'user'")
		return
	}

	u, err := h.svc.CreateUser(r.Context(), service.CreateUserInput{
		Name: req.Name, Username: req.Username, Email: req.Email, Password: req.Password, SystemRole: req.SystemRole,
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrUsernameTaken):
			writeError(w, http.StatusConflict, "username already registered")
		case errors.Is(err, service.ErrEmailTaken):
			writeError(w, http.StatusConflict, "email already registered")
		default:
			writeError(w, http.StatusInternalServerError, "failed to create user")
		}
		return
	}

	writeJSON(w, http.StatusCreated, userResponse{
		ID: u.ID, Name: u.Name, Username: u.Username, Email: u.Email,
		SystemRole: u.SystemRoleName, Status: u.Status,
	})
}

type loginRequest struct {
	Identifier string `json:"identifier"`
	Password   string `json:"password"`
	ProductID  string `json:"product_id,omitempty"`
}

type loginResponse struct {
	Token     string `json:"token"`
	ExpiresAt string `json:"expires_at"`
}

// Login godoc
// @Summary      Log in with username or email
// @Tags         auth
// @Accept       json
// @Produce      json
// @Param        request body loginRequest true "Login payload"
// @Success      200 {object} loginResponse
// @Failure      401 {object} map[string]string
// @Router       /auth/login [post]
func (h *AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	token, expiresAt, err := h.svc.Login(r.Context(), service.LoginInput{
		Identifier: req.Identifier,
		Password:   req.Password,
		IPAddress:  clientIP(r),
		UserAgent:  r.UserAgent(),
		ProductID:  firstNonEmpty(req.ProductID, r.Header.Get("X-Product-ID")),
	})
	if errors.Is(err, service.ErrProductRequired) {
		writeError(w, http.StatusBadRequest, "product_id is required")
		return
	}
	if err != nil {
		writeError(w, http.StatusUnauthorized, "invalid username/email or password")
		return
	}

	writeJSON(w, http.StatusOK, loginResponse{Token: token, ExpiresAt: expiresAt.Format(timeFormat)})
}

// Logout godoc
// @Summary      Revoke the current session's token
// @Description  Revokes only the bearer token used on THIS request — any other active sessions for the same user (e.g. logged in on a second device) are unaffected.
// @Tags         auth
// @Security     BearerAuth
// @Success      200 {object} map[string]bool
// @Failure      401 {object} map[string]string
// @Router       /auth/logout [post]
func (h *AuthHandler) Logout(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.ClaimsFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing session")
		return
	}
	if err := h.revocationRepo.Revoke(r.Context(), claims.JTI, claims.ExpiresAt.Time); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to revoke token")
		return
	}
	writeJSON(w, http.StatusOK, nil)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
