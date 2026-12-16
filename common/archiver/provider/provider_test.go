package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/uber/cadence/common/archiver"
	"github.com/uber/cadence/common/config/yaml"
)

var testSchemeSequence atomic.Uint64

func nextTestScheme(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, testSchemeSequence.Add(1))
}

func TestRegisterBootstrapContainer(t *testing.T) {
	p := NewArchiverProvider(nil, nil)
	serviceName := "test-service"
	historyContainer := &archiver.HistoryBootstrapContainer{}
	visibilityContainer := &archiver.VisibilityBootstrapContainer{}

	if err := p.RegisterBootstrapContainer(serviceName, historyContainer, visibilityContainer); err != nil {
		t.Fatalf("RegisterBootstrapContainer() error = %v", err)
	}
	if err := p.RegisterBootstrapContainer(serviceName, historyContainer, nil); !errors.Is(err, ErrBootstrapContainerAlreadyRegistered) {
		t.Fatalf("RegisterBootstrapContainer() error = %v, want %v", err, ErrBootstrapContainerAlreadyRegistered)
	}
	if err := p.RegisterBootstrapContainer(serviceName, nil, visibilityContainer); !errors.Is(err, ErrBootstrapContainerAlreadyRegistered) {
		t.Fatalf("RegisterBootstrapContainer() error = %v, want %v", err, ErrBootstrapContainerAlreadyRegistered)
	}
	if err := p.RegisterBootstrapContainer(serviceName, nil, nil); err != nil {
		t.Fatalf("RegisterBootstrapContainer() with nil containers error = %v", err)
	}
}

func TestGetHistoryArchiver(t *testing.T) {
	scheme := nextTestScheme("history")
	configKey := scheme + "-config"
	container := &archiver.HistoryBootstrapContainer{}
	config := &yaml.Node{}
	want := &archiver.HistoryArchiverMock{}
	var constructorCalls int

	if err := RegisterHistoryArchiver(scheme, configKey, func(gotConfig *yaml.Node, gotContainer *archiver.HistoryBootstrapContainer) (archiver.HistoryArchiver, error) {
		constructorCalls++
		if gotConfig != config {
			t.Errorf("constructor config = %p, want %p", gotConfig, config)
		}
		if gotContainer != container {
			t.Errorf("constructor container = %p, want %p", gotContainer, container)
		}
		return want, nil
	}); err != nil {
		t.Fatalf("RegisterHistoryArchiver() error = %v", err)
	}

	p := NewArchiverProvider(archiver.HistoryArchiverProvider{configKey: config}, nil)
	if err := p.RegisterBootstrapContainer("service", container, nil); err != nil {
		t.Fatalf("RegisterBootstrapContainer() error = %v", err)
	}

	for i := 0; i < 2; i++ {
		got, err := p.GetHistoryArchiver(scheme, "service")
		if err != nil {
			t.Fatalf("GetHistoryArchiver() error = %v", err)
		}
		if got != want {
			t.Fatalf("GetHistoryArchiver() = %p, want cached archiver %p", got, want)
		}
	}
	if constructorCalls != 1 {
		t.Fatalf("constructor called %d times, want 1", constructorCalls)
	}
}

func TestGetHistoryArchiverErrors(t *testing.T) {
	constructorErr := errors.New("constructor failed")
	tests := []struct {
		name        string
		setup       func(*testing.T, string, string, *archiverProvider)
		serviceName string
		wantErr     error
		wantText    string
	}{
		{
			name:        "missing container",
			serviceName: "missing",
			wantErr:     ErrBootstrapContainerNotFound,
		},
		{
			name: "missing constructor",
			setup: func(t *testing.T, scheme, _ string, p *archiverProvider) {
				if err := p.RegisterBootstrapContainer("service", &archiver.HistoryBootstrapContainer{}, nil); err != nil {
					t.Fatal(err)
				}
			},
			serviceName: "service",
			wantText:    "no history archiver constructor",
		},
		{
			name: "missing config",
			setup: func(t *testing.T, scheme, configKey string, p *archiverProvider) {
				if err := RegisterHistoryArchiver(scheme, configKey, func(*yaml.Node, *archiver.HistoryBootstrapContainer) (archiver.HistoryArchiver, error) {
					return &archiver.HistoryArchiverMock{}, nil
				}); err != nil {
					t.Fatal(err)
				}
				if err := p.RegisterBootstrapContainer("service", &archiver.HistoryBootstrapContainer{}, nil); err != nil {
					t.Fatal(err)
				}
			},
			serviceName: "service",
			wantText:    "no history archiver config",
		},
		{
			name: "constructor error",
			setup: func(t *testing.T, scheme, configKey string, p *archiverProvider) {
				if err := RegisterHistoryArchiver(scheme, configKey, func(*yaml.Node, *archiver.HistoryBootstrapContainer) (archiver.HistoryArchiver, error) {
					return nil, constructorErr
				}); err != nil {
					t.Fatal(err)
				}
				p.historyArchiverConfigs[configKey] = &yaml.Node{}
				if err := p.RegisterBootstrapContainer("service", &archiver.HistoryBootstrapContainer{}, nil); err != nil {
					t.Fatal(err)
				}
			},
			serviceName: "service",
			wantErr:     constructorErr,
			wantText:    "history archiver constructor failed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := nextTestScheme("history-error")
			configKey := scheme + "-config"
			p := NewArchiverProvider(archiver.HistoryArchiverProvider{}, nil).(*archiverProvider)
			if tt.setup != nil {
				tt.setup(t, scheme, configKey, p)
			}

			_, err := p.GetHistoryArchiver(scheme, tt.serviceName)
			if err == nil {
				t.Fatal("GetHistoryArchiver() error = nil, want error")
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Errorf("GetHistoryArchiver() error = %v, want wrapped %v", err, tt.wantErr)
			}
			if tt.wantText != "" && !strings.Contains(err.Error(), tt.wantText) {
				t.Errorf("GetHistoryArchiver() error = %q, want it to contain %q", err, tt.wantText)
			}
		})
	}
}

