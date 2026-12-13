package store

import (
	"fmt"
	"strings"

	"jobber/internal/config"
)

// Open initializes PostgresStore when JOBBER_STORE_DRIVER=postgres, or LocalStore by default.
func Open(cfg *config.AppConfig) (Repository, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.Env.StoreDriver)) {
	case "postgres", "postgresql", "pg":
		return NewPostgresStore(cfg.Env.DatabaseURL)
	case "local", "json", "":
		return NewLocalStore(cfg.Env.LocalDataPath)
	default:
		return nil, fmt.Errorf("unknown JOBBER_STORE_DRIVER '%s' (expected 'local' or 'postgres')", cfg.Env.StoreDriver)
	}
}
