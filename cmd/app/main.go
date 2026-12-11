package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"main/config"
	"main/internal/app"
)

func main() {
	cfg, err := config.LoadConfig()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	if cfg.Auth.MigrationAuditOnly {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := app.WriteAuthAudit(ctx, cfg.DB, os.Stdout); err != nil {
			log.Fatal(err)
		}
		log.Print("auth audit-only: complete; no migrations or HTTP server started; waiting for shutdown; remove AUTH_MIGRATION_AUDIT_ONLY to resume normal startup")
		<-ctx.Done()
		return
	}
	app.Run(cfg)
}
