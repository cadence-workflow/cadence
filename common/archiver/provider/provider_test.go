package provider

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uber/cadence/common/archiver"
	"github.com/uber/cadence/common/config/yaml"
	"github.com/uber/cadence/common/syncmap"
)

func resetConstructors(t *testing.T) {
	oldHistory, oldVisibility := historyConstructors, visibilityConstructors
	historyConstructors = syncmap.New[string, historyConstructor]()
	visibilityConstructors = syncmap.New[string, visibilityConstructor]()
	t.Cleanup(func() {
		historyConstructors, visibilityConstructors = oldHistory, oldVisibility
	})
}

func TestRegisterBootstrapContainer(t *testing.T) {
	p := NewArchiverProvider(nil, nil)
	serviceName := "test-service"
	historyContainer := &archiver.HistoryBootstrapContainer{}
	visibilityContainer := &archiver.VisibilityBootstrapContainer{}

	require.NoError(t, p.RegisterBootstrapContainer(serviceName, historyContainer, visibilityContainer))
	require.ErrorIs(t, p.RegisterBootstrapContainer(serviceName, historyContainer, nil), ErrBootstrapContainerAlreadyRegistered)
	require.ErrorIs(t, p.RegisterBootstrapContainer(serviceName, nil, visibilityContainer), ErrBootstrapContainerAlreadyRegistered)
	require.NoError(t, p.RegisterBootstrapContainer(serviceName, nil, nil))
	require.NoError(t, p.RegisterBootstrapContainer("nil-containers", nil, nil))
}

func TestGetHistoryArchiver(t *testing.T) {
	resetConstructors(t)

	const (
		scheme    = "test-scheme"
		configKey = "test-config"
	)
	container := &archiver.HistoryBootstrapContainer{}
	config := &yaml.Node{}
	want := &archiver.HistoryArchiverMock{}
	var constructorCalls int

	require.NoError(t, RegisterHistoryArchiver(scheme, configKey, func(gotConfig *yaml.Node, gotContainer *archiver.HistoryBootstrapContainer) (archiver.HistoryArchiver, error) {
		constructorCalls++
		assert.Same(t, config, gotConfig)
		assert.Same(t, container, gotContainer)
		return want, nil
	}))

	p := NewArchiverProvider(archiver.HistoryArchiverProvider{configKey: config}, nil)
	require.NoError(t, p.RegisterBootstrapContainer("service", container, nil))

	for i := 0; i < 2; i++ {
		got, err := p.GetHistoryArchiver(scheme, "service")
		require.NoError(t, err)
		assert.Same(t, want, got)
	}
	assert.Equal(t, 1, constructorCalls)
}

func TestGetHistoryArchiverErrors(t *testing.T) {
	constructorErr := errors.New("constructor failed")
	tests := []struct {
		name        string
		setup       func(*testing.T, *archiverProvider)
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
			setup: func(t *testing.T, p *archiverProvider) {
				require.NoError(t, p.RegisterBootstrapContainer("service", &archiver.HistoryBootstrapContainer{}, nil))
			},
			serviceName: "service",
			wantText:    "no history archiver constructor",
		},
		{
			name: "missing config",
			setup: func(t *testing.T, p *archiverProvider) {
				require.NoError(t, RegisterHistoryArchiver("test-scheme", "test-config", func(*yaml.Node, *archiver.HistoryBootstrapContainer) (archiver.HistoryArchiver, error) {
					return &archiver.HistoryArchiverMock{}, nil
				}))
				require.NoError(t, p.RegisterBootstrapContainer("service", &archiver.HistoryBootstrapContainer{}, nil))
			},
			serviceName: "service",
			wantText:    "no history archiver config",
		},
		{
			name: "constructor error",
			setup: func(t *testing.T, p *archiverProvider) {
				require.NoError(t, RegisterHistoryArchiver("test-scheme", "test-config", func(*yaml.Node, *archiver.HistoryBootstrapContainer) (archiver.HistoryArchiver, error) {
					return nil, constructorErr
				}))
				p.historyArchiverConfigs["test-config"] = &yaml.Node{}
				require.NoError(t, p.RegisterBootstrapContainer("service", &archiver.HistoryBootstrapContainer{}, nil))
			},
			serviceName: "service",
			wantErr:     constructorErr,
			wantText:    "history archiver constructor failed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resetConstructors(t)
			p := NewArchiverProvider(archiver.HistoryArchiverProvider{}, nil).(*archiverProvider)
			if tt.setup != nil {
				tt.setup(t, p)
			}

			_, err := p.GetHistoryArchiver("test-scheme", tt.serviceName)
			require.Error(t, err)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			}
			if tt.wantText != "" {
				require.Contains(t, err.Error(), tt.wantText)
			}
		})
	}
}

func TestRegisterHistoryArchiverDuplicate(t *testing.T) {
	resetConstructors(t)
	constructor := func(*yaml.Node, *archiver.HistoryBootstrapContainer) (archiver.HistoryArchiver, error) {
		return &archiver.HistoryArchiverMock{}, nil
	}
	require.NoError(t, RegisterHistoryArchiver("test-scheme", "config", constructor))
	require.Error(t, RegisterHistoryArchiver("test-scheme", "config", constructor))
}

