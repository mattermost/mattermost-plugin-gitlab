// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/mattermost/mattermost/server/public/pluginapi/actions"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/mattermost/mattermost-plugin-gitlab/server/gitlab"
)

const (
	testActionCaller  = "com.mattermost.weave"
	testActionProject = "group/project"
	testOriginUserID  = "origin_user_id"
	testServiceUserID = "service_user_id"
)

// fakeActionGitLab serves the GitLab API endpoints the actions use.
type fakeActionGitLab struct {
	t            *testing.T
	visibility   string
	confidential bool
	assignees    []map[string]any
	hooks        []map[string]any

	mu       sync.Mutex
	requests []string
	bodies   map[string]map[string]any
}

func newFakeActionGitLab(t *testing.T) (*fakeActionGitLab, *httptest.Server) {
	fake := &fakeActionGitLab{
		t: t, visibility: "public", assignees: []map[string]any{{"username": "alice"}}, bodies: map[string]map[string]any{},
	}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	return fake, server
}

func (f *fakeActionGitLab) did(request string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.requests, request)
}

func (f *fakeActionGitLab) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	for _, prefix := range []string{"/api/v4/projects/" + testActionProject, "/api/v4/projects/123"} {
		path = strings.TrimPrefix(path, prefix)
	}
	request := r.Method + " " + path
	f.mu.Lock()
	f.requests = append(f.requests, request)
	if body, _ := io.ReadAll(r.Body); len(body) > 0 {
		decoded := map[string]any{}
		_ = json.Unmarshal(body, &decoded)
		f.bodies[request] = decoded
	}
	f.mu.Unlock()

	webURL := "https://gitlab.example.com/" + testActionProject
	issue := map[string]any{
		"id": 1, "iid": 12, "project_id": 123, "title": "Broken build", "state": "opened",
		"description": "Steps", "labels": []string{"bug"}, "confidential": f.confidential,
		"author": map[string]any{"username": "alice"}, "web_url": webURL + "/-/issues/12",
		"assignees": f.assignees, "milestone": map[string]any{"title": "v2"}, "due_date": "2027-01-15", "weight": 2,
		"user_notes_count": 4, "created_at": "2026-12-01T10:00:00Z",
	}

	var status int
	var response any
	switch {
	case request == "GET ":
		status, response = http.StatusOK, map[string]any{
			"id": 123, "path": "project", "path_with_namespace": testActionProject, "visibility": f.visibility,
			"web_url": webURL, "namespace": map[string]any{"full_path": "group"},
		}
	case r.URL.Path == "/api/v4/groups/"+testActionProject:
		status, response = http.StatusNotFound, map[string]any{"message": "404 Group Not Found"}
	case request == "GET /labels":
		status, response = http.StatusOK, []map[string]any{{"id": 1, "name": "bug", "color": "#ff0000"}}
	case request == "GET /issues/12":
		status, response = http.StatusOK, issue
	case request == "PUT /issues/12":
		issue["state"] = "closed"
		status, response = http.StatusOK, issue
	case request == "POST /issues":
		status, response = http.StatusCreated, issue
	case request == "POST /issues/12/notes":
		status, response = http.StatusCreated, map[string]any{"id": 77, "body": "Looking into it"}
	case request == "POST /merge_requests/3/notes":
		status, response = http.StatusCreated, map[string]any{"id": 78, "body": "note"}
	case request == "GET /merge_requests/3":
		status, response = http.StatusOK, map[string]any{
			"id": 2, "iid": 3, "project_id": 123, "title": "Fix build", "state": "opened",
			"source_branch": "fix", "target_branch": "main", "detailed_merge_status": "mergeable",
			"author":    map[string]any{"username": "alice"},
			"reviewers": []map[string]any{{"username": "bob"}},
			"web_url":   webURL + "/-/merge_requests/3",
			"draft":     true, "has_conflicts": true, "sha": "abc123", "changes_count": "4", "user_notes_count": 2,
			"head_pipeline": map[string]any{"id": 9, "status": "failed"},
			"merged_by":     map[string]any{"username": "carol"}, "merged_at": "2026-12-02T09:30:00+01:00",
		}
	case request == "GET /members/all":
		status, response = http.StatusOK, []map[string]any{{"id": 7, "username": "alice"}}
	case request == "GET /hooks":
		status, response = http.StatusOK, f.hooks
	case request == "POST /hooks":
		status, response = http.StatusCreated, map[string]any{"id": 99, "url": "https://example.com/plugins/com.github.manland.mattermost-plugin-gitlab/webhook"}
	case request == "POST /pipeline":
		status, response = http.StatusCreated, map[string]any{"id": 5, "status": "created", "ref": "main", "sha": "deadbeef", "web_url": webURL + "/-/pipelines/5", "user": map[string]any{"name": "Alice"}}
	default:
		f.t.Logf("unhandled GitLab request %s %s", r.Method, r.URL.Path)
		status, response = http.StatusNotFound, map[string]any{"message": "404 Not Found"}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(response)
}

