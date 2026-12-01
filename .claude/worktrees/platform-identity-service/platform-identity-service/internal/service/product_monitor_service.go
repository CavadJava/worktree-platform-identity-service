package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"platform-identity-service/internal/repository"
	"platform-identity-service/internal/service/shopassign"
)

var ErrInvalidMonitorInput = errors.New("invalid monitoring input")

type ProductMonitorService struct {
	repo       *repository.ProductMonitorRepository
	productSvc *ProductService
	client     *http.Client
}

func NewProductMonitorService(repo *repository.ProductMonitorRepository, productSvc *ProductService) *ProductMonitorService {
	return &ProductMonitorService{
		repo:       repo,
		productSvc: productSvc,
		client:     &http.Client{Timeout: 8 * time.Second},
	}
}

type ProductOverview struct {
	Config     repository.ProductMonitorConfig
	Stats      repository.ProductStats
	Daily      []repository.DailyCount
	Uptime24h  *float64
	Uptime7d   *float64
	LastHealth *repository.HealthCheck
}

func (s *ProductMonitorService) Overview(ctx context.Context, caller shopassign.Caller, productID string) (*ProductOverview, error) {
	if err := s.productSvc.CanManage(ctx, caller, productID); err != nil {
		return nil, err
	}
	cfg, err := s.repo.GetConfig(ctx, productID)
	if err != nil {
		return nil, err
	}
	stats, err := s.repo.Stats(ctx, productID)
	if err != nil {
		return nil, err
	}
	daily, err := s.repo.DailyActivity(ctx, productID, 30)
	if err != nil {
		return nil, err
	}
	up24, err := s.repo.Uptime(ctx, productID, 24*time.Hour)
	if err != nil {
		return nil, err
	}
	up7, err := s.repo.Uptime(ctx, productID, 7*24*time.Hour)
	if err != nil {
		return nil, err
	}
	o := &ProductOverview{Config: *cfg, Stats: *stats, Daily: daily, Uptime24h: up24, Uptime7d: up7}
	if last, err := s.repo.ListHealthChecks(ctx, productID, 1); err == nil && len(last) > 0 {
		o.LastHealth = &last[0]
	}
	return o, nil
}

func (s *ProductMonitorService) Activity(ctx context.Context, caller shopassign.Caller, productID string, limit int) ([]repository.ProductActivity, error) {
	if err := s.productSvc.CanManage(ctx, caller, productID); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	return s.repo.ListActivity(ctx, productID, limit)
}

func (s *ProductMonitorService) HealthHistory(ctx context.Context, caller shopassign.Caller, productID string, limit int) ([]repository.HealthCheck, error) {
	if err := s.productSvc.CanManage(ctx, caller, productID); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 1000 {
		limit = 288
	}
	return s.repo.ListHealthChecks(ctx, productID, limit)
}

func validURL(raw string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%w: invalid url %q", ErrInvalidMonitorInput, raw)
	}
	return nil
}

func (s *ProductMonitorService) SetConfig(ctx context.Context, caller shopassign.Caller, productID, siteURL, healthURL string, autoSubscribe *bool) error {
	if err := s.productSvc.CanManage(ctx, caller, productID); err != nil {
		return err
	}
	siteURL, healthURL = strings.TrimSpace(siteURL), strings.TrimSpace(healthURL)
	if err := validURL(siteURL); err != nil {
		return err
	}
	if err := validURL(healthURL); err != nil {
		return err
	}
	return s.repo.SetConfig(ctx, productID, siteURL, healthURL, autoSubscribe)
}

// CheckNow pings the product immediately, stores and returns the result.
func (s *ProductMonitorService) CheckNow(ctx context.Context, caller shopassign.Caller, productID string) (*repository.HealthCheck, error) {
	if err := s.productSvc.CanManage(ctx, caller, productID); err != nil {
		return nil, err
	}
	cfg, err := s.repo.GetConfig(ctx, productID)
	if err != nil {
		return nil, err
	}
	target := targetURL(*cfg)
	if target == "" {
		return nil, fmt.Errorf("%w: product has no site/health url", ErrInvalidMonitorInput)
	}
	h := s.ping(ctx, target)
	if err := s.repo.InsertHealthCheck(ctx, productID, h); err != nil {
		return nil, err
	}
	return &h, nil
}

// RecordActivity is best-effort: failures are logged, never surfaced.
func (s *ProductMonitorService) RecordActivity(ctx context.Context, productID, userID, event, ip, ua string) {
	if err := s.repo.RecordActivity(ctx, productID, userID, event, ip, ua); err != nil {
		log.Printf("[ProductMonitor] record activity %s/%s: %v", productID, userID, err)
	}
}

func targetURL(c repository.ProductMonitorConfig) string {
	if c.HealthURL != "" {
		return c.HealthURL
	}
	return c.SiteURL
}

func (s *ProductMonitorService) ping(ctx context.Context, target string) repository.HealthCheck {
	h := repository.HealthCheck{URL: target, CheckedAt: time.Now().UTC()}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		h.Error = err.Error()
		return h
	}
	req.Header.Set("User-Agent", "teslahubs-identity-monitor/1.0")
	start := time.Now()
	resp, err := s.client.Do(req)
	h.LatencyMS = int(time.Since(start).Milliseconds())
	if err != nil {
		h.Error = err.Error()
		return h
	}
	resp.Body.Close()
	h.StatusCode = resp.StatusCode
	h.Up = resp.StatusCode < 500
	if !h.Up {
		h.Error = resp.Status
	}
	return h
}

// StartChecker pings every product that has a URL on the given interval
// until ctx is cancelled, and prunes history older than 7 days.
func (s *ProductMonitorService) StartChecker(ctx context.Context, interval time.Duration) {
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			s.checkAll(ctx)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (s *ProductMonitorService) checkAll(ctx context.Context) {
	configs, err := s.repo.ListConfigs(ctx)
	if err != nil {
		log.Printf("[ProductMonitor] list configs: %v", err)
		return
	}
	for _, c := range configs {
		target := targetURL(c)
		if target == "" {
			continue
		}
		h := s.ping(ctx, target)
		if err := s.repo.InsertHealthCheck(ctx, c.ProductID, h); err != nil {
			log.Printf("[ProductMonitor] insert check %s: %v", c.ProductID, err)
		}
	}
	if err := s.repo.PruneHealthChecks(ctx, 7*24*time.Hour); err != nil {
		log.Printf("[ProductMonitor] prune: %v", err)
	}
}