func TestRegisterHistoryArchiverDuplicate(t *testing.T) {
	scheme := nextTestScheme("history-duplicate")
	constructor := func(*yaml.Node, *archiver.HistoryBootstrapContainer) (archiver.HistoryArchiver, error) {
		return &archiver.HistoryArchiverMock{}, nil
	}
	if err := RegisterHistoryArchiver(scheme, "config", constructor); err != nil {
		t.Fatalf("first RegisterHistoryArchiver() error = %v", err)
	}
	if err := RegisterHistoryArchiver(scheme, "config", constructor); err == nil {
		t.Fatal("duplicate RegisterHistoryArchiver() error = nil, want error")
	}
}

func TestGetVisibilityArchiver(t *testing.T) {
	scheme := nextTestScheme("visibility")
	configKey := scheme + "-config"
	container := &archiver.VisibilityBootstrapContainer{}
	config := &yaml.Node{}
	want := &archiver.VisibilityArchiverMock{}
	var constructorCalls int

	if err := RegisterVisibilityArchiver(scheme, configKey, func(gotConfig *yaml.Node, gotContainer *archiver.VisibilityBootstrapContainer) (archiver.VisibilityArchiver, error) {
		constructorCalls++
		if gotConfig != config {
			t.Errorf("constructor config = %p, want %p", gotConfig, config)
		}
		if gotContainer != container {
			t.Errorf("constructor container = %p, want %p", gotContainer, container)
		}
		return want, nil
	}); err != nil {
		t.Fatalf("RegisterVisibilityArchiver() error = %v", err)
	}

	p := NewArchiverProvider(nil, archiver.VisibilityArchiverProvider{configKey: config})
	if err := p.RegisterBootstrapContainer("service", nil, container); err != nil {
		t.Fatalf("RegisterBootstrapContainer() error = %v", err)
	}

	for i := 0; i < 2; i++ {
		got, err := p.GetVisibilityArchiver(scheme, "service")
		if err != nil {
			t.Fatalf("GetVisibilityArchiver() error = %v", err)
		}
		if got != want {
			t.Fatalf("GetVisibilityArchiver() = %p, want cached archiver %p", got, want)
		}
	}
	if constructorCalls != 1 {
		t.Fatalf("constructor called %d times, want 1", constructorCalls)
	}
}

