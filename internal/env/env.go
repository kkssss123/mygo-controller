package env

import (
	"context"
	"crypto/hmac"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sync"
	"time"
)

var (
	// ErrNotFound is returned when an environment does not exist or has expired.
	// Expired and missing environments are not distinguished because Reap deletes
	// expired entries from the in-memory map immediately.
	ErrNotFound         = errors.New("env: environment not found")
	ErrCapacityExceeded = errors.New("env: maximum capacity exceeded")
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

type Resource struct {
	ID     string
	Labels map[string]string
}

type DockerClient interface {
	CreateNetwork(ctx context.Context, env Environment) error
	RemoveNetwork(ctx context.Context, env Environment) error
	ListNetworks(ctx context.Context) ([]Resource, error)

	CreateVolume(ctx context.Context, env Environment) error
	RemoveVolume(ctx context.Context, env Environment) error
	ListVolumes(ctx context.Context) ([]string, error)

	CreateContainer(ctx context.Context, env Environment) error
	StartContainer(ctx context.Context, env Environment) error
	RemoveContainer(ctx context.Context, env Environment) error
	ContainerAddr(ctx context.Context, env Environment) (string, error)
	ListContainers(ctx context.Context) ([]Resource, error)
}

// ReadinessFunc blocks until the environment's MyGo container is ready,
// or returns an error if ctx ends or the check fails.
type ReadinessFunc func(ctx context.Context, env Environment) error

const defaultRollbackTimeout = 10 * time.Second

// Manager orchestrates environment lifecycles.
// Callers are responsible for setting context deadlines or timeouts,
// except for rollback during Create.
type Manager struct {
	mu              sync.Mutex
	docker          DockerClient
	envs            map[string]Environment
	ready           ReadinessFunc
	rollbackTimeout time.Duration
	maxEnvs         int
	inFlight        int
	now             func() time.Time
}

func NewManager(docker DockerClient, ready ReadinessFunc, maxEnvs int) *Manager {
	return &Manager{
		docker:          docker,
		envs:            make(map[string]Environment),
		ready:           ready,
		rollbackTimeout: defaultRollbackTimeout,
		maxEnvs:         maxEnvs,
		now:             time.Now,
	}
}

func (m *Manager) Create(ctx context.Context, env Environment) (err error) {
	if m.docker == nil || m.ready == nil {
		return errors.New("env: manager requires a docker client and readiness check")
	}
	if err := validateEnvID(env.ID); err != nil {
		return err
	}

	m.mu.Lock()
	if m.maxEnvs > 0 && len(m.envs)+m.inFlight >= m.maxEnvs {
		m.mu.Unlock()
		return ErrCapacityExceeded
	}
	m.inFlight++
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		m.inFlight--
		if err == nil {
			m.envs[env.ID] = env
		}
		m.mu.Unlock()
	}()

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

func (m *Manager) removeResources(ctx context.Context, id string, container, volume, network bool) error {
	target := Environment{ID: id}
	var errs []error
	if container {
		if err := m.docker.RemoveContainer(ctx, target); err != nil {
			errs = append(errs, fmt.Errorf("remove container %s: %w", id, err))
		}
	}
	if volume {
		if err := m.docker.RemoveVolume(ctx, target); err != nil {
			errs = append(errs, fmt.Errorf("remove volume %s: %w", id, err))
		}
	}
	if network {
		if err := m.docker.RemoveNetwork(ctx, target); err != nil {
			errs = append(errs, fmt.Errorf("remove network %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

func (m *Manager) Recover(ctx context.Context) error {
	if m.docker == nil {
		return errors.New("env: manager requires a docker client")
	}

	containers, err := m.docker.ListContainers(ctx)
	if err != nil {
		return fmt.Errorf("list containers: %w", err)
	}
	networks, err := m.docker.ListNetworks(ctx)
	if err != nil {
		return fmt.Errorf("list networks: %w", err)
	}
	volumes, err := m.docker.ListVolumes(ctx)
	if err != nil {
		return fmt.Errorf("list volumes: %w", err)
	}

	type group struct {
		container *Resource
		network   bool
		volume    bool
	}
	groups := make(map[string]*group)
	get := func(id string) *group {
		if validateEnvID(id) != nil {
			return nil
		}
		if groups[id] == nil {
			groups[id] = &group{}
		}
		return groups[id]
	}
	for i := range containers {
		if g := get(containers[i].ID); g != nil {
			g.container = &containers[i]
		}
	}
	for _, n := range networks {
		if g := get(n.ID); g != nil {
			g.network = true
		}
	}
	for _, id := range volumes {
		if g := get(id); g != nil {
			g.volume = true
		}
	}

	now := m.now()
	restored := make(map[string]Environment)
	var errs []error

	for id, g := range groups {
		if err := ctx.Err(); err != nil {
			break
		}
		if g.container != nil && g.network && g.volume {
			env, err := parseEnvLabels(id, g.container.Labels)
			if err == nil && now.Before(env.ExpiresAt) {
				restored[id] = env
				continue
			}
		}
		if err := m.removeResources(ctx, id, g.container != nil, g.volume, g.network); err != nil {
			errs = append(errs, err)
		}
	}

	m.mu.Lock()
	maps.Copy(m.envs, restored)
	m.mu.Unlock()

	if err := ctx.Err(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func parseEnvLabels(wantID string, labels map[string]string) (Environment, error) {
	id, cookie := labels["env_id"], labels["cookie_hash"]
	if id == "" || cookie == "" {
		return Environment{}, errors.New("missing env_id or cookie_hash label")
	}
	if id != wantID {
		return Environment{}, fmt.Errorf("env_id label %q does not match %q", id, wantID)
	}
	created, err := time.Parse(time.RFC3339, labels["created_at"])
	if err != nil {
		return Environment{}, fmt.Errorf("created_at label: %w", err)
	}
	expires, err := time.Parse(time.RFC3339, labels["expires_at"])
	if err != nil {
		return Environment{}, fmt.Errorf("expires_at label: %w", err)
	}
	return Environment{ID: id, CreatedAt: created, ExpiresAt: expires, CookieHash: cookie}, nil
}

func (m *Manager) Reap(ctx context.Context) error {
	if m.docker == nil {
		return errors.New("env: manager requires a docker client")
	}

	now := m.now()
	var expired []Environment

	m.mu.Lock()
	for _, e := range m.envs {
		if !e.ExpiresAt.After(now) {
			expired = append(expired, e)
		}
	}
	m.mu.Unlock()

	var errs []error
	for _, e := range expired {
		if err := ctx.Err(); err != nil {
			break
		}
		if err := m.removeResources(ctx, e.ID, true, true, true); err != nil {
			errs = append(errs, err)
			continue
		}
		m.mu.Lock()
		delete(m.envs, e.ID)
		m.mu.Unlock()
	}

	if err := ctx.Err(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (m *Manager) EnsureRunning(ctx context.Context, id string) (string, error) {
	if m.docker == nil || m.ready == nil {
		return "", errors.New("env: manager requires a docker client and readiness check")
	}
	if err := validateEnvID(id); err != nil {
		return "", ErrNotFound
	}

	m.mu.Lock()
	env, ok := m.envs[id]
	m.mu.Unlock()
	if !ok || !env.ExpiresAt.After(m.now()) {
		return "", ErrNotFound
	}

	if err := m.docker.StartContainer(ctx, env); err != nil {
		return "", fmt.Errorf("start container: %w", err)
	}
	if err := m.ready(ctx, env); err != nil {
		return "", err
	}
	return m.docker.ContainerAddr(ctx, env)
}

func (m *Manager) FindByCookieHash(cookieHash string) (Environment, error) {
	if cookieHash == "" {
		return Environment{}, ErrNotFound
	}

	m.mu.Lock()
	envs := maps.Clone(m.envs)
	m.mu.Unlock()

	now := m.now()
	for _, e := range envs {
		if !e.ExpiresAt.After(now) {
			continue
		}
		if hmac.Equal([]byte(e.CookieHash), []byte(cookieHash)) {
			return e, nil
		}
	}
	return Environment{}, ErrNotFound
}
