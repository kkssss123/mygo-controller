package env

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

type mockDocker struct {
	calls       []string
	failOn      map[string]error
	ctxErrs     map[string]error
	hasDeadline map[string]bool
	cancel      context.CancelFunc

	networks   []Resource
	volumes    []string
	containers []Resource

	removals []string
	failIDs  map[string]error
	listErr  map[string]error
}

func (m *mockDocker) recRemove(ctx context.Context, name string, env Environment) error {
	key := name + ":" + env.ID
	m.removals = append(m.removals, key)
	if err, ok := m.failIDs[key]; ok {
		m.calls = append(m.calls, name)
		if errors.Is(err, context.Canceled) && m.cancel != nil {
			m.cancel()
			return nil
		}
		return err
	}
	return m.rec(ctx, name)
}

func (m *mockDocker) rec(ctx context.Context, name string) error {
	m.calls = append(m.calls, name)
	if m.ctxErrs == nil {
		m.ctxErrs, m.hasDeadline = map[string]error{}, map[string]bool{}
	}
	m.ctxErrs[name] = ctx.Err()
	_, m.hasDeadline[name] = ctx.Deadline()
	if err, ok := m.failOn[name]; ok {
		if m.cancel != nil {
			m.cancel()
		}
		return err
	}
	return nil
}

func (m *mockDocker) CreateNetwork(ctx context.Context, _ Environment) error {
	return m.rec(ctx, "CreateNetwork")
}
func (m *mockDocker) RemoveNetwork(ctx context.Context, env Environment) error {
	return m.recRemove(ctx, "RemoveNetwork", env)
}
func (m *mockDocker) CreateVolume(ctx context.Context, _ Environment) error {
	return m.rec(ctx, "CreateVolume")
}
func (m *mockDocker) RemoveVolume(ctx context.Context, env Environment) error {
	return m.recRemove(ctx, "RemoveVolume", env)
}
func (m *mockDocker) CreateContainer(ctx context.Context, _ Environment) error {
	return m.rec(ctx, "CreateContainer")
}
func (m *mockDocker) StartContainer(ctx context.Context, _ Environment) error {
	return m.rec(ctx, "StartContainer")
}
func (m *mockDocker) RemoveContainer(ctx context.Context, env Environment) error {
	return m.recRemove(ctx, "RemoveContainer", env)
}
func (m *mockDocker) ContainerAddr(ctx context.Context, _ Environment) (string, error) {
	if err := m.rec(ctx, "ContainerAddr"); err != nil {
		return "", err
	}
	return "127.0.0.1:0", nil
}
func (m *mockDocker) ListNetworks(ctx context.Context) ([]Resource, error) {
	if err := m.listErr["ListNetworks"]; err != nil {
		return nil, err
	}
	return m.networks, nil
}
func (m *mockDocker) ListVolumes(ctx context.Context) ([]string, error) {
	if err := m.listErr["ListVolumes"]; err != nil {
		return nil, err
	}
	return m.volumes, nil
}
func (m *mockDocker) ListContainers(ctx context.Context) ([]Resource, error) {
	if err := m.listErr["ListContainers"]; err != nil {
		return nil, err
	}
	return m.containers, nil
}

func newTestManager(m *mockDocker, readyErr error) *Manager {
	return NewManager(m, func(ctx context.Context, _ Environment) error {
		m.calls = append(m.calls, "Ready")
		if readyErr != nil && m.cancel != nil {
			m.cancel()
		}
		return readyErr
	}, 0)
}

