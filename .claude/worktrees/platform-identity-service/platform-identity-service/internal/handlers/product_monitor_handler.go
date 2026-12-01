package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"platform-identity-service/internal/middleware"
	"platform-identity-service/internal/repository"
	"platform-identity-service/internal/service"
)

type ProductMonitorHandler struct {
	svc *service.ProductMonitorService
}

func NewProductMonitorHandler(svc *service.ProductMonitorService) *ProductMonitorHandler {
	return &ProductMonitorHandler{svc: svc}
}

type healthCheckResponse struct {
	URL        string `json:"url"`
	Up         bool   `json:"up"`
	StatusCode int    `json:"status_code"`
	LatencyMS  int    `json:"latency_ms"`
	Error      string `json:"error"`
	CheckedAt  string `json:"checked_at"`
}

func toHealthResponse(h repository.HealthCheck) healthCheckResponse {
	return healthCheckResponse{
		URL: h.URL, Up: h.Up, StatusCode: h.StatusCode, LatencyMS: h.LatencyMS,
		Error: h.Error, CheckedAt: h.CheckedAt.Format(timeFormat),
	}
}

type dailyResponse struct {
	Day         string `json:"day"`
	Events      int    `json:"events"`
	UniqueUsers int    `json:"unique_users"`
}

type overviewResponse struct {
	ProductID string `json:"product_id"`
	Name      string `json:"name"`
	SiteURL   string `json:"site_url"`
	HealthURL string `json:"health_url"`
	// AutoSubscribeExisting: existing accounts may log in and are
	// subscribed automatically on first login.
	AutoSubscribeExisting bool `json:"auto_subscribe_existing"`
	Stats                 struct {
		TotalSubscribers   int     `json:"total_subscribers"`
		ActiveSubscribers  int     `json:"active_subscribers"`
		RenewedSubscribers int     `json:"renewed_subscribers"`
		NewSubscribers7d   int     `json:"new_subscribers_7d"`
		NewSubscribers30d  int     `json:"new_subscribers_30d"`
		Events24h          int     `json:"events_24h"`
		UniqueUsers24h     int     `json:"unique_users_24h"`
		UniqueUsers7d      int     `json:"unique_users_7d"`
		UniqueUsers30d     int     `json:"unique_users_30d"`
		LastActivityAt     *string `json:"last_activity_at"`
	} `json:"stats"`
	Daily      []dailyResponse      `json:"daily"`
	Uptime24h  *float64             `json:"uptime_24h"`
	Uptime7d   *float64             `json:"uptime_7d"`
	LastHealth *healthCheckResponse `json:"last_health"`
}

type activityResponse struct {
	ID        int64  `json:"id"`
	UserID    string `json:"user_id"`
	Name      string `json:"name"`
	Username  string `json:"username"`
	Event     string `json:"event"`
	IPAddress string `json:"ip_address"`
	UserAgent string `json:"user_agent"`
	CreatedAt string `json:"created_at"`
}

type monitorConfigRequest struct {
	SiteURL   string `json:"site_url"`
	HealthURL string `json:"health_url"`
	// nil = leave unchanged
	AutoSubscribeExisting *bool `json:"auto_subscribe_existing,omitempty"`
}

func (h *ProductMonitorHandler) writeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrForbidden):
		writeError(w, http.StatusForbidden, "not permitted to manage this product")
	case errors.Is(err, repository.ErrProductNotFound):
		writeError(w, http.StatusNotFound, "product not found")
	case errors.Is(err, service.ErrInvalidMonitorInput):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "monitoring request failed")
	}
}

func limitParam(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	return n
}

