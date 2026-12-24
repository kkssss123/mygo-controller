//go:build integration

// Integration tests against a real Docker daemon.
//
// Build on the dev machine and run on the target host:
//
//	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go test -c -tags integration -o env.test ./internal/env
//	MYGO_IT_IMAGE=mygo:v2.0.1-dev ./env.test -test.v
//
// Optional: set MYGO_IT_USER="$(id -u):$(id -g)" to override the container UID:GID.
//
// The controller must be able to reach container IPs on internal networks
// (run it on a Linux host, not through Docker Desktop).
package env

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"
)

func itConfig(t *testing.T) DockerConfig {
	t.Helper()

	image := os.Getenv("MYGO_IT_IMAGE")
	if image == "" {
		t.Skipf("MYGO_IT_IMAGE is not set")
	}

	user := os.Getenv("MYGO_IT_USER")
	if user == "" {
		user = fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid())
	}

	cfg := DockerConfig{
		Image:      image,
		User:       user,
		DataDir:    t.TempDir(),
		TenantsDir: t.TempDir(),
	}
	return cfg
}

func itDocker(t *testing.T, cfg DockerConfig) *Docker {
	t.Helper()
	cli, err := client.New(client.FromEnv)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := cli.Ping(ctx, client.PingOptions{}); err != nil {
		t.Skipf("docker daemon unavailable: %v", err)
	}

	d, err := NewDocker(cli, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func itEnv(t *testing.T, d *Docker) Environment {
	t.Helper()
	env := Environment{
		ID:         strings.ToLower(rand.Text()),
		CreatedAt:  time.Now(),
		ExpiresAt:  time.Now().Add(time.Hour),
		CookieHash: "it",
	}

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = d.RemoveContainer(ctx, env)
		_ = d.RemoveVolume(ctx, env)
		_ = d.RemoveNetwork(ctx, env)
	})
	return env
}

func httpReady(d *Docker) ReadinessFunc {
	return func(ctx context.Context, env Environment) error {
		tick := time.NewTicker(300 * time.Millisecond)
		defer tick.Stop()

		var last error
		for {
			addr, err := d.ContainerAddr(ctx, env)
			if err == nil {
				err = getOK(ctx, addr)
			}
			last = err
			if err == nil {
				return nil
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("%w (last: %v)", ctx.Err(), last)
			case <-tick.C:
			}
		}
	}
}

func getOK(ctx context.Context, addr string) error {
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://"+addr+"/healthz", nil)
	if err != nil {
		return err
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}

func assertGone(t *testing.T, d *Docker, env Environment) {
	t.Helper()
	ctx := context.Background()
	name := envResourceName(env)
	if _, err := d.cli.ContainerInspect(ctx, name, client.ContainerInspectOptions{}); !errdefs.IsNotFound(err) {
		t.Errorf("container %s still exists (err=%v)", name, err)
	}
	if _, err := d.cli.NetworkInspect(ctx, name, client.NetworkInspectOptions{}); !errdefs.IsNotFound(err) {
		t.Errorf("network %s still exists (err=%v)", name, err)
	}
	dir := filepath.Join(d.cfg.TenantsDir, env.ID)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("state dir %s still exists (err=%v)", dir, err)
	}
}

func TestIntegrationCreateAndReachable(t *testing.T) {
	d := itDocker(t, itConfig(t))
	env := itEnv(t, d)
	mgr := NewManager(d, httpReady(d), 0)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := mgr.Create(ctx, env); err != nil {
		t.Fatalf("Create: %v", err)
	}

	res, err := d.cli.ContainerInspect(ctx, envResourceName(env), client.ContainerInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Container.State.Running {
		t.Error("container is not running")
	}
	for p, b := range res.Container.NetworkSettings.Ports {
		if len(b) > 0 {
			t.Errorf("port %s is published to the host: %v", p, b)
		}
	}
	if _, err := os.Stat(filepath.Join(d.cfg.TenantsDir, env.ID)); err != nil {
		t.Errorf("state dir missing: %v", err)
	}

	cctx, ccancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer ccancel()
	for _, step := range []func(context.Context, Environment) error{
		d.RemoveContainer, d.RemoveVolume, d.RemoveNetwork,
	} {
		if err := step(cctx, env); err != nil {
			t.Fatalf("cleanup: %v", err)
		}
	}
	assertGone(t, d, env)
}

func TestIntegrationRollbackOnReadinessFailure(t *testing.T) {
	d := itDocker(t, itConfig(t))
	env := itEnv(t, d)
	mgr := NewManager(d, func(context.Context, Environment) error {
		return errors.New("forced readiness failure")
	}, 0)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := mgr.Create(ctx, env); err == nil {
		t.Fatal("expected error")
	}
	assertGone(t, d, env)
}

func TestIntegrationRollbackOnContainerCreateFailure(t *testing.T) {
	cfg := itConfig(t)
	cfg.Image = "mygo-it-missing:none" // network and directory exist, container creation fails
	d := itDocker(t, cfg)
	env := itEnv(t, d)
	mgr := NewManager(d, func(context.Context, Environment) error { return nil }, 0)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := mgr.Create(ctx, env); err == nil {
		t.Fatal("expected error")
	}
	assertGone(t, d, env)
}

func TestIntegrationRollbackAfterContextCancel(t *testing.T) {
	d := itDocker(t, itConfig(t))
	env := itEnv(t, d)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr := NewManager(d, func(context.Context, Environment) error {
		cancel()
		return ctx.Err()
	}, 0)
	if err := mgr.Create(ctx, env); err == nil {
		t.Fatal("expected error")
	}
	assertGone(t, d, env)
}
