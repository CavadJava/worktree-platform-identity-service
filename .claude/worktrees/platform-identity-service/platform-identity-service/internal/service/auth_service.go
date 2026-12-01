package service

import (
	"context"
	"errors"
	"log"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"

	"platform-identity-service/internal/auth"
	"platform-identity-service/internal/models"
	"platform-identity-service/internal/repository"
)

const systemRoleIDUser int16 = 3

var (
	ErrUserNotFound       = repository.ErrUserNotFound
	ErrUsernameTaken      = repository.ErrUsernameTaken
	ErrEmailTaken         = repository.ErrEmailTaken
	ErrInvalidCredentials = errors.New("invalid username/email or password")
)

type AuthService struct {
	userRepo    *repository.UserRepository
	jwt         *auth.JWTManager
	sessionRepo *repository.SessionRepository
}

func NewAuthService(userRepo *repository.UserRepository, jwt *auth.JWTManager, sessionRepo *repository.SessionRepository) *AuthService {
	return &AuthService{userRepo: userRepo, jwt: jwt, sessionRepo: sessionRepo}
}

type RegisterInput struct {
	Name     string
	Username string
	Email    string
	Phone    string // optional — empty string stored as NULL, see nilIfEmpty
	Password string
	// ProductID (optional) makes this an account owned by that product.
	ProductID string
}

