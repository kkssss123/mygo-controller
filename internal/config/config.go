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
	DefaultAddr            = ":8080"
	DefaultMaxEnvironments = 30
	DefaultPerIPLimit      = 3
	DefaultPerIPWindow     = time.Hour
	DefaultGlobalLimit     = 5
	DefaultGlobalWindow    = time.Minute
)

type Config struct {
	Addr            string
	BaseDomain      string
	EntryPath       string
	HMACKey         string
	MaxEnvironments int
	PerIPLimit      int
	PerIPWindow     time.Duration
	GlobalLimit     int
	GlobalWindow    time.Duration
	TrustedProxies  string
	Image           string
	User            string
	DataDir         string
	TenantsDir      string
}

func Load() (Config, error) {
	var cfg Config

	if cfg.Addr = strings.TrimSpace(os.Getenv("MCTR_ADDR")); cfg.Addr == "" {
		cfg.Addr = DefaultAddr
	}

	cfg.BaseDomain = strings.Trim(strings.ToLower(strings.TrimSpace(os.Getenv("MCTR_BASE_DOMAIN"))), ".")
	if cfg.BaseDomain == "" {
		return Config{}, errors.New("MCTR_BASE_DOMAIN must not be empty")
	}

	cfg.EntryPath = strings.TrimSpace(os.Getenv("MCTR_ENTRY_PATH"))
	if cfg.EntryPath == "" {
		return Config{}, errors.New("MCTR_ENTRY_PATH must not be empty")
	}
	if !strings.HasPrefix(cfg.EntryPath, "/") {
		return Config{}, errors.New("MCTR_ENTRY_PATH must start with /")
	}
	if cfg.EntryPath == "/" {
		return Config{}, errors.New("MCTR_ENTRY_PATH must not be /")
	}

	cfg.HMACKey = strings.TrimSpace(os.Getenv("MCTR_HMAC_KEY"))
	if cfg.HMACKey == "" {
		return Config{}, errors.New("MCTR_HMAC_KEY must not be empty")
	}

	var err error
	if cfg.MaxEnvironments, err = parsePositive("MCTR_MAX_ENVIRONMENTS", DefaultMaxEnvironments, strconv.Atoi); err != nil {
		return Config{}, err
	}
	if cfg.PerIPLimit, err = parsePositive("MCTR_PER_IP_LIMIT", DefaultPerIPLimit, strconv.Atoi); err != nil {
		return Config{}, err
	}
	if cfg.PerIPWindow, err = parsePositive("MCTR_PER_IP_WINDOW", DefaultPerIPWindow, time.ParseDuration); err != nil {
		return Config{}, err
	}
	if cfg.GlobalLimit, err = parsePositive("MCTR_GLOBAL_LIMIT", DefaultGlobalLimit, strconv.Atoi); err != nil {
		return Config{}, err
	}
	if cfg.GlobalWindow, err = parsePositive("MCTR_GLOBAL_WINDOW", DefaultGlobalWindow, time.ParseDuration); err != nil {
		return Config{}, err
	}

	cfg.TrustedProxies = strings.TrimSpace(os.Getenv("MCTR_TRUSTED_PROXIES"))
	cfg.Image = strings.TrimSpace(os.Getenv("MCTR_DOCKER_IMAGE"))
	cfg.User = strings.TrimSpace(os.Getenv("MCTR_DOCKER_USER"))
	cfg.DataDir = strings.TrimSpace(os.Getenv("MCTR_DATA_DIR"))
	cfg.TenantsDir = strings.TrimSpace(os.Getenv("MCTR_TENANTS_DIR"))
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
