package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultMaxEnvironments = 30
	DefaultPerIPLimit      = 3
	DefaultPerIPWindow     = time.Hour
	DefaultGlobalLimit     = 5
	DefaultGlobalWindow    = time.Minute
)

type Config struct {
	EntryPath       string
	HMACKey         string
	MaxEnvironments int
	PerIPLimit      int
	PerIPWindow     time.Duration
	GlobalLimit     int
	GlobalWindow    time.Duration
}

func Load(dev bool) (Config, error) {
	var cfg Config

	cfg.EntryPath = strings.TrimSpace(os.Getenv("ENTRY_PATH"))
	if cfg.EntryPath == "" {
		return Config{}, errors.New("ENTRY_PATH must not be empty")
	}
	if !strings.HasPrefix(cfg.EntryPath, "/") {
		return Config{}, errors.New("ENTRY_PATH must start with /")
	}
	if !dev && cfg.EntryPath == "/" {
		return Config{}, errors.New("ENTRY_PATH must not be /")
	}

	cfg.HMACKey = strings.TrimSpace(os.Getenv("HMAC_KEY"))
	if !dev && cfg.HMACKey == "" {
		return Config{}, errors.New("HMAC_KEY must not be empty")
	}

	var err error
	if cfg.MaxEnvironments, err = parsePositive("MAX_ENVIRONMENTS", DefaultMaxEnvironments, strconv.Atoi); err != nil {
		return Config{}, err
	}
	if cfg.PerIPLimit, err = parsePositive("PER_IP_LIMIT", DefaultPerIPLimit, strconv.Atoi); err != nil {
		return Config{}, err
	}
	if cfg.PerIPWindow, err = parsePositive("PER_IP_WINDOW", DefaultPerIPWindow, time.ParseDuration); err != nil {
		return Config{}, err
	}
	if cfg.GlobalLimit, err = parsePositive("GLOBAL_LIMIT", DefaultGlobalLimit, strconv.Atoi); err != nil {
		return Config{}, err
	}
	if cfg.GlobalWindow, err = parsePositive("GLOBAL_WINDOW", DefaultGlobalWindow, time.ParseDuration); err != nil {
		return Config{}, err
	}

	return cfg, nil
}

func parsePositive[T ~int | ~int64](key string, def T, parse func(string) (T, error)) (T, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def, nil
	}
	val, err := parse(v)
	if err != nil {
		return 0, fmt.Errorf("parse error: invalid %s: %w", key, err)
	}
	if val <= 0 {
		return 0, fmt.Errorf("%s must be positive", key)
	}
	return val, nil
}
