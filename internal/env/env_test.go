package env

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

type mockDocker struct {
	calls       []string
	failOn      map[string]error
	ctxErrs     map[string]error
	hasDeadline map[string]bool
	cancel      context.CancelFunc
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
func (m *mockDocker) RemoveNetwork(ctx context.Context, _ Environment) error {
	return m.rec(ctx, "RemoveNetwork")
}
func (m *mockDocker) CreateVolume(ctx context.Context, _ Environment) error {
	return m.rec(ctx, "CreateVolume")
}
func (m *mockDocker) RemoveVolume(ctx context.Context, _ Environment) error {
	return m.rec(ctx, "RemoveVolume")
}
func (m *mockDocker) CreateContainer(ctx context.Context, _ Environment) error {
	return m.rec(ctx, "CreateContainer")
}
func (m *mockDocker) StartContainer(ctx context.Context, _ Environment) error {
	return m.rec(ctx, "StartContainer")
}
func (m *mockDocker) RemoveContainer(ctx context.Context, _ Environment) error {
	return m.rec(ctx, "RemoveContainer")
}
func (m *mockDocker) ContainerAddr(context.Context, Environment) (string, error) {
	return "127.0.0.1:0", nil
}

func newTestManager(m *mockDocker, readyErr error) *Manager {
	return NewManager(m, func(ctx context.Context, _ Environment) error {
		m.calls = append(m.calls, "Ready")
		if readyErr != nil && m.cancel != nil {
			m.cancel()
		}
		return readyErr
	})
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
