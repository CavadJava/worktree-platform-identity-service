package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"platform-identity-service/internal/middleware"
	"platform-identity-service/internal/repository"
	"platform-identity-service/internal/service"
)

type ShopPortalHandler struct {
	svc *service.ShopPortalService
}

func NewShopPortalHandler(svc *service.ShopPortalService) *ShopPortalHandler {
	return &ShopPortalHandler{svc: svc}
}

type portalResponse struct {
	ShopID            string   `json:"shop_id"`
	Name              string   `json:"name"`
	ProductID         string   `json:"product_id"`
	Slug              string   `json:"slug"`
	Kind              string   `json:"kind"`
	LoginMethods      []string `json:"login_methods"`
	LoginURL          string   `json:"login_url"`
	MaxFailedAttempts int      `json:"max_failed_attempts"`
	LockMinutes       int      `json:"lock_minutes"`
}

func toPortalResponse(p *repository.ShopPortal) portalResponse {
	resp := portalResponse{ShopID: p.ShopID, Name: p.Name, ProductID: p.ProductID, Slug: p.Slug, Kind: p.Kind, LoginMethods: p.LoginMethods,
		MaxFailedAttempts: p.MaxFailedAttempts, LockMinutes: p.LockMinutes}
	if p.Slug != "" {
		resp.LoginURL = strings.TrimRight(p.SiteURL, "/") + "/m/" + p.Slug + "/giris"
	}
	return resp
}

type memberIdentifiersResponse struct {
	UserID   string `json:"user_id"`
	Name     string `json:"name"`
	Username string `json:"username"`
	TIN      string `json:"tin"`
	FIN      string `json:"fin"`
	Phone    string `json:"phone"`
}

func writePortalError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrForbidden):
		writeError(w, http.StatusForbidden, "not permitted to manage this shop")
	case errors.Is(err, repository.ErrPortalNotFound), errors.Is(err, repository.ErrMembershipNotFound):
		writeError(w, http.StatusNotFound, "not found")
	case errors.Is(err, repository.ErrSlugTaken), errors.Is(err, service.ErrIdentifierConflict):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, service.ErrInvalidPortalInput):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, service.ErrInvalidCredentials):
		writeError(w, http.StatusUnauthorized, "identifikator və ya şifrə yanlışdır")
	case errors.Is(err, service.ErrPortalLoginBlocked):
		mins := 1
		var le *service.PortalLockedError
		if errors.As(err, &le) {
			mins = int(math.Ceil(le.Remaining.Minutes()))
		}
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("çox sayda yanlış cəhd, %d dəqiqə sonra yenidən yoxlayın", mins))
	default:
		writeError(w, http.StatusInternalServerError, "portal request failed")
	}
}

// GetPublic godoc
// @Summary      Public sub-store info for its login page
// @Tags         portal
// @Param        slug path string true "Shop slug"
// @Success      200 {object} portalResponse
// @Router       /portal/{slug} [get]
func (h *ShopPortalHandler) GetPublic(w http.ResponseWriter, r *http.Request) {
	p, err := h.svc.GetPublic(r.Context(), chi.URLParam(r, "slug"))
	if err != nil {
		writePortalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toPortalResponse(p))
}

type portalLoginRequest struct {
	Method     string `json:"method"`
	Identifier string `json:"identifier"`
	Password   string `json:"password"`
}

type portalLoginResponse struct {
	Token     string `json:"token"`
	ExpiresAt string `json:"expires_at"`
	ShopID    string `json:"shop_id"`
	ProductID string `json:"product_id"`
}

// Login godoc
// @Summary      Log into a sub-store with one of its allowed identifiers
// @Tags         portal
// @Param        slug path string true "Shop slug"
// @Param        body body portalLoginRequest true "method: tin|username|fin|phone"
// @Success      200 {object} portalLoginResponse
// @Failure      401 {object} map[string]string
// @Failure      429 {object} map[string]string
// @Router       /portal/{slug}/login [post]
func (h *ShopPortalHandler) Login(w http.ResponseWriter, r *http.Request) {
	var req portalLoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	token, exp, p, err := h.svc.Login(r.Context(), service.PortalLoginInput{
		Slug: chi.URLParam(r, "slug"), Method: req.Method, Identifier: req.Identifier, Password: req.Password,
		IPAddress: clientIP(r), UserAgent: r.UserAgent(),
	})
	if err != nil {
		writePortalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, portalLoginResponse{Token: token, ExpiresAt: exp.Format(timeFormat), ShopID: p.ShopID, ProductID: p.ProductID})
}

// Get godoc
// @Summary      Sub-store portal settings and members' login identifiers
// @Tags         portal
// @Security     BearerAuth
// @Param        id path string true "Shop ID"
// @Router       /shops/{id}/portal [get]
func (h *ShopPortalHandler) Get(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	p, members, err := h.svc.Get(r.Context(), caller, chi.URLParam(r, "id"))
	if err != nil {
		writePortalError(w, err)
		return
	}
	resp := struct {
		portalResponse
		Members []memberIdentifiersResponse `json:"members"`
	}{portalResponse: toPortalResponse(p), Members: make([]memberIdentifiersResponse, len(members))}
	for i, m := range members {
		resp.Members[i] = memberIdentifiersResponse{UserID: m.UserID, Name: m.Name, Username: m.Username, TIN: m.TIN, FIN: m.FIN, Phone: m.Phone}
	}
	writeJSON(w, http.StatusOK, resp)
}

type portalUpdateRequest struct {
	ProductID         string   `json:"product_id"`
	Slug              string   `json:"slug"`
	Kind              string   `json:"kind"`
	LoginMethods      []string `json:"login_methods"`
	MaxFailedAttempts *int     `json:"max_failed_attempts"`
	LockMinutes       *int     `json:"lock_minutes"`
}

// Update godoc
// @Summary      Set sub-store product/slug/kind (superadmin) and login methods (superadmin or shop-admin)
// @Tags         portal
// @Security     BearerAuth
// @Param        id path string true "Shop ID"
// @Param        body body portalUpdateRequest true "Portal settings"
// @Success      200 {object} portalResponse
// @Router       /shops/{id}/portal [post]
func (h *ShopPortalHandler) Update(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req portalUpdateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	p, err := h.svc.Update(r.Context(), caller, chi.URLParam(r, "id"), service.PortalUpdate{
		ProductID: strings.TrimSpace(req.ProductID), Slug: req.Slug, Kind: req.Kind, LoginMethods: req.LoginMethods,
		MaxFailedAttempts: req.MaxFailedAttempts, LockMinutes: req.LockMinutes,
	})
	if err != nil {
		writePortalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toPortalResponse(p))
}

type memberIdentifiersRequest struct {
	TIN   string `json:"tin"`
	FIN   string `json:"fin"`
	Phone string `json:"phone"`
}

// SetMemberIdentifiers godoc
// @Summary      Set a shop member's TIN / FIN / phone (portal login identifiers)
// @Tags         portal
// @Security     BearerAuth
// @Param        id path string true "Shop ID"
// @Param        userId path string true "User ID"
// @Param        body body memberIdentifiersRequest true "Empty string clears"
// @Router       /shops/{id}/members/{userId}/identifiers [post]
func (h *ShopPortalHandler) SetMemberIdentifiers(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req memberIdentifiersRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := h.svc.SetMemberIdentifiers(r.Context(), caller, chi.URLParam(r, "id"), chi.URLParam(r, "userId"), req.TIN, req.FIN, req.Phone); err != nil {
		writePortalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
