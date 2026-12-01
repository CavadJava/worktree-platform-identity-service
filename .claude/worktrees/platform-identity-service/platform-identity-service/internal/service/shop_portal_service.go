package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"platform-identity-service/internal/auth"
	"platform-identity-service/internal/models"
	"platform-identity-service/internal/repository"
	"platform-identity-service/internal/service/shopassign"
)

var (
	ErrInvalidPortalInput = errors.New("invalid portal input")
	ErrPortalLoginBlocked = errors.New("too many failed attempts, try again later")
	ErrIdentifierConflict = errors.New("another member of this shop already uses this identifier")
)

var (
	AllowedLoginMethods = []string{"tin", "username", "fin", "phone"}
	slugRe              = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{2,40}$`)
	tinRe               = regexp.MustCompile(`^\d{10}$`)
	finRe               = regexp.MustCompile(`^[A-Z0-9]{7}$`)
	nonDigitRe          = regexp.MustCompile(`\D`)
)

// NormalizeIdentifier brings user input into the same form the repository
// compares against (see identifierExpr).
func NormalizeIdentifier(method, value string) string {
	value = strings.TrimSpace(value)
	switch method {
	case "username":
		return strings.ToLower(value)
	case "fin":
		return strings.ToUpper(value)
	case "tin":
		return nonDigitRe.ReplaceAllString(value, "")
	case "phone":
		d := nonDigitRe.ReplaceAllString(value, "")
		if len(d) > 9 {
			d = d[len(d)-9:]
		}
		return d
	}
	return ""
}

type ShopPortalService struct {
	repo          *repository.ShopPortalRepository
	userRepo      *repository.UserRepository
	productRepo   *repository.ProductRepository
	subRepo       *repository.SubscriptionRepository
	authSvc       *AuthService
	membershipSvc *ShopMembershipService

	mu       sync.Mutex
	failures map[string][]time.Time
}

func NewShopPortalService(repo *repository.ShopPortalRepository, userRepo *repository.UserRepository, productRepo *repository.ProductRepository, subRepo *repository.SubscriptionRepository, authSvc *AuthService, membershipSvc *ShopMembershipService) *ShopPortalService {
	return &ShopPortalService{
		repo: repo, userRepo: userRepo, productRepo: productRepo, subRepo: subRepo, authSvc: authSvc, membershipSvc: membershipSvc,
		failures: map[string][]time.Time{},
	}
}

// GetPublic is the unauthenticated lookup the sub-store login page uses.
func (s *ShopPortalService) GetPublic(ctx context.Context, slug string) (*repository.ShopPortal, error) {
	p, err := s.repo.GetBySlug(ctx, strings.ToLower(strings.TrimSpace(slug)))
	if err != nil {
		return nil, err
	}
	if len(p.LoginMethods) == 0 {
		return nil, repository.ErrPortalNotFound
	}
	return p, nil
}

// PortalLockedError carries how long the caller must wait.
type PortalLockedError struct{ Remaining time.Duration }

func (e *PortalLockedError) Error() string { return ErrPortalLoginBlocked.Error() }
func (e *PortalLockedError) Unwrap() error { return ErrPortalLoginBlocked }

// lockedFor reports the remaining lock time for key under p's own limits
// (0 = not locked). Old failures outside the window are dropped.
func (s *ShopPortalService) lockedFor(key string, p *repository.ShopPortal) time.Duration {
	if p.MaxFailedAttempts <= 0 {
		return 0
	}
	window := time.Duration(p.LockMinutes) * time.Minute
	s.mu.Lock()
	defer s.mu.Unlock()
	cutoff := time.Now().Add(-window)
	kept := s.failures[key][:0]
	for _, t := range s.failures[key] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	s.failures[key] = kept
	if len(kept) < p.MaxFailedAttempts {
		return 0
	}
	// Locked until lock_minutes after the attempt that hit the limit.
	return time.Until(kept[len(kept)-p.MaxFailedAttempts].Add(window))
}

func (s *ShopPortalService) fail(key string) {
	s.mu.Lock()
	s.failures[key] = append(s.failures[key], time.Now())
	s.mu.Unlock()
}

func (s *ShopPortalService) clear(key string) {
	s.mu.Lock()
	delete(s.failures, key)
	s.mu.Unlock()
}

type PortalLoginInput struct {
	Slug, Method, Identifier, Password, IPAddress, UserAgent string
}

// Login authenticates a member of the sub-store identified by slug, using
// one of the identifier types the store allows. Every failure mode returns
// ErrInvalidCredentials so the response doesn't reveal which part was wrong.
func (s *ShopPortalService) Login(ctx context.Context, in PortalLoginInput) (string, time.Time, *repository.ShopPortal, error) {
	p, err := s.GetPublic(ctx, in.Slug)
	if err != nil {
		return "", time.Time{}, nil, err
	}
	// Lock is per sub-store + identifier (the account being guessed at),
	// with the limits configured on that sub-store.
	key := p.ShopID + "|" + in.Method + "|" + NormalizeIdentifier(in.Method, in.Identifier)
	if rem := s.lockedFor(key, p); rem > 0 {
		return "", time.Time{}, nil, &PortalLockedError{Remaining: rem}
	}
	allowed := false
	for _, m := range p.LoginMethods {
		allowed = allowed || m == in.Method
	}
	value := NormalizeIdentifier(in.Method, in.Identifier)
	if !allowed || value == "" || in.Password == "" {
		s.fail(key)
		return "", time.Time{}, nil, ErrInvalidCredentials
	}
	ids, err := s.repo.FindMemberIDs(ctx, p.ShopID, in.Method, value)
	if err != nil {
		return "", time.Time{}, nil, err
	}
	if len(ids) != 1 {
		s.fail(key)
		return "", time.Time{}, nil, ErrInvalidCredentials
	}
	u, err := s.userRepo.GetByID(ctx, ids[0])
	if err != nil {
		return "", time.Time{}, nil, err
	}
	if !auth.CheckPassword(u.PasswordHash, in.Password) || u.Status != models.UserStatusActive {
		s.fail(key)
		return "", time.Time{}, nil, ErrInvalidCredentials
	}
	// Membership of a product's sub-store grants that product: create the
	// subscription on first portal login. An existing row is left alone, so
	// an admin who switched it off keeps the member locked out.
	if p.ProductID != "" {
		_, err := s.subRepo.GetByUserAndProduct(ctx, u.ID, p.ProductID)
		if errors.Is(err, repository.ErrSubscriptionNotFound) {
			now := time.Now().UTC()
			err = s.subRepo.Upsert(ctx, &models.Subscription{
				ID: uuid.NewString(), UserID: u.ID, ProductID: p.ProductID,
				Subscripted: true, Renewed: true, Notes: "sub-mağaza: " + p.Name,
				CreatedAt: now, UpdatedAt: now,
			})
		}
		if err != nil {
			return "", time.Time{}, nil, err
		}
	}
	s.clear(key)
	token, exp, err := s.authSvc.IssueToken(ctx, u, p.ProductID, in.IPAddress, in.UserAgent)
	return token, exp, p, err
}

func (s *ShopPortalService) Get(ctx context.Context, caller shopassign.Caller, shopID string) (*repository.ShopPortal, []repository.MemberIdentifiers, error) {
	if err := s.membershipSvc.authorizeView(ctx, caller, shopID); err != nil {
		return nil, nil, err
	}
	p, err := s.repo.GetByShopID(ctx, shopID)
	if err != nil {
		return nil, nil, err
	}
	members, err := s.repo.ListMemberIdentifiers(ctx, shopID)
	return p, members, err
}

type PortalUpdate struct {
	ProductID         string
	Slug              string
	Kind              string
	LoginMethods      []string
	MaxFailedAttempts *int
	LockMinutes       *int
}

// Update: a superadmin may change everything; the shop's own shop-admin may
// only change which login methods are allowed (product/slug/kind stay).
func (s *ShopPortalService) Update(ctx context.Context, caller shopassign.Caller, shopID string, in PortalUpdate) (*repository.ShopPortal, error) {
	if err := s.membershipSvc.authorize(ctx, caller, shopID); err != nil {
		return nil, err
	}
	cur, err := s.repo.GetByShopID(ctx, shopID)
	if err != nil {
		return nil, err
	}
	methods := []string{}
	seen := map[string]bool{}
	for _, m := range in.LoginMethods {
		ok := false
		for _, a := range AllowedLoginMethods {
			ok = ok || a == m
		}
		if !ok {
			return nil, fmt.Errorf("%w: unknown login method %q", ErrInvalidPortalInput, m)
		}
		if !seen[m] {
			seen[m] = true
			methods = append(methods, m)
		}
	}
	next := *cur
	next.LoginMethods = methods
	if caller.SystemRole == models.SystemRoleSuperadmin {
		next.Slug = strings.ToLower(strings.TrimSpace(in.Slug))
		next.Kind = in.Kind
		next.ProductID = in.ProductID
		if next.Slug != "" && !slugRe.MatchString(next.Slug) {
			return nil, fmt.Errorf("%w: slug must be 3-41 chars of a-z, 0-9, '-'", ErrInvalidPortalInput)
		}
		if next.Kind != "" && next.Kind != "diler" && next.Kind != "magaza" {
			return nil, fmt.Errorf("%w: kind must be 'diler' or 'magaza'", ErrInvalidPortalInput)
		}
		if in.MaxFailedAttempts != nil {
			if *in.MaxFailedAttempts < 0 || *in.MaxFailedAttempts > 100 {
				return nil, fmt.Errorf("%w: cəhd sayı 0-100 olmalıdır (0 = blok yoxdur)", ErrInvalidPortalInput)
			}
			next.MaxFailedAttempts = *in.MaxFailedAttempts
		}
		if in.LockMinutes != nil {
			if *in.LockMinutes < 1 || *in.LockMinutes > 1440 {
				return nil, fmt.Errorf("%w: blok müddəti 1-1440 dəqiqə olmalıdır", ErrInvalidPortalInput)
			}
			next.LockMinutes = *in.LockMinutes
		}
		if next.ProductID != "" {
			if _, err := s.productRepo.GetByID(ctx, next.ProductID); err != nil {
				return nil, fmt.Errorf("%w: product not found", ErrInvalidPortalInput)
			}
		}
	}
	if next.Slug != "" && len(next.LoginMethods) == 0 {
		return nil, fmt.Errorf("%w: choose at least one login method", ErrInvalidPortalInput)
	}
	if err := s.repo.Update(ctx, next); err != nil {
		return nil, err
	}
	return s.repo.GetByShopID(ctx, shopID)
}

// SetMemberIdentifiers sets a member's TIN/FIN/phone, validating format and
// that no other member of the same shop already uses the same value (which
// would make portal login ambiguous).
func (s *ShopPortalService) SetMemberIdentifiers(ctx context.Context, caller shopassign.Caller, shopID, userID, tin, fin, phone string) error {
	if err := s.membershipSvc.authorize(ctx, caller, shopID); err != nil {
		return err
	}
	members, err := s.repo.ListMemberIdentifiers(ctx, shopID)
	if err != nil {
		return err
	}
	isMember := false
	for _, m := range members {
		isMember = isMember || m.UserID == userID
	}
	if !isMember {
		return repository.ErrMembershipNotFound
	}
	tin = NormalizeIdentifier("tin", tin)
	fin = NormalizeIdentifier("fin", fin)
	phone = strings.TrimSpace(phone)
	if tin != "" && !tinRe.MatchString(tin) {
		return fmt.Errorf("%w: VÖEN 10 rəqəm olmalıdır", ErrInvalidPortalInput)
	}
	if fin != "" && !finRe.MatchString(fin) {
		return fmt.Errorf("%w: FİN 7 simvol (hərf/rəqəm) olmalıdır", ErrInvalidPortalInput)
	}
	if phone != "" && len(NormalizeIdentifier("phone", phone)) < 9 {
		return fmt.Errorf("%w: telefon ən azı 9 rəqəm olmalıdır", ErrInvalidPortalInput)
	}
	for _, m := range members {
		if m.UserID == userID {
			continue
		}
		if (tin != "" && m.TIN == tin) || (fin != "" && strings.ToUpper(m.FIN) == fin) ||
			(phone != "" && NormalizeIdentifier("phone", m.Phone) == NormalizeIdentifier("phone", phone)) {
			return ErrIdentifierConflict
		}
	}
	return s.repo.SetIdentifiers(ctx, userID, tin, fin, phone)
}
