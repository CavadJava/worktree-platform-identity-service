package main

import (
	"context"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"github.com/google/uuid"
	httpSwagger "github.com/swaggo/http-swagger/v2"

	"platform-identity-service/internal/auth"
	appconfig "platform-identity-service/internal/config"
	"platform-identity-service/internal/database"
	_ "platform-identity-service/internal/docs"
	"platform-identity-service/internal/handlers"
	"platform-identity-service/internal/logclient"
	appmiddleware "platform-identity-service/internal/middleware"
	"platform-identity-service/internal/repository"
	"platform-identity-service/internal/service"
)

// @title           Teslahubs Identity Service API
// @version         2.0
// @description     Teslahubs-un mərkəzi identity modulu: istifadəçilər Shop-lara (many-to-many, shop-admin/shop-user rolları ilə) üzv ola bilər və Product-lara (manual subscription) abunə ola bilər. Sistem rolları: superadmin/admin/user.
// @BasePath        /api/v1
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
func main() {
	cfg, err := appconfig.Load()
	if err != nil {
		log.Fatalf("config error: %v", err)
	}

	db, err := database.Connect(cfg)
	if err != nil {
		log.Fatalf("database error: %v", err)
	}
	defer db.Close()

	if err := database.Migrate(db); err != nil {
		log.Fatalf("migration error: %v", err)
	}

	superadminHash, err := auth.HashPassword(cfg.SuperadminPassword)
	if err != nil {
		log.Fatalf("failed to hash superadmin password: %v", err)
	}
	if err := database.SeedSuperadmin(db, uuid.NewString(), cfg.SuperadminUsername, superadminHash); err != nil {
		log.Fatalf("failed to seed superadmin: %v", err)
	}

	userRepo := repository.NewUserRepository(db)
	shopRepo := repository.NewShopRepository(db)
	membershipRepo := repository.NewShopMembershipRepository(db)
	productRepo := repository.NewProductRepository(db)
	subscriptionRepo := repository.NewSubscriptionRepository(db)
	contentGrantRepo := repository.NewContentGrantRepository(db)
	subprojectRepo := repository.NewSubprojectRepository(db)
	systemRoleRepo := repository.NewSystemRoleRepository(db)
	shopRoleRepo := repository.NewShopRoleRepository(db)
	productAdminRequestRepo := repository.NewProductAdminRequestRepository(db)
	settingsRepo := repository.NewSettingsRepository(db)
	tokenRevocationRepo := repository.NewTokenRevocationRepository(db)
	sessionRepo := repository.NewSessionRepository(db)
	jwtManager := auth.NewJWTManager(cfg.JWTSecret, cfg.JWTTTLMinutes)

	// The DB-stored TTL (admin-editable, see SettingsService) is the real
	// source of truth once it exists — the .env value only matters for a
	// brand-new deployment before the migration's seed row would apply.
	// Read it now so a restart doesn't silently revert to the .env
	// default after a superadmin has changed it via the panel.
	if storedTTL, err := settingsRepo.Get(context.Background(), "jwt_ttl_minutes"); err == nil {
		if minutes, convErr := strconv.Atoi(storedTTL); convErr == nil && minutes > 0 {
			jwtManager.SetTTL(minutes)
		}
	}

	authService := service.NewAuthService(userRepo, jwtManager, sessionRepo)
	userService := service.NewUserService(userRepo)
	shopService := service.NewShopService(shopRepo)
	membershipService := service.NewShopMembershipService(membershipRepo, userRepo, shopRepo, authService, userService)
	productService := service.NewProductService(productRepo, subscriptionRepo, subprojectRepo, productAdminRequestRepo, userRepo, authService)
	contentGrantService := service.NewContentGrantService(contentGrantRepo, subscriptionRepo)
	systemRoleService := service.NewSystemRoleService(systemRoleRepo)
	shopRoleService := service.NewShopRoleService(shopRoleRepo)
	settingsService := service.NewSettingsService(settingsRepo, jwtManager)

	authHandler := handlers.NewAuthHandler(authService, tokenRevocationRepo)
	userHandler := handlers.NewUserHandler(userService, membershipService, sessionRepo, tokenRevocationRepo)
	userHandler.SetSubscriptionRepository(subscriptionRepo)
	shopHandler := handlers.NewShopHandler(shopService)
	membershipHandler := handlers.NewShopMembershipHandler(membershipService)
	productHandler := handlers.NewProductHandler(productService)
	contentGrantHandler := handlers.NewContentGrantHandler(contentGrantService)
	systemRoleHandler := handlers.NewSystemRoleHandler(systemRoleService)
	shopRoleHandler := handlers.NewShopRoleHandler(shopRoleService)
	settingsHandler := handlers.NewSettingsHandler(settingsService)

	productMonitorService := service.NewProductMonitorService(repository.NewProductMonitorRepository(db), productService)
	productMonitorService.StartChecker(context.Background(), 5*time.Minute)
	productMonitorHandler := handlers.NewProductMonitorHandler(productMonitorService)

	shopPortalService := service.NewShopPortalService(repository.NewShopPortalRepository(db), userRepo, productRepo, subscriptionRepo, authService, membershipService)
	shopPortalHandler := handlers.NewShopPortalHandler(shopPortalService)

	r := chi.NewRouter()
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   cfg.CORSAllowedOrigins,
		AllowedMethods:   []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type"},
		AllowCredentials: false,
		MaxAge:           300,
	}))
	r.Use(logclient.RequestLogger(logclient.New(cfg.LogServiceURL, "platform-identity-service")))

	r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status":"ok"}`))
	})

	r.Get("/swagger/*", httpSwagger.WrapHandler)

	r.Route("/api/v1", func(r chi.Router) {
		r.Post("/shops", shopHandler.Create)
		r.Get("/shops", shopHandler.List)
		r.Get("/shops/{id}", shopHandler.Get)
		r.Get("/system-roles", systemRoleHandler.List)
		r.Get("/shop-roles", shopRoleHandler.List)
		r.Get("/products", productHandler.List)
		r.Get("/products/{id}/subprojects", productHandler.ListSubprojects)
		r.Post("/products/{id}/register", productHandler.Register)

		r.Get("/portal/{slug}", shopPortalHandler.GetPublic)
		r.Post("/portal/{slug}/login", shopPortalHandler.Login)

		r.Post("/auth/register", authHandler.Register)
		r.Post("/auth/login", authHandler.Login)

		r.Group(func(r chi.Router) {
			r.Use(appmiddleware.RequireAuth(jwtManager, userRepo, tokenRevocationRepo))

			r.Get("/users/{id}", userHandler.Get)
			r.Get("/users", userHandler.ListAll)
			r.Get("/users/basic", userHandler.ListBasic)
			r.Post("/users", authHandler.CreateUser)
			r.Post("/users/{id}/system-role", userHandler.SetSystemRole)
			r.Post("/users/{id}/status", userHandler.SetStatus)
			r.Post("/users/{id}/profile", userHandler.UpdateProfile)
			r.Delete("/users/{id}", userHandler.Delete)
			r.Get("/users/{id}/sessions", userHandler.ListSessions)
			r.Delete("/users/{id}/sessions/{jti}", userHandler.RevokeSession)
			r.Get("/users/{id}/shops", userHandler.ListMyShops)
			r.Get("/users/{id}/password", userHandler.GetPlainPassword)
			r.Post("/auth/logout", authHandler.Logout)

			r.Get("/settings/jwt-ttl", settingsHandler.GetJWTTTL)
			r.Post("/settings/jwt-ttl", settingsHandler.SetJWTTTL)

			r.Post("/shops/{id}/profile", shopHandler.UpdateProfile)
			r.Post("/shops/{id}/members", membershipHandler.AddMember)
			r.Post("/shops/{id}/members/new", membershipHandler.AddNewMember)
			r.Get("/shops/{id}/members", membershipHandler.ListMembers)
			r.Post("/shops/{id}/members/{userId}/role", membershipHandler.SetMemberRole)
			r.Delete("/shops/{id}/members/{userId}", membershipHandler.RemoveMember)
			r.Post("/shops/{id}/members/{userId}/profile", membershipHandler.UpdateMemberProfile)
			r.Get("/shops/{id}/portal", shopPortalHandler.Get)
			r.Post("/shops/{id}/portal", shopPortalHandler.Update)
			r.Post("/shops/{id}/members/{userId}/identifiers", shopPortalHandler.SetMemberIdentifiers)

			r.Post("/products", productHandler.Create)
			r.Get("/products/{id}/access", productMonitorHandler.Track("access", productHandler.CheckAccess))
			r.Get("/products/{id}/grants/me", productMonitorHandler.Track("access", contentGrantHandler.MyAccess))
			r.Get("/products/{id}/grants/check", contentGrantHandler.Check)
			r.Get("/products/{id}/grants", contentGrantHandler.ListForUser)
			r.Post("/products/{id}/grants", contentGrantHandler.Grant)
			r.Post("/products/{id}/grants/revoke", contentGrantHandler.Revoke)
			r.Post("/users/{userId}/products/{productId}/subscribe", productHandler.SetSubscription)
			r.Post("/products/{id}/profile", productHandler.UpdateProfile)
			r.Post("/products/{id}/subprojects", productHandler.AddSubproject)
			r.Delete("/products/{id}/subprojects/{subId}", productHandler.RemoveSubproject)
			r.Post("/products/{id}/users", productHandler.CreateUserAndSubscribe)

			r.Get("/products/mine", productHandler.ListMine)
			r.Get("/products/browse", productHandler.ListBrowse)
			r.Post("/products/{id}/admin-requests", productHandler.RequestAdmin)
			r.Get("/products/{id}/admin-requests", productHandler.ListAdminRequests)
			r.Post("/products/{id}/admin-requests/{requestId}/decide", productHandler.DecideAdminRequest)
			r.Post("/products/{id}/admin", productHandler.PromoteAdmin)
			r.Get("/products/{id}/customers", productHandler.ListCustomers)

			r.Get("/products/{id}/monitor", productMonitorHandler.Overview)
			r.Get("/products/{id}/monitor/activity", productMonitorHandler.Activity)
			r.Get("/products/{id}/monitor/health", productMonitorHandler.HealthHistory)
			r.Post("/products/{id}/monitor/check", productMonitorHandler.CheckNow)
			r.Post("/products/{id}/monitor/config", productMonitorHandler.SetConfig)
		})
	})

	log.Printf("platform-identity-service listening on :%s", cfg.Port)
	if err := http.ListenAndServe(":"+cfg.Port, r); err != nil {
		log.Fatalf("server error: %v", err)
	}
}
