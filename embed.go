package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

func loadExternalConfig() (tursoURL, tursoToken string) {
	candidates := []string{
		filepath.Join(getDataDir(), "config.json"),
		"config.json",
	}
	for _, p := range candidates {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var cfg struct {
			TursoURL   string `json:"turso_url"`
			TursoToken string `json:"turso_token"`
		}
		if json.Unmarshal(data, &cfg) == nil && (cfg.TursoURL != "" || cfg.TursoToken != "") {
			return cfg.TursoURL, cfg.TursoToken
		}
	}
	return "", ""
}
