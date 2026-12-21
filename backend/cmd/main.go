package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gorilla/mux"

	"erpagent-backend/internal/audit"
	"erpagent-backend/internal/auth"
	"erpagent-backend/internal/chathistory"
	"erpagent-backend/internal/config"
	"erpagent-backend/internal/connectors"
	"erpagent-backend/internal/database"
	"erpagent-backend/internal/handlers"
	"erpagent-backend/internal/llmsettings"
	"erpagent-backend/internal/realtime"
	"erpagent-backend/middleware"
)

// fatalInProduction prevents a production process from silently running on
// in-memory stores after a database or cache outage.
func fatalInProduction(cfg *config.Config, format string, args ...any) {
	if cfg.Environment == "production" {
		log.Fatalf(format, args...)
	}
	log.Printf(format, args...)
}

func corsMiddleware(cfg *config.Config) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if origin := r.Header.Get("Origin"); origin != "" {
				parsed, err := url.Parse(origin)
				allowed := err == nil && (parsed.Host == r.Host ||
					(cfg.Environment != "production" && (parsed.Hostname() == "localhost" || parsed.Hostname() == "127.0.0.1")))
				if allowed {
					w.Header().Set("Access-Control-Allow-Origin", origin)
					w.Header().Set("Vary", "Origin")
					w.Header().Set("Access-Control-Allow-Credentials", "true")
				}
			}
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Tenant-ID, X-Internal-Token")

			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusOK)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// @title ERPAgent Universal Gateway API