func storeTestConnection(t *testing.T, api *plugintest.API, userID string) {
	t.Helper()
	info, err := json.Marshal(gitlab.UserInfo{UserID: userID, GitlabUsername: userID + "_gitlab", GitlabUserID: 1})
	require.NoError(t, err)
	token, err := encrypt([]byte(testEncryptionKeyForAPI), testGitlabTokenForAPI)
	require.NoError(t, err)
	api.On("KVGet", userID+GitlabUserInfoKey).Return(info, nil)
	api.On("KVGet", userID+GitlabUserTokenKey).Return([]byte(token), nil)
}

// newActionTestPlugin returns a plugin whose actions are registered and backed by a fake GitLab.
// Origin user connections are stored; anyone else is unconnected.
func newActionTestPlugin(t *testing.T, gitlabURL string, configure func(*configuration)) (*Plugin, *plugintest.API) {
	t.Helper()
	config := &configuration{
		GitlabURL:               gitlabURL,
		EncryptionKey:           testEncryptionKeyForAPI,
		GitlabOAuthClientID:     "client_id",
		GitlabOAuthClientSecret: "client_secret",
		WebhookSecret:           "secret",
		EventBusTrustedPlugins:  testActionCaller,
	}
	if configure != nil {
		configure(config)
	}

	api := &plugintest.API{}
	allowLogs(api)
	siteURL := "https://example.com"
	api.On("GetConfig").Return(&model.Config{ServiceSettings: model.ServiceSettings{SiteURL: &siteURL}}).Maybe()
	api.On("LogAuditRec", mock.Anything).Maybe()
	storeTestConnection(t, api, testOriginUserID)
	storeTestConnection(t, api, testServiceUserID)
	expectEventBusSupported(api)
	api.On("RegisterAction", mock.AnythingOfType("model.ActionDescriptor")).Return(nil)
	api.On("KVSetWithOptions", mock.MatchedBy(func(key string) bool { return strings.HasPrefix(key, automationMarkerPrefix) }), []byte{1}, mock.Anything).Return(true, nil).Maybe()

	p := NewPlugin()
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, nil)
	p.configuration = config
	p.gitlabClient = gitlab.New(config.GitlabURL, config.GitlabGroup, p.isNamespaceAllowed)
	require.NoError(t, p.registerEventBusActions(p.eventBusActions(config)))
	return p, api
}

// markerTTL returns how long the action's automation marker for the event lasts, or 0 if none was set.
func markerTTL(api *plugintest.API, event, originID string) time.Duration {
	key := automationMarkerKey(event, testActionProject, originID)
	for _, call := range api.Calls {
		if call.Method == "KVSetWithOptions" && call.Arguments.String(0) == key {
			return time.Duration(call.Arguments.Get(2).(model.PluginKVSetOptions).ExpireInSeconds) * time.Second
		}
	}
	return 0
}

func originCall(action string, fields map[string]model.EventValue) *model.ActionCall {
	return &model.ActionCall{
		Action:         action,
		Fields:         fields,
		CallerPluginID: testActionCaller,
		ActingUserID:   testOriginUserID,
		ActingAs:       model.ActingAsOriginUser,
		OriginUserID:   testOriginUserID,
	}
}

func botCall(action string, fields map[string]model.EventValue) *model.ActionCall {
	return &model.ActionCall{
		Action:         action,
		Fields:         fields,
		CallerPluginID: testActionCaller,
		ActingUserID:   "weave_bot_id",
		ActingAs:       model.ActingAsBot,
	}
}

