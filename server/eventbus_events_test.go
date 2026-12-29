// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"bytes"
	"fmt"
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

	"github.com/mattermost/mattermost-plugin-gitlab/server/gitlab"
	"github.com/mattermost/mattermost-plugin-gitlab/server/webhook"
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

const testProjectJSON = `"project": {"id": 5, "path_with_namespace": "group/project", "web_url": "https://gitlab.example.com/group/project"}`

// Release and deployment webhooks carry the project's numeric visibility level.
const testLevelProjectJSON = `"project": {"id": 5, "path_with_namespace": "group/project", "web_url": "https://gitlab.example.com/group/project", "visibility_level": 20}`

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
			body: `{"object_kind": "merge_request", "user": {"username": "alice", "name": "Alice Liddell"}, ` + testProjectJSON + `,
				"object_attributes": {"action": "merge", "iid": 7, "title": "Add feature", "url": "https://gitlab.example.com/group/project/-/merge_requests/7",
					"source_branch": "feature", "target_branch": "main", "description": "Adds the feature", "state": "merged", "draft": false,
					"author_id": 11, "milestone_id": 3, "detailed_merge_status": "not_open", "merge_commit_sha": "feedface", "head_pipeline_id": 900,
					"blocking_discussions_resolved": true, "last_commit": {"id": "c0ffee", "title": "Final touch"}},
				"labels": [{"title": "backend"}, {"title": "feature"}],
				"assignees": [{"username": "alice"}], "reviewers": [{"username": "bob"}, {"username": "carol"}]}`,
			wantEvent: eventMergeRequestMerged,
			want: events.Fields{
				"iid": events.Int(7), "title": events.Text("Add feature"), "source_branch": events.Text("feature"), "target_branch": events.Text("main"),
				"url": events.Text("https://gitlab.example.com/group/project/-/merge_requests/7"), "actor_gitlab_username": events.Text("alice"),
				"actor_name": events.Text("Alice Liddell"), "description": events.Text("Adds the feature"), "state": events.Text("merged"),
				"draft": events.Bool(false), "author_gitlab_id": events.Int(11), "assignees": events.Text("alice"), "reviewers": events.Text("bob,carol"),
				"labels": events.Text("backend,feature"), "milestone_id": events.Int(3), "detailed_merge_status": events.Text("not_open"),
				"merge_commit_sha": events.Text("feedface"), "last_commit_sha": events.Text("c0ffee"), "last_commit_title": events.Text("Final touch"),
				"head_pipeline_id": events.Int(900), "blocking_discussions_resolved": events.Bool(true),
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
			body: `{"object_kind": "issue", ` + testProjectJSON + `, "object_attributes": {"action": "close", "iid": 4, "title": "Bug",
					"description": "It breaks", "state": "closed", "author_id": 12, "milestone_id": 2, "due_date": "2027-01-15", "weight": 3},
				"labels": [{"title": "bug"}], "assignees": [{"username": "bob"}, {"username": "carol"}]}`,
			wantEvent: eventIssueClosed,
			want: events.Fields{
				"iid": events.Int(4), "confidential": events.Bool(false), "description": events.Text("It breaks"), "state": events.Text("closed"),
				"author_gitlab_id": events.Int(12), "assignees": events.Text("bob,carol"), "labels": events.Text("bug"), "milestone_id": events.Int(2),
				"due_date": events.Text("2027-01-15"), "weight": events.Int(3),
			},
		},
		{
			name:      "issue comment",
			eventType: gitlabLib.EventTypeNote,
			body: `{"object_kind": "note", "user": {"username": "carol", "name": "Carol"}, "project_id": 5, ` + testProjectJSON + `,
				"object_attributes": {"id": 99, "noteable_type": "Issue", "url": "https://gitlab.example.com/group/project/-/issues/4#note_99",
					"note": "Same here", "discussion_id": "d1"},
				"issue": {"iid": 4, "title": "Bug", "state": "opened", "labels": [{"title": "bug"}]}}`,
			wantEvent: eventIssueCommentCreated,
			want: events.Fields{
				"iid": events.Int(4), "note_id": events.Int(99), "actor_gitlab_username": events.Text("carol"), "actor_name": events.Text("Carol"),
				"confidential": events.Bool(false), "project_id": events.Int(5), "note": events.Text("Same here"),
				"discussion_id": events.Text("d1"), "state": events.Text("opened"), "labels": events.Text("bug"),
			},
		},
		{
			name:      "internal merge request note is confidential",
			eventType: gitlabLib.EventTypeNote,
			body: `{"object_kind": "note", "event_type": "confidential_note", ` + testProjectJSON + `,
				"object_attributes": {"id": 5, "noteable_type": "MergeRequest", "note": "Please rename this", "discussion_id": "abc123",
					"position": {"new_path": "server/plugin.go", "new_line": 42}},
				"merge_request": {"iid": 8, "title": "MR", "state": "opened", "work_in_progress": true, "source_branch": "feature", "target_branch": "main",
					"labels": [{"title": "review"}]}}`,
			wantEvent: eventMergeRequestCommentCreated,
			want: events.Fields{
				"iid": events.Int(8), "note_id": events.Int(5), "confidential": events.Bool(true), "note": events.Text("Please rename this"),
				"discussion_id": events.Text("abc123"), "file_path": events.Text("server/plugin.go"), "line": events.Int(42),
				"state": events.Text("opened"), "draft": events.Bool(true), "source_branch": events.Text("feature"), "labels": events.Text("review"),
			},
			confidential: true,
		},
		{
			name:      "push",
			eventType: gitlabLib.EventTypePush,
			body: `{"object_kind": "push", "ref": "refs/heads/main", "user_username": "dave", "user_name": "Dave", "total_commits_count": 2,
				"before": "aaa111", "after": "bbb222", "commits": [
					{"id": "bbb222", "title": "Second", "url": "https://gitlab.example.com/group/project/-/commit/bbb222", "author": {"name": "Dave"}},
					{"id": "abc000", "title": "First", "author": {"name": "Eve"}}
				], ` + testProjectJSON + `}`,
			wantEvent: eventPush,
			want: events.Fields{
				"ref": events.Text("main"), "commit_count": events.Int(2), "actor_gitlab_username": events.Text("dave"), "actor_name": events.Text("Dave"),
				"before": events.Text("aaa111"), "after": events.Text("bbb222"), "last_commit_title": events.Text("Second"),
				"last_commit_url": events.Text("https://gitlab.example.com/group/project/-/commit/bbb222"), "last_commit_author": events.Text("Dave"),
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
			body: `{"object_kind": "tag_push", "ref": "refs/tags/v1.0.0", "before": "0000000000000000000000000000000000000000",
				"after": "82b3d5ae", "checkout_sha": "da1560886", "message": "Release 1.0", ` + testProjectJSON + `}`,
			wantEvent: eventTagCreated,
			want: events.Fields{
				"ref": events.Text("v1.0.0"), "url": events.Text("https://gitlab.example.com/group/project/-/tags/v1.0.0"),
				"sha": events.Text("da1560886"), "message": events.Text("Release 1.0"),
			},
		},
		{
			name:      "tag deleted",
			eventType: gitlabLib.EventTypeTagPush,
			body: `{"object_kind": "tag_push", "ref": "refs/tags/v1.0.0", "before": "82b3d5ae",
				"after": "0000000000000000000000000000000000000000", ` + testProjectJSON + `}`,
			wantEvent: eventTagDeleted,
			want:      events.Fields{"ref": events.Text("v1.0.0"), "sha": events.Text("82b3d5ae")},
		},
		{
			name:      "pipeline failed",
			eventType: gitlabLib.EventTypePipeline,
			body: `{"object_kind": "pipeline", "user": {"username": "erin"}, ` + testProjectJSON + `,
				"object_attributes": {"id": 42, "iid": 12, "name": "Nightly", "status": "failed", "detailed_status": "failed", "ref": "main",
					"sha": "deadbeef", "before_sha": "0000000000000000000000000000000000000000", "source": "push", "duration": 300, "queued_duration": 4},
				"merge_request": {"iid": 7}, "commit": {"title": "Fix flaky test", "url": "https://gitlab.example.com/group/project/-/commit/deadbeef"},
				"builds": [{"name": "test", "status": "failed"}, {"name": "lint", "status": "failed", "allow_failure": true}, {"name": "build", "status": "success"}]}`,
			wantEvent: eventPipelineFailed,
			want: events.Fields{
				"pipeline_id": events.Int(42), "ref": events.Text("main"), "sha": events.Text("deadbeef"), "source": events.Text("push"),
				"url": events.Text("https://gitlab.example.com/group/project/-/pipelines/42"), "pipeline_iid": events.Int(12),
				"name": events.Text("Nightly"), "tag": events.Bool(false), "status": events.Text("failed"), "detailed_status": events.Text("failed"),
				"duration": events.Int(300), "queued_duration": events.Int(4), "commit_title": events.Text("Fix flaky test"),
				"commit_url": events.Text("https://gitlab.example.com/group/project/-/commit/deadbeef"), "merge_request_iid": events.Int(7),
				"failed_jobs": events.Text("test"),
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
			body: `{"object_kind": "release", "action": "create", "id": 31, "name": "v1", "tag": "v1.0.0", "description": "First release",
				"released_at": "2026-12-01 10:00:00 UTC", "commit": {"id": "cafe01"},
				"url": "https://gitlab.example.com/group/project/-/releases/v1.0.0", ` + testLevelProjectJSON + `}`,
			wantEvent: eventReleaseCreated,
			want: events.Fields{
				"name": events.Text("v1"), "tag": events.Text("v1.0.0"), "release_id": events.Int(31), "description": events.Text("First release"),
				"released_at": events.Text("2026-12-01 10:00:00 UTC"), "sha": events.Text("cafe01"),
			},
		},
		{
			name:      "deployment succeeded",
			eventType: gitlabLib.EventTypeDeployment,
			body: `{"object_kind": "deployment", "status": "success", "environment": "production", "ref": "main", "short_sha": "abc123",
				"deployable_url": "https://gitlab.example.com/group/project/-/jobs/1", "user": {"username": "frank"}, ` + testLevelProjectJSON + `,
				"deployment_id": 15, "deployable_id": 1, "environment_slug": "production", "environment_external_url": "https://app.example.com",
				"status_changed_at": "2026-12-01 10:00:00 +0000", "commit_title": "Ship it", "commit_url": "https://gitlab.example.com/group/project/-/commit/abc123"}`,
			wantEvent: eventDeploymentSucceeded,
			want: events.Fields{
				"environment": events.Text("production"), "short_sha": events.Text("abc123"), "actor_gitlab_username": events.Text("frank"),
				"deployment_id": events.Int(15), "deployable_id": events.Int(1), "environment_slug": events.Text("production"),
				"environment_url": events.Text("https://app.example.com"), "status": events.Text("success"),
				"status_changed_at": events.Text("2026-12-01 10:00:00 +0000"), "commit_title": events.Text("Ship it"),
				"commit_url": events.Text("https://gitlab.example.com/group/project/-/commit/abc123"),
			},
		},
		{
			name:      "job events are not offered",
			eventType: gitlabLib.EventTypeJob,
			body:      `{"object_kind": "build", "build_status": "failed"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name, payload, confidential := webhookEventPayload(parseTestWebhook(t, tc.eventType, tc.body), false, new(webhook.PublicVisibilityLevel))
			require.Equal(t, tc.wantEvent, name)
			if tc.wantEvent == "" {
				return
			}
			assert.Equal(t, tc.confidential, confidential)
			assert.Equal(t, events.Text("group/project"), payload["project"])
			assert.Equal(t, events.Text("https://gitlab.example.com/group/project"), payload["project_url"])
			assert.Equal(t, events.Bool(false), payload["private"])
			assert.Equal(t, events.Text("group"), payload["namespace"])
			assert.Equal(t, events.Text("public"), payload["visibility"])
			if tc.eventType != gitlabLib.EventTypeNote {
				assert.Equal(t, events.Int(5), payload["project_id"])
			}
			for key, value := range tc.want {
				assert.Equal(t, value, payload[key], key)
			}
			_, err := model.ValidateEventPayload(eventSpecFields(t, name), payload)
			assert.NoError(t, err)
		})
	}
}

func TestWebhookChangeEvents(t *testing.T) {
	type wantEvent struct {
		name  string
		extra events.Fields
		users map[string]string
	}
	for _, tc := range []struct {
		name      string
		eventType gitlabLib.EventType
		body      string
		want      []wantEvent
	}{
		{
			name:      "opened merge request requests its reviewers and adds its assignees and labels",
			eventType: gitlabLib.EventTypeMergeRequest,
			body: `{"object_kind": "merge_request", ` + testProjectJSON + `, "object_attributes": {"action": "open", "iid": 7},
				"reviewers": [{"username": "bob"}], "assignees": [{"username": "carol"}], "labels": [{"title": "backend"}]}`,
			want: []wantEvent{
				{name: eventMergeRequestOpened},
				{eventMergeRequestReviewRequest, events.Fields{"reviewer_gitlab_username": events.Text("bob")}, map[string]string{"reviewer_user_id": "bob"}},
				{eventMergeRequestAssigned, events.Fields{"assignee_gitlab_username": events.Text("carol")}, map[string]string{"assignee_user_id": "carol"}},
				{eventMergeRequestLabeled, events.Fields{"label": events.Text("backend")}, nil},
			},
		},
		{
			name:      "first push to a new branch creates it",
			eventType: gitlabLib.EventTypePush,
			body: `{"object_kind": "push", "ref": "refs/heads/feature", "user_username": "dave", "total_commits_count": 1,
				"before": "0000000000000000000000000000000000000000", "after": "bbb222", "commits": [{"id": "bbb222", "title": "Start"}], ` + testProjectJSON + `}`,
			want: []wantEvent{
				{eventPush, events.Fields{"commit_count": events.Int(1)}, nil},
				{eventBranchCreated, events.Fields{
					"ref": events.Text("feature"), "sha": events.Text("bbb222"), "actor_gitlab_username": events.Text("dave"),
					"url": events.Text("https://gitlab.example.com/group/project/-/tree/feature"),
				}, nil},
			},
		},
		{
			name:      "branch created from an existing commit has no push",
			eventType: gitlabLib.EventTypePush,
			body: `{"object_kind": "push", "ref": "refs/heads/feature", "total_commits_count": 0,
				"before": "0000000000000000000000000000000000000000", "after": "bbb222", ` + testProjectJSON + `}`,
			want: []wantEvent{{eventBranchCreated, events.Fields{"sha": events.Text("bbb222")}, nil}},
		},
		{
			name:      "branch deleted",
			eventType: gitlabLib.EventTypePush,
			body: `{"object_kind": "push", "ref": "refs/heads/old", "total_commits_count": 0,
				"before": "aaa111", "after": "0000000000000000000000000000000000000000", ` + testProjectJSON + `}`,
			want: []wantEvent{{eventBranchDeleted, events.Fields{
				"ref": events.Text("old"), "sha": events.Text("aaa111"), "url": events.Text("https://gitlab.example.com/group/project"),
			}, nil}},
		},
		{
			name:      "update marks a draft ready and adds only new reviewers and labels",
			eventType: gitlabLib.EventTypeMergeRequest,
			body: `{"object_kind": "merge_request", ` + testProjectJSON + `, "object_attributes": {"action": "update", "iid": 7}, "changes": {
				"draft": {"previous": true, "current": false},
				"reviewers": {"previous": [{"username": "bob"}], "current": [{"username": "bob"}, {"username": "dave"}]},
				"labels": {"previous": [{"title": "backend"}], "current": [{"title": "frontend"}]}}}`,
			want: []wantEvent{
				{name: eventMergeRequestReadyForReview},
				{eventMergeRequestReviewRequest, events.Fields{"reviewer_gitlab_username": events.Text("dave")}, map[string]string{"reviewer_user_id": "dave"}},
				{eventMergeRequestLabeled, events.Fields{"label": events.Text("frontend")}, nil},
			},
		},
		{
			name:      "converting to draft or removing people has no event",
			eventType: gitlabLib.EventTypeMergeRequest,
			body: `{"object_kind": "merge_request", ` + testProjectJSON + `, "object_attributes": {"action": "update", "iid": 7}, "changes": {
				"draft": {"previous": false, "current": true}, "assignees": {"previous": [{"username": "carol"}], "current": []}}}`,
		},
		{
			name:      "opened issue adds its assignees and labels",
			eventType: gitlabLib.EventTypeIssue,
			body: `{"object_kind": "issue", ` + testProjectJSON + `, "object_attributes": {"action": "open", "iid": 4},
				"assignees": [{"username": "erin"}], "labels": [{"title": "bug"}, {"title": "ui"}]}`,
			want: []wantEvent{
				{name: eventIssueOpened},
				{eventIssueAssigned, events.Fields{"assignee_gitlab_username": events.Text("erin")}, map[string]string{"assignee_user_id": "erin"}},
				{eventIssueLabeled, events.Fields{"label": events.Text("bug")}, nil},
				{eventIssueLabeled, events.Fields{"label": events.Text("ui")}, nil},
			},
		},
		{
			name:      "closing an issue with a quick action also reports the label it added",
			eventType: gitlabLib.EventTypeIssue,
			body: `{"object_kind": "issue", ` + testProjectJSON + `, "object_attributes": {"action": "close", "iid": 4}, "changes": {
				"labels": {"previous": [], "current": [{"title": "wontfix"}]}}}`,
			want: []wantEvent{
				{name: eventIssueClosed},
				{eventIssueLabeled, events.Fields{"label": events.Text("wontfix")}, nil},
			},
		},
		{
			name:      "issue update assigns someone",
			eventType: gitlabLib.EventTypeIssue,
			body: `{"object_kind": "issue", ` + testProjectJSON + `, "object_attributes": {"action": "update", "iid": 4}, "changes": {
				"assignees": {"previous": [], "current": [{"username": "frank"}]}}}`,
			want: []wantEvent{
				{eventIssueAssigned, events.Fields{"assignee_gitlab_username": events.Text("frank")}, map[string]string{"assignee_user_id": "frank"}},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mapped, _ := webhookEvents(parseTestWebhook(t, tc.eventType, tc.body), false, nil)
			require.Len(t, mapped, len(tc.want))
			for i, want := range tc.want {
				got := mapped[i]
				assert.Equal(t, want.name, got.name)
				assert.Equal(t, want.users, got.users)
				assert.Equal(t, events.Text("group/project"), got.payload["project"])
				for key, value := range want.extra {
					assert.Equal(t, value, got.payload[key], key)
				}
				_, err := model.ValidateEventPayload(eventSpecFields(t, got.name), got.payload)
				assert.NoError(t, err, got.name)
			}
			if len(mapped) > 1 {
				mapped[1].payload["iid"] = events.Int(999)
				assert.NotEqual(t, events.Int(999), mapped[0].payload["iid"], "derived events get their own payload")
			}
		})
	}
}

func TestDiffCommentOnRemovedLineUsesOldPosition(t *testing.T) {
	body := `{"object_kind": "note", ` + testProjectJSON + `, "object_attributes": {"id": 5, "noteable_type": "MergeRequest",
		"position": {"old_path": "removed.go", "old_line": 7}}, "merge_request": {"iid": 8}}`

	_, payload, _ := webhookEventPayload(parseTestWebhook(t, gitlabLib.EventTypeNote, body), false, nil)

	assert.Equal(t, events.Text("removed.go"), payload["file_path"])
	assert.Equal(t, events.Int(7), payload["line"])
}

func TestTagWithoutShasFallsBackToCommits(t *testing.T) {
	created := `{"object_kind": "tag_push", "ref": "refs/tags/v1", "commits": [{"id": "abc"}], ` + testProjectJSON + `}`
	deleted := `{"object_kind": "tag_push", "ref": "refs/tags/v1", ` + testProjectJSON + `}`

	name, _, _ := webhookEventPayload(parseTestWebhook(t, gitlabLib.EventTypeTagPush, created), false, nil)
	assert.Equal(t, eventTagCreated, name)
	name, _, _ = webhookEventPayload(parseTestWebhook(t, gitlabLib.EventTypeTagPush, deleted), false, nil)
	assert.Equal(t, eventTagDeleted, name)
}

func TestJoinWithinLimit(t *testing.T) {
	assert.Equal(t, "a,bb", joinWithinLimit([]string{"a", "", "bb", "ccc"}, 5))
	assert.Equal(t, "a,bb", joinWithinLimit([]string{"a", "bb", "ccc"}, 6), "an item that doesn't fit whole is dropped")
	assert.Equal(t, "abc", joinWithinLimit([]string{"abcdef", "g"}, 3), "a lone oversized item is cut")
	assert.Equal(t, "", joinWithinLimit(nil, 5))

	names := make([]string, 0, 40)
	for i := range 40 {
		names = append(names, fmt.Sprintf("user%02d", i))
	}
	joined := joinWithinLimit(names, model.EventTextMaxRunes)
	assert.LessOrEqual(t, len(joined), model.EventTextMaxRunes)
	assert.True(t, strings.HasSuffix(joined, ",user17"), joined)
}

func TestWebhookVisibility(t *testing.T) {
	for _, tc := range []struct {
		name    string
		value   gitlabLib.VisibilityValue
		level   *int
		private bool
		want    string
	}{
		{name: "name wins", value: gitlabLib.InternalVisibility, level: new(webhook.PrivateVisibilityLevel), want: "internal"},
		{name: "private level", level: new(webhook.PrivateVisibilityLevel), want: "private"},
		{name: "internal level", level: new(webhook.InternalVisibilityLevel), want: "internal"},
		{name: "public level", level: new(webhook.PublicVisibilityLevel), want: "public"},
		{name: "unknown level falls back to the private check", level: new(15), private: true, want: "private"},
		{name: "nothing known", want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, webhookVisibility(tc.value, tc.level, tc.private))
		})
	}
}

func TestReleaseAndDeploymentUseTheirOwnVisibilityLevel(t *testing.T) {
	body := `{"object_kind": "release", "action": "create", "tag": "v1", "project": {"id": 5, "path_with_namespace": "group/project", "visibility_level": 10}}`

	_, payload, _ := webhookEventPayload(parseTestWebhook(t, gitlabLib.EventTypeRelease, body), false, nil)

	assert.Equal(t, events.Text("internal"), payload["visibility"])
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
	markRegistered(p, config)
	api.On("KVGet", mock.MatchedBy(func(key string) bool { return strings.HasPrefix(key, automationMarkerPrefix) })).Return(nil, nil).Maybe()
	return p, api
}

func markRegistered(p *Plugin, config *configuration) {
	p.bus.activated.Store(true)
	p.bus.status.Store(int32(eventBusRegistered))
	p.bus.privateRegistered.Store(config.EnablePrivateRepo)
}

const pushWebhookBody = `{"object_kind": "push", "ref": "refs/heads/main", "user_username": "alice", "total_commits_count": 1, ` + testProjectJSON + `}`

func TestEmitWebhookEventSkipsEverythingWhenNotRegistered(t *testing.T) {
	for _, status := range []eventBusStatus{eventBusInactive, eventBusUnsupported} {
		p, api := newEventBusTestPlugin(t, &configuration{})
		p.bus.status.Store(int32(status))

		p.emitWebhookEvent(parseTestWebhook(t, gitlabLib.EventTypePush, pushWebhookBody), false, nil)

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

	p.emitWebhookEvent(parseTestWebhook(t, gitlabLib.EventTypePush, pushWebhookBody), false, nil)
}

func TestEmitWebhookEventResolvesEachDerivedEvent(t *testing.T) {
	p, api := newRegisteredEventBusPlugin(t, &configuration{})
	actorID, reviewerID := model.NewId(), model.NewId()
	api.On("KVGet", "alice"+GitlabUsernameKey).Return([]byte(actorID), nil).Once()
	api.On("KVGet", "bob"+GitlabUsernameKey).Return([]byte(reviewerID), nil).Once()
	api.On("EmitEvent", eventMergeRequestReadyForReview, mock.MatchedBy(func(payload map[string]model.EventValue) bool {
		_, hasReviewer := payload["reviewer_user_id"]
		return payload["actor_user_id"].Text == actorID && !hasReviewer
	}), model.EventCause(""), (*model.EmitOptions)(nil)).Return(&model.EmitResult{}, nil).Once()
	api.On("EmitEvent", eventMergeRequestReviewRequest, mock.MatchedBy(func(payload map[string]model.EventValue) bool {
		return payload["actor_user_id"].Text == actorID && payload["reviewer_user_id"].Text == reviewerID
	}), model.EventCause(""), (*model.EmitOptions)(nil)).Return(&model.EmitResult{}, nil).Once()

	body := `{"object_kind": "merge_request", "user": {"username": "alice"}, ` + testProjectJSON + `,
		"object_attributes": {"action": "update", "iid": 7}, "changes": {"draft": {"previous": true, "current": false},
		"reviewers": {"previous": [], "current": [{"username": "bob"}]}}}`
	p.emitWebhookEvent(parseTestWebhook(t, gitlabLib.EventTypeMergeRequest, body), false, nil)
}

func TestEmitWebhookEventFlagsActionEchoes(t *testing.T) {
	config := &configuration{}
	p, api := newEventBusTestPlugin(t, config)
	markRegistered(p, config)
	api.On("KVGet", "alice"+GitlabUsernameKey).Return(nil, nil)
	api.On("KVGet", automationMarkerKey(eventIssueOpened, "Group/Project", iidOrigin(12))).Return([]byte{1}, nil)
	api.On("KVGet", automationMarkerKey(eventIssueLabeled, "group/project", labelOrigin(12, "BUG"))).Return(nil, nil)
	api.On("EmitEvent", eventIssueOpened, mock.MatchedBy(func(payload map[string]model.EventValue) bool {
		return payload["from_automation"].Bool
	}), model.EventCause(""), (*model.EmitOptions)(nil)).Return(&model.EmitResult{}, nil).Once()
	api.On("EmitEvent", eventIssueLabeled, mock.MatchedBy(func(payload map[string]model.EventValue) bool {
		v, ok := payload["from_automation"]
		return ok && !v.Bool
	}), model.EventCause(""), (*model.EmitOptions)(nil)).Return(&model.EmitResult{}, nil).Once()

	body := `{"object_kind": "issue", "user": {"username": "alice"}, ` + testProjectJSON + `,
		"object_attributes": {"action": "open", "iid": 12}, "labels": [{"title": "bug"}]}`
	p.emitWebhookEvent(parseTestWebhook(t, gitlabLib.EventTypeIssue, body), false, nil)
}

func TestEmitWebhookEventLeavesOutUnmappedActor(t *testing.T) {
	p, api := newRegisteredEventBusPlugin(t, &configuration{})
	api.On("KVGet", "alice"+GitlabUsernameKey).Return(nil, nil)
	api.On("EmitEvent", eventPush, mock.MatchedBy(func(payload map[string]model.EventValue) bool {
		_, ok := payload["actor_user_id"]
		return !ok
	}), model.EventCause(""), (*model.EmitOptions)(nil)).Return(&model.EmitResult{}, nil).Once()

	p.emitWebhookEvent(parseTestWebhook(t, gitlabLib.EventTypePush, pushWebhookBody), false, nil)
}

func TestEmitWebhookEventPrivateContent(t *testing.T) {
	confidentialIssue := `{"object_kind": "issue", ` + testProjectJSON + `, "object_attributes": {"action": "open", "iid": 1, "confidential": true}}`

	t.Run("dropped while private repositories are off", func(t *testing.T) {
		p, api := newRegisteredEventBusPlugin(t, &configuration{})

		p.emitWebhookEvent(parseTestWebhook(t, gitlabLib.EventTypePush, pushWebhookBody), true, nil)
		p.emitWebhookEvent(parseTestWebhook(t, gitlabLib.EventTypeIssue, confidentialIssue), false, nil)

		api.AssertNotCalled(t, "EmitEvent", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("dropped until events are registered for trusted plugins only", func(t *testing.T) {
		p, api := newRegisteredEventBusPlugin(t, &configuration{EnablePrivateRepo: true})
		p.bus.privateRegistered.Store(false)

		p.emitWebhookEvent(parseTestWebhook(t, gitlabLib.EventTypeIssue, confidentialIssue), false, nil)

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

		p.emitWebhookEvent(parseTestWebhook(t, gitlabLib.EventTypePush, pushWebhookBody), true, nil)
		p.emitWebhookEvent(parseTestWebhook(t, gitlabLib.EventTypeIssue, confidentialIssue), false, nil)
	})
}

func TestEmitEventOriginUser(t *testing.T) {
	userID := model.NewId()
	origin := &model.EmitOptions{OriginUserID: userID}

	t.Run("set when allowed", func(t *testing.T) {
		p, api := newRegisteredEventBusPlugin(t, &configuration{})
		api.On("EmitEvent", eventUserConnected, mock.Anything, model.EventCause(""), origin).Return(&model.EmitResult{}, nil).Once()

		p.emitUserConnected(userID, &gitlab.UserInfo{GitlabUsername: "alice"})
	})

	t.Run("retried once without it when refused", func(t *testing.T) {
		p, api := newRegisteredEventBusPlugin(t, &configuration{})
		api.On("EmitEvent", eventUserConnected, mock.Anything, model.EventCause(""), origin).Return(nil, model.ErrActingUserNotAllowed).Once()
		api.On("EmitEvent", eventUserConnected, mock.Anything, model.EventCause(""), (*model.EmitOptions)(nil)).Return(&model.EmitResult{}, nil).Once()

		p.emitUserConnected(userID, &gitlab.UserInfo{GitlabUsername: "alice"})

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
		return err == nil && payload["reason"].Text == disconnectReasonRevoked && payload["user_id"].Text == userID &&
			payload["gitlab_username"].Text == "alice" && payload["gitlab_user_id"].Int == 42
	}), model.EventCause(""), &model.EmitOptions{OriginUserID: userID}).Return(&model.EmitResult{}, nil).Once()

	p.emitUserDisconnected(userID, &gitlab.UserInfo{GitlabUsername: "alice", GitlabUserID: 42}, disconnectReasonRevoked)
}

func TestEmitSubscriptionEventPayload(t *testing.T) {
	p, api := newRegisteredEventBusPlugin(t, &configuration{})
	userID, channelID, teamID := model.NewId(), model.NewId(), model.NewId()
	api.On("GetChannel", channelID).Return(&model.Channel{Id: channelID, TeamId: teamID}, nil).Once()
	api.On("EmitEvent", eventSubscriptionCreated, mock.MatchedBy(func(payload map[string]model.EventValue) bool {
		_, err := model.ValidateEventPayload(eventSpecFields(t, eventSubscriptionCreated), payload)
		return err == nil && payload["channel_id"].Text == channelID && payload["team_id"].Text == teamID && payload["features"].Text == "merges,issues"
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
