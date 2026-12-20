package env

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/moby/moby/client"
)

func TestNewDockerValidation(t *testing.T) {
	cli := &client.Client{}
	absData := t.TempDir()
	absTenants := t.TempDir()
	fileAsTenants := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(fileAsTenants, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		cli     *client.Client
		cfg     DockerConfig
		wantErr bool
	}{
		{
			name: "valid config",
			cli:  cli,
			cfg:  DockerConfig{Image: "mygo:dev", DataDir: absData, TenantsDir: absTenants},
		},
		{
			name:    "nil client",
			cli:     nil,
			cfg:     DockerConfig{Image: "mygo:dev", DataDir: absData, TenantsDir: absTenants},
			wantErr: true,
		},
		{
			name:    "empty image",
			cli:     cli,
			cfg:     DockerConfig{Image: "", DataDir: absData, TenantsDir: absTenants},
			wantErr: true,
		},
		{
			name:    "relative data dir",
			cli:     cli,
			cfg:     DockerConfig{Image: "mygo:dev", DataDir: "./data", TenantsDir: absTenants},
			wantErr: true,
		},
		{
			name:    "relative tenants dir",
			cli:     cli,
			cfg:     DockerConfig{Image: "mygo:dev", DataDir: absData, TenantsDir: "~/tenants"},
			wantErr: true,
		},
		{
			name:    "tenants dir is a file",
			cli:     cli,
			cfg:     DockerConfig{Image: "mygo:dev", DataDir: absData, TenantsDir: fileAsTenants},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewDocker(tc.cli, tc.cfg)
			if (err != nil) != tc.wantErr {
				t.Fatalf("NewDocker() err = %v, wantErr = %v", err, tc.wantErr)
			}
		})
	}
}

func TestNewDockerCreatesTenantsDir(t *testing.T) {
	cli := &client.Client{}
	absData := t.TempDir()
	missingTenants := filepath.Join(t.TempDir(), "tenants")

	if _, err := NewDocker(cli, DockerConfig{
		Image:      "mygo:dev",
		DataDir:    absData,
		TenantsDir: missingTenants,
	}); err != nil {
		t.Fatalf("NewDocker() unexpected err: %v", err)
	}

	info, err := os.Stat(missingTenants)
	if err != nil {
		t.Fatalf("TenantsDir was not created: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("TenantsDir is not a directory")
	}
	wantPerm := os.FileMode(0o700)
	if runtime.GOOS == "windows" {
		wantPerm = 0o777
	}
	if perm := info.Mode().Perm(); perm != wantPerm {
		t.Fatalf("TenantsDir perm = %o, want %o", perm, wantPerm)
	}
}

func TestDockerStateDirValidation(t *testing.T) {
	d, err := NewDocker(&client.Client{}, DockerConfig{
		Image:      "mygo:dev",
		DataDir:    t.TempDir(),
		TenantsDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewDocker() unexpected err: %v", err)
	}

	valid := []string{"0", "abcdefghijklmnopqrstuvwxyz0123456789", "dedefed"}
	for _, id := range valid {
		if _, err := d.stateDir(Environment{ID: id}); err != nil {
			t.Errorf("expected valid id %q, got err: %v", id, err)
		}
	}

	invalid := []string{"", "../etc", "a/b", "ABCDEF", "123-456", "a b"}
	for _, id := range invalid {
		if _, err := d.stateDir(Environment{ID: id}); err == nil {
			t.Errorf("expected error for invalid id %q, got nil", id)
		}
	}
}

func TestDockerVolumeLifecycle(t *testing.T) {
	tenantsDir := t.TempDir()
	d, err := NewDocker(&client.Client{}, DockerConfig{
		Image:      "mygo:dev",
		DataDir:    t.TempDir(),
		TenantsDir: tenantsDir,
	})
	if err != nil {
		t.Fatalf("NewDocker() unexpected err: %v", err)
	}

	ctx := context.Background()
	env := Environment{ID: "a1b2c3d4"}
	dir := filepath.Join(tenantsDir, env.ID)

	if err := d.CreateVolume(ctx, env); err != nil {
		t.Fatalf("CreateVolume() err: %v", err)
	}

	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat created dir: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("expected directory at %s", dir)
	}

	wantPerm := os.FileMode(0o700)
	if runtime.GOOS == "windows" {
		wantPerm = 0o777
	}
	if perm := info.Mode().Perm(); perm != wantPerm {
		t.Errorf("dir perm = %o, want %o", perm, wantPerm)
	}

	if err := d.RemoveVolume(ctx, env); err != nil {
		t.Fatalf("RemoveVolume() err: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("expected dir to be removed, stat err = %v", err)
	}

	if err := d.RemoveVolume(ctx, env); err != nil {
		t.Fatalf("second RemoveVolume() err: %v", err)
	}
}