func issueFields() map[string]model.EventValue {
	return map[string]model.EventValue{"project": model.EventTextValue(testActionProject), "iid": model.EventIntValue(12)}
}

func requireActionStatus(t *testing.T, err error, status int) {
	t.Helper()
	require.Error(t, err)
	var appErr *model.AppError
	require.ErrorAs(t, err, &appErr)
	assert.Equal(t, status, appErr.StatusCode, appErr.Error())
}

func TestEventBusActionDescriptorsAreValid(t *testing.T) {
	p := NewPlugin()
	for _, spec := range p.eventBusActionSpecs() {
		descriptor := spec.descriptor
		descriptor.Version = 1
		descriptor.AllowedCallers = []string{testActionCaller}
		assert.NoError(t, descriptor.Validate(), descriptor.Type)
	}
}

func TestRegisterEventBusActions(t *testing.T) {
	t.Run("registers each action for the trusted plugins only", func(t *testing.T) {
		_, server := newFakeActionGitLab(t)
		_, api := newActionTestPlugin(t, server.URL, func(c *configuration) {
			c.EventBusTrustedPlugins = "com.mattermost.weave, com.example.other"
		})

		api.AssertNumberOfCalls(t, "RegisterAction", len(NewPlugin().eventBusActionSpecs()))
		for _, call := range api.Calls {
			if call.Method != "RegisterAction" {
				continue
			}
			descriptor := call.Arguments.Get(0).(model.ActionDescriptor)
			assert.NotEmpty(t, descriptor.Group)
			assert.Equal(t, []string{"com.mattermost.weave", "com.example.other"}, descriptor.AllowedCallers)
		}
	})

	t.Run("registers nothing when no plugin is trusted", func(t *testing.T) {
		p, api := newEventBusTestPlugin(t, &configuration{})

		assert.Empty(t, p.eventBusActions(p.getConfiguration()))

		api.AssertNotCalled(t, "RegisterAction", mock.Anything)
	})
}

func TestOnActionCallWithoutClient(t *testing.T) {
	p := NewPlugin()

	_, err := p.OnActionCall(nil, originCall(actionGetIssue, issueFields()))

	requireActionStatus(t, err, http.StatusServiceUnavailable)
}

func TestActionRechecksCallerTrust(t *testing.T) {
	fake, server := newFakeActionGitLab(t)
	p, _ := newActionTestPlugin(t, server.URL, nil)
	p.configuration.EventBusTrustedPlugins = "com.example.other"

	_, err := p.OnActionCall(nil, originCall(actionGetIssue, issueFields()))

	requireActionStatus(t, err, http.StatusForbidden)
	assert.Empty(t, fake.requests)
}

func TestResolveActionActor(t *testing.T) {
	_, server := newFakeActionGitLab(t)

	t.Run("uses the connected origin user", func(t *testing.T) {
		p, _ := newActionTestPlugin(t, server.URL, func(c *configuration) { c.EventBusServiceAccount = "svc" })

		result, err := p.OnActionCall(nil, originCall(actionGetIssue, issueFields()))

		require.NoError(t, err)
		assert.Equal(t, "Broken build", result.Fields["title"].Text)
	})

	t.Run("falls back to the service account for a bot call", func(t *testing.T) {
		p, api := newActionTestPlugin(t, server.URL, func(c *configuration) { c.EventBusServiceAccount = "@svc" })
		api.On("GetUserByUsername", "svc").Return(&model.User{Id: testServiceUserID}, nil)

		actor, err := p.resolveActionActor(contextFor(p, botCall(actionGetIssue, nil)), true)

		require.NoError(t, err)
		assert.True(t, actor.serviceAccount)
		assert.Equal(t, testServiceUserID, actor.info.UserID)
	})

	t.Run("falls back to the service account for an unconnected origin user", func(t *testing.T) {
		p, api := newActionTestPlugin(t, server.URL, func(c *configuration) { c.EventBusServiceAccount = "svc" })
		api.On("GetUserByUsername", "svc").Return(&model.User{Id: testServiceUserID}, nil)
		api.On("KVGet", mock.Anything).Return(nil, nil)
		call := originCall(actionGetIssue, nil)
		call.ActingUserID = "unconnected_id"

		actor, err := p.resolveActionActor(contextFor(p, call), true)

		require.NoError(t, err)
		assert.True(t, actor.serviceAccount)
	})

	t.Run("ignores caller attributes", func(t *testing.T) {
		p, _ := newActionTestPlugin(t, server.URL, nil)
		call := botCall(actionGetIssue, nil)
		call.Attributes = map[string]string{"user_id": testOriginUserID}

		_, err := p.resolveActionActor(contextFor(p, call), true)

		requireActionStatus(t, err, http.StatusForbidden)
	})

	t.Run("refuses the service account when the action needs the origin user", func(t *testing.T) {
		p, _ := newActionTestPlugin(t, server.URL, func(c *configuration) { c.EventBusServiceAccount = "svc" })

		_, err := p.OnActionCall(nil, botCall(actionTriggerPipeline, map[string]model.EventValue{
			"project": model.EventTextValue(testActionProject), "ref": model.EventTextValue("main"),
		}))

		requireActionStatus(t, err, http.StatusForbidden)
	})

	t.Run("refuses a service account that isn't connected", func(t *testing.T) {
		p, api := newActionTestPlugin(t, server.URL, func(c *configuration) { c.EventBusServiceAccount = "svc" })
		api.On("GetUserByUsername", "svc").Return(&model.User{Id: "svc_unconnected"}, nil)
		api.On("KVGet", mock.Anything).Return(nil, nil)

		_, err := p.OnActionCall(nil, botCall(actionGetIssue, issueFields()))

		requireActionStatus(t, err, http.StatusForbidden)
	})
}

