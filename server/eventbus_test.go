// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"errors"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// allowLogs accepts log calls with any number of key/value pairs.
func allowLogs(api *plugintest.API) {
	for _, level := range []string{"LogDebug", "LogInfo", "LogWarn", "LogError"} {
		args := []any{mock.Anything}
		for range 8 {
			api.On(level, args...).Maybe()
			args = append(args, mock.Anything, mock.Anything)
		}
	}
}

func newEventBusTestPlugin(t *testing.T, config *configuration) (*Plugin, *plugintest.API) {
	t.Helper()
	api := &plugintest.API{}
	t.Cleanup(func() { api.AssertExpectations(t) })
	allowLogs(api)
	p := NewPlugin()
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, nil)
	p.configuration = config
	return p, api
}

func expectEventBusSupported(api *plugintest.API) {
	api.On("ListEventContributions", (*model.EventCatalogOptions)(nil)).Return(&model.EventCatalog{}, nil)
}

func expectEventRegistration(api *plugintest.API) {
	api.On("RegisterEventGroup", mock.MatchedBy(func(g model.EventGroup) bool { return g.Name == eventBusGroupName })).Return(nil)
	api.On("RegisterEvent", mock.AnythingOfType("model.EventDescriptor")).Return(nil)
}

func TestRegisterEventBusRequiresActivation(t *testing.T) {
	p, _ := newEventBusTestPlugin(t, &configuration{})

	p.registerEventBus()

	assert.Equal(t, eventBusInactive, p.eventBusStatus())
}

func TestRegisterEventBusUnsupportedServer(t *testing.T) {
	p, api := newEventBusTestPlugin(t, &configuration{})
	// Old servers answer unknown RPC methods with zero values.
	api.On("ListEventContributions", (*model.EventCatalogOptions)(nil)).Return(nil, nil)

	p.activateEventBus()

	assert.Equal(t, eventBusUnsupported, p.eventBusStatus())
	assert.False(t, p.eventBusReady())
	api.AssertNotCalled(t, "RegisterEventGroup", mock.Anything)
	api.AssertNumberOfCalls(t, "ListEventContributions", 1)
}

func TestRegisterEventBusDisabled(t *testing.T) {
	p, api := newEventBusTestPlugin(t, &configuration{})
	api.On("ListEventContributions", (*model.EventCatalogOptions)(nil)).Return(nil, model.ErrEventBusDisabled)
	api.On("RegisterEventGroup", mock.Anything).Return(model.ErrEventBusDisabled)

	p.activateEventBus()

	assert.Equal(t, eventBusUnavailable, p.eventBusStatus())
}

func TestRegisterEventBusRegistersEvents(t *testing.T) {
	p, api := newEventBusTestPlugin(t, &configuration{})
	expectEventBusSupported(api)
	expectEventRegistration(api)

	p.activateEventBus()

	assert.Equal(t, eventBusRegistered, p.eventBusStatus())
	assert.True(t, p.eventBusReady())
	api.AssertNumberOfCalls(t, "RegisterEvent", len(eventBusEventSpecs()))
}

func TestRegisterEventBusRecoversOnConfigurationChange(t *testing.T) {
	p, api := newEventBusTestPlugin(t, &configuration{})
	api.On("ListEventContributions", (*model.EventCatalogOptions)(nil)).Return(nil, nil).Once()

	p.activateEventBus()
	require.Equal(t, eventBusUnsupported, p.eventBusStatus())

	expectEventBusSupported(api)
	expectEventRegistration(api)
	p.registerEventBus()

	assert.Equal(t, eventBusRegistered, p.eventBusStatus())
}

func TestDeactivateEventBusStopsRegistration(t *testing.T) {
	p, api := newEventBusTestPlugin(t, &configuration{})
	expectEventBusSupported(api)
	expectEventRegistration(api)
	p.activateEventBus()
	require.Equal(t, eventBusRegistered, p.eventBusStatus())

	p.deactivateEventBus()
	p.registerEventBus()

	assert.Equal(t, eventBusInactive, p.eventBusStatus())
	assert.False(t, p.eventBusReady())
	api.AssertNumberOfCalls(t, "RegisterEventGroup", 1)
}

func TestEventBusReadyRetriesUnavailableRegistration(t *testing.T) {
	p, api := newEventBusTestPlugin(t, &configuration{})
	expectEventBusSupported(api)
	api.On("RegisterEventGroup", mock.Anything).Return(errors.New("transient")).Once()

	p.activateEventBus()
	require.Equal(t, eventBusUnavailable, p.eventBusStatus())

	assert.False(t, p.eventBusReady(), "a recent attempt must not be retried")
	api.AssertNumberOfCalls(t, "RegisterEventGroup", 1)

	expectEventRegistration(api)
	p.bus.lastAttempt.Store(time.Now().Add(-eventBusRetryInterval - time.Second).UnixNano())

	assert.True(t, p.eventBusReady())
	assert.Equal(t, eventBusRegistered, p.eventBusStatus())
}

func TestEventBusReadyDoesNotWaitForRegistration(t *testing.T) {
	p, _ := newEventBusTestPlugin(t, &configuration{})
	p.bus.activated.Store(true)
	p.bus.status.Store(int32(eventBusUnavailable))

	p.bus.mu.Lock()
	defer p.bus.mu.Unlock()
	assert.False(t, p.eventBusReady())
}

func TestMarkEventBusUnavailableOnlyFromRegistered(t *testing.T) {
	p, _ := newEventBusTestPlugin(t, &configuration{})

	p.bus.status.Store(int32(eventBusUnsupported))
	p.markEventBusUnavailable(model.ErrEventNotRegistered)
	assert.Equal(t, eventBusUnsupported, p.eventBusStatus())

	p.bus.status.Store(int32(eventBusRegistered))
	p.markEventBusUnavailable(model.ErrEventNotRegistered)
	assert.Equal(t, eventBusUnavailable, p.eventBusStatus())
}

func TestEventBusEventDescriptors(t *testing.T) {
	t.Run("public only", func(t *testing.T) {
		descriptors := eventBusEventDescriptors(&configuration{EventBusTrustedPlugins: "com.mattermost.weave"})
		require.Len(t, descriptors, len(eventBusEventSpecs()))
		for _, d := range descriptors {
			assert.Equal(t, model.EventVisibilityAny, d.Visibility, d.Name)
			assert.Empty(t, d.AllowedSubscribers, d.Name)
			assert.NoError(t, d.Validate(), d.Name)
		}
	})

	t.Run("private repositories restrict subscribers to trusted plugins", func(t *testing.T) {
		descriptors := eventBusEventDescriptors(&configuration{EnablePrivateRepo: true, EventBusTrustedPlugins: "com.mattermost.weave, other.plugin"})
		for _, d := range descriptors {
			assert.Equal(t, model.EventVisibilityAllowlist, d.Visibility, d.Name)
			assert.Equal(t, []string{"com.mattermost.weave", "other.plugin"}, d.AllowedSubscribers, d.Name)
			assert.NoError(t, d.Validate(), d.Name)
		}
	})

	t.Run("private repositories without trusted plugins hide events", func(t *testing.T) {
		descriptors := eventBusEventDescriptors(&configuration{EnablePrivateRepo: true})
		for _, d := range descriptors {
			assert.Equal(t, model.EventVisibilityAllowlist, d.Visibility, d.Name)
			assert.Empty(t, d.AllowedSubscribers, d.Name)
			assert.NoError(t, d.Validate(), d.Name)
		}
	})
}
