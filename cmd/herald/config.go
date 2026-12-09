package main

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
)

// config is everything herald reads from the environment. Secrets come only
// from here and are never logged.
type config struct {
	addr        string     // HERALD_ADDR, default ":8080"
	databaseURL string     // HERALD_DATABASE_URL, required
	logLevel    slog.Level // HERALD_LOG_LEVEL: debug | info | warn | error, default info
}

func loadConfig(getenv func(string) string) (config, error) {
	c := config{addr: getenv("HERALD_ADDR"), databaseURL: getenv("HERALD_DATABASE_URL")}
	if c.addr == "" {
		c.addr = ":8080"
	}
	if c.databaseURL == "" {
		return config{}, errors.New("HERALD_DATABASE_URL is not set (see .env.example)")
	}
	if lvl := getenv("HERALD_LOG_LEVEL"); lvl != "" {
		if err := c.logLevel.UnmarshalText([]byte(strings.ToLower(lvl))); err != nil {
			return config{}, fmt.Errorf("HERALD_LOG_LEVEL %q: use debug, info, warn or error", lvl)
		}
	}
	return c, nil
}
