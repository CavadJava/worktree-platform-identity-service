package service

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"platform-identity-service/internal/models"
	"platform-identity-service/internal/repository"
	"platform-identity-service/internal/service/shopassign"
)

var ErrProductNotFound = repository.ErrProductNotFound

var (
	ErrAlreadyHasAccess      = errors.New("subject already has access to this product")
	ErrRequestAlreadyPending = errors.New("a pending request already exists for this user and product")
)

const (
	AccessFull = "full"
	AccessDemo = "demo"
)

type ProductService struct {
	productRepo *repository.ProductRepository
	subRepo     *repository.SubscriptionRepository
	subprojRepo *repository.SubprojectRepository
	reqRepo     *repository.ProductAdminRequestRepository
	userRepo    *repository.UserRepository
	authSvc     *AuthService
}

func NewProductService(
	productRepo *repository.ProductRepository,
	subRepo *repository.SubscriptionRepository,
	subprojRepo *repository.SubprojectRepository,
	reqRepo *repository.ProductAdminRequestRepository,
	userRepo *repository.UserRepository,
	authSvc *AuthService,
) *ProductService {
	return &ProductService{
		productRepo: productRepo, subRepo: subRepo, subprojRepo: subprojRepo,
		reqRepo: reqRepo, userRepo: userRepo, authSvc: authSvc,
	}
}

// canManage reports whether caller may administer productID: a superadmin
// always may; an admin may only for a product they hold a subscription to.
// A plain user is never allowed, and never reaches this far in practice
// since the HTTP layer requires an authenticated caller with a system role
// of admin or superadmin to reach any of these handlers at all.
func (s *ProductService) canManage(ctx context.Context, caller shopassign.Caller, productID string) error {
	if caller.SystemRole == models.SystemRoleSuperadmin {
		return nil
	}
	if caller.SystemRole != models.SystemRoleAdmin {
		return ErrForbidden
	}
	if _, err := uuid.Parse(caller.UserID); err != nil {
		return ErrForbidden
	}
	_, err := s.subRepo.GetByUserAndProduct(ctx, caller.UserID, productID)
	if errors.Is(err, repository.ErrSubscriptionNotFound) {
		return ErrForbidden
	}
	if err != nil {
		return err
	}
	return nil
}

