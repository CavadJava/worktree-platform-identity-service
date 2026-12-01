# Service-to-Service Token Mint — Design Spec

**Date:** 2026-10-28
**Status:** Approved by user, pending implementation plan

## Context and motivation

This is a third, newly-discovered step in the larger session-unification
project. Step 1 (this service's token revocation — `jti` claim,
`token_revocations` table, `POST /auth/logout`) is shipped. Step 2
(AutoParts's JWT-only cookies) is specced but blocked on a real gap found
while designing it: AutoParts's shop login
(`internal/auth/handler.go`'s `Login`/`Register` in that repo) authenticates
shops against a **local** bcrypt password — these shops may have no
platform-identity-service account at all, or may already be bridged to one
(`auth.shop.identity_user_id` set) whose *current* password AutoParts does
not know (e.g. an admin reset it via `SetCredentials`, or it was
auto-generated at an earlier bridging step and discarded).

For AutoParts's JWT-only cookie design to work for this login path, it
needs a way to obtain a fresh, valid JWT for a **known** identity-service
`user_id` without supplying a password. No such capability exists today —
only `POST /auth/login` (requires the real password) and
`POST /auth/register` (creates a brand-new account) issue tokens.

Two approaches were considered: rotating the shop's identity-service
password on every AutoParts login (rejected — invasive, and turns every
AutoParts login into a 2-call round trip against this service), versus a
new superadmin-gated endpoint that mints a token directly. The user chose
the latter.

## Approach

Add `POST /users/{id}/token`: given a target user's `id`, mint and return
a fresh JWT for that user — no password check, because the caller's own
bearer token (superadmin-gated) is the credential. This mirrors how
`CreateUser` and `GetPlainPassword` already let a superadmin act on/see
another user's data without that user's own password.

`internal/auth/jwt.go`'s `JWTManager.Generate(userID, systemRole string)
(string, time.Time, error)` already does the actual minting — it has no
credential check of its own (that always happens one layer up, before
`Generate` is called); this is exactly what lets this new endpoint reuse
it unchanged. Every token it mints already gets a fresh `jti` (from this
session's own step-1 work), so the revocation system needs no special
case for tokens minted this way — they're indistinguishable from any
other token once issued, and `POST /auth/logout` revokes them the same.

## Authorization

Superadmin-only — the same gate `CreateUser` already uses:

```go
caller, ok := middleware.CallerFromContext(r.Context())
if !ok {
	writeError(w, http.StatusUnauthorized, "unauthorized")
	return
}
if caller.SystemRole != models.SystemRoleSuperadmin {
	writeError(w, http.StatusForbidden, "superadmin role required")
	return
}
```

This is stricter than `GetPlainPassword`'s existing admin-or-superadmin
gate. The user explicitly chose superadmin-only here: minting a live
token for another account is a step further than merely viewing its
password — it immediately lets the caller act as that account, with no
further check — so this endpoint sits in a more sensitive class and gets
the tighter of the two existing precedents.

## Endpoint

`POST /users/{id}/token`, inside the existing `RequireAuth`-protected
route group in `cmd/api/main.go` (alongside `/users/{id}/password`,
`/users/{id}/system-role`, etc.) — so it is itself reachable only with a
valid, non-revoked bearer token belonging to a superadmin.

- **Request:** no body.
- **Response (200):** same envelope/shape as `/auth/login`'s existing
  `loginResponse` — `{"success": true, "data": {"token": "...",
  "expires_at": "2026-..."}}`.
- **Failure (404):** target `{id}` does not exist
  (`service.ErrUserNotFound`).
- **Failure (403):** target user's `Status` is not `ACTIVE` — minting a
  token for a deactivated account would be immediately useless (`RequireAuth`
  already rejects it on first use via its existing status re-check) and
  silently succeeding here would be misleading; failing fast here instead
  gives the caller (AutoParts) a clear, immediate signal instead of a
  confusing later 401 on first use.
- **Failure (403, from the gate above):** caller is not superadmin.

## Implementation

`UserService` (`internal/service/user_service.go`) is constructed with
only `NewUserService(repo *repository.UserRepository)` — it has no
`*auth.JWTManager` to mint anything with. `AuthService`
(`internal/service/auth_service.go`) already holds both `userRepo` *and*
`jwt` (`NewAuthService(userRepo *repository.UserRepository, jwt
*auth.JWTManager)`), since it's what `Login`/`Register` already use to
mint tokens — so the new logic belongs there, not on `UserService`, even
though the URL path lives under `/users/...`. This mirrors `CreateUser`'s
own precedent: it lives on `*AuthHandler` and is routed at `POST /users`
despite being conceptually "a users action," for the same reason (it
needs `AuthService`'s dependencies, not `UserService`'s).

New method on `*AuthService`. `internal/service/auth_service.go` already
re-exports `ErrUserNotFound = repository.ErrUserNotFound` at the top of
the file (so callers in this package, and the handler, use the
`service.`-prefixed alias, never `repository` directly) — `GetByID`'s own
not-found error surfaces through that existing alias unchanged, no new
mapping needed:

```go
var ErrUserInactive = errors.New("user is not active")

func (s *AuthService) MintToken(ctx context.Context, userID string) (string, time.Time, error) {
	u, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return "", time.Time{}, err // already service.ErrUserNotFound via the repository, or a real DB error
	}
	if u.Status != models.UserStatusActive {
		return "", time.Time{}, ErrUserInactive
	}
	return s.jwt.Generate(u.ID, u.SystemRoleName)
}
```

New handler method on `*AuthHandler` (`internal/handlers/auth_handler.go`,
alongside `CreateUser`):

```go
func (h *AuthHandler) MintToken(w http.ResponseWriter, r *http.Request) {
	caller, ok := middleware.CallerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if caller.SystemRole != models.SystemRoleSuperadmin {
		writeError(w, http.StatusForbidden, "superadmin role required")
		return
	}

	id := chi.URLParam(r, "id")
	token, expiresAt, err := h.svc.MintToken(r.Context(), id)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrUserNotFound):
			writeError(w, http.StatusNotFound, "user not found")
		case errors.Is(err, service.ErrUserInactive):
			writeError(w, http.StatusForbidden, "user is not active")
		default:
			writeError(w, http.StatusInternalServerError, "failed to mint token")
		}
		return
	}
	writeJSON(w, http.StatusOK, loginResponse{Token: token, ExpiresAt: expiresAt.Format(timeFormat)})
}
```

(`loginResponse`/`timeFormat` are the existing types already defined in
the same file — reused as-is, not redefined. `h.svc` on `*AuthHandler` is
already `*service.AuthService`, unchanged. `internal/handlers/auth_handler.go`
already imports `service`, so no new import is needed for
`service.ErrUserNotFound`/`service.ErrUserInactive`.)

Route wiring in `cmd/api/main.go`, inside the existing `RequireAuth` group:

```go
r.Post("/users/{id}/token", authHandler.MintToken)
```

## Testing

Following this project's existing conventions (`TEST_DSN`, the
`fakeIdentityService`-style real-component test pattern already used in
`internal/handlers/auth_handler_test.go` and
`internal/handlers/product_handler_test.go`):

- A superadmin caller successfully mints a token for an existing active
  user; the minted token works against a `RequireAuth`-protected route
  for that user's own id.
- A non-superadmin caller (plain `user` or `admin`) gets 403.
- A request for a nonexistent user id gets 404.
- A request for a deactivated user gets 403.
- The minted token can be revoked via the existing `POST /auth/logout`
  exactly like any other token (proves no special-casing is needed — this
  is a regression guard on the "no special case needed" claim above, not
  new revocation logic).

## Out of scope (explicitly deferred)

- Audit logging for this endpoint's use. `GetPlainPassword` — an existing
  endpoint of comparable sensitivity — has none today, and this project
  has no audit-log infrastructure anywhere; building one just for this
  endpoint would be scope creep. Matches existing convention.
- Rate limiting. Not present anywhere else in this service either.
- Any AutoParts-side consumption of this endpoint — that's step 2's plan,
  which was blocked on this spec existing and can now proceed.
