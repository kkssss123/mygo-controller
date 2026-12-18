package env

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"
)

type Environment struct {
	ID         string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	CookieHash string
}

var validEnvID = regexp.MustCompile(`^[a-z0-9]+$`)

func validateEnvID(id string) error {
	if !validEnvID.MatchString(id) {
		return fmt.Errorf("env: invalid env id: %q", id)
	}
	return nil
}

type DockerClient interface {
	CreateNetwork(ctx context.Context, env Environment) error
	RemoveNetwork(ctx context.Context, env Environment) error

	CreateVolume(ctx context.Context, env Environment) error
	RemoveVolume(ctx context.Context, env Environment) error

	CreateContainer(ctx context.Context, env Environment) error
	StartContainer(ctx context.Context, env Environment) error
	RemoveContainer(ctx context.Context, env Environment) error
	ContainerAddr(ctx context.Context, env Environment) (string, error)
}

// ReadinessFunc blocks until the environment's MyGo container is ready,
// or returns an error if ctx ends or the check fails.
type ReadinessFunc func(ctx context.Context, env Environment) error

const defaultRollbackTimeout = 10 * time.Second

type Manager struct {
	docker          DockerClient
	ready           ReadinessFunc
	rollbackTimeout time.Duration
}

func NewManager(docker DockerClient, ready ReadinessFunc) *Manager {
	return &Manager{docker: docker, ready: ready, rollbackTimeout: defaultRollbackTimeout}
}

func (m *Manager) Create(ctx context.Context, env Environment) (err error) {
	if m.docker == nil || m.ready == nil {
		return errors.New("env: manager requires a docker client and readiness check")
	}
	if err := validateEnvID(env.ID); err != nil {
		return err
	}
	var cleanups []func(context.Context, Environment) error
	defer func() {
		if err == nil {
			return
		}
		// Keep values of ctx but ignore its cancellation so cleanup still runs.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), m.rollbackTimeout)
		defer cancel()
		for _, cleanup := range slices.Backward(cleanups) {
			if cerr := cleanup(rctx, env); cerr != nil {
				err = errors.Join(err, fmt.Errorf("rollback: %w", cerr))
			}
		}
	}()

	if err = m.docker.CreateNetwork(ctx, env); err != nil {
		return fmt.Errorf("create network: %w", err)
	}
	cleanups = append(cleanups, m.docker.RemoveNetwork)

	if err = m.docker.CreateVolume(ctx, env); err != nil {
		return fmt.Errorf("create volume: %w", err)
	}
	cleanups = append(cleanups, m.docker.RemoveVolume)

	if err = m.docker.CreateContainer(ctx, env); err != nil {
		return fmt.Errorf("create container: %w", err)
	}
	cleanups = append(cleanups, m.docker.RemoveContainer)

	if err = m.docker.StartContainer(ctx, env); err != nil {
		return fmt.Errorf("start container: %w", err)
	}
	if err = m.ready(ctx, env); err != nil {
		return fmt.Errorf("readiness check: %w", err)
	}
	return nil
}