func (s *ProductService) Create(ctx context.Context, name string) (*models.Product, error) {
	p := &models.Product{ID: uuid.NewString(), Name: name, CreatedAt: time.Now().UTC()}
	if err := s.productRepo.Create(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

func (s *ProductService) List(ctx context.Context) ([]models.Product, error) {
	return s.productRepo.List(ctx)
}

// ListForCaller returns every product a superadmin may see, or only the
// products an admin holds a subscription to.
func (s *ProductService) ListForCaller(ctx context.Context, caller shopassign.Caller) ([]models.Product, error) {
	if caller.SystemRole == models.SystemRoleSuperadmin {
		return s.productRepo.List(ctx)
	}
	productIDs, err := s.subRepo.ListProductIDsByUser(ctx, caller.UserID)
	if err != nil {
		return nil, err
	}
	all, err := s.productRepo.List(ctx)
	if err != nil {
		return nil, err
	}
	idSet := make(map[string]bool, len(productIDs))
	for _, id := range productIDs {
		idSet[id] = true
	}
	filtered := make([]models.Product, 0, len(productIDs))
	for _, p := range all {
		if idSet[p.ID] {
			filtered = append(filtered, p)
		}
	}
	return filtered, nil
}

// ListCustomers returns every subscriber of productID — gated the same way
// as the other product-management methods: superadmin may view any
// product's customers, an admin only a product they manage.
func (s *ProductService) ListCustomers(ctx context.Context, caller shopassign.Caller, productID string) ([]models.SubscriptionWithUser, error) {
	if err := s.canManage(ctx, caller, productID); err != nil {
		return nil, err
	}
	return s.subRepo.ListByProduct(ctx, productID)
}

// UpdateProfile lets a superadmin or an admin who holds a subscription to the product set a product's description and tech
// stack. Both fields are always submitted together by the admin panel form.
func (s *ProductService) UpdateProfile(ctx context.Context, caller shopassign.Caller, productID, description, techStack string) (*models.Product, error) {
	if err := s.canManage(ctx, caller, productID); err != nil {
		return nil, err
	}
	if err := s.productRepo.Update(ctx, productID, description, techStack); err != nil {
		return nil, err
	}
	return s.productRepo.GetByID(ctx, productID)
}

// AddSubproject lets a superadmin or an admin who holds a subscription to the product record a named internal module of a
// product (e.g. Teslahubs -> auth-service). Manually entered, no external
// discovery.
func (s *ProductService) AddSubproject(ctx context.Context, caller shopassign.Caller, productID, name, description string) (*models.ProductSubproject, error) {
	if err := s.canManage(ctx, caller, productID); err != nil {
		return nil, err
	}
	if _, err := s.productRepo.GetByID(ctx, productID); err != nil {
		return nil, err
	}
	sub := &models.ProductSubproject{
		ID: uuid.NewString(), ProductID: productID, Name: name, Description: description,
		CreatedAt: time.Now().UTC(),
	}
	if err := s.subprojRepo.Create(ctx, sub); err != nil {
		return nil, err
	}
	return sub, nil
}

// ListSubprojects has no caller-role check, matching List's existing
// no-auth read pattern — subprojects are visible to anyone who can see the
// product.
func (s *ProductService) ListSubprojects(ctx context.Context, productID string) ([]models.ProductSubproject, error) {
	return s.subprojRepo.ListByProduct(ctx, productID)
}

func (s *ProductService) RemoveSubproject(ctx context.Context, caller shopassign.Caller, subprojectID string) error {
	sub, err := s.subprojRepo.GetByID(ctx, subprojectID)
	if err != nil {
		return err
	}
	if err := s.canManage(ctx, caller, sub.ProductID); err != nil {
		return err
	}
	return s.subprojRepo.Delete(ctx, subprojectID)
}

// CheckAccess reports "full" if userID has an active subscription to
// productID, "demo" otherwise (including when no subscription row exists
// at all — a user who never subscribed still gets demo access, not an
// error) — UNLESS the product has AutoSubscribe set, in which case a
// missing subscription is created on the spot (Subscripted: true) rather
// than left as demo. This only fires when NO subscription row exists yet
// — an admin who has explicitly unsubscribed a user from an
// auto_subscribe product (Subscripted: false, a row DOES exist) is never
// silently re-subscribed by this path; ESound-style products (which keep
// AutoSubscribe false) are unaffected by this branch entirely, since the
// auto-create check is gated on p.AutoSubscribe.
func (s *ProductService) CheckAccess(ctx context.Context, userID, productID string) (string, error) {
	p, err := s.productRepo.GetByID(ctx, productID)
	if err != nil {
		return "", err
	}

	sub, err := s.subRepo.GetByUserAndProduct(ctx, userID, productID)
	if errors.Is(err, repository.ErrSubscriptionNotFound) {
		if !p.AutoSubscribe {
			return AccessDemo, nil
		}
		now := time.Now().UTC()
		newSub := &models.Subscription{
			ID: uuid.NewString(), UserID: userID, ProductID: productID,
			Subscripted: true, Renewed: true,
			CreatedAt: now, UpdatedAt: now,
		}
		if err := s.subRepo.Upsert(ctx, newSub); err != nil {
			return "", err
		}
		return AccessFull, nil
	}
	if err != nil {
		return "", err
	}
	if sub.Subscripted {
		return AccessFull, nil
	}
	return AccessDemo, nil
}

// SetSubscription is called by an admin/superadmin to manually toggle a
// user's subscription — there is no payment gateway integration in this
// scope.
func (s *ProductService) SetSubscription(ctx context.Context, caller shopassign.Caller, targetUserID, productID string, subscripted, renewed bool, notes string) (*models.Subscription, error) {
	if err := s.canManage(ctx, caller, productID); err != nil {
		return nil, err
	}
	if _, err := s.productRepo.GetByID(ctx, productID); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	existing, err := s.subRepo.GetByUserAndProduct(ctx, targetUserID, productID)
	id := uuid.NewString()
	createdAt := now
	if err == nil {
		id = existing.ID
		createdAt = existing.CreatedAt
	} else if !errors.Is(err, repository.ErrSubscriptionNotFound) {
		return nil, err
	}

	sub := &models.Subscription{
		ID: id, UserID: targetUserID, ProductID: productID,
		Subscripted: subscripted, Renewed: renewed, Notes: notes,
		CreatedAt: createdAt, UpdatedAt: now,
	}
	if err := s.subRepo.Upsert(ctx, sub); err != nil {
		return nil, err
	}
	return sub, nil
}

// CreateUserAndSubscribe creates a brand-new Teslahubs account and
// immediately subscribes it to productID. systemRole is the new account's
// starting role ("user" or "admin") — chosen freely by whoever creates the
// account (admin or superadmin managing this product), since a brand-new
// account has no prior state the request/approval path exists to protect;
// that path is specifically for elevating an *existing* user.
func (s *ProductService) CreateUserAndSubscribe(ctx context.Context, caller shopassign.Caller, productID string, in CreateUserInput, systemRole string) (*models.Subscription, error) {
	if err := s.canManage(ctx, caller, productID); err != nil {
		return nil, err
	}
	if _, err := s.productRepo.GetByID(ctx, productID); err != nil {
		return nil, err
	}

	in.SystemRole = systemRole
	u, err := s.authSvc.CreateUser(ctx, in)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	sub := &models.Subscription{
		ID: uuid.NewString(), UserID: u.ID, ProductID: productID,
		Subscripted: true, Renewed: false,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := s.subRepo.Upsert(ctx, sub); err != nil {
		return nil, err
	}
	return sub, nil
}

// RegisterAndSubscribe is the PUBLIC, self-service counterpart to
// CreateUserAndSubscribe above — no caller/canManage check, since this is
// meant for a product's own public signup form (e.g. driving-app's
// LoginGate register tab), where the visitor has no admin JWT to call the
// admin-only version. Always creates a plain 'user'-role account (via
// AuthService.Register, which has no system_role field to abuse) and
// immediately marks it subscribed — there is still no payment/approval
// gate anywhere in this service, so "registered" and "subscribed" are the
// same event here, by design, not an oversight. Logs the new account in
// immediately afterward so the caller gets a usable token in one round
// trip instead of having to submit the login form a second time.
func (s *ProductService) RegisterAndSubscribe(ctx context.Context, productID string, in RegisterInput) (string, time.Time, error) {
	if _, err := s.productRepo.GetByID(ctx, productID); err != nil {
		return "", time.Time{}, err
	}

	in.ProductID = productID
	u, err := s.authSvc.Register(ctx, in)
	if err != nil {
		return "", time.Time{}, err
	}

	now := time.Now().UTC()
	sub := &models.Subscription{
		ID: uuid.NewString(), UserID: u.ID, ProductID: productID,
		Subscripted: true, Renewed: false,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := s.subRepo.Upsert(ctx, sub); err != nil {
		return "", time.Time{}, err
	}

	return s.authSvc.Login(ctx, LoginInput{Identifier: in.Username, Password: in.Password, ProductID: productID})
}

// promoteToAdminAndSubscribe sets subjectUserID's system_role to admin and
// creates/updates their subscription to productID — the shared end effect
// of an approved request and a direct promotion.
func (s *ProductService) promoteToAdminAndSubscribe(ctx context.Context, subjectUserID, productID string) (*models.Subscription, error) {
	roleID, ok := systemRoleNameToID[models.SystemRoleAdmin]
	if !ok {
		return nil, ErrInvalidSystemRole
	}
	if err := s.userRepo.SetSystemRole(ctx, subjectUserID, roleID); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	existing, err := s.subRepo.GetByUserAndProduct(ctx, subjectUserID, productID)
	id := uuid.NewString()
	createdAt := now
	if err == nil {
		id = existing.ID
		createdAt = existing.CreatedAt
	} else if !errors.Is(err, repository.ErrSubscriptionNotFound) {
		return nil, err
	}

	sub := &models.Subscription{
		ID: id, UserID: subjectUserID, ProductID: productID,
		Subscripted: true, Renewed: false,
		CreatedAt: createdAt, UpdatedAt: now,
	}
	if err := s.subRepo.Upsert(ctx, sub); err != nil {
		return nil, err
	}
	return sub, nil
}

// RequestProductAdmin lets an admin (managing productID) or superadmin file
// a request to make subjectUserID an admin for productID. Only ever creates
// the request row — the actual role/subscription change happens in
// DecideRequest (or PromoteDirectly, which skips the request entirely).
func (s *ProductService) RequestProductAdmin(ctx context.Context, caller shopassign.Caller, productID, subjectUserID string) (*models.ProductAdminRequest, error) {
	if err := s.canManage(ctx, caller, productID); err != nil {
		return nil, err
	}
	if _, err := s.subRepo.GetByUserAndProduct(ctx, subjectUserID, productID); err == nil {
		return nil, ErrAlreadyHasAccess
	} else if !errors.Is(err, repository.ErrSubscriptionNotFound) {
		return nil, err
	}
	hasPending, err := s.reqRepo.HasPending(ctx, productID, subjectUserID)
	if err != nil {
		return nil, err
	}
	if hasPending {
		return nil, ErrRequestAlreadyPending
	}

	req := &models.ProductAdminRequest{
		ID: uuid.NewString(), ProductID: productID, SubjectUserID: subjectUserID,
		RequestedByUserID: caller.UserID, Status: models.ProductAdminRequestPending,
		CreatedAt: time.Now().UTC(),
	}
	if err := s.reqRepo.Create(ctx, req); err != nil {
		return nil, err
	}
	return req, nil
}

// ListPendingRequests retrieves pending admin requests for a product.
// This method has no built-in authorization check; the caller layer
// (Task 6 handler) gates read access for admin vs superadmin, but both
// call this method the same way. Only DecideRequest enforces superadmin-only.
func (s *ProductService) ListPendingRequests(ctx context.Context, productID string) ([]models.ProductAdminRequest, error) {
	return s.reqRepo.ListPendingByProduct(ctx, productID)
}

// DecideRequest is superadmin-only. Approving sets the subject's
// system_role to admin (if not already) and creates/updates their
// subscription to the product — the same end effect as PromoteDirectly.
func (s *ProductService) DecideRequest(ctx context.Context, caller shopassign.Caller, requestID string, approve bool) (*models.ProductAdminRequest, error) {
	if caller.SystemRole != models.SystemRoleSuperadmin {
		return nil, ErrForbidden
	}
	req, err := s.reqRepo.GetByID(ctx, requestID)
	if err != nil {
		return nil, err
	}

	status := models.ProductAdminRequestRejected
	if approve {
		status = models.ProductAdminRequestApproved
		if _, err := s.promoteToAdminAndSubscribe(ctx, req.SubjectUserID, req.ProductID); err != nil {
			return nil, err
		}
	}
	if err := s.reqRepo.SetStatus(ctx, requestID, status, caller.UserID); err != nil {
		return nil, err
	}
	return s.reqRepo.GetByID(ctx, requestID)
}

// PromoteDirectly is superadmin-only: the same end effect as an approved
// request, but with no request row created at all.
func (s *ProductService) PromoteDirectly(ctx context.Context, caller shopassign.Caller, productID, subjectUserID string) (*models.Subscription, error) {
	if caller.SystemRole != models.SystemRoleSuperadmin {
		return nil, ErrForbidden
	}
	return s.promoteToAdminAndSubscribe(ctx, subjectUserID, productID)
}

// CanManage is the exported form of canManage, for other services (e.g.
// ProductMonitorService) that gate on the same product-admin rule.
func (s *ProductService) CanManage(ctx context.Context, caller shopassign.Caller, productID string) error {
	return s.canManage(ctx, caller, productID)
}