func TestGetVisibilityArchiverErrors(t *testing.T) {
	constructorErr := errors.New("constructor failed")
	tests := []struct {
		name        string
		setup       func(*testing.T, string, string, *archiverProvider)
		serviceName string
		wantErr     error
		wantText    string
	}{
		{
			name:        "missing container",
			serviceName: "missing",
			wantErr:     ErrBootstrapContainerNotFound,
		},
		{
			name: "missing constructor",
			setup: func(t *testing.T, _, _ string, p *archiverProvider) {
				if err := p.RegisterBootstrapContainer("service", nil, &archiver.VisibilityBootstrapContainer{}); err != nil {
					t.Fatal(err)
				}
			},
			serviceName: "service",
			wantText:    "no visibility archiver constructor",
		},
		{
			name: "missing config",
			setup: func(t *testing.T, scheme, configKey string, p *archiverProvider) {
				if err := RegisterVisibilityArchiver(scheme, configKey, func(*yaml.Node, *archiver.VisibilityBootstrapContainer) (archiver.VisibilityArchiver, error) {
					return &archiver.VisibilityArchiverMock{}, nil
				}); err != nil {
					t.Fatal(err)
				}
				if err := p.RegisterBootstrapContainer("service", nil, &archiver.VisibilityBootstrapContainer{}); err != nil {
					t.Fatal(err)
				}
			},
			serviceName: "service",
			wantText:    "no visibility archiver config",
		},
		{
			name: "constructor error",
			setup: func(t *testing.T, scheme, configKey string, p *archiverProvider) {
				if err := RegisterVisibilityArchiver(scheme, configKey, func(*yaml.Node, *archiver.VisibilityBootstrapContainer) (archiver.VisibilityArchiver, error) {
					return nil, constructorErr
				}); err != nil {
					t.Fatal(err)
				}
				p.visibilityArchiverConfigs[configKey] = &yaml.Node{}
				if err := p.RegisterBootstrapContainer("service", nil, &archiver.VisibilityBootstrapContainer{}); err != nil {
					t.Fatal(err)
				}
			},
			serviceName: "service",
			wantErr:     constructorErr,
			wantText:    "visibility archiver constructor failed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := nextTestScheme("visibility-error")
			configKey := scheme + "-config"
			p := NewArchiverProvider(nil, archiver.VisibilityArchiverProvider{}).(*archiverProvider)
			if tt.setup != nil {
				tt.setup(t, scheme, configKey, p)
			}

			_, err := p.GetVisibilityArchiver(scheme, tt.serviceName)
			if err == nil {
				t.Fatal("GetVisibilityArchiver() error = nil, want error")
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Errorf("GetVisibilityArchiver() error = %v, want wrapped %v", err, tt.wantErr)
			}
			if tt.wantText != "" && !strings.Contains(err.Error(), tt.wantText) {
				t.Errorf("GetVisibilityArchiver() error = %q, want it to contain %q", err, tt.wantText)
			}
		})
	}
}

func TestRegisterVisibilityArchiverDuplicate(t *testing.T) {
	scheme := nextTestScheme("visibility-duplicate")
	constructor := func(*yaml.Node, *archiver.VisibilityBootstrapContainer) (archiver.VisibilityArchiver, error) {
		return &archiver.VisibilityArchiverMock{}, nil
	}
	if err := RegisterVisibilityArchiver(scheme, "config", constructor); err != nil {
		t.Fatalf("first RegisterVisibilityArchiver() error = %v", err)
	}
	if err := RegisterVisibilityArchiver(scheme, "config", constructor); err == nil {
		t.Fatal("duplicate RegisterVisibilityArchiver() error = nil, want error")
	}
}

func TestNoOpArchiverProvider(t *testing.T) {
	p := NewNoOpArchiverProvider()
	if err := p.RegisterBootstrapContainer("service", nil, nil); err != nil {
		t.Fatalf("RegisterBootstrapContainer() error = %v", err)
	}

	uri, err := archiver.NewURI("file:///archive")
	if err != nil {
		t.Fatalf("NewURI() error = %v", err)
	}

	history, err := p.GetHistoryArchiver("unknown", "service")
	if err != nil {
		t.Fatalf("GetHistoryArchiver() error = %v", err)
	}
	if err := history.Archive(context.Background(), uri, nil); err != nil {
		t.Errorf("HistoryArchiver.Archive() error = %v", err)
	}
	historyResponse, err := history.Get(context.Background(), uri, nil)
	if err != nil {
		t.Errorf("HistoryArchiver.Get() error = %v", err)
	}
	if historyResponse == nil {
		t.Error("HistoryArchiver.Get() response = nil, want non-nil response")
	}
	if err := history.ValidateURI(uri); err != nil {
		t.Errorf("HistoryArchiver.ValidateURI() error = %v", err)
	}

	visibility, err := p.GetVisibilityArchiver("unknown", "service")
	if err != nil {
		t.Fatalf("GetVisibilityArchiver() error = %v", err)
	}
	if err := visibility.Archive(context.Background(), uri, nil); err != nil {
		t.Errorf("VisibilityArchiver.Archive() error = %v", err)
	}
	visibilityResponse, err := visibility.Query(context.Background(), uri, nil)
	if err != nil {
		t.Errorf("VisibilityArchiver.Query() error = %v", err)
	}
	if visibilityResponse == nil {
		t.Error("VisibilityArchiver.Query() response = nil, want non-nil response")
	}
	if err := visibility.ValidateURI(uri); err != nil {
		t.Errorf("VisibilityArchiver.ValidateURI() error = %v", err)
	}
}
