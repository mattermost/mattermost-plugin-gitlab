// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/mattermost/mattermost/server/public/pluginapi/events"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	gitlabLib "github.com/xanzy/go-gitlab"
)

func parseTestWebhook(t *testing.T, eventType gitlabLib.EventType, body string) any {
	t.Helper()
	event, err := gitlabLib.ParseWebhook(eventType, []byte(body))
	require.NoError(t, err)
	return event
}

func eventSpecFields(t *testing.T, name string) []model.EventField {
	t.Helper()
	for _, spec := range eventBusEventSpecs() {
		if spec.name == name {
			return spec.fields
		}
	}
	t.Fatalf("event %s is not in the catalog", name)
	return nil
}

const testProjectJSON = `"project": {"path_with_namespace": "group/project", "web_url": "https://gitlab.example.com/group/project"}`

func TestWebhookEventPayload(t *testing.T) {
	for _, tc := range []struct {
		name         string
		eventType    gitlabLib.EventType
		body         string
		wantEvent    string
		want         events.Fields
		confidential bool
	}{
		{
			name:      "merge request merged",
			eventType: gitlabLib.EventTypeMergeRequest,
			body: `{"object_kind": "merge_request", "user": {"username": "alice"}, ` + testProjectJSON + `,
				"object_attributes": {"action": "merge", "iid": 7, "title": "Add feature", "url": "https://gitlab.example.com/group/project/-/merge_requests/7", "source_branch": "feature", "target_branch": "main"}}`,
			wantEvent: eventMergeRequestMerged,
			want: events.Fields{
				"iid": events.Int(7), "title": events.Text("Add feature"), "source_branch": events.Text("feature"), "target_branch": events.Text("main"),
				"url": events.Text("https://gitlab.example.com/group/project/-/merge_requests/7"), "actor_gitlab_username": events.Text("alice"),
			},
		},
		{
			name:      "merge request update has no event",
			eventType: gitlabLib.EventTypeMergeRequest,
			body:      `{"object_kind": "merge_request", ` + testProjectJSON + `, "object_attributes": {"action": "update", "iid": 7}}`,
		},
		{
			name:      "confidential issue opened",
			eventType: gitlabLib.EventTypeIssue,
			body: `{"object_kind": "issue", "event_type": "confidential_issue", "user": {"username": "bob"}, ` + testProjectJSON + `,
				"object_attributes": {"action": "open", "iid": 3, "title": "Secret", "url": "https://gitlab.example.com/group/project/-/issues/3", "confidential": true}}`,
			wantEvent:    eventIssueOpened,
			want:         events.Fields{"iid": events.Int(3), "title": events.Text("Secret"), "confidential": events.Bool(true)},
			confidential: true,
		},
		{
			name:      "issue closed",
			eventType: gitlabLib.EventTypeIssue,
			body:      `{"object_kind": "issue", ` + testProjectJSON + `, "object_attributes": {"action": "close", "iid": 4, "title": "Bug"}}`,
			wantEvent: eventIssueClosed,
			want:      events.Fields{"iid": events.Int(4), "confidential": events.Bool(false)},
		},
		{
			name:      "issue comment",
			eventType: gitlabLib.EventTypeNote,
			body: `{"object_kind": "note", "user": {"username": "carol"}, ` + testProjectJSON + `,
				"object_attributes": {"id": 99, "noteable_type": "Issue", "url": "https://gitlab.example.com/group/project/-/issues/4#note_99"},
				"issue": {"iid": 4, "title": "Bug"}}`,
			wantEvent: eventIssueCommentCreated,
			want:      events.Fields{"iid": events.Int(4), "note_id": events.Int(99), "actor_gitlab_username": events.Text("carol"), "confidential": events.Bool(false)},
		},
		{
			name:      "internal merge request note is confidential",
			eventType: gitlabLib.EventTypeNote,
			body: `{"object_kind": "note", "event_type": "confidential_note", ` + testProjectJSON + `,
				"object_attributes": {"id": 5, "noteable_type": "MergeRequest"}, "merge_request": {"iid": 8, "title": "MR"}}`,
			wantEvent:    eventMergeRequestCommentCreated,
			want:         events.Fields{"iid": events.Int(8), "note_id": events.Int(5), "confidential": events.Bool(true)},
			confidential: true,
		},
		{
			name:      "push",
			eventType: gitlabLib.EventTypePush,
			body:      `{"object_kind": "push", "ref": "refs/heads/main", "user_username": "dave", "total_commits_count": 2, ` + testProjectJSON + `}`,
			wantEvent: eventPush,
			want: events.Fields{
				"ref": events.Text("main"), "commit_count": events.Int(2), "actor_gitlab_username": events.Text("dave"),
				"url": events.Text("https://gitlab.example.com/group/project/-/commits/main"),
			},
		},
		{
			name:      "branch deletion has no event",
			eventType: gitlabLib.EventTypePush,
			body:      `{"object_kind": "push", "ref": "refs/heads/old", "total_commits_count": 0, ` + testProjectJSON + `}`,
		},
		{
			name:      "tag created",
			eventType: gitlabLib.EventTypeTagPush,
			body:      `{"object_kind": "tag_push", "ref": "refs/tags/v1.0.0", "commits": [{"id": "abc"}], ` + testProjectJSON + `}`,
			wantEvent: eventTagCreated,
			want:      events.Fields{"ref": events.Text("v1.0.0"), "url": events.Text("https://gitlab.example.com/group/project/-/tags/v1.0.0")},
		},
		{
			name:      "tag deleted",
			eventType: gitlabLib.EventTypeTagPush,
			body:      `{"object_kind": "tag_push", "ref": "refs/tags/v1.0.0", ` + testProjectJSON + `}`,
			wantEvent: eventTagDeleted,
			want:      events.Fields{"ref": events.Text("v1.0.0")},
		},
		{
			name:      "pipeline failed",
			eventType: gitlabLib.EventTypePipeline,
			body: `{"object_kind": "pipeline", "user": {"username": "erin"}, ` + testProjectJSON + `,
				"object_attributes": {"id": 42, "status": "failed", "ref": "main", "sha": "deadbeef", "source": "push"}}`,
			wantEvent: eventPipelineFailed,
			want: events.Fields{
				"pipeline_id": events.Int(42), "ref": events.Text("main"), "sha": events.Text("deadbeef"), "source": events.Text("push"),
				"url": events.Text("https://gitlab.example.com/group/project/-/pipelines/42"),
			},
		},
		{
			name:      "running pipeline has no event",
			eventType: gitlabLib.EventTypePipeline,
			body:      `{"object_kind": "pipeline", ` + testProjectJSON + `, "object_attributes": {"id": 42, "status": "running"}}`,
		},
		{
			name:      "release created",
			eventType: gitlabLib.EventTypeRelease,
			body:      `{"object_kind": "release", "action": "create", "name": "v1", "tag": "v1.0.0", "url": "https://gitlab.example.com/group/project/-/releases/v1.0.0", ` + testProjectJSON + `}`,
			wantEvent: eventReleaseCreated,
			want:      events.Fields{"name": events.Text("v1"), "tag": events.Text("v1.0.0")},
		},
		{
			name:      "deployment succeeded",
			eventType: gitlabLib.EventTypeDeployment,
			body: `{"object_kind": "deployment", "status": "success", "environment": "production", "ref": "main", "short_sha": "abc123",
				"deployable_url": "https://gitlab.example.com/group/project/-/jobs/1", "user": {"username": "frank"}, ` + testProjectJSON + `}`,
			wantEvent: eventDeploymentSucceeded,
			want:      events.Fields{"environment": events.Text("production"), "short_sha": events.Text("abc123"), "actor_gitlab_username": events.Text("frank")},
		},
		{
			name:      "job events are not offered",
			eventType: gitlabLib.EventTypeJob,
			body:      `{"object_kind": "build", "build_status": "failed"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name, payload, confidential := webhookEventPayload(parseTestWebhook(t, tc.eventType, tc.body), false)
			require.Equal(t, tc.wantEvent, name)
			if tc.wantEvent == "" {
				return
			}
			assert.Equal(t, tc.confidential, confidential)
			assert.Equal(t, events.Text("group/project"), payload["project"])
			assert.Equal(t, events.Text("https://gitlab.example.com/group/project"), payload["project_url"])
			assert.Equal(t, events.Bool(false), payload["private"])
			for key, value := range tc.want {
				assert.Equal(t, value, payload[key], key)
			}
			_, err := model.ValidateEventPayload(eventSpecFields(t, name), payload)
			assert.NoError(t, err)
		})
	}
}

func TestSetTextTruncatesToEventLimit(t *testing.T) {
	payload := events.Fields{}
	setText(payload, "title", strings.Repeat("é", model.EventTextMaxRunes+10))
	setText(payload, "empty", "")

	assert.Equal(t, strings.Repeat("é", model.EventTextMaxRunes), payload.Text("title"))
	assert.False(t, payload.Has("empty"))
}

func newRegisteredEventBusPlugin(t *testing.T, config *configuration) (*Plugin, *plugintest.API) {
	t.Helper()
	p, api := newEventBusTestPlugin(t, config)
	p.bus.activated.Store(true)
	p.bus.status.Store(int32(eventBusRegistered))
	p.bus.privateRegistered.Store(config.EnablePrivateRepo)
	return p, api
}

const pushWebhookBody = `{"object_kind": "push", "ref": "refs/heads/main", "user_username": "alice", "total_commits_count": 1, ` + testProjectJSON + `}`

func TestEmitWebhookEventSkipsEverythingWhenNotRegistered(t *testing.T) {
	for _, status := range []eventBusStatus{eventBusInactive, eventBusUnsupported} {
		p, api := newEventBusTestPlugin(t, &configuration{})
		p.bus.status.Store(int32(status))

		p.emitWebhookEvent(parseTestWebhook(t, gitlabLib.EventTypePush, pushWebhookBody), false)

		api.AssertNotCalled(t, "KVGet", mock.Anything)
		api.AssertNotCalled(t, "EmitEvent", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	}
}

func TestEmitWebhookEventAddsMattermostActor(t *testing.T) {
	p, api := newRegisteredEventBusPlugin(t, &configuration{})
	userID := model.NewId()
	api.On("KVGet", "alice"+GitlabUsernameKey).Return([]byte(userID), nil)
	api.On("EmitEvent", eventPush, mock.MatchedBy(func(payload map[string]model.EventValue) bool {
		return payload["actor_user_id"].Text == userID && payload["actor_gitlab_username"].Text == "alice"
	}), model.EventCause(""), (*model.EmitOptions)(nil)).Return(&model.EmitResult{}, nil).Once()

	p.emitWebhookEvent(parseTestWebhook(t, gitlabLib.EventTypePush, pushWebhookBody), false)
}

func TestEmitWebhookEventLeavesOutUnmappedActor(t *testing.T) {
	p, api := newRegisteredEventBusPlugin(t, &configuration{})
	api.On("KVGet", "alice"+GitlabUsernameKey).Return(nil, nil)
	api.On("EmitEvent", eventPush, mock.MatchedBy(func(payload map[string]model.EventValue) bool {
		_, ok := payload["actor_user_id"]
		return !ok
	}), model.EventCause(""), (*model.EmitOptions)(nil)).Return(&model.EmitResult{}, nil).Once()

	p.emitWebhookEvent(parseTestWebhook(t, gitlabLib.EventTypePush, pushWebhookBody), false)
}

func TestEmitWebhookEventPrivateContent(t *testing.T) {
	confidentialIssue := `{"object_kind": "issue", ` + testProjectJSON + `, "object_attributes": {"action": "open", "iid": 1, "confidential": true}}`

	t.Run("dropped while private repositories are off", func(t *testing.T) {
		p, api := newRegisteredEventBusPlugin(t, &configuration{})

		p.emitWebhookEvent(parseTestWebhook(t, gitlabLib.EventTypePush, pushWebhookBody), true)
		p.emitWebhookEvent(parseTestWebhook(t, gitlabLib.EventTypeIssue, confidentialIssue), false)

		api.AssertNotCalled(t, "EmitEvent", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("dropped until events are registered for trusted plugins only", func(t *testing.T) {
		p, api := newRegisteredEventBusPlugin(t, &configuration{EnablePrivateRepo: true})
		p.bus.privateRegistered.Store(false)

		p.emitWebhookEvent(parseTestWebhook(t, gitlabLib.EventTypeIssue, confidentialIssue), false)

		api.AssertNotCalled(t, "EmitEvent", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("emitted when private repositories are on", func(t *testing.T) {
		p, api := newRegisteredEventBusPlugin(t, &configuration{EnablePrivateRepo: true})
		api.On("KVGet", "alice"+GitlabUsernameKey).Return(nil, nil)
		api.On("EmitEvent", eventPush, mock.MatchedBy(func(payload map[string]model.EventValue) bool {
			return payload["private"].Bool
		}), model.EventCause(""), (*model.EmitOptions)(nil)).Return(&model.EmitResult{}, nil).Once()
		api.On("EmitEvent", eventIssueOpened, mock.MatchedBy(func(payload map[string]model.EventValue) bool {
			return payload["confidential"].Bool
		}), model.EventCause(""), (*model.EmitOptions)(nil)).Return(&model.EmitResult{}, nil).Once()

		p.emitWebhookEvent(parseTestWebhook(t, gitlabLib.EventTypePush, pushWebhookBody), true)
		p.emitWebhookEvent(parseTestWebhook(t, gitlabLib.EventTypeIssue, confidentialIssue), false)
	})
}

func TestEmitEventOriginUser(t *testing.T) {
	userID := model.NewId()
	origin := &model.EmitOptions{OriginUserID: userID}

	t.Run("set when allowed", func(t *testing.T) {
		p, api := newRegisteredEventBusPlugin(t, &configuration{})
		api.On("EmitEvent", eventUserConnected, mock.Anything, model.EventCause(""), origin).Return(&model.EmitResult{}, nil).Once()

		p.emitUserConnected(userID, "alice")
	})

	t.Run("retried once without it when refused", func(t *testing.T) {
		p, api := newRegisteredEventBusPlugin(t, &configuration{})
		api.On("EmitEvent", eventUserConnected, mock.Anything, model.EventCause(""), origin).Return(nil, model.ErrActingUserNotAllowed).Once()
		api.On("EmitEvent", eventUserConnected, mock.Anything, model.EventCause(""), (*model.EmitOptions)(nil)).Return(&model.EmitResult{}, nil).Once()

		p.emitUserConnected(userID, "alice")

		assert.Equal(t, eventBusRegistered, p.eventBusStatus())
	})
}

func TestEmitEventErrors(t *testing.T) {
	for _, tc := range []struct {
		name       string
		result     *model.EmitResult
		err        error
		wantStatus eventBusStatus
	}{
		{name: "rate limited keeps status", err: model.ErrEventRootRateLimited, wantStatus: eventBusRegistered},
		{name: "disabled", err: model.ErrEventBusDisabled, wantStatus: eventBusUnavailable},
		{name: "not registered", err: model.ErrEventNotRegistered.Wrapf("gitlab/push"), wantStatus: eventBusUnavailable},
		{name: "unsupported server answers with zero values", wantStatus: eventBusUnavailable},
		{name: "other failure keeps status", err: model.ErrEventPayloadInvalid, wantStatus: eventBusRegistered},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, api := newRegisteredEventBusPlugin(t, &configuration{})
			api.On("EmitEvent", eventPush, mock.Anything, model.EventCause(""), (*model.EmitOptions)(nil)).Return(tc.result, tc.err).Once()

			p.emitEvent(eventPush, events.Fields{}, "")

			assert.Equal(t, tc.wantStatus, p.eventBusStatus())
		})
	}
}

func TestEmitUserDisconnectedPayload(t *testing.T) {
	p, api := newRegisteredEventBusPlugin(t, &configuration{})
	userID := model.NewId()
	api.On("EmitEvent", eventUserDisconnected, mock.MatchedBy(func(payload map[string]model.EventValue) bool {
		_, err := model.ValidateEventPayload(eventSpecFields(t, eventUserDisconnected), payload)
		return err == nil && payload["reason"].Text == disconnectReasonRevoked && payload["user_id"].Text == userID
	}), model.EventCause(""), &model.EmitOptions{OriginUserID: userID}).Return(&model.EmitResult{}, nil).Once()

	p.emitUserDisconnected(userID, "alice", disconnectReasonRevoked)
}

func TestEmitSubscriptionEventPayload(t *testing.T) {
	p, api := newRegisteredEventBusPlugin(t, &configuration{})
	userID, channelID := model.NewId(), model.NewId()
	api.On("EmitEvent", eventSubscriptionCreated, mock.MatchedBy(func(payload map[string]model.EventValue) bool {
		_, err := model.ValidateEventPayload(eventSpecFields(t, eventSubscriptionCreated), payload)
		return err == nil && payload["channel_id"].Text == channelID && payload["features"].Text == "merges,issues"
	}), model.EventCause(""), &model.EmitOptions{OriginUserID: userID}).Return(&model.EmitResult{}, nil).Once()

	p.emitSubscriptionEvent(eventSubscriptionCreated, userID, channelID, "group/project", "merges,issues")
}

func TestHandleWebhookEmitsBusEvent(t *testing.T) {
	p, api := newRegisteredEventBusPlugin(t, &configuration{WebhookSecret: "secret"})
	p.WebhookHandler = fakeWebhookHandler{}
	api.On("KVSetWithOptions", mock.Anything, mock.Anything, mock.Anything).Return(true, nil).Maybe()
	api.On("KVGet", mock.Anything).Return(nil, nil).Maybe()
	api.On("PublishWebSocketEvent", mock.Anything, mock.Anything, mock.Anything).Maybe()
	api.On("CreatePost", mock.Anything).Return(&model.Post{}, nil).Maybe()
	api.On("EmitEvent", eventIssueOpened, mock.MatchedBy(func(payload map[string]model.EventValue) bool {
		return payload["project"].Text == "group/project" && payload["iid"].Int == 12
	}), model.EventCause(""), (*model.EmitOptions)(nil)).Return(&model.EmitResult{}, nil).Once()

	body := `{"object_kind": "issue", "user": {"username": "test"}, ` + testProjectJSON + `, "object_attributes": {"action": "open", "iid": 12, "title": "New"}}`
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(body))
	req.Header.Add("X-Gitlab-Token", "secret")
	req.Header.Add("X-Gitlab-Event", string(gitlabLib.EventTypeIssue))
	w := httptest.NewRecorder()

	p.handleWebhook(w, req)

	assert.Equal(t, http.StatusOK, w.Result().StatusCode)
}