func TestCreateSuccess(t *testing.T) {
	m := &mockDocker{}
	mgr := newTestManager(m, nil)
	if err := mgr.Create(context.Background(), Environment{ID: "e1"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"CreateNetwork", "CreateVolume", "CreateContainer", "StartContainer", "Ready"}
	if !slices.Equal(m.calls, want) {
		t.Fatalf("calls = %v, want %v", m.calls, want)
	}
}

func TestCreateRollback(t *testing.T) {
	tests := []struct {
		name     string
		failOn   map[string]error
		readyErr error
		want     []string
	}{
		{"network", map[string]error{"CreateNetwork": errors.New("network failed")}, nil, []string{"CreateNetwork"}},
		{"volume", map[string]error{"CreateVolume": errors.New("volume failed")}, nil, []string{"CreateNetwork", "CreateVolume", "RemoveNetwork"}},
		{"create container", map[string]error{"CreateContainer": errors.New("create failed")}, nil, []string{"CreateNetwork", "CreateVolume", "CreateContainer", "RemoveVolume", "RemoveNetwork"}},
		{"start container", map[string]error{"StartContainer": errors.New("start failed")}, nil, []string{"CreateNetwork", "CreateVolume", "CreateContainer", "StartContainer", "RemoveContainer", "RemoveVolume", "RemoveNetwork"}},
		{"readiness", nil, errors.New("not ready"), []string{"CreateNetwork", "CreateVolume", "CreateContainer", "StartContainer", "Ready", "RemoveContainer", "RemoveVolume", "RemoveNetwork"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &mockDocker{failOn: tt.failOn}
			mgr := newTestManager(m, tt.readyErr)
			if err := mgr.Create(context.Background(), Environment{ID: "e1"}); err == nil {
				t.Fatal("expected error")
			}
			if !slices.Equal(m.calls, tt.want) {
				t.Fatalf("calls = %v, want %v", m.calls, tt.want)
			}
		})
	}
}

func TestCreateRollbackRunsAfterCancel(t *testing.T) {
	for _, failOn := range []string{"StartContainer", ""} {
		ctx, cancel := context.WithCancel(context.Background())
		var failMap map[string]error
		var readyErr error
		if failOn != "" {
			failMap = map[string]error{failOn: errors.New(failOn + " failed")}
		} else {
			readyErr = context.Canceled
		}
		m := &mockDocker{failOn: failMap, cancel: cancel}
		mgr := newTestManager(m, readyErr)
		if err := mgr.Create(ctx, Environment{ID: "e1"}); err == nil {
			t.Fatal("expected error")
		}
		if ctx.Err() == nil {
			t.Fatal("ctx should be cancelled")
		}
		for _, name := range []string{"RemoveContainer", "RemoveVolume", "RemoveNetwork"} {
			if err, ok := m.ctxErrs[name]; !ok {
				t.Fatalf("%s not called", name)
			} else if err != nil {
				t.Fatalf("%s got cancelled ctx: %v", name, err)
			}
			if !m.hasDeadline[name] {
				t.Fatalf("%s ctx has no timeout", name)
			}
		}
	}
}

func TestRollbackErrorsAreJoined(t *testing.T) {
	errCV := errors.New("CreateVolume failed")
	errRN := errors.New("RemoveNetwork failed")

	m := &mockDocker{
		failOn: map[string]error{
			"CreateVolume":  errCV,
			"RemoveNetwork": errRN,
		},
	}
	mgr := newTestManager(m, nil)
	mgr.rollbackTimeout = time.Second

	err := mgr.Create(context.Background(), Environment{ID: "e1"})
	if !errors.Is(err, errCV) {
		t.Fatalf("expected original error %v in %v", errCV, err)
	}
	if !errors.Is(err, errRN) {
		t.Fatalf("expected rollback error %v in %v", errRN, err)
	}
	want := []string{"CreateNetwork", "CreateVolume", "RemoveNetwork"}
	if !slices.Equal(m.calls, want) {
		t.Fatalf("calls = %v, want %v", m.calls, want)
	}
}

func TestCreateRejectsInvalidID(t *testing.T) {
	for _, id := range []string{"", "../etc", "a/b", "ABCDEF", "123-456", "a b"} {
		m := &mockDocker{}
		mgr := newTestManager(m, nil)
		if err := mgr.Create(context.Background(), Environment{ID: id}); err == nil {
			t.Errorf("id %q: expected error", id)
		}
		if len(m.calls) != 0 {
			t.Errorf("id %q: expected no calls, got %v", id, m.calls)
		}
	}
}

func TestCreateEnforcesMaxEnvConcurrently(t *testing.T) {
	m := &mockDocker{}
	started := make(chan struct{})
	release := make(chan struct{})

	mgr := NewManager(m, func(context.Context, Environment) error {
		close(started)
		<-release
		return nil
	}, 1)

	errCh := make(chan error, 1)
	go func() {
		errCh <- mgr.Create(context.Background(), Environment{ID: "aa11"})
	}()

	<-started

	if err := mgr.Create(context.Background(), Environment{ID: "bb22"}); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("second Create err = %v, want %v", err, ErrCapacityExceeded)
	}

	close(release)
	if err := <-errCh; err != nil {
		t.Fatalf("first Create unexpected err = %v", err)
	}
}

