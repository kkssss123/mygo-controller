package env

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"
)

type DockerConfig struct {
	Image          string // e.g. "mygo:v2.0.1-dev"
	User           string // e.g. "1001:109"
	DataDir        string // e.g. "/home/ubuntu/mygo-app/data"
	TenantsDir     string // e.g. "/home/ubuntu/mygo-app/tenants"
	TrustedProxies string
	MemoryBytes    int64
	NanoCPUs       int64
	PidsLimit      int64
}

type Docker struct {
	cli *client.Client
	cfg DockerConfig
}

func NewDocker(cli *client.Client, cfg DockerConfig) (*Docker, error) {
	if cli == nil {
		return nil, fmt.Errorf("docker client is required")
	}
	if cfg.Image == "" {
		return nil, fmt.Errorf("image is required")
	}
	if !filepath.IsAbs(cfg.DataDir) {
		return nil, fmt.Errorf("data dir must be absolute: %q", cfg.DataDir)
	}
	if !filepath.IsAbs(cfg.TenantsDir) {
		return nil, fmt.Errorf("tenants dir must be absolute: %q", cfg.TenantsDir)
	}
	return &Docker{
		cli: cli,
		cfg: cfg,
	}, nil
}

func envResourceName(env Environment) string {
	return "mygo-env-" + env.ID
}

func envLabels(env Environment) map[string]string {
	return map[string]string{
		"env_id":      env.ID,
		"created_at":  env.CreatedAt.UTC().Format(time.RFC3339),
		"expires_at":  env.ExpiresAt.UTC().Format(time.RFC3339),
		"cookie_hash": env.CookieHash,
	}
}

func (d *Docker) stateDir(env Environment) (string, error) {
	if err := validateEnvID(env.ID); err != nil {
		return "", err
	}
	return filepath.Join(d.cfg.TenantsDir, env.ID), nil
}

func (d *Docker) CreateNetwork(ctx context.Context, env Environment) error {
	_, err := d.cli.NetworkCreate(ctx, envResourceName(env), client.NetworkCreateOptions{
		Internal: true,
		Labels:   envLabels(env),
	})
	if err != nil && !errdefs.IsAlreadyExists(err) {
		return err
	}
	return nil
}

func (d *Docker) RemoveNetwork(ctx context.Context, env Environment) error {
	_, err := d.cli.NetworkRemove(ctx, envResourceName(env), client.NetworkRemoveOptions{})
	if err != nil && !errdefs.IsNotFound(err) {
		return err
	}
	return nil
}

func (d *Docker) CreateVolume(_ context.Context, env Environment) error {
	dir, err := d.stateDir(env)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}

func (d *Docker) RemoveVolume(_ context.Context, env Environment) error {
	dir, err := d.stateDir(env)
	if err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

func (d *Docker) CreateContainer(ctx context.Context, env Environment) error {
	stateDir, err := d.stateDir(env)
	if err != nil {
		return err
	}

	name := envResourceName(env)

	cfg := &container.Config{
		Image:  d.cfg.Image,
		User:   d.cfg.User,
		Labels: envLabels(env),
		Cmd: []string{
			"-host", "0.0.0.0",
			"-port", "8080",
			"-root", "/data",
			"-auth", "/state/.auth",
			"-log", "/state/mygo.log",
		},
	}
	if d.cfg.TrustedProxies != "" {
		cfg.Env = []string{"MYGO_TRUSTED_PROXIES=" + d.cfg.TrustedProxies}
	}

	host := &container.HostConfig{
		NetworkMode:    container.NetworkMode(name),
		ReadonlyRootfs: true,
		CapDrop:        []string{"ALL"},
		SecurityOpt:    []string{"no-new-privileges:true"},
		RestartPolicy:  container.RestartPolicy{Name: container.RestartPolicyDisabled},
		LogConfig: container.LogConfig{
			Type:   "json-file",
			Config: map[string]string{"max-size": "1m", "max-file": "2"},
		},
		Mounts: []mount.Mount{
			{Type: mount.TypeBind, Source: d.cfg.DataDir, Target: "/data", ReadOnly: true},
			{Type: mount.TypeBind, Source: stateDir, Target: "/state"},
		},
	}

	if d.cfg.MemoryBytes > 0 {
		host.Memory = d.cfg.MemoryBytes
		host.MemorySwap = d.cfg.MemoryBytes
	}
	if d.cfg.NanoCPUs > 0 {
		host.NanoCPUs = d.cfg.NanoCPUs
	}
	if d.cfg.PidsLimit > 0 {
		host.PidsLimit = new(d.cfg.PidsLimit)
	}

	_, err = d.cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name:       name,
		Config:     cfg,
		HostConfig: host,
	})
	return err
}

func (d *Docker) StartContainer(ctx context.Context, env Environment) error {
	_, err := d.cli.ContainerStart(ctx, envResourceName(env), client.ContainerStartOptions{})
	return err
}

func (d *Docker) RemoveContainer(ctx context.Context, env Environment) error {
	_, err := d.cli.ContainerRemove(ctx, envResourceName(env), client.ContainerRemoveOptions{
		Force: true,
	})
	if err != nil && !errdefs.IsNotFound(err) {
		return err
	}
	return nil
}

func (d *Docker) ContainerAddr(ctx context.Context, env Environment) (string, error) {
	name := envResourceName(env)
	res, err := d.cli.ContainerInspect(ctx, name, client.ContainerInspectOptions{})
	if err != nil {
		return "", err
	}
	netSettings, ok := res.Container.NetworkSettings.Networks[name]
	if !ok || !netSettings.IPAddress.IsValid() {
		return "", fmt.Errorf("container %s has no IP on network %s", name, name)
	}
	return net.JoinHostPort(netSettings.IPAddress.String(), "8080"), nil
}
