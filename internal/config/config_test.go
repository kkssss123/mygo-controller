package config_test

import (
	"testing"
	"time"

	"github.com/kkssss123/mygo-controller/internal/config"
)

var envKeys = []string{
	"MCTR_ENTRY_PATH", "MCTR_HMAC_KEY", "MCTR_MAX_ENVIRONMENTS",
	"MCTR_PER_IP_LIMIT", "MCTR_PER_IP_WINDOW", "MCTR_GLOBAL_LIMIT",
	"MCTR_GLOBAL_WINDOW", "MCTR_TRUSTED_PROXIES", "MCTR_DOCKER_IMAGE",
	"MCTR_DOCKER_USER", "MCTR_DATA_DIR", "MCTR_TENANTS_DIR",
}

func setEnv(t *testing.T, env map[string]string) {
	t.Helper()
	for _, k := range envKeys {
		t.Setenv(k, "")
	}

	for k, v := range env {
		t.Setenv(k, v)
	}
}

func TestLoad(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		dev     bool
		want    config.Config
		wantErr bool
	}{
		{
			name: "prod defaults",
			env: map[string]string{
				"MCTR_ENTRY_PATH": "/demo",
				"MCTR_HMAC_KEY":   "secret-key",
			},
			dev: false,
			want: config.Config{
				EntryPath:       "/demo",
				HMACKey:         "secret-key",
				MaxEnvironments: config.DefaultMaxEnvironments,
				PerIPLimit:      config.DefaultPerIPLimit,
				PerIPWindow:     config.DefaultPerIPWindow,
				GlobalLimit:     config.DefaultGlobalLimit,
				GlobalWindow:    config.DefaultGlobalWindow,
			},
		},
		{
			name: "dev allows root entry path and empty hmac key",
			env: map[string]string{
				"MCTR_ENTRY_PATH": "/",
			},
			dev: true,
			want: config.Config{
				EntryPath:       "/",
				HMACKey:         "",
				MaxEnvironments: config.DefaultMaxEnvironments,
				PerIPLimit:      config.DefaultPerIPLimit,
				PerIPWindow:     config.DefaultPerIPWindow,
				GlobalLimit:     config.DefaultGlobalLimit,
				GlobalWindow:    config.DefaultGlobalWindow,
			},
		},
		{
			name: "override all limits",
			env: map[string]string{
				"MCTR_ENTRY_PATH":       " /custom-demo ",
				"MCTR_HMAC_KEY":         " another-secret ",
				"MCTR_MAX_ENVIRONMENTS": "50",
				"MCTR_PER_IP_LIMIT":     "10",
				"MCTR_PER_IP_WINDOW":    "30m",
				"MCTR_GLOBAL_LIMIT":     "20",
				"MCTR_GLOBAL_WINDOW":    "2m",
			},
			dev: false,
			want: config.Config{
				EntryPath:       "/custom-demo",
				HMACKey:         "another-secret",
				MaxEnvironments: 50,
				PerIPLimit:      10,
				PerIPWindow:     30 * time.Minute,
				GlobalLimit:     20,
				GlobalWindow:    2 * time.Minute,
			},
		},
		{
			name: "docker settings are trimmed",
			env: map[string]string{
				"MCTR_ENTRY_PATH":      "/demo",
				"MCTR_HMAC_KEY":        "secret-key",
				"MCTR_DOCKER_IMAGE":    " mygo:v2.0.1-dev ",
				"MCTR_DOCKER_USER":     " 1001:109 ",
				"MCTR_DATA_DIR":        " /srv/mygo/data ",
				"MCTR_TENANTS_DIR":     " /srv/mygo/tenants ",
				"MCTR_TRUSTED_PROXIES": " 10.0.0.0/8 ",
			},
			dev: false,
			want: config.Config{
				EntryPath:       "/demo",
				HMACKey:         "secret-key",
				MaxEnvironments: config.DefaultMaxEnvironments,
				PerIPLimit:      config.DefaultPerIPLimit,
				PerIPWindow:     config.DefaultPerIPWindow,
				GlobalLimit:     config.DefaultGlobalLimit,
				GlobalWindow:    config.DefaultGlobalWindow,
				Image:           "mygo:v2.0.1-dev",
				User:            "1001:109",
				DataDir:         "/srv/mygo/data",
				TenantsDir:      "/srv/mygo/tenants",
				TrustedProxies:  "10.0.0.0/8",
			},
		},
		{
			name:    "missing entry path",
			env:     map[string]string{"MCTR_HMAC_KEY": "secret-key"},
			dev:     false,
			wantErr: true,
		},
		{
			name:    "missing entry path in dev",
			env:     map[string]string{},
			dev:     true,
			wantErr: true,
		},
		{
			name: "entry path without leading slash",
			env: map[string]string{
				"MCTR_ENTRY_PATH": "demo",
				"MCTR_HMAC_KEY":   "secret-key",
			},
			dev:     false,
			wantErr: true,
		},
		{
			name: "prod rejects root entry path",
			env: map[string]string{
				"MCTR_ENTRY_PATH": "/",
				"MCTR_HMAC_KEY":   "secret-key",
			},
			dev:     false,
			wantErr: true,
		},
		{
			name: "prod rejects missing hmac key",
			env: map[string]string{
				"MCTR_ENTRY_PATH": "/demo",
			},
			dev:     false,
			wantErr: true,
		},
		{
			name: "invalid max environments",
			env: map[string]string{
				"MCTR_ENTRY_PATH":       "/demo",
				"MCTR_HMAC_KEY":         "secret-key",
				"MCTR_MAX_ENVIRONMENTS": "abc",
			},
			dev:     false,
			wantErr: true,
		},
		{
			name: "zero max environments",
			env: map[string]string{
				"MCTR_ENTRY_PATH":       "/demo",
				"MCTR_HMAC_KEY":         "secret-key",
				"MCTR_MAX_ENVIRONMENTS": "0",
			},
			dev:     false,
			wantErr: true,
		},
		{
			name: "negative per ip limit",
			env: map[string]string{
				"MCTR_ENTRY_PATH":   "/demo",
				"MCTR_HMAC_KEY":     "secret-key",
				"MCTR_PER_IP_LIMIT": "-1",
			},
			dev:     false,
			wantErr: true,
		},
		{
			name: "invalid per ip window",
			env: map[string]string{
				"MCTR_ENTRY_PATH":    "/demo",
				"MCTR_HMAC_KEY":      "secret-key",
				"MCTR_PER_IP_WINDOW": "1hour",
			},
			dev:     false,
			wantErr: true,
		},
		{
			name: "zero global limit",
			env: map[string]string{
				"MCTR_ENTRY_PATH":   "/demo",
				"MCTR_HMAC_KEY":     "secret-key",
				"MCTR_GLOBAL_LIMIT": "0",
			},
			dev:     false,
			wantErr: true,
		},
		{
			name: "negative global window",
			env: map[string]string{
				"MCTR_ENTRY_PATH":    "/demo",
				"MCTR_HMAC_KEY":      "secret-key",
				"MCTR_GLOBAL_WINDOW": "-5s",
			},
			dev:     false,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setEnv(t, tt.env)

			got, err := config.Load(tt.dev)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Load(dev=%v) error = %v, wantErr = %v", tt.dev, err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if got != tt.want {
				t.Errorf("Load(dev=%v) = %+v, want %+v", tt.dev, got, tt.want)
			}
		})
	}
}