func recoverLabels(id string, expires time.Time) map[string]string {
	return envLabels(Environment{
		ID:         id,
		CreatedAt:  time.Now().Add(-time.Hour),
		ExpiresAt:  expires,
		CookieHash: "hash-" + id,
	})
}

func withLabels(labels map[string]string, edit func(map[string]string)) map[string]string {
	out := make(map[string]string, len(labels))
	maps.Copy(out, labels)
	edit(out)
	return out
}

func removalsFor(removals []string, id string) []string {
	var out []string
	for _, r := range removals {
		if strings.HasSuffix(r, ":"+id) {
			out = append(out, r)
		}
	}
	return out
}

func addFullEnv(m *mockDocker, id string, labels map[string]string) {
	m.containers = append(m.containers, Resource{ID: id, Labels: labels})
	m.networks = append(m.networks, Resource{ID: id, Labels: labels})
	m.volumes = append(m.volumes, id)
}

func TestRecoverRestoresValidEnvironment(t *testing.T) {
	m := &mockDocker{}
	expires := time.Now().Add(time.Hour)
	addFullEnv(m, "abc123", recoverLabels("abc123", expires))
	mgr := newTestManager(m, nil)

	if err := mgr.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(m.removals) != 0 {
		t.Fatalf("unexpected removals: %v", m.removals)
	}
	got, ok := mgr.envs["abc123"]
	if !ok || len(mgr.envs) != 1 {
		t.Fatalf("envs = %v", mgr.envs)
	}
	if got.CookieHash != "hash-abc123" || !got.ExpiresAt.Equal(expires.Truncate(time.Second)) {
		t.Fatalf("restored env = %+v", got)
	}
}

func TestRecoverRemovesExpiredEnvironment(t *testing.T) {
	m := &mockDocker{}
	addFullEnv(m, "abc123", recoverLabels("abc123", time.Now().Add(-time.Minute)))
	mgr := newTestManager(m, nil)

	if err := mgr.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(mgr.envs) != 0 {
		t.Fatalf("envs = %v", mgr.envs)
	}
	want := []string{"RemoveContainer:abc123", "RemoveVolume:abc123", "RemoveNetwork:abc123"}
	if !slices.Equal(m.removals, want) {
		t.Fatalf("removals = %v, want %v", m.removals, want)
	}
}