func contextFor(p *Plugin, call *model.ActionCall) *actions.Context {
	return actions.NewContext(p.API, call)
}

func TestReadActions(t *testing.T) {
	fake, server := newFakeActionGitLab(t)
	p, _ := newActionTestPlugin(t, server.URL, nil)

	issue, err := p.OnActionCall(nil, originCall(actionGetIssue, issueFields()))
	require.NoError(t, err)
	assert.Equal(t, int64(12), issue.Fields["iid"].Int)
	assert.Equal(t, "Steps", issue.Fields["description"].Text)
	assert.Equal(t, "alice", issue.Fields["author"].Text)
	assert.Equal(t, "bug", issue.Fields["labels"].Text)
	assert.Equal(t, "alice", issue.Fields["assignees"].Text)
	assert.Equal(t, "v2", issue.Fields["milestone"].Text)
	assert.Equal(t, "2027-01-15", issue.Fields["due_date"].Text)
	assert.Equal(t, int64(2), issue.Fields["weight"].Int)
	assert.Equal(t, int64(4), issue.Fields["user_notes_count"].Int)
	assert.Equal(t, "2026-12-01T10:00:00Z", issue.Fields["created_at"].Text)
	assertResultsDeclared(t, actionGetIssue, issue.Fields)

	mr, err := p.OnActionCall(nil, originCall(actionGetMergeRequest, map[string]model.EventValue{
		"project": model.EventTextValue(testActionProject), "iid": model.EventIntValue(3),
	}))
	require.NoError(t, err)
	assert.Equal(t, "fix", mr.Fields["source_branch"].Text)
	assert.Equal(t, "bob", mr.Fields["reviewers"].Text)
	assert.Equal(t, "mergeable", mr.Fields["merge_status"].Text)
	assert.True(t, mr.Fields["draft"].Bool)
	assert.True(t, mr.Fields["has_conflicts"].Bool)
	assert.Equal(t, "failed", mr.Fields["head_pipeline_status"].Text)
	assert.Equal(t, "carol", mr.Fields["merged_by"].Text)
	assert.Equal(t, "2026-12-02T08:30:00Z", mr.Fields["merged_at"].Text)
	assert.Equal(t, "4", mr.Fields["changes_count"].Text)
	assertResultsDeclared(t, actionGetMergeRequest, mr.Fields)

	assert.True(t, fake.did("GET /issues/12"))
}

// assertResultsDeclared checks that the server would pass every result through unchanged.
func assertResultsDeclared(t *testing.T, action string, results map[string]model.EventValue) {
	t.Helper()
	var p Plugin
	for _, spec := range p.eventBusActionSpecs() {
		if spec.descriptor.Type != action {
			continue
		}
		filtered, err := model.FilterActionResults(spec.descriptor.Results, results)
		require.NoError(t, err)
		assert.Equal(t, results, filtered)
		return
	}
	t.Fatalf("unknown action %s", action)
}

