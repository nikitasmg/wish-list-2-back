// auth-audit only reads aggregate counts. It never writes mappings or prints credentials.
package main

import (
	"encoding/json"
	"log"
	"main/config"
	"main/internal/repo/persistent"
	"main/pkg/postgres"
	"os"
)

func main() {
	cfg, err := config.LoadConfig()
	if err != nil {
		log.Fatal("configuration unavailable")
	}
	db, err := postgres.New(cfg.DB)
	if err != nil {
		log.Fatal("database unavailable")
	}
	report, err := persistent.ReadAuthAudit(db)
	if err != nil {
		log.Fatal("audit failed")
	}
	if err = json.NewEncoder(os.Stdout).Encode(report); err != nil {
		log.Fatal("output failed")
	}
}