func TestRecoverRemovesIncompleteAndOrphanResources(t *testing.T) {
	const id = "abc123"
	valid := recoverLabels(id, time.Now().Add(time.Hour))
	net := []Resource{{ID: id, Labels: valid}}
	vol := []string{id}
	ctr := []Resource{{ID: id, Labels: valid}}

	tests := []struct {
		name       string
		networks   []Resource
		volumes    []string
		containers []Resource
		want       []string
	}{
		{"network only", net, nil, nil,
			[]string{"RemoveNetwork:" + id}},
		{"volume only", nil, vol, nil,
			[]string{"RemoveVolume:" + id}},
		{"container only", nil, nil, ctr,
			[]string{"RemoveContainer:" + id}},
		{"network and volume without container", net, vol, nil,
			[]string{"RemoveVolume:" + id, "RemoveNetwork:" + id}},
		{"container without volume", net, nil, ctr,
			[]string{"RemoveContainer:" + id, "RemoveNetwork:" + id}},
		{"container without network", nil, vol, ctr,
			[]string{"RemoveContainer:" + id, "RemoveVolume:" + id}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &mockDocker{containers: tt.containers, networks: tt.networks, volumes: tt.volumes}
			mgr := newTestManager(m, nil)
			if err := mgr.Recover(context.Background()); err != nil {
				t.Fatal(err)
			}
			if len(mgr.envs) != 0 {
				t.Fatalf("envs = %v", mgr.envs)
			}
			if !slices.Equal(m.removals, tt.want) {
				t.Fatalf("removals = %v, want %v", m.removals, tt.want)
			}
		})
	}
}

func TestRecoverRemovesInvalidLabels(t *testing.T) {
	const id = "abc123"
	valid := recoverLabels(id, time.Now().Add(time.Hour))
	tests := []struct {
		name string
		edit func(map[string]string)
	}{
		{"missing env_id", func(l map[string]string) { delete(l, "env_id") }},
		{"env_id mismatch", func(l map[string]string) { l["env_id"] = "def456" }},
		{"invalid created_at", func(l map[string]string) { l["created_at"] = "2026/01/02 03:04:05" }},
		{"invalid expires_at", func(l map[string]string) { l["expires_at"] = "tomorrow" }},
		{"missing cookie_hash", func(l map[string]string) { delete(l, "cookie_hash") }},
		{"empty cookie_hash", func(l map[string]string) { l["cookie_hash"] = "" }},
		{"no labels", func(l map[string]string) { clear(l) }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &mockDocker{}
			addFullEnv(m, id, withLabels(valid, tt.edit))
			mgr := newTestManager(m, nil)
			if err := mgr.Recover(context.Background()); err != nil {
				t.Fatal(err)
			}
			if len(mgr.envs) != 0 {
				t.Fatalf("envs = %v", mgr.envs)
			}
			want := []string{"RemoveContainer:" + id, "RemoveVolume:" + id, "RemoveNetwork:" + id}
			if !slices.Equal(m.removals, want) {
				t.Fatalf("removals = %v, want %v", m.removals, want)
			}
		})
	}
}

func TestRecoverIgnoresInvalidIDs(t *testing.T) {
	expired := time.Now().Add(-time.Hour)
	m := &mockDocker{}
	for _, id := range []string{"../", "ABC123", "abc-123", "a/b", ""} {
		addFullEnv(m, id, recoverLabels(id, expired))
	}
	mgr := newTestManager(m, nil)
	if err := mgr.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(m.removals) != 0 || len(mgr.envs) != 0 {
		t.Fatalf("removals = %v, envs = %v", m.removals, mgr.envs)
	}
}

func TestRecoverContinuesAfterRemovalErrors(t *testing.T) {
	boom := errors.New("container busy")
	expired := time.Now().Add(-time.Hour)
	m := &mockDocker{failIDs: map[string]error{"RemoveContainer:aa11": boom}}
	addFullEnv(m, "aa11", recoverLabels("aa11", expired))
	addFullEnv(m, "bb22", recoverLabels("bb22", expired))
	addFullEnv(m, "cc33", recoverLabels("cc33", time.Now().Add(time.Hour)))
	mgr := newTestManager(m, nil)

	err := mgr.Recover(context.Background())
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want %v", err, boom)
	}

	for _, id := range []string{"aa11", "bb22"} {
		want := []string{"RemoveContainer:" + id, "RemoveVolume:" + id, "RemoveNetwork:" + id}
		if got := removalsFor(m.removals, id); !slices.Equal(got, want) {
			t.Fatalf("removals for %s = %v, want %v", id, got, want)
		}
	}
	if got := removalsFor(m.removals, "cc33"); len(got) != 0 {
		t.Fatalf("valid env was touched: %v", got)
	}
	if _, ok := mgr.envs["cc33"]; !ok || len(mgr.envs) != 1 {
		t.Fatalf("envs = %v", mgr.envs)
	}
}

