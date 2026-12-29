// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"

	"github.com/mattermost/mattermost/server/public/pluginapi"
)

// An action's effect comes back as a webhook that starts a new chain, out of reach of the
// server's loop protection. A short-lived marker lets the webhook side flag it as from_automation.
const (
	automationMarkerPrefix = "evbus_auto_"
	automationMarkerTTL    = 10 * time.Minute
	// A pipeline reports back when it finishes, which can take much longer than other changes.
	pipelineMarkerTTL = 24 * time.Hour
)

// Origin IDs identify the object a change applies to. GitLab usernames and label names are
// case-insensitive.
func iidOrigin(iid int) string {
	return "iid:" + strconv.Itoa(iid)
}

func noteOrigin(noteID int) string {
	return "note:" + strconv.Itoa(noteID)
}

func pipelineOrigin(pipelineID int) string {
	return "pipeline:" + strconv.Itoa(pipelineID)
}

func labelOrigin(iid int, label string) string {
	return iidOrigin(iid) + ":label:" + strings.ToLower(label)
}

func assigneeOrigin(iid int, username string) string {
	return iidOrigin(iid) + ":assignee:" + strings.ToLower(username)
}

func automationMarkerKey(event, project, originID string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{event, strings.ToLower(project), originID}, "\x00")))
	return automationMarkerPrefix + hex.EncodeToString(sum[:16])
}

// markAutomation records that an action just caused the events on an object of the project.
func (p *Plugin) markAutomation(project, originID string, ttl time.Duration, eventNames ...string) {
	for _, event := range eventNames {
		key := automationMarkerKey(event, project, originID)
		if _, err := p.client.KV.Set(key, []byte{1}, pluginapi.SetExpiry(ttl)); err != nil {
			p.client.Log.Warn("Failed to store event bus automation marker", "event", event, "error", err.Error())
		}
	}
}

func (p *Plugin) isAutomationEcho(event, project, originID string) bool {
	var marker []byte
	if err := p.client.KV.Get(automationMarkerKey(event, project, originID), &marker); err != nil {
		p.client.Log.Debug("Failed to read event bus automation marker", "event", event, "error", err.Error())
		return false
	}
	return len(marker) > 0
}