// Overview godoc
// @Summary      Product monitoring overview (stats, daily activity, uptime)
// @Tags         monitoring
// @Security     BearerAuth
// @Param        id path string true "Product ID"
// @Success      200 {object} overviewResponse
// @Router       /products/{id}/monitor [get]
func (h *ProductMonitorHandler) Overview(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	o, err := h.svc.Overview(r.Context(), caller, chi.URLParam(r, "id"))
	if err != nil {
		h.writeErr(w, err)
		return
	}
	var resp overviewResponse
	resp.ProductID, resp.Name = o.Config.ProductID, o.Config.Name
	resp.SiteURL, resp.HealthURL = o.Config.SiteURL, o.Config.HealthURL
	resp.AutoSubscribeExisting = o.Config.AutoSubscribeExisting
	s := o.Stats
	resp.Stats.TotalSubscribers = s.TotalSubscribers
	resp.Stats.ActiveSubscribers = s.ActiveSubscribers
	resp.Stats.RenewedSubscribers = s.RenewedSubscribers
	resp.Stats.NewSubscribers7d = s.NewSubscribers7d
	resp.Stats.NewSubscribers30d = s.NewSubscribers30d
	resp.Stats.Events24h = s.Events24h
	resp.Stats.UniqueUsers24h = s.UniqueUsers24h
	resp.Stats.UniqueUsers7d = s.UniqueUsers7d
	resp.Stats.UniqueUsers30d = s.UniqueUsers30d
	if s.LastActivityAt != nil {
		t := s.LastActivityAt.Format(timeFormat)
		resp.Stats.LastActivityAt = &t
	}
	resp.Daily = make([]dailyResponse, len(o.Daily))
	for i, d := range o.Daily {
		resp.Daily[i] = dailyResponse{Day: d.Day.Format("2006-01-02"), Events: d.Events, UniqueUsers: d.UniqueUsers}
	}
	resp.Uptime24h, resp.Uptime7d = o.Uptime24h, o.Uptime7d
	if o.LastHealth != nil {
		lh := toHealthResponse(*o.LastHealth)
		resp.LastHealth = &lh
	}
	writeJSON(w, http.StatusOK, resp)
}

// Activity godoc
// @Summary      Recent usage events for a product
// @Tags         monitoring
// @Security     BearerAuth
// @Param        id path string true "Product ID"
// @Param        limit query int false "Max rows (default 100)"
// @Success      200 {array} activityResponse
// @Router       /products/{id}/monitor/activity [get]
func (h *ProductMonitorHandler) Activity(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	items, err := h.svc.Activity(r.Context(), caller, chi.URLParam(r, "id"), limitParam(r))
	if err != nil {
		h.writeErr(w, err)
		return
	}
	resp := make([]activityResponse, len(items))
	for i, a := range items {
		resp[i] = activityResponse{
			ID: a.ID, UserID: a.UserID, Name: a.UserName, Username: a.UserUsername, Event: a.Event,
			IPAddress: a.IPAddress, UserAgent: a.UserAgent, CreatedAt: a.CreatedAt.Format(timeFormat),
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// HealthHistory godoc
// @Summary      Uptime check history for a product (newest first)
// @Tags         monitoring
// @Security     BearerAuth
// @Param        id path string true "Product ID"
// @Param        limit query int false "Max rows (default 288)"
// @Success      200 {array} healthCheckResponse
// @Router       /products/{id}/monitor/health [get]
func (h *ProductMonitorHandler) HealthHistory(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	items, err := h.svc.HealthHistory(r.Context(), caller, chi.URLParam(r, "id"), limitParam(r))
	if err != nil {
		h.writeErr(w, err)
		return
	}
	resp := make([]healthCheckResponse, len(items))
	for i, c := range items {
		resp[i] = toHealthResponse(c)
	}
	writeJSON(w, http.StatusOK, resp)
}

// CheckNow godoc
// @Summary      Ping the product now and store the result
// @Tags         monitoring
// @Security     BearerAuth
// @Param        id path string true "Product ID"
// @Success      200 {object} healthCheckResponse
// @Router       /products/{id}/monitor/check [post]
func (h *ProductMonitorHandler) CheckNow(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	res, err := h.svc.CheckNow(r.Context(), caller, chi.URLParam(r, "id"))
	if err != nil {
		h.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toHealthResponse(*res))
}

// SetConfig godoc
// @Summary      Set a product's site URL and health-check URL
// @Tags         monitoring
// @Security     BearerAuth
// @Param        id path string true "Product ID"
// @Param        body body monitorConfigRequest true "URLs (empty clears)"
// @Success      200 {object} map[string]bool
// @Router       /products/{id}/monitor/config [post]
func (h *ProductMonitorHandler) SetConfig(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req monitorConfigRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := h.svc.SetConfig(r.Context(), caller, chi.URLParam(r, "id"), req.SiteURL, req.HealthURL, req.AutoSubscribeExisting); err != nil {
		h.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// Track wraps a product-scoped handler (route param "id") so that every
// successful (2xx) call by an authenticated user is recorded as a usage
// event for that product. Recording is throttled in the repository.
func (h *ProductMonitorHandler) Track(event string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next(rec, r)
		if rec.status < 200 || rec.status >= 300 {
			return
		}
		caller, ok := middleware.CallerFromContext(r.Context())
		if !ok || caller.UserID == "" {
			return
		}
		h.svc.RecordActivity(r.Context(), chi.URLParam(r, "id"), caller.UserID, event, clientIP(r), r.UserAgent())
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}
