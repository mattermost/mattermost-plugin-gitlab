// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/pluginapi"
)

// eventBusRetryInterval is how often the emit path may retry a failed registration.
const eventBusRetryInterval = 5 * time.Minute

type eventBusStatus int32

const (
	eventBusInactive eventBusStatus = iota
	eventBusUnavailable
	eventBusUnsupported
	eventBusRegistered
)

func (s eventBusStatus) String() string {
	switch s {
	case eventBusUnavailable:
		return "unavailable"
	case eventBusUnsupported:
		return "unsupported"
	case eventBusRegistered:
		return "registered"
	default:
		return "inactive"
	}
}

// eventBusState tracks this plugin's registration with the plugin event bus. The server wipes
// registrations right before OnActivate, so nothing is registered until activated is set.
type eventBusState struct {
	// mu serializes registration attempts.
	mu          sync.Mutex
	activated   atomic.Bool
	status      atomic.Int32
	lastAttempt atomic.Int64
	// privateRegistered is set when the events were last registered for trusted plugins only,
	// which private and confidential content requires.
	privateRegistered atomic.Bool
}

func (p *Plugin) eventBusStatus() eventBusStatus {
	return eventBusStatus(p.bus.status.Load())
}

// setEventBusStatus records a new status and logs only when it changes.
func (p *Plugin) setEventBusStatus(status eventBusStatus, err error) {
	previous := eventBusStatus(p.bus.status.Swap(int32(status)))
	if previous == status {
		return
	}
	p.logEventBusTransition(previous, status, err)
}

// markEventBusUnavailable moves a registered bus to unavailable, so a stale status from a
// concurrent registration is never overwritten.
func (p *Plugin) markEventBusUnavailable(err error) {
	if p.bus.status.CompareAndSwap(int32(eventBusRegistered), int32(eventBusUnavailable)) {
		p.logEventBusTransition(eventBusRegistered, eventBusUnavailable, err)
	}
}

func (p *Plugin) logEventBusTransition(previous, status eventBusStatus, err error) {
	if p.client == nil {
		return
	}
	switch status {
	case eventBusRegistered:
		p.client.Log.Info("Registered with the plugin event bus")
	case eventBusUnsupported:
		p.client.Log.Info("The server does not support the plugin event bus; GitLab events and actions are not offered")
	case eventBusUnavailable:
		if err != nil && !errors.Is(err, model.ErrEventBusDisabled) {
			p.client.Log.Warn("The plugin event bus is unavailable", "previous_status", previous.String(), "error", err.Error())
			return
		}
		p.client.Log.Info("The plugin event bus is disabled; GitLab events and actions are not offered")
	}
}

// activateEventBus registers with the event bus at the end of OnActivate.
func (p *Plugin) activateEventBus() {
	p.bus.activated.Store(true)
	p.registerEventBus()
}

// deactivateEventBus runs first in OnDeactivate so no registration starts afterwards.
func (p *Plugin) deactivateEventBus() {
	p.bus.activated.Store(false)
	p.bus.mu.Lock()
	defer p.bus.mu.Unlock()
	p.bus.status.Store(int32(eventBusInactive))
}

// registerEventBus registers or re-registers the group, events and actions. It runs from
// OnActivate and every OnConfigurationChange, which is also how the plugin picks up the bus
// being turned on or a settings change that alters visibility or callers.
func (p *Plugin) registerEventBus() {
	p.bus.mu.Lock()
	defer p.bus.mu.Unlock()
	p.registerEventBusLocked()
}

func (p *Plugin) registerEventBusLocked() {
	if !p.bus.activated.Load() || p.client == nil {
		return
	}
	p.bus.lastAttempt.Store(time.Now().UnixNano())

	config := p.getConfiguration()
	// Private content stays off while descriptors may still say any plugin can receive it.
	if !config.EnablePrivateRepo {
		p.bus.privateRegistered.Store(false)
	}
	err := p.registerEventBusContributions(config)
	switch {
	case err == nil:
		p.bus.privateRegistered.Store(config.EnablePrivateRepo)
		p.setEventBusStatus(eventBusRegistered, nil)
	case errors.Is(err, pluginapi.ErrEventBusUnsupported):
		p.setEventBusStatus(eventBusUnsupported, err)
	default:
		p.setEventBusStatus(eventBusUnavailable, err)
	}
}

func (p *Plugin) registerEventBusContributions(config *configuration) error {
	descriptors := eventBusEventDescriptors(config)
	actionSpecs := p.eventBusActions(config)

	// An empty group would show as a bare heading, so only groups with contributions are registered.
	used := map[string]bool{}
	for _, descriptor := range descriptors {
		used[descriptor.Group] = true
	}
	for _, spec := range actionSpecs {
		used[spec.descriptor.Group] = true
	}
	for _, group := range eventBusGroups {
		if !used[group.Name] {
			continue
		}
		if err := p.client.Events.RegisterGroup(group); err != nil {
			return err
		}
	}

	for _, descriptor := range descriptors {
		if err := p.client.Events.Register(descriptor); err != nil {
			return err
		}
	}
	return p.registerEventBusActions(actionSpecs)
}

// eventBusReady reports whether events can be emitted. While unavailable it retries the
// registration at most every eventBusRetryInterval, without ever making a caller wait.
func (p *Plugin) eventBusReady() bool {
	switch p.eventBusStatus() {
	case eventBusRegistered:
		return true
	case eventBusUnavailable:
		if time.Since(time.Unix(0, p.bus.lastAttempt.Load())) < eventBusRetryInterval || !p.bus.mu.TryLock() {
			return false
		}
		defer p.bus.mu.Unlock()
		if p.eventBusStatus() == eventBusUnavailable && time.Since(time.Unix(0, p.bus.lastAttempt.Load())) >= eventBusRetryInterval {
			p.registerEventBusLocked()
		}
		return p.eventBusStatus() == eventBusRegistered
	default:
		return false
	}
}