func TestReadActionsCutLongListsAtTheActionLimit(t *testing.T) {
	fake, server := newFakeActionGitLab(t)
	fake.assignees = nil
	for i := range 200 {
		fake.assignees = append(fake.assignees, map[string]any{"username": fmt.Sprintf("member%04d", i)})
	}
	p, _ := newActionTestPlugin(t, server.URL, nil)

	issue, err := p.OnActionCall(nil, originCall(actionGetIssue, issueFields()))

	require.NoError(t, err)
	assignees := issue.Fields["assignees"].Text
	assert.LessOrEqual(t, len(assignees), model.ActionTextMaxRunes)
	assert.True(t, strings.HasSuffix(assignees, ",member0092"), assignees)
	assertResultsDeclared(t, actionGetIssue, issue.Fields)
}

func TestActionInputValidation(t *testing.T) {
	_, server := newFakeActionGitLab(t)
	p, _ := newActionTestPlugin(t, server.URL, nil)

	for name, call := range map[string]*model.ActionCall{
		"missing project": originCall(actionGetIssue, map[string]model.EventValue{"iid": model.EventIntValue(1)}),
		"missing iid":     originCall(actionGetIssue, map[string]model.EventValue{"project": model.EventTextValue(testActionProject)}),
		"bad project":     originCall(actionGetIssue, map[string]model.EventValue{"project": model.EventTextValue("project"), "iid": model.EventIntValue(1)}),
		"empty comment":   originCall(actionAddIssueComment, map[string]model.EventValue{"project": model.EventTextValue(testActionProject), "iid": model.EventIntValue(12), "body": model.EventTextareaValue("  ")}),
		"bad state":       originCall(actionUpdateIssue, map[string]model.EventValue{"project": model.EventTextValue(testActionProject), "iid": model.EventIntValue(12), "state_event": model.EventTextValue("delete")}),
		"unknown member":  originCall(actionCreateIssue, map[string]model.EventValue{"project": model.EventTextValue(testActionProject), "title": model.EventTextValue("New"), "assignee_usernames": model.EventTextValue("mallory")}),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := p.OnActionCall(nil, call)
			requireActionStatus(t, err, http.StatusBadRequest)
		})
	}
}

func TestWriteActions(t *testing.T) {
	fake, server := newFakeActionGitLab(t)
	p, api := newActionTestPlugin(t, server.URL, nil)

	created, err := p.OnActionCall(nil, originCall(actionCreateIssue, map[string]model.EventValue{
		"project":            model.EventTextValue(testActionProject),
		"title":              model.EventTextValue("New"),
		"labels":             model.EventTextValue("bug, ui"),
		"assignee_usernames": model.EventTextValue("@alice"),
	}))
	require.NoError(t, err)
	assert.Equal(t, int64(12), created.Fields["iid"].Int)
	assert.Equal(t, "Broken build", created.Fields["title"].Text)
	assertResultsDeclared(t, actionCreateIssue, created.Fields)
	assert.Equal(t, []any{float64(7)}, fake.bodies["POST /issues"]["assignee_ids"])
	assert.Equal(t, "bug,ui", fake.bodies["POST /issues"]["labels"])
	assert.Equal(t, automationMarkerTTL, markerTTL(api, eventIssueOpened, iidOrigin(12)))
	assert.Equal(t, automationMarkerTTL, markerTTL(api, eventIssueLabeled, labelOrigin(12, "bug")))
	assert.Equal(t, automationMarkerTTL, markerTTL(api, eventIssueAssigned, assigneeOrigin(12, "alice")))

	updated, err := p.OnActionCall(nil, originCall(actionUpdateIssue, map[string]model.EventValue{
		"project": model.EventTextValue(testActionProject), "iid": model.EventIntValue(12), "state_event": model.EventTextValue("close"),
	}))
	require.NoError(t, err)
	assert.Equal(t, "closed", updated.Fields["state"].Text)
	assert.Equal(t, "bug", updated.Fields["labels"].Text)
	assertResultsDeclared(t, actionUpdateIssue, updated.Fields)
	assert.Equal(t, map[string]any{"state_event": "close"}, fake.bodies["PUT /issues/12"])
	assert.Equal(t, automationMarkerTTL, markerTTL(api, eventIssueClosed, iidOrigin(12)))
	assert.Zero(t, markerTTL(api, eventIssueReopened, iidOrigin(12)))

	comment, err := p.OnActionCall(nil, originCall(actionAddIssueComment, map[string]model.EventValue{
		"project": model.EventTextValue(testActionProject), "iid": model.EventIntValue(12), "body": model.EventTextareaValue("Looking into it"),
	}))
	require.NoError(t, err)
	assert.Equal(t, int64(77), comment.Fields["note_id"].Int)
	assert.Equal(t, "Looking into it", comment.Fields["body"].Text)
	assert.Equal(t, automationMarkerTTL, markerTTL(api, eventIssueCommentCreated, noteOrigin(77)))
	assertResultsDeclared(t, actionAddIssueComment, comment.Fields)

	mrComment, err := p.OnActionCall(nil, originCall(actionAddMRComment, map[string]model.EventValue{
		"project": model.EventTextValue(testActionProject), "iid": model.EventIntValue(3), "body": model.EventTextareaValue("LGTM"),
	}))
	require.NoError(t, err)
	assert.Equal(t, int64(78), mrComment.Fields["note_id"].Int)
	assert.Equal(t, automationMarkerTTL, markerTTL(api, eventMergeRequestCommentCreated, noteOrigin(78)))
	assert.Equal(t, map[string]any{"body": "LGTM"}, fake.bodies["POST /merge_requests/3/notes"])
	assert.False(t, fake.did("GET /merge_requests/3"), "merge request comments skip the confidential check")
}