func TestRecoverListFailureRemovesNothing(t *testing.T) {
	for _, name := range []string{"ListContainers", "ListNetworks", "ListVolumes"} {
		t.Run(name, func(t *testing.T) {
			boom := errors.New(name + " failed")
			m := &mockDocker{listErr: map[string]error{name: boom}}
			addFullEnv(m, "abc123", recoverLabels("abc123", time.Now().Add(-time.Hour)))
			mgr := newTestManager(m, nil)

			err := mgr.Recover(context.Background())
			if !errors.Is(err, boom) {
				t.Fatalf("err = %v, want %v", err, boom)
			}
			if len(m.removals) != 0 || len(mgr.envs) != 0 {
				t.Fatalf("removals = %v, envs = %v", m.removals, mgr.envs)
			}
		})
	}
}

func TestRecoverStopsAfterCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	expired := time.Now().Add(-time.Hour)
	m := &mockDocker{
		cancel: cancel,
		failIDs: map[string]error{
			"RemoveNetwork:aa11": context.Canceled,
			"RemoveNetwork:bb22": context.Canceled,
		},
	}
	addFullEnv(m, "aa11", recoverLabels("aa11", expired))
	addFullEnv(m, "bb22", recoverLabels("bb22", expired))
	addFullEnv(m, "cc33", recoverLabels("cc33", time.Now().Add(time.Hour)))
	mgr := newTestManager(m, nil)

	err := mgr.Recover(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want %v", err, context.Canceled)
	}
	if len(m.removals) != 3 {
		t.Fatalf("removals = %v, want exactly 1 env (3 calls) before break", m.removals)
	}
	if got := removalsFor(m.removals, "cc33"); len(got) != 0 {
		t.Fatalf("valid env was touched: %v", got)
	}
}

func newReapManager(m *mockDocker, now time.Time, expiries map[string]time.Time) *Manager {
	mgr := newTestManager(m, nil)
	mgr.now = func() time.Time { return now }
	for id, exp := range expiries {
		mgr.envs[id] = Environment{ID: id, ExpiresAt: exp, CookieHash: "hash-" + id}
	}
	return mgr
}

func removalSet(id string) []string {
	return []string{"RemoveContainer:" + id, "RemoveVolume:" + id, "RemoveNetwork:" + id}
}

func TestReapRemovesOnlyExpiredEnvironments(t *testing.T) {
	now := time.Now()
	m := &mockDocker{}
	mgr := newReapManager(m, now, map[string]time.Time{
		"aa11": now.Add(-time.Hour),
		"bb22": now.Add(-time.Second),
		"cc33": now.Add(time.Hour),
	})

	if err := mgr.Reap(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"aa11", "bb22"} {
		if got := removalsFor(m.removals, id); !slices.Equal(got, removalSet(id)) {
			t.Fatalf("removals for %s = %v, want %v", id, got, removalSet(id))
		}
	}
	if got := removalsFor(m.removals, "cc33"); len(got) != 0 {
		t.Fatalf("active env was touched: %v", got)
	}
	if _, ok := mgr.envs["cc33"]; !ok || len(mgr.envs) != 1 {
		t.Fatalf("envs = %v, want only cc33", mgr.envs)
	}
}

