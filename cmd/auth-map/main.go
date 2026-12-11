// auth-map defaults to read-only validation. --apply requires an explicitly approved mapping.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"main/config"
	"main/internal/repo/persistent"
	"main/pkg/postgres"
	"os"
)

func main() {
	file := flag.String("file", "", "reviewed mapping JSON outside the repository")
	apply := flag.Bool("apply", false, "write the reviewed mapping (requires explicit operator authorization)")
	flag.Parse()
	if *file == "" {
		flag.Usage()
		os.Exit(2)
	}
	f, err := os.Open(*file)
	if err != nil {
		log.Fatal("cannot read mapping")
	}
	defer f.Close()
	var mappings []persistent.AuthMapping
	decoder := json.NewDecoder(io.LimitReader(f, 1024*1024))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&mappings); err != nil {
		log.Fatal("invalid mapping JSON")
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		log.Fatal("unexpected trailing mapping data")
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		log.Fatal("invalid configuration")
	}
	db, err := postgres.New(cfg.DB)
	if err != nil {
		log.Fatal("database unavailable")
	}
	if err = persistent.ValidateAuthMappings(context.Background(), db, mappings, *apply); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Validated %d mappings; applied=%t\n", len(mappings), *apply)
}
