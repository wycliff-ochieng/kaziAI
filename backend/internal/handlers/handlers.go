package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// RespondJSON is a utility helper to write JSON HTTP responses.
func RespondJSON(w http.ResponseWriter, status int, payload interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// RespondError is a utility helper to write JSON error responses.
func RespondError(w http.ResponseWriter, status int, message string) {
	RespondJSON(w, status, map[string]string{"error": message})
}

// HealthCheck godoc
// @Summary System Health
// @Description returns system health status
// @Tags System
// @Produce json
// @Success 200 {object} map[string]string
// @Router /health [get]
func HealthCheck(w http.ResponseWriter, r *http.Request) {
	RespondJSON(w, http.StatusOK, map[string]string{
		"status":  "up",
		"service": "ERPAgent Gateway (Gorilla Mux)",
	})
}

// ReadyCheck is a named dependency probe evaluated by Ready.
type ReadyCheck struct {
	Name string
	Ping func(context.Context) error
}

// Ready is a deep readiness check: it returns 200 only when every dependency
// (Postgres, Redis) responds within the timeout, and 503 otherwise.
func Ready(checks []ReadyCheck) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()

		results := make(map[string]string, len(checks))
		failed := false
		for _, c := range checks {
			if err := c.Ping(ctx); err != nil {
				results[c.Name] = "down: " + err.Error()
				failed = true
			} else {
				results[c.Name] = "up"
			}
		}

		if failed {
			RespondJSON(w, http.StatusServiceUnavailable, map[string]any{
				"status": "not_ready",
				"checks": results,
			})
			return
		}
		RespondJSON(w, http.StatusOK, map[string]any{
			"status": "ready",
			"checks": results,
		})
	}
}