func TestReapNothingExpired(t *testing.T) {
	now := time.Now()
	m := &mockDocker{}
	mgr := newReapManager(m, now, map[string]time.Time{"aa11": now.Add(time.Hour)})

	if err := mgr.Reap(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(m.removals) != 0 || len(mgr.envs) != 1 {
		t.Fatalf("removals = %v, envs = %v", m.removals, mgr.envs)
	}
}

func TestReapExpiryBoundary(t *testing.T) {
	now := time.Now()
	tests := []struct {
		name        string
		expiresAt   time.Time
		wantRemoved bool
	}{
		{"expires exactly now", now, true},
		{"expired one nanosecond ago", now.Add(-time.Nanosecond), true},
		{"expires one nanosecond from now", now.Add(time.Nanosecond), false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &mockDocker{}
			mgr := newReapManager(m, now, map[string]time.Time{"aa11": tt.expiresAt})

			if err := mgr.Reap(context.Background()); err != nil {
				t.Fatal(err)
			}
			_, registered := mgr.envs["aa11"]
			if tt.wantRemoved {
				if !slices.Equal(m.removals, removalSet("aa11")) || registered {
					t.Fatalf("removals = %v, registered = %v", m.removals, registered)
				}
			} else if len(m.removals) != 0 || !registered {
				t.Fatalf("removals = %v, registered = %v", m.removals, registered)
			}
		})
	}
}

func TestReapContinuesAfterRemovalFailure(t *testing.T) {
	for _, failing := range []string{"RemoveContainer", "RemoveVolume", "RemoveNetwork"} {
		t.Run(failing, func(t *testing.T) {
			boom := errors.New(failing + " failed")
			now := time.Now()
			m := &mockDocker{failIDs: map[string]error{failing + ":aa11": boom}}
			mgr := newReapManager(m, now, map[string]time.Time{
				"aa11": now.Add(-time.Hour),
				"bb22": now.Add(-time.Hour),
				"cc33": now.Add(time.Hour),
			})

			err := mgr.Reap(context.Background())
			if !errors.Is(err, boom) {
				t.Fatalf("err = %v, want %v", err, boom)
			}
			for _, id := range []string{"aa11", "bb22"} {
				if got := removalsFor(m.removals, id); !slices.Equal(got, removalSet(id)) {
					t.Fatalf("removals for %s = %v, want %v", id, got, removalSet(id))
				}
			}
			if _, ok := mgr.envs["aa11"]; !ok {
				t.Error("failed env was removed from envs")
			}
			if _, ok := mgr.envs["bb22"]; ok {
				t.Error("cleaned env is still registered")
			}
			if _, ok := mgr.envs["cc33"]; !ok {
				t.Error("active env was removed from envs")
			}
		})
	}
}

func TestReapStopsAfterCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	now := time.Now()
	m := &mockDocker{
		cancel: cancel,
		failIDs: map[string]error{
			"RemoveNetwork:aa11": context.Canceled,
			"RemoveNetwork:bb22": context.Canceled,
		},
	}
	mgr := newReapManager(m, now, map[string]time.Time{
		"aa11": now.Add(-time.Hour),
		"bb22": now.Add(-time.Hour),
	})

	err := mgr.Reap(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want %v", err, context.Canceled)
	}
	if len(m.removals) != 3 {
		t.Fatalf("removals = %v, want exactly 1 env (3 calls) before stopping", m.removals)
	}
	if len(mgr.envs) != 1 {
		t.Fatalf("envs = %v, want exactly 1 left", mgr.envs)
	}
}

func TestEnsureRunningSuccess(t *testing.T) {
	m := &mockDocker{}
	mgr := newTestManager(m, nil)
	mgr.envs["aa11"] = Environment{ID: "aa11", ExpiresAt: time.Now().Add(time.Hour)}

	addr, err := mgr.EnsureRunning(context.Background(), "aa11")
	if err != nil {
		t.Fatal(err)
	}
	if addr != "127.0.0.1:0" {
		t.Fatalf("addr = %q, want %q", addr, "127.0.0.1:0")
	}
	want := []string{"StartContainer", "Ready", "ContainerAddr"}
	if !slices.Equal(m.calls, want) {
		t.Fatalf("calls = %v, want %v", m.calls, want)
	}
}

