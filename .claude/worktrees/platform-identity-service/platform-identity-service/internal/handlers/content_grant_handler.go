package handlers

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"platform-identity-service/internal/middleware"
	"platform-identity-service/internal/service"
)

type ContentGrantHandler struct {
	svc *service.ContentGrantService
}

func NewContentGrantHandler(svc *service.ContentGrantService) *ContentGrantHandler {
	return &ContentGrantHandler{svc: svc}
}

func writeGrantError(w http.ResponseWriter, err error, fallback string) {
	switch {
	case errors.Is(err, service.ErrForbidden):
		writeError(w, http.StatusForbidden, "not permitted")
	case errors.Is(err, service.ErrInvalidGrantPath):
		writeError(w, http.StatusBadRequest, "invalid path or user id")
	default:
		writeError(w, http.StatusInternalServerError, fallback)
	}
}

// MyAccess godoc
// @Summary      What the caller may read in this product's content
// @Tags         content-grants
// @Security     BearerAuth
// @Router       /products/{id}/grants/me [get]
func (h *ContentGrantHandler) MyAccess(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	access, err := h.svc.MyAccess(r.Context(), caller, chi.URLParam(r, "id"))
	if err != nil {
		writeGrantError(w, err, "failed to load access")
		return
	}
	writeJSON(w, http.StatusOK, access)
}

// Check is called by the reverse proxy (Caddy forward_auth) before serving
// protected content. The original URI arrives in X-Forwarded-Uri. 200 means
// allowed; anything else denies the request.
func (h *ContentGrantHandler) Check(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	path, protected := service.ContentPathFromURI(r.Header.Get("X-Forwarded-Uri"))
	if !protected {
		writeError(w, http.StatusForbidden, "not permitted")
		return
	}
	allowed, err := h.svc.Allowed(r.Context(), caller, chi.URLParam(r, "id"), path)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to check access")
		return
	}
	if !allowed {
		writeError(w, http.StatusForbidden, "not permitted")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"allowed": true})
}

// ListForUser godoc
// @Summary      Granted paths of one user (admin)
// @Tags         content-grants
// @Security     BearerAuth
// @Router       /products/{id}/grants [get]
func (h *ContentGrantHandler) ListForUser(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	paths, err := h.svc.ListForUser(r.Context(), caller, chi.URLParam(r, "id"), r.URL.Query().Get("user_id"))
	if err != nil {
		writeGrantError(w, err, "failed to list grants")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"paths": paths})
}

type grantRequest struct {
	UserID string   `json:"user_id"`
	Paths  []string `json:"paths"`
}

// Grant godoc
// @Summary      Grant a user access to content paths (admin)
// @Tags         content-grants
// @Security     BearerAuth
// @Router       /products/{id}/grants [post]
func (h *ContentGrantHandler) Grant(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req grantRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := h.svc.Grant(r.Context(), caller, chi.URLParam(r, "id"), req.UserID, req.Paths); err != nil {
		writeGrantError(w, err, "failed to grant access")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type revokeRequest struct {
	UserID string `json:"user_id"`
	Path   string `json:"path"`
}

// Revoke godoc
// @Summary      Revoke one granted path from a user (admin)
// @Tags         content-grants
// @Security     BearerAuth
// @Router       /products/{id}/grants/revoke [post]
func (h *ContentGrantHandler) Revoke(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req revokeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := h.svc.Revoke(r.Context(), caller, chi.URLParam(r, "id"), req.UserID, req.Path); err != nil {
		writeGrantError(w, err, "failed to revoke access")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