// nilIfEmpty turns an optional form field ("" when not provided) into the
// NULL a *string column needs — an empty-string phone would otherwise be
// stored as a literal empty value instead of "not provided".
func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// Register creates a Teslahubs-wide account. Every registered user starts
// as system role 'user' with no shop memberships — shop membership is
// admin-granted afterward via ShopMembershipService, not part of signup.
func (s *AuthService) Register(ctx context.Context, in RegisterInput) (*models.User, error) {
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	u := &models.User{
		ID:            uuid.NewString(),
		Name:          in.Name,
		Username:      in.Username,
		Email:         in.Email,
		Phone:         nilIfEmpty(in.Phone),
		ProductID:     nilIfEmpty(in.ProductID),
		PasswordHash:  hash,
		PlainPassword: &in.Password,
		SystemRoleID:  systemRoleIDUser,
		Status:        models.UserStatusActive,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := s.userRepo.Create(ctx, u); err != nil {
		return nil, err
	}

	return s.userRepo.GetByID(ctx, u.ID)
}

// CreateUser is the superadmin-only counterpart to Register: unlike
// self-service registration, the caller specifies the new user's system
// role directly. Authorization (caller must be superadmin) is enforced by
// the handler via middleware.CallerFromContext before this is called,
// mirroring how UserService's other superadmin-only methods are gated —
// this method itself trusts its caller, the same way Register trusts
// that no role field ever reaches it from the client.
type CreateUserInput struct {
	Name       string
	Username   string
	Email      string
	Password   string
	SystemRole string
}

func (s *AuthService) CreateUser(ctx context.Context, in CreateUserInput) (*models.User, error) {
	roleID, ok := systemRoleNameToID[in.SystemRole]
	if !ok {
		return nil, ErrInvalidSystemRole
	}

	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	u := &models.User{
		ID:            uuid.NewString(),
		Name:          in.Name,
		Username:      in.Username,
		Email:         in.Email,
		PasswordHash:  hash,
		PlainPassword: &in.Password,
		SystemRoleID:  roleID,
		Status:        models.UserStatusActive,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := s.userRepo.Create(ctx, u); err != nil {
		return nil, err
	}

	return s.userRepo.GetByID(ctx, u.ID)
}

type LoginInput struct {
	Identifier string
	Password   string
	IPAddress  string
	UserAgent  string
	// ProductID (optional) ties the session to the product being logged in to.
	ProductID string
}

// ErrProductRequired: non-admin accounts must log in with a product_id.
var ErrProductRequired = errors.New("product_id is required")

// errNotSubscribed: platform-wide account without an active subscription
// to the requested product.
var errNotSubscribed = errors.New("not subscribed to product")

// Login resolves the account by (identifier, product):
//   - with product_id: the product's own account; otherwise a platform-wide
//     account that is superadmin or actively subscribed to that product;
//   - without product_id: platform-wide superadmin/admin only.
func (s *AuthService) Login(ctx context.Context, in LoginInput) (string, time.Time, error) {
	u, err := s.resolveLoginUser(ctx, in.Identifier, in.ProductID)
	if err != nil && !errors.Is(err, ErrProductRequired) && !errors.Is(err, errNotSubscribed) {
		if errors.Is(err, repository.ErrUserNotFound) {
			return "", time.Time{}, ErrInvalidCredentials
		}
		return "", time.Time{}, err
	}

	// Password first, so "product_id is required" never reveals that an
	// account exists to someone who doesn't know its password.
	if !auth.CheckPassword(u.PasswordHash, in.Password) {
		return "", time.Time{}, ErrInvalidCredentials
	}
	if errors.Is(err, errNotSubscribed) {
		if u.Status != models.UserStatusActive {
			return "", time.Time{}, ErrInvalidCredentials
		}
		// Existing account, correct password: products with
		// auto_subscribe_existing subscribe it now; others reject.
		ok, serr := s.userRepo.AutoSubscribeOnLogin(ctx, u.ID, in.ProductID)
		if serr != nil {
			return "", time.Time{}, serr
		}
		if !ok {
			return "", time.Time{}, ErrInvalidCredentials
		}
		err = nil
	}
	if err != nil {
		return "", time.Time{}, err
	}

	if u.Status != models.UserStatusActive {
		return "", time.Time{}, ErrInvalidCredentials
	}

	token, expiresAt, jti, err := s.jwt.GenerateWithJTI(u.ID, u.SystemRoleName)
	if err != nil {
		return "", time.Time{}, err
	}

	// Best-effort: a session-history row failing to write should never
	// block a real login (the JWT itself is already valid at this
	// point) — logged, not surfaced as a login failure.
	if err := s.sessionRepo.CreateForProduct(ctx, jti, u.ID, s.validProduct(ctx, in.ProductID), expiresAt, in.IPAddress, in.UserAgent); err != nil {
		log.Printf("[AuthService.Login] failed to record session for user %s: %v", u.ID, err)
	}

	return token, expiresAt, nil
}

// IssueToken signs a JWT for an already-authenticated user and records the
// session row — the tail of Login, shared with ShopPortalService.Login.
func (s *AuthService) IssueToken(ctx context.Context, u *models.User, productID, ip, ua string) (string, time.Time, error) {
	token, expiresAt, jti, err := s.jwt.GenerateWithJTI(u.ID, u.SystemRoleName)
	if err != nil {
		return "", time.Time{}, err
	}
	if err := s.sessionRepo.CreateForProduct(ctx, jti, u.ID, s.validProduct(ctx, productID), expiresAt, ip, ua); err != nil {
		log.Printf("[AuthService.IssueToken] failed to record session for user %s: %v", u.ID, err)
	}
	return token, expiresAt, nil
}

// validProduct keeps productID only if it is a well-formed UUID; the
// session insert drops ids of non-existent products.
func (s *AuthService) validProduct(_ context.Context, productID string) string {
	if _, err := uuid.Parse(productID); err != nil {
		return ""
	}
	return productID
}

func (s *AuthService) resolveLoginUser(ctx context.Context, identifier, productID string) (*models.User, error) {
	if productID == "" {
		u, err := s.userRepo.GetByUsernameOrEmail(ctx, identifier)
		if err != nil {
			return nil, err
		}
		if requireProductID() && u.SystemRoleName != models.SystemRoleSuperadmin && u.SystemRoleName != models.SystemRoleAdmin {
			return u, ErrProductRequired
		}
		return u, nil
	}
	if _, err := uuid.Parse(productID); err != nil {
		return nil, repository.ErrUserNotFound
	}
	u, err := s.userRepo.GetProductAccount(ctx, productID, identifier)
	if err == nil {
		return u, nil
	}
	if !errors.Is(err, repository.ErrUserNotFound) {
		return nil, err
	}
	u, err = s.userRepo.GetByUsernameOrEmail(ctx, identifier)
	if err != nil {
		return nil, err
	}
	if u.SystemRoleName == models.SystemRoleSuperadmin {
		return u, nil
	}
	ok, err := s.userRepo.HasActiveSubscription(ctx, u.ID, productID)
	if err != nil {
		return nil, err
	}
	if !ok {
		// Not subscribed: Login may still auto-subscribe it, but only
		// after the password has been verified.
		return u, errNotSubscribed
	}
	if !ok {
		return nil, repository.ErrUserNotFound
	}
	return u, nil
}

// requireProductID: transition switch. While client apps are being updated
// to send product_id, REQUIRE_PRODUCT_ID is unset/false and product-less
// logins of platform-wide accounts keep working; set it to "true" once all
// clients send product_id.
func requireProductID() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("REQUIRE_PRODUCT_ID")))
	return v == "true" || v == "1"
}