func TestEnsureRunningNotFound(t *testing.T) {
	now := time.Now()
	tests := []struct {
		name string
		id   string
		envs map[string]time.Time
	}{
		{"invalid id", "../etc", map[string]time.Time{"aa11": now.Add(time.Hour)}},
		{"missing id", "bb22", map[string]time.Time{"aa11": now.Add(time.Hour)}},
		{"expired", "aa11", map[string]time.Time{"aa11": now.Add(-time.Second)}},
		{"expires exactly now", "aa11", map[string]time.Time{"aa11": now}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &mockDocker{}
			mgr := newReapManager(m, now, tt.envs)

			addr, err := mgr.EnsureRunning(context.Background(), tt.id)
			if !errors.Is(err, ErrNotFound) {
				t.Fatalf("err = %v, want ErrNotFound", err)
			}
			if addr != "" {
				t.Fatalf("addr = %q, want empty", addr)
			}
			if len(m.calls) != 0 {
				t.Fatalf("expected no calls, got %v", m.calls)
			}
		})
	}
}

func TestEnsureRunningFailures(t *testing.T) {
	errStart := errors.New("start failed")
	errReady := context.DeadlineExceeded
	errAddr := errors.New("addr failed")

	tests := []struct {
		name     string
		failOn   map[string]error
		readyErr error
		wantErr  error
		want     []string
	}{
		{
			name:    "start container",
			failOn:  map[string]error{"StartContainer": errStart},
			wantErr: errStart,
			want:    []string{"StartContainer"},
		},
		{
			name:     "readiness",
			readyErr: errReady,
			wantErr:  errReady,
			want:     []string{"StartContainer", "Ready"},
		},
		{
			name:    "container addr",
			failOn:  map[string]error{"ContainerAddr": errAddr},
			wantErr: errAddr,
			want:    []string{"StartContainer", "Ready", "ContainerAddr"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &mockDocker{failOn: tt.failOn}
			mgr := newTestManager(m, tt.readyErr)
			mgr.envs["aa11"] = Environment{ID: "aa11", ExpiresAt: time.Now().Add(time.Hour)}

			addr, err := mgr.EnsureRunning(context.Background(), "aa11")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if addr != "" {
				t.Fatalf("addr = %q, want empty", addr)
			}
			if !slices.Equal(m.calls, tt.want) {
				t.Fatalf("calls = %v, want %v", m.calls, tt.want)
			}
		})
	}
}

func TestFindByCookieHashSuccess(t *testing.T) {
	now := time.Now()
	mgr := newReapManager(&mockDocker{}, now, map[string]time.Time{
		"aa11": now.Add(time.Hour),
		"bb22": now.Add(-time.Second),
	})

	got, err := mgr.FindByCookieHash("hash-aa11")
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if got.ID != "aa11" || got.CookieHash != "hash-aa11" {
		t.Fatalf("got = %+v, want ID=aa11", got)
	}
}

func TestFindByCookieHashNotFound(t *testing.T) {
	now := time.Now()
	envs := map[string]time.Time{
		"aa11": now.Add(time.Hour),
		"bb22": now.Add(-time.Second),
		"cc33": now,
	}

	tests := []struct {
		name string
		hash string
	}{
		{"empty hash", ""},
		{"unknown hash", "hash-unknown"},
		{"expired", "hash-bb22"},
		{"expires exactly now", "hash-cc33"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mgr := newReapManager(&mockDocker{}, now, envs)

			got, err := mgr.FindByCookieHash(tt.hash)
			if !errors.Is(err, ErrNotFound) {
				t.Fatalf("err = %v, want ErrNotFound", err)
			}
			if got.ID != "" {
				t.Fatalf("got = %+v, want zero Environment", got)
			}
		})
	}
}
