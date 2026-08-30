// Command alertroster-ari is a voice-escalation engine for Asterisk, built on
// the Asterisk REST Interface (ARI). It exposes a small HTTP API: POST an alert
// and it calls a roster of people in turn, plays a message, and escalates until
// someone acknowledges by pressing a digit. Optionally it also blasts the alert
// out a paging/PA endpoint in parallel.
//
// It is the open-source telephony connector for AlertRoster, but depends on
// nothing AlertRoster-specific: any monitoring system that can POST JSON can
// drive it.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/CyCoreSystems/ari/v6/client/native"

	"github.com/CloudBedrock/alertroster-ari/internal/config"
	"github.com/CloudBedrock/alertroster-ari/internal/escalation"
)

func main() {
	cfgPath := flag.String("config", "config.yaml", "path to config file")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	log.Info("connecting to ARI", "url", cfg.ARI.URL, "app", cfg.ARI.Application)
	cl, err := native.Connect(&native.Options{
		Application:  cfg.ARI.Application,
		URL:          cfg.ARI.URL,
		WebsocketURL: cfg.ARI.WebsocketURL,
		Username:     cfg.ARI.Username,
		Password:     cfg.ARI.Password,
	})
	if err != nil {
		log.Error("ari connect", "err", err)
		os.Exit(1)
	}
	defer cl.Close()

	eng := escalation.New(cl, cfg, log)
	go eng.Run(ctx)

	srv := &http.Server{
		Addr:              cfg.HTTP.Listen,
		Handler:           routes(eng, cfg, log),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()

	log.Info("listening", "addr", cfg.HTTP.Listen)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Error("http server", "err", err)
		os.Exit(1)
	}
	log.Info("shut down")
}

// alertRequest is the POST /alert body. All fields are optional; omitted fields
// fall back to configured defaults.
type alertRequest struct {
	Message string          `json:"message,omitempty"` // reserved for future TTS; currently informational
	Sound   string          `json:"sound,omitempty"`   // Asterisk sound name to play, overrides config
	Roster  []config.Member `json:"roster,omitempty"`  // escalation order, overrides config default
}

func routes(eng *escalation.Engine, cfg *config.Config, log *slog.Logger) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})

	mux.HandleFunc("POST /alert", func(w http.ResponseWriter, r *http.Request) {
		var req alertRequest
		if r.Body != nil {
			// An empty body is fine — it means "use all defaults".
			_ = json.NewDecoder(r.Body).Decode(&req)
		}
		log.Info("alert received", "roster_len", len(req.Roster), "sound", req.Sound)

		// Run the escalation with its own context so it survives the HTTP request
		// returning; the API responds immediately with an accepted status and the
		// escalation continues in the background.
		go func() {
			res := eng.Escalate(context.Background(), req.Roster, req.Sound)
			log.Info("escalation complete",
				"acknowledged", res.Acknowledged,
				"acked_by", res.AckedBy,
				"attempts", len(res.Attempts),
				"duration", res.Duration.String())
		}()

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "escalation started"})
	})

	return mux
}
