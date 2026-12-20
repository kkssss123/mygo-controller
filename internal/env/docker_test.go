package env

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewDocker(tt.cli, tt.cfg)
			if (err != nil) != tt.wantErr {
				t.Fatalf("NewDocker() err = %v, wantErr = %v", err, tt.wantErr)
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

func TestDockerVolumeContextCanceled(t *testing.T) {
	tenantsDir := t.TempDir()
	d, err := NewDocker(&client.Client{}, DockerConfig{
		Image:      "mygo:dev",
		DataDir:    t.TempDir(),
		TenantsDir: tenantsDir,
	})
	if err != nil {
		t.Fatalf("NewDocker() unexpected err: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	env := Environment{ID: "a1b2c3d4"}
	dir := filepath.Join(tenantsDir, env.ID)

	if err := d.CreateVolume(ctx, env); !errors.Is(err, context.Canceled) {
		t.Fatalf("CreateVolume() err = %v, want %v", err, context.Canceled)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected dir not to be created, stat err = %v", err)
	}

	if err := d.CreateVolume(context.Background(), env); err != nil {
		t.Fatalf("CreateVolume() unexpected err: %v", err)
	}
	if err := d.RemoveVolume(ctx, env); !errors.Is(err, context.Canceled) {
		t.Fatalf("RemoveVolume() err = %v, want %v", err, context.Canceled)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("expected dir to still exist, stat err = %v", err)
	}
}

func TestDockerListVolumes(t *testing.T) {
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

	got, err := d.ListVolumes(ctx)
	if err != nil || len(got) != 0 {
		t.Fatalf("empty dir: got %v, err %v", got, err)
	}

	for _, name := range []string{"aa11", "0123abcd", "ABC", "a-b", ".hidden"} {
		if err := os.Mkdir(filepath.Join(tenantsDir, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(tenantsDir, "bb22"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	got, err = d.ListVolumes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	if want := []string{"0123abcd", "aa11"}; !slices.Equal(got, want) {
		t.Fatalf("ListVolumes() = %v, want %v", got, want)
	}

	if err := os.RemoveAll(tenantsDir); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ListVolumes(ctx); err == nil {
		t.Fatal("expected error when tenants dir is missing")
	}
}