func TestActionsRespectPrivateRepositorySetting(t *testing.T) {
	t.Run("private project", func(t *testing.T) {
		fake, server := newFakeActionGitLab(t)
		fake.visibility = "private"
		p, _ := newActionTestPlugin(t, server.URL, nil)

		_, err := p.OnActionCall(nil, originCall(actionGetIssue, issueFields()))
		requireActionStatus(t, err, http.StatusForbidden)
		assert.False(t, fake.did("GET /issues/12"))

		p.configuration.EnablePrivateRepo = true
		_, err = p.OnActionCall(nil, originCall(actionGetIssue, issueFields()))
		require.NoError(t, err)
	})

	t.Run("confidential issue", func(t *testing.T) {
		fake, server := newFakeActionGitLab(t)
		fake.confidential = true
		p, _ := newActionTestPlugin(t, server.URL, nil)

		_, err := p.OnActionCall(nil, originCall(actionGetIssue, issueFields()))
		requireActionStatus(t, err, http.StatusForbidden)

		_, err = p.OnActionCall(nil, originCall(actionAddIssueComment, map[string]model.EventValue{
			"project": model.EventTextValue(testActionProject), "iid": model.EventIntValue(12), "body": model.EventTextareaValue("hi"),
		}))
		requireActionStatus(t, err, http.StatusForbidden)
		assert.False(t, fake.did("POST /issues/12/notes"))
	})

	t.Run("group lock", func(t *testing.T) {
		fake, server := newFakeActionGitLab(t)
		p, _ := newActionTestPlugin(t, server.URL, func(c *configuration) { c.GitlabGroup = "other" })

		_, err := p.OnActionCall(nil, originCall(actionGetIssue, issueFields()))

		requireActionStatus(t, err, http.StatusForbidden)
		assert.Empty(t, fake.requests)
	})
}

func pluginHook(events bool) map[string]any {
	return map[string]any{
		"id": 41, "url": "https://example.com/plugins/com.github.manland.mattermost-plugin-gitlab/webhook",
		"push_events": true, "tag_push_events": events, "issues_events": events, "confidential_issues_events": events,
		"note_events": events, "confidential_note_events": events, "merge_requests_events": events, "job_events": events,
		"pipeline_events": events, "wiki_page_events": events, "deployment_events": events, "releases_events": events,
	}
}

