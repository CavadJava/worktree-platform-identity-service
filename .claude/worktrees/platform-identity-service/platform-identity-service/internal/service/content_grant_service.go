package service

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/google/uuid"

	"platform-identity-service/internal/models"
	"platform-identity-service/internal/repository"
	"platform-identity-service/internal/service/shopassign"
)

var ErrInvalidGrantPath = errors.New("invalid content path")

// MyAccess describes what the caller may read in a product's content.
type MyAccess struct {
	All   bool     `json:"all"`   // admins/superadmins: every path
	Paths []string `json:"paths"` // otherwise: granted paths
}

type ContentGrantService struct {
	grants  *repository.ContentGrantRepository
	subRepo *repository.SubscriptionRepository
}

func NewContentGrantService(grants *repository.ContentGrantRepository, subRepo *repository.SubscriptionRepository) *ContentGrantService {
	return &ContentGrantService{grants: grants, subRepo: subRepo}
}

func isAdminRole(role string) bool {
	return role == models.SystemRoleAdmin || role == models.SystemRoleSuperadmin
}

// subscribed reports whether userID has a subscription row with
// subscripted = true for productID.
func (s *ContentGrantService) subscribed(ctx context.Context, userID, productID string) (bool, error) {
	sub, err := s.subRepo.GetByUserAndProduct(ctx, userID, productID)
	if errors.Is(err, repository.ErrSubscriptionNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return sub.Subscripted, nil
}

// canManage: superadmin always; admin only if they hold a subscription row
// for the product (same rule as ProductService.canManage).
func (s *ContentGrantService) canManage(ctx context.Context, caller shopassign.Caller, productID string) error {
	if caller.SystemRole == models.SystemRoleSuperadmin {
		return nil
	}
	if caller.SystemRole != models.SystemRoleAdmin {
		return ErrForbidden
	}
	if _, err := uuid.Parse(caller.UserID); err != nil {
		return ErrForbidden
	}
	if _, err := s.subRepo.GetByUserAndProduct(ctx, caller.UserID, productID); err != nil {
		if errors.Is(err, repository.ErrSubscriptionNotFound) {
			return ErrForbidden
		}
		return err
	}
	return nil
}

// MyAccess: admins see everything; subscribers see their grants; anyone
// else gets ErrForbidden.
func (s *ContentGrantService) MyAccess(ctx context.Context, caller shopassign.Caller, productID string) (MyAccess, error) {
	if isAdminRole(caller.SystemRole) {
		return MyAccess{All: true, Paths: []string{}}, nil
	}
	ok, err := s.subscribed(ctx, caller.UserID, productID)
	if err != nil {
		return MyAccess{}, err
	}
	if !ok {
		return MyAccess{}, ErrForbidden
	}
	paths, err := s.grants.ListByUser(ctx, caller.UserID, productID)
	if err != nil {
		return MyAccess{}, err
	}
	return MyAccess{Paths: paths}, nil
}

// Allowed reports whether caller may read contentPath (a route path such as
// "java-algorithms/01-giris/02-x" or a non-content asset such as
// "search-index.json"). Used by the reverse proxy auth check.
func (s *ContentGrantService) Allowed(ctx context.Context, caller shopassign.Caller, productID, contentPath string) (bool, error) {
	if isAdminRole(caller.SystemRole) {
		return true, nil
	}
	ok, err := s.subscribed(ctx, caller.UserID, productID)
	if err != nil || !ok {
		return false, err
	}
	// Any subscriber may load the search index; it lists titles only and
	// the lesson bodies themselves are still checked per path.
	if contentPath == "search-index.json" {
		return true, nil
	}
	granted, err := s.grants.ListByUser(ctx, caller.UserID, productID)
	if err != nil {
		return false, err
	}
	for _, g := range granted {
		if contentPath == g || strings.HasPrefix(contentPath, g+"/") {
			return true, nil
		}
	}
	return false, nil
}

// Grant gives userID access to the given paths. Caller must be able to manage the product.
func (s *ContentGrantService) Grant(ctx context.Context, caller shopassign.Caller, productID, userID string, paths []string) error {
	if err := s.canManage(ctx, caller, productID); err != nil {
		return err
	}
	if _, err := uuid.Parse(userID); err != nil {
		return ErrInvalidGrantPath
	}
	clean := make([]string, 0, len(paths))
	for _, p := range paths {
		n, err := NormalizeGrantPath(p)
		if err != nil {
			return err
		}
		clean = append(clean, n)
	}
	if len(clean) == 0 {
		return ErrInvalidGrantPath
	}
	return s.grants.Add(ctx, userID, productID, clean, caller.UserID)
}

func (s *ContentGrantService) Revoke(ctx context.Context, caller shopassign.Caller, productID, userID, path string) error {
	if err := s.canManage(ctx, caller, productID); err != nil {
		return err
	}
	n, err := NormalizeGrantPath(path)
	if err != nil {
		return err
	}
	return s.grants.Remove(ctx, userID, productID, n)
}

func (s *ContentGrantService) ListForUser(ctx context.Context, caller shopassign.Caller, productID, userID string) ([]string, error) {
	if err := s.canManage(ctx, caller, productID); err != nil {
		return nil, err
	}
	if _, err := uuid.Parse(userID); err != nil {
		return nil, ErrInvalidGrantPath
	}
	return s.grants.ListByUser(ctx, userID, productID)
}

// NormalizeGrantPath turns "/content/x/y.md", "x/y/" or "x/y" into "x/y".
func NormalizeGrantPath(p string) (string, error) {
	n := strings.TrimSpace(p)
	n = strings.TrimPrefix(n, "/content/")
	n = strings.TrimPrefix(n, "/")
	n = strings.TrimSuffix(n, "/")
	n = strings.TrimSuffix(n, ".md")
	if n == "" || strings.Contains(n, "..") || strings.ContainsAny(n, "?#\\") {
		return "", ErrInvalidGrantPath
	}
	return n, nil
}

// ContentPathFromURI maps a request URI (as seen by the proxy) to the
// content path used for grants. Returns ok=false for URIs that are not
// protected content.
func ContentPathFromURI(uri string) (string, bool) {
	u, err := url.Parse(uri)
	if err != nil {
		return "", false
	}
	p := u.Path
	if p == "/search-index.json" {
		return "search-index.json", true
	}
	if !strings.HasPrefix(p, "/content/") {
		return "", false
	}
	n, err := NormalizeGrantPath(p)
	if err != nil {
		return "", false
	}
	return n, true
}