// @version 1.0
// @description Gorilla Mux API Gateway connecting frontend client prompts to AI Engine and ERP Connectors (Odoo, SAP, Dynamics).
// @host localhost:3000
// @BasePath /api/v1
func main() {
	cfg := config.LoadConfig()
	// MIGRATE_ONLY runs the embedded idempotent migrations and exits; used by
	// the pre-deploy Kubernetes Job.
	migrateOnly := os.Getenv("MIGRATE_ONLY") == "1"

	r := mux.NewRouter()

	// Global Middlewares
	r.Use(corsMiddleware(cfg))
	r.Use(middleware.Logger)
	r.Use(middleware.Recover)

	// API Subrouter (/api/v1)
	api := r.PathPrefix("/api/v1").Subrouter()

	// Public System Health
	api.HandleFunc("/health", handlers.HealthCheck).Methods(http.MethodGet)

	// Single multiplexed WebSocket: chat stream + tenant activity (locked Q7).
	// Tenant/conversation travel via query params (browsers can't set WS headers).
	var chatStore realtime.Store = realtime.NewMemoryStore()
	if !migrateOnly {
		redisAttempts := 1
		if cfg.Environment == "production" {
			redisAttempts = 30
		}
		if rs, err := realtime.NewRedisStoreWithRetry(cfg.RedisURL, redisAttempts); err != nil {
			fatalInProduction(cfg, "Redis unavailable at %s (%v); refusing to use in-memory chat state", cfg.RedisURL, err)
		} else {
			chatStore = rs
		}
	}

	// Shared Postgres pool for audit + connectors (locked Q8/Q9).
	// Falls back to in-memory stores when PG is unreachable (local dev).
	pg, pgErr := database.OpenPostgres(cfg)
	if pgErr != nil {
		fatalInProduction(cfg, "Postgres unavailable (%v); refusing to use in-memory stores", pgErr)
	}

	// Immutable audit trail (locked Q8).
	var auditStore audit.Store = audit.NewMemoryStore()
	if pg != nil {
		if ps, err := audit.NewPostgresStore(pg); err != nil {
			fatalInProduction(cfg, "Audit migrate failed (%v)", err)
		} else {
			auditStore = ps
		}
	}

	// Tenant ERP connectors (locked Q9).
	var connStore connectors.Store = connectors.NewMemoryStore()
	if pg != nil {
		if cs, err := connectors.NewPostgresStore(pg); err != nil {
			fatalInProduction(cfg, "Connectors migrate failed (%v)", err)
		} else {
			connStore = cs
		}
	}
	handlers.GlobalConnStore = connStore

	// Accounts and sessions. Postgres is required for multi-user production;
	// memory keeps local dev usable without PG.
	var authStore auth.Store = auth.NewMemoryStore()
	if pg != nil {
		if as, err := auth.NewPostgresStore(pg); err != nil {
			fatalInProduction(cfg, "Auth migrate failed (%v)", err)
		} else {
			authStore = as
		}
	}

	// Durable chat history (browsable conversations).
	var historyStore chathistory.Store = chathistory.NewMemoryStore()
	if pg != nil {
		if hs, err := chathistory.NewPostgresStore(pg); err != nil {
			fatalInProduction(cfg, "Chat history migrate failed (%v)", err)
		} else {
			historyStore = hs
		}
	}

	// Runtime LLM settings (UI-managed, encrypted at rest).
	var llmStore llmsettings.Store = llmsettings.NewMemoryStore()
	if pg != nil {
		if ls, err := llmsettings.NewPostgresStore(pg, cfg.SettingsEncryptionKey); err != nil {
			fatalInProduction(cfg, "LLM settings migrate failed (%v)", err)
		} else {
			llmStore = ls
		}
	}

	// Deep readiness check: Postgres and Redis must both respond.
	var readyChecks []handlers.ReadyCheck
	if pg != nil {
		readyChecks = append(readyChecks, handlers.ReadyCheck{Name: "postgres", Ping: pg.PingContext})
	}
	if rs, ok := chatStore.(*realtime.RedisStore); ok {
		readyChecks = append(readyChecks, handlers.ReadyCheck{Name: "redis", Ping: rs.Ping})
	}
	api.HandleFunc("/ready", handlers.Ready(readyChecks)).Methods(http.MethodGet)

	if migrateOnly {
		log.Printf("MIGRATE_ONLY set: migrations applied; exiting")
		if pg != nil {
			_ = pg.Close()
		}
		return
	}

	api.HandleFunc("/ws", handlers.ChatSocket(cfg, chatStore, auditStore, connStore, authStore, historyStore))
	// Internal config pull for the AI engine; protected by INTERNAL_API_TOKEN.
	api.HandleFunc("/internal/llm-config", handlers.InternalLLMConfig(llmStore, cfg)).Methods(http.MethodGet)

	// Public account endpoints.
	api.HandleFunc("/auth/register", handlers.Register(authStore, cfg)).Methods(http.MethodPost)
	api.HandleFunc("/auth/login", handlers.Login(authStore, cfg)).Methods(http.MethodPost)
	api.HandleFunc("/auth/logout", handlers.Logout(authStore, cfg)).Methods(http.MethodPost)

	// Protected Subrouter with session auth.
	protected := api.PathPrefix("/").Subrouter()
	protected.Use(middleware.Auth(authStore, cfg.InternalAPIToken, cfg.Environment))

	// Account profile.
	protected.HandleFunc("/auth/me", handlers.Me(authStore)).Methods(http.MethodGet)
	protected.HandleFunc("/auth/profile", handlers.UpdateProfile(authStore)).Methods(http.MethodPatch)
	protected.HandleFunc("/auth/password", handlers.ChangePassword(authStore)).Methods(http.MethodPost)

	// Browsable chat history.
	protected.HandleFunc("/chats", handlers.ListChats(historyStore)).Methods(http.MethodGet)
	protected.HandleFunc("/chats/{id}", handlers.GetChat(historyStore)).Methods(http.MethodGet)
	protected.HandleFunc("/chats/{id}", handlers.DeleteChat(historyStore)).Methods(http.MethodDelete)

	// AI Intent & Natural Language Chat Endpoints
	protected.HandleFunc("/chat", handlers.HandleChat(cfg)).Methods(http.MethodPost)
	protected.HandleFunc("/intents", handlers.HandleChat(cfg)).Methods(http.MethodPost)

	// Sales App REST API Endpoints
	sales := protected.PathPrefix("/sales").Subrouter()
	sales.HandleFunc("/customers", handlers.GetCustomers(cfg)).Methods(http.MethodGet)
	sales.HandleFunc("/customers/count", handlers.CountCustomers(cfg)).Methods(http.MethodGet)
	sales.HandleFunc("/products", handlers.GetProducts(cfg)).Methods(http.MethodGet)
	sales.HandleFunc("/products/count", handlers.CountProducts(cfg)).Methods(http.MethodGet)
	sales.HandleFunc("/orders", handlers.GetSaleOrders(cfg)).Methods(http.MethodGet)
	sales.HandleFunc("/orders/count", handlers.CountSaleOrders(cfg)).Methods(http.MethodGet)
	sales.HandleFunc("/orders", handlers.CreateSaleOrder(cfg)).Methods(http.MethodPost)
	sales.HandleFunc("/orders/{id}", handlers.GetSaleOrderByID(cfg)).Methods(http.MethodGet)
	sales.HandleFunc("/orders/{id}/confirm", handlers.ConfirmSaleOrder(cfg)).Methods(http.MethodPost)
	sales.HandleFunc("/orders/{id}/cancel", handlers.CancelSaleOrder(cfg)).Methods(http.MethodPost)
	sales.HandleFunc("/orders/{id}/deliver", handlers.DeliverSaleOrder(cfg)).Methods(http.MethodPost)
	sales.HandleFunc("/orders/{id}/invoice", handlers.CreateInvoice(cfg)).Methods(http.MethodPost)
	sales.HandleFunc("/invoices", handlers.GetInvoices(cfg)).Methods(http.MethodGet)
	sales.HandleFunc("/invoices/count", handlers.CountInvoices(cfg)).Methods(http.MethodGet)
	sales.HandleFunc("/invoices/{id}/post", handlers.PostInvoice(cfg)).Methods(http.MethodPost)

	// Purchase App REST API Endpoints (canonical; ERP mapping lives in adapters)
	purchase := protected.PathPrefix("/purchase").Subrouter()
	purchase.HandleFunc("/vendors", handlers.GetVendors(cfg)).Methods(http.MethodGet)
	purchase.HandleFunc("/vendors/count", handlers.CountVendors(cfg)).Methods(http.MethodGet)
	purchase.HandleFunc("/orders", handlers.GetPurchaseOrders(cfg)).Methods(http.MethodGet)
	purchase.HandleFunc("/orders", handlers.CreateRFQ(cfg)).Methods(http.MethodPost)
	purchase.HandleFunc("/orders/{id}", handlers.GetPurchaseOrderByID(cfg)).Methods(http.MethodGet)
	purchase.HandleFunc("/orders/{id}/confirm", handlers.ConfirmPurchaseOrder(cfg)).Methods(http.MethodPost)
	purchase.HandleFunc("/orders/{id}/cancel", handlers.CancelPurchaseOrder(cfg)).Methods(http.MethodPost)
	purchase.HandleFunc("/orders/{id}/receive", handlers.ReceivePurchaseOrder(cfg)).Methods(http.MethodPost)
	purchase.HandleFunc("/orders/{id}/bill", handlers.CreateVendorBill(cfg)).Methods(http.MethodPost)
	purchase.HandleFunc("/bills", handlers.GetVendorBills(cfg)).Methods(http.MethodGet)
	purchase.HandleFunc("/bills/{id}/post", handlers.PostVendorBill(cfg)).Methods(http.MethodPost)

	// Immutable audit trail (locked Q8)
	protected.HandleFunc("/audit", handlers.GetAuditEvents(auditStore, cfg)).Methods(http.MethodGet)
	protected.HandleFunc("/audit/export", handlers.ExportAuditCSV(auditStore, cfg)).Methods(http.MethodGet)
	protected.HandleFunc("/audit/verify", handlers.VerifyAuditChain(auditStore, cfg)).Methods(http.MethodGet)

	// Tenant ERP connectors (locked Q9)
	protected.HandleFunc("/connectors", handlers.ListConnectors(connStore, cfg)).Methods(http.MethodGet)
	protected.HandleFunc("/connectors", handlers.UpsertConnector(connStore, cfg)).Methods(http.MethodPost)
	protected.HandleFunc("/connectors/test", handlers.TestConnectorAdhoc(connStore, cfg)).Methods(http.MethodPost)
	protected.HandleFunc("/connectors/{name}", handlers.DeleteConnector(connStore, cfg)).Methods(http.MethodDelete)
	protected.HandleFunc("/connectors/{name}/test", handlers.TestConnectorStored(connStore, cfg)).Methods(http.MethodPost)

	// Runtime AI model settings, editable from the workspace UI.
	protected.HandleFunc("/settings/llm", handlers.GetLLMSettings(llmStore, authStore, cfg)).Methods(http.MethodGet)
	protected.HandleFunc("/settings/llm", handlers.SaveLLMSettings(llmStore, authStore, cfg)).Methods(http.MethodPost)
	protected.HandleFunc("/settings/llm/test", handlers.TestLLMSettings(llmStore, authStore, cfg)).Methods(http.MethodPost)

	srv := &http.Server{
		Handler:           r,
		Addr:              ":" + cfg.Port,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	if cfg.Environment == "production" && cfg.AdminEmail == "" {
		log.Printf("WARNING: ADMIN_EMAIL is not set; deployment-wide AI model settings are disabled")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go func() {
		log.Printf("Starting ERPAgent Gateway (Gorilla Mux) on port %s", cfg.Port)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("gateway server failed: %v", err)
		}
	}()

	<-ctx.Done()
	log.Printf("Shutting down gateway")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("gateway shutdown error: %v", err)
	}
}
