package service

import (
	"context"
	"errors"

	"platform-identity-service/internal/auth"
	"platform-identity-service/internal/models"
	"platform-identity-service/internal/repository"
	"platform-identity-service/internal/service/shopassign"
)

var (
	ErrForbidden         = errors.New("forbidden")
	ErrInvalidSystemRole = errors.New("invalid system role: must be 'superadmin', 'admin', or 'user'")
	ErrInvalidStatus     = errors.New("invalid status: must be 'ACTIVE' or 'IN_ACTIVE'")
	ErrCannotDeleteSelf  = errors.New("cannot delete your own account")
)

var systemRoleNameToID = map[string]int16{
	models.SystemRoleSuperadmin: 1,
	models.SystemRoleAdmin:      2,
	models.SystemRoleUser:       3,
}

type UserService struct {
	repo *repository.UserRepository
}

func NewUserService(repo *repository.UserRepository) *UserService {
	return &UserService{repo: repo}
}

// Get returns userID's record if caller is that same user or a superadmin.
// Shop-scoped viewing (e.g. a shop-admin seeing their own shop's members)
// goes through ShopMembershipService instead — this method is strictly
// about the system-wide user record.
func (s *UserService) Get(ctx context.Context, caller shopassign.Caller, userID string) (*models.User, error) {
	if caller.UserID != userID && caller.SystemRole != models.SystemRoleSuperadmin {
		return nil, ErrForbidden
	}
	return s.repo.GetByID(ctx, userID)
}

// GetPlainPassword lets admin or superadmin view a user's stored plain-text
// password (see the plain_password column comment in postgres.go for the
// tradeoff this makes). Returns an empty string, not an error, if the
// user's password predates this column and was never captured. Not
// available to the user themselves via this method — this is an
// admin-oversight action, not a "view my own password" feature.
func (s *UserService) GetPlainPassword(ctx context.Context, caller shopassign.Caller, userID string) (string, error) {
	if caller.SystemRole != models.SystemRoleAdmin && caller.SystemRole != models.SystemRoleSuperadmin {
		return "", ErrForbidden
	}
	u, err := s.repo.GetByID(ctx, userID)
	if err != nil {
		return "", err
	}
	if u.PlainPassword == nil {
		return "", nil
	}
	return *u.PlainPassword, nil
}

// ListAll (with shop-membership data) is admin as well as superadmin —
// widened from superadmin-only so a plain 'admin' can use the
// İstifadəçilər admin-panel tab (list/password/status/delete), same
// access level ListBasic/GetPlainPassword already use below.
func (s *UserService) ListAll(ctx context.Context, caller shopassign.Caller) ([]models.User, error) {
	if caller.SystemRole != models.SystemRoleAdmin && caller.SystemRole != models.SystemRoleSuperadmin {
		return nil, ErrForbidden
	}
	return s.repo.ListAll(ctx)
}

// ListBasic is a narrower listing than ListAll: no shop-membership data,
// available to admin as well as superadmin — an admin managing a product
// needs to pick a subject user (for a subscription or an admin-request)
// without gaining visibility into everyone's shop memberships, which
// ListAll's superadmin-only gate exists specifically to protect.
func (s *UserService) ListBasic(ctx context.Context, caller shopassign.Caller) ([]models.User, error) {
	if caller.SystemRole != models.SystemRoleAdmin && caller.SystemRole != models.SystemRoleSuperadmin {
		return nil, ErrForbidden
	}
	return s.repo.ListAll(ctx)
}

func (s *UserService) SetSystemRole(ctx context.Context, caller shopassign.Caller, targetUserID, newSystemRoleName string) (*models.User, error) {
	if caller.SystemRole != models.SystemRoleSuperadmin {
		return nil, ErrForbidden
	}
	roleID, ok := systemRoleNameToID[newSystemRoleName]
	if !ok {
		return nil, ErrInvalidSystemRole
	}
	if err := s.repo.SetSystemRole(ctx, targetUserID, roleID); err != nil {
		return nil, err
	}
	return s.repo.GetByID(ctx, targetUserID)
}

// SetStatus is admin as well as superadmin, same widening as ListAll
// above — deactivating/reactivating an account is the kind of day-to-day
// moderation action a plain admin needs, unlike SetSystemRole (privilege
// escalation) which stays superadmin-only.
func (s *UserService) SetStatus(ctx context.Context, caller shopassign.Caller, targetUserID, newStatus string) (*models.User, error) {
	if caller.SystemRole != models.SystemRoleAdmin && caller.SystemRole != models.SystemRoleSuperadmin {
		return nil, ErrForbidden
	}
	if newStatus != models.UserStatusActive && newStatus != models.UserStatusInActive {
		return nil, ErrInvalidStatus
	}
	if err := s.repo.SetStatus(ctx, targetUserID, newStatus); err != nil {
		return nil, err
	}
	return s.repo.GetByID(ctx, targetUserID)
}

// Delete permanently removes targetUserID. Admin as well as superadmin
// (same widening as ListAll/SetStatus above), and the caller may not
// delete their own account — self-deletion through this path would leave
// the caller's own JWT pointing at a user that no longer exists
// mid-session, and could leave the platform with zero superadmins if the
// target were the last one.
func (s *UserService) Delete(ctx context.Context, caller shopassign.Caller, targetUserID string) error {
	if caller.SystemRole != models.SystemRoleAdmin && caller.SystemRole != models.SystemRoleSuperadmin {
		return ErrForbidden
	}
	if caller.UserID == targetUserID {
		return ErrCannotDeleteSelf
	}
	return s.repo.Delete(ctx, targetUserID)
}

// ProfileUpdate mirrors repository.UserUpdate at the service boundary —
// nil fields are left unchanged, and Password (plaintext, if provided) is
// hashed here before ever reaching the repository.
type ProfileUpdate struct {
	Name     *string
	Email    *string
	Password *string
}

// UpdateProfile lets a user edit their own name/email/password, or lets
// an admin/superadmin edit anyone's (widened from superadmin-only so a
// plain admin can reset another user's password from the İstifadəçilər
// admin-panel tab, same access level ListAll/SetStatus/Delete above now
// use). Editing a shop-mate's profile as a shop-admin goes through
// ShopMembershipService.UpdateMemberProfile instead, since that
// authorization decision needs the shop-membership lookup this service
// doesn't have.
func (s *UserService) UpdateProfile(ctx context.Context, caller shopassign.Caller, targetUserID string, in ProfileUpdate) (*models.User, error) {
	isAdminOrAbove := caller.SystemRole == models.SystemRoleAdmin || caller.SystemRole == models.SystemRoleSuperadmin
	if caller.UserID != targetUserID && !isAdminOrAbove {
		return nil, ErrForbidden
	}
	return s.applyProfileUpdate(ctx, targetUserID, in)
}

// applyProfileUpdate does the actual hash-and-write, shared by
// UserService.UpdateProfile and ShopMembershipService.UpdateMemberProfile
// (which perform their own, different authorization checks before calling
// this — UserService exports it as a package-level helper via this method
// rather than duplicating the hashing logic).
func (s *UserService) applyProfileUpdate(ctx context.Context, targetUserID string, in ProfileUpdate) (*models.User, error) {
	update := repository.UserUpdate{Name: in.Name, Email: in.Email}
	if in.Password != nil {
		hash, err := auth.HashPassword(*in.Password)
		if err != nil {
			return nil, err
		}
		update.PasswordHash = &hash
		update.PlainPassword = in.Password
	}
	if err := s.repo.Update(ctx, targetUserID, update); err != nil {
		return nil, err
	}
	return s.repo.GetByID(ctx, targetUserID)
}