func TestGetWebhookStatusAction(t *testing.T) {
	fake, server := newFakeActionGitLab(t)
	fake.hooks = []map[string]any{{"id": 1, "url": "https://elsewhere.example.com/hook", "push_events": true}, pluginHook(false)}
	p, _ := newActionTestPlugin(t, server.URL, nil)

	result, err := p.OnActionCall(nil, originCall(actionGetWebhookStatus, map[string]model.EventValue{"namespace": model.EventTextValue(testActionProject)}))

	require.NoError(t, err)
	assert.True(t, result.Fields["configured"].Bool)
	assert.Equal(t, int64(1), result.Fields["hook_count"].Int)
	assert.Equal(t, "tag_push,issues,confidential_issues,note,confidential_note,merge_requests,job,pipeline,wiki_page,deployment,release", result.Fields["missing_events"].Text)
}

func TestCreateWebhookAction(t *testing.T) {
	namespace := map[string]model.EventValue{"namespace": model.EventTextValue(testActionProject)}

	t.Run("requires a system admin", func(t *testing.T) {
		fake, server := newFakeActionGitLab(t)
		p, api := newActionTestPlugin(t, server.URL, nil)
		api.On("GetUser", testOriginUserID).Return(&model.User{Id: testOriginUserID, Roles: model.SystemUserRoleId}, nil)

		_, err := p.OnActionCall(nil, originCall(actionCreateWebhook, namespace))

		requireActionStatus(t, err, http.StatusForbidden)
		assert.False(t, fake.did("POST /hooks"))
	})

	t.Run("refuses the service account", func(t *testing.T) {
		_, server := newFakeActionGitLab(t)
		p, _ := newActionTestPlugin(t, server.URL, func(c *configuration) { c.EventBusServiceAccount = "svc" })

		_, err := p.OnActionCall(nil, botCall(actionCreateWebhook, namespace))

		requireActionStatus(t, err, http.StatusForbidden)
	})

	t.Run("creates the webhook for an admin", func(t *testing.T) {
		fake, server := newFakeActionGitLab(t)
		p, api := newActionTestPlugin(t, server.URL, nil)
		api.On("GetUser", testOriginUserID).Return(&model.User{Id: testOriginUserID, Roles: model.SystemAdminRoleId + " " + model.SystemUserRoleId}, nil)

		result, err := p.OnActionCall(nil, originCall(actionCreateWebhook, namespace))

		require.NoError(t, err)
		assert.True(t, result.Fields["created"].Bool)
		assert.Equal(t, int64(99), result.Fields["hook_id"].Int)
		assert.Equal(t, "secret", fake.bodies["POST /hooks"]["token"])
	})

	t.Run("keeps a complete existing webhook", func(t *testing.T) {
		fake, server := newFakeActionGitLab(t)
		fake.hooks = []map[string]any{pluginHook(true)}
		p, api := newActionTestPlugin(t, server.URL, nil)
		api.On("GetUser", testOriginUserID).Return(&model.User{Id: testOriginUserID, Roles: model.SystemAdminRoleId}, nil)

		result, err := p.OnActionCall(nil, originCall(actionCreateWebhook, namespace))

		require.NoError(t, err)
		assert.False(t, result.Fields["created"].Bool)
		assert.Equal(t, int64(41), result.Fields["hook_id"].Int)
		assert.False(t, fake.did("POST /hooks"))
	})
}

func TestTriggerPipelineAction(t *testing.T) {
	fake, server := newFakeActionGitLab(t)
	p, api := newActionTestPlugin(t, server.URL, nil)

	result, err := p.OnActionCall(nil, originCall(actionTriggerPipeline, map[string]model.EventValue{
		"project": model.EventTextValue(testActionProject), "ref": model.EventTextValue("main"),
	}))

	require.NoError(t, err)
	assert.Equal(t, int64(5), result.Fields["pipeline_id"].Int)
	assert.Equal(t, "created", result.Fields["status"].Text)
	assert.Equal(t, "main", result.Fields["ref"].Text)
	assert.Equal(t, "deadbeef", result.Fields["sha"].Text)
	assertResultsDeclared(t, actionTriggerPipeline, result.Fields)
	assert.True(t, fake.did("POST /pipeline"))
	assert.Equal(t, pipelineMarkerTTL, markerTTL(api, eventPipelineSucceeded, pipelineOrigin(5)))
	assert.Equal(t, pipelineMarkerTTL, markerTTL(api, eventPipelineFailed, pipelineOrigin(5)))
}
