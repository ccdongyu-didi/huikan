package app

import (
	"os"
	"path/filepath"
	"strings"
)

func legacyIdentity() string {
	return envOr("AUTH_DB_PATH", filepath.Join(filepath.Dir(legacyTrades()), "system.db"))
}

func legacyTrades() string { return envOr("DB_PATH", "data/trades.db") }
func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}
func configValue(key string) string {
	if s, ok := os.LookupEnv(key); ok {
		return s
	}
	path := "data/huikan.env"
	if key == "MYSQL_PASSWORD" {
		path = "data/mysql.env"
	}
	data, _ := os.ReadFile(path)
	for _, line := range strings.Split(string(data), "\n") {
		if s, ok := strings.CutPrefix(strings.TrimSpace(line), key+"="); ok {
			return s
		}
	}
	return ""
}