func TestGetVisibilityArchiver(t *testing.T) {
	resetConstructors(t)

	const (
		scheme    = "test-scheme"
		configKey = "test-config"
	)
	container := &archiver.VisibilityBootstrapContainer{}
	config := &yaml.Node{}
	want := &archiver.VisibilityArchiverMock{}
	var constructorCalls int

	require.NoError(t, RegisterVisibilityArchiver(scheme, configKey, func(gotConfig *yaml.Node, gotContainer *archiver.VisibilityBootstrapContainer) (archiver.VisibilityArchiver, error) {
		constructorCalls++
		assert.Same(t, config, gotConfig)
		assert.Same(t, container, gotContainer)
		return want, nil
	}))

	p := NewArchiverProvider(nil, archiver.VisibilityArchiverProvider{configKey: config})
	require.NoError(t, p.RegisterBootstrapContainer("service", nil, container))

	for i := 0; i < 2; i++ {
		got, err := p.GetVisibilityArchiver(scheme, "service")
		require.NoError(t, err)
		assert.Same(t, want, got)
	}
	assert.Equal(t, 1, constructorCalls)
}

func TestGetVisibilityArchiverErrors(t *testing.T) {
	constructorErr := errors.New("constructor failed")
	tests := []struct {
		name        string
		setup       func(*testing.T, *archiverProvider)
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
			setup: func(t *testing.T, p *archiverProvider) {
				require.NoError(t, p.RegisterBootstrapContainer("service", nil, &archiver.VisibilityBootstrapContainer{}))
			},
			serviceName: "service",
			wantText:    "no visibility archiver constructor",
		},
		{
			name: "missing config",
			setup: func(t *testing.T, p *archiverProvider) {
				require.NoError(t, RegisterVisibilityArchiver("test-scheme", "test-config", func(*yaml.Node, *archiver.VisibilityBootstrapContainer) (archiver.VisibilityArchiver, error) {
					return &archiver.VisibilityArchiverMock{}, nil
				}))
				require.NoError(t, p.RegisterBootstrapContainer("service", nil, &archiver.VisibilityBootstrapContainer{}))
			},
			serviceName: "service",
			wantText:    "no visibility archiver config",
		},
		{
			name: "constructor error",
			setup: func(t *testing.T, p *archiverProvider) {
				require.NoError(t, RegisterVisibilityArchiver("test-scheme", "test-config", func(*yaml.Node, *archiver.VisibilityBootstrapContainer) (archiver.VisibilityArchiver, error) {
					return nil, constructorErr
				}))
				p.visibilityArchiverConfigs["test-config"] = &yaml.Node{}
				require.NoError(t, p.RegisterBootstrapContainer("service", nil, &archiver.VisibilityBootstrapContainer{}))
			},
			serviceName: "service",
			wantErr:     constructorErr,
			wantText:    "visibility archiver constructor failed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resetConstructors(t)
			p := NewArchiverProvider(nil, archiver.VisibilityArchiverProvider{}).(*archiverProvider)
			if tt.setup != nil {
				tt.setup(t, p)
			}

			_, err := p.GetVisibilityArchiver("test-scheme", tt.serviceName)
			require.Error(t, err)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			}
			if tt.wantText != "" {
				require.Contains(t, err.Error(), tt.wantText)
			}
		})
	}
}

func TestRegisterVisibilityArchiverDuplicate(t *testing.T) {
	resetConstructors(t)
	constructor := func(*yaml.Node, *archiver.VisibilityBootstrapContainer) (archiver.VisibilityArchiver, error) {
		return &archiver.VisibilityArchiverMock{}, nil
	}
	require.NoError(t, RegisterVisibilityArchiver("test-scheme", "config", constructor))
	require.Error(t, RegisterVisibilityArchiver("test-scheme", "config", constructor))
}

func TestNoOpArchiverProvider(t *testing.T) {
	p := NewNoOpArchiverProvider()
	require.NoError(t, p.RegisterBootstrapContainer("service", nil, nil))

	uri, err := archiver.NewURI("file:///archive")
	require.NoError(t, err)

	history, err := p.GetHistoryArchiver("unknown", "service")
	require.NoError(t, err)
	require.NoError(t, history.Archive(context.Background(), uri, nil))
	historyResponse, err := history.Get(context.Background(), uri, nil)
	require.NoError(t, err)
	require.NotNil(t, historyResponse)
	require.NoError(t, history.ValidateURI(uri))

	visibility, err := p.GetVisibilityArchiver("unknown", "service")
	require.NoError(t, err)
	require.NoError(t, visibility.Archive(context.Background(), uri, nil))
	visibilityResponse, err := visibility.Query(context.Background(), uri, nil)
	require.NoError(t, err)
	require.NotNil(t, visibilityResponse)
	require.NoError(t, visibility.ValidateURI(uri))
}
