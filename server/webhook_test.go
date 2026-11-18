// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	gitlabLib "github.com/xanzy/go-gitlab"

	"github.com/mattermost/mattermost-plugin-gitlab/server/gitlab"
	"github.com/mattermost/mattermost-plugin-gitlab/server/webhook"
)

type fakeWebhookHandler struct{}

func (fakeWebhookHandler) HandleIssue(_ context.Context, _ *gitlabLib.IssueEvent, _ gitlabLib.EventType) ([]*webhook.HandleWebhook, []string, error) {
	return []*webhook.HandleWebhook{{
		Message: "hello",
		From:    "test",
		ToUsers: []string{"unknown"},
	}}, []string{}, nil
}

func (fakeWebhookHandler) HandleMergeRequest(_ context.Context, _ *gitlabLib.MergeEvent) ([]*webhook.HandleWebhook, []string, error) {
	return []*webhook.HandleWebhook{{
		Message:    "hello",
		From:       "test",
		ToChannels: []string{"town-square"},
	}}, []string{}, nil
}

func (fakeWebhookHandler) HandleIssueComment(_ context.Context, _ *gitlabLib.IssueCommentEvent) ([]*webhook.HandleWebhook, []string, error) {
	return nil, []string{}, nil
}

func (fakeWebhookHandler) HandleMergeRequestComment(_ context.Context, _ *gitlabLib.MergeCommentEvent) ([]*webhook.HandleWebhook, []string, error) {
	return nil, []string{}, nil
}

func (fakeWebhookHandler) HandlePipeline(_ context.Context, _ *gitlabLib.PipelineEvent) ([]*webhook.HandleWebhook, error) {
	return nil, nil
}

func (fakeWebhookHandler) HandleTag(_ context.Context, _ *gitlabLib.TagEvent) ([]*webhook.HandleWebhook, error) {
	return nil, nil
}

func (fakeWebhookHandler) HandlePush(_ context.Context, _ *gitlabLib.PushEvent) ([]*webhook.HandleWebhook, error) {
	return nil, nil
}

func (fakeWebhookHandler) HandleJobs(_ context.Context, _ *gitlabLib.JobEvent) ([]*webhook.HandleWebhook, error) {
	return nil, nil
}

func (fakeWebhookHandler) HandleDeployment(_ context.Context, _ *gitlabLib.DeploymentEvent) ([]*webhook.HandleWebhook, error) {
	return nil, nil
}

func (fakeWebhookHandler) HandleRelease(_ context.Context, _ *gitlabLib.ReleaseEvent) ([]*webhook.HandleWebhook, error) {
	return nil, nil
}

func TestEffectiveAccess(t *testing.T) {
	tests := []struct {
		name             string
		perms            *gitlabLib.Permissions
		expectedLevel    gitlabLib.AccessLevelValue
		expectedAllowsMR bool
	}{
		{
			name:  "nil permissions",
			perms: nil,
		},
		{
			name:  "no project or group membership",
			perms: &gitlabLib.Permissions{},
		},
		{
			name: "guest on project only",
			perms: &gitlabLib.Permissions{
				ProjectAccess: &gitlabLib.ProjectAccess{AccessLevel: gitlabLib.GuestPermissions},
			},
			expectedLevel: gitlabLib.GuestPermissions,
		},
		{
			name: "reporter on project only",
			perms: &gitlabLib.Permissions{
				ProjectAccess: &gitlabLib.ProjectAccess{AccessLevel: gitlabLib.ReporterPermissions},
			},
			expectedLevel:    gitlabLib.ReporterPermissions,
			expectedAllowsMR: true,
		},
		{
			name: "reporter inherited from group only",
			perms: &gitlabLib.Permissions{
				GroupAccess: &gitlabLib.GroupAccess{AccessLevel: gitlabLib.ReporterPermissions},
			},
			expectedLevel:    gitlabLib.ReporterPermissions,
			expectedAllowsMR: true,
		},
		{
			name: "group access outranks guest project access",
			perms: &gitlabLib.Permissions{
				ProjectAccess: &gitlabLib.ProjectAccess{AccessLevel: gitlabLib.GuestPermissions},
				GroupAccess:   &gitlabLib.GroupAccess{AccessLevel: gitlabLib.MaintainerPermissions},
			},
			expectedLevel:    gitlabLib.MaintainerPermissions,
			expectedAllowsMR: true,
		},
		{
			name: "project access outranks guest group access",
			perms: &gitlabLib.Permissions{
				ProjectAccess: &gitlabLib.ProjectAccess{AccessLevel: gitlabLib.OwnerPermissions},
				GroupAccess:   &gitlabLib.GroupAccess{AccessLevel: gitlabLib.GuestPermissions},
			},
			expectedLevel:    gitlabLib.OwnerPermissions,
			expectedAllowsMR: true,
		},
		{
			name: "guest at both levels",
			perms: &gitlabLib.Permissions{
				ProjectAccess: &gitlabLib.ProjectAccess{AccessLevel: gitlabLib.GuestPermissions},
				GroupAccess:   &gitlabLib.GroupAccess{AccessLevel: gitlabLib.GuestPermissions},
			},
			expectedLevel: gitlabLib.GuestPermissions,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			level := effectiveAccess(test.perms)
			assert.Equal(t, test.expectedLevel, level)
			assert.Equal(t, test.expectedAllowsMR, level > gitlabLib.GuestPermissions)
		})
	}
}

func TestHandleWebhookBadSecret(t *testing.T) {
	p := &Plugin{configuration: &configuration{WebhookSecret: "secret"}}
	req := httptest.NewRequest("POST", "http://example.com/foo", bytes.NewBufferString(""))
	req.Header.Add("X-Gitlab-Token", "bad_secret")
	w := httptest.NewRecorder()
	p.handleWebhook(w, req)
	resp := w.Result()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

func TestHandleWebhookBadBody(t *testing.T) {
	p := &Plugin{configuration: &configuration{WebhookSecret: "secret"}, WebhookHandler: fakeWebhookHandler{}}
	mock := &plugintest.API{}
	mock.On("LogDebug", "Can't parse webhook", "err", "unexpected event type: ", "header", "", "body_size", 2).Return(nil)
	p.SetAPI(mock)
	p.client = pluginapi.NewClient(mock, p.Driver)
	req := httptest.NewRequest("POST", "/", bytes.NewBufferString(`{}`))
	req.Header.Add("X-Gitlab-Token", "secret")
	w := httptest.NewRecorder()
	p.handleWebhook(w, req)
	resp := w.Result()
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	mock.AssertCalled(t, "LogDebug", "Can't parse webhook", "err", "unexpected event type: ", "header", "", "body_size", 2)
}

func TestHandleWebhookRejectsBodyOverLimit(t *testing.T) {
	p := &Plugin{configuration: &configuration{WebhookSecret: "secret"}, WebhookHandler: fakeWebhookHandler{}}
	body := `{"pad":"` + strings.Repeat("a", maxWebhookRequestBodySize) + `"}`
	req := httptest.NewRequest("POST", "/", strings.NewReader(body))
	req.Header.Add("X-Gitlab-Token", "secret")
	w := httptest.NewRecorder()
	p.handleWebhook(w, req)
	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Result().StatusCode)
}

func TestHandleWebhookWithKnowAuthorButUnknowToUser(t *testing.T) {
	p := &Plugin{configuration: &configuration{WebhookSecret: "secret"}, WebhookHandler: fakeWebhookHandler{}}

	mock := &plugintest.API{}
	mock.On("KVGet", "test_gitlabusername").Return([]byte("1"), nil).Once()
	mock.On("KVGet", "unknown_gitlabusername").Return(nil, nil).Once()
	mock.On("PublishWebSocketEvent", WsEventRefresh, map[string]any(nil), &model.WebsocketBroadcast{UserId: "1"}).Return(nil).Once()
	mock.On("LogInfo", "new msg", "message", "hello", "from", "test").Return(nil)
	mock.On("LogInfo", "userFrom", "from", "1").Return(nil)
	p.SetAPI(mock)
	p.client = pluginapi.NewClient(mock, p.Driver)

	req := httptest.NewRequest("POST", "/", bytes.NewBufferString(`{"user": {"username":"test"}}`))
	req.Header.Add("X-Gitlab-Token", "secret")
	req.Header.Add("X-Gitlab-Event", string(gitlabLib.EventTypeIssue))
	w := httptest.NewRecorder()

	p.handleWebhook(w, req)
	resp := w.Result()

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	mock.AssertCalled(t, "KVGet", "test_gitlabusername")
	mock.AssertCalled(t, "KVGet", "unknown_gitlabusername")
	mock.AssertNumberOfCalls(t, "KVGet", 2)
	mock.AssertCalled(t, "PublishWebSocketEvent", WsEventRefresh, map[string]any(nil), &model.WebsocketBroadcast{UserId: "1"})
	mock.AssertNumberOfCalls(t, "PublishWebSocketEvent", 1)
}

func TestHandleWebhookToChannel(t *testing.T) {
	p := &Plugin{configuration: &configuration{WebhookSecret: "secret"}, WebhookHandler: fakeWebhookHandler{}}

	mock := &plugintest.API{}
	mock.On("KVGet", "test_gitlabusername").Return([]byte("1"), nil).Once()
	mock.On("PublishWebSocketEvent", WsEventRefresh, map[string]any(nil), &model.WebsocketBroadcast{UserId: "1"}).Return(nil).Once()
	mock.On("LogInfo", "new msg", "message", "hello", "from", "test").Return(nil)
	mock.On("LogInfo", "userFrom", "from", "1").Return(nil)
	mock.On("CreatePost", &model.Post{Id: "", CreateAt: 0, UpdateAt: 0, EditAt: 0, DeleteAt: 0, IsPinned: false, UserId: "", ChannelId: "town-square", RootId: "", OriginalId: "", Message: "hello", MessageSource: "", Type: "", Hashtags: "", Filenames: model.StringArray(nil), FileIds: model.StringArray(nil), PendingPostId: "", HasReactions: false, Metadata: (*model.PostMetadata)(nil)}).Return(&model.Post{}, nil)
	p.SetAPI(mock)
	p.client = pluginapi.NewClient(mock, p.Driver)

	req := httptest.NewRequest("POST", "/", bytes.NewBufferString(`{"user": {"username":"test"}}`))
	req.Header.Add("X-Gitlab-Token", "secret")
	req.Header.Add("X-Gitlab-Event", string(gitlabLib.EventTypeMergeRequest))
	w := httptest.NewRecorder()

	p.handleWebhook(w, req)
	resp := w.Result()

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	mock.AssertCalled(t, "KVGet", "test_gitlabusername")
	mock.AssertNumberOfCalls(t, "KVGet", 1)
	mock.AssertCalled(t, "PublishWebSocketEvent", WsEventRefresh, map[string]any(nil), &model.WebsocketBroadcast{UserId: "1"})
	mock.AssertNumberOfCalls(t, "PublishWebSocketEvent", 1)
	mock.AssertNumberOfCalls(t, "CreatePost", 1)
}

func TestHandleWebhookForChildPipelineNotficationDisabled(t *testing.T) {
	p := &Plugin{configuration: &configuration{WebhookSecret: "secret", EnableChildPipelineNotifications: false}, WebhookHandler: fakeWebhookHandler{}}

	mock := &plugintest.API{}
	p.SetAPI(mock)
	p.client = pluginapi.NewClient(mock, p.Driver)

	req := httptest.NewRequest("POST", "/", bytes.NewBufferString(`{"user": {"username":"test"}, "object_attributes": {"source":"parent_pipeline"}}`))
	req.Header.Add("X-Gitlab-Token", "secret")
	req.Header.Add("X-Gitlab-Event", string(gitlabLib.EventTypePipeline))
	w := httptest.NewRecorder()

	p.handleWebhook(w, req)
	resp := w.Result()

	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestHandleWebhookForChildPipelineNotficationEnabled(t *testing.T) {
	p := &Plugin{configuration: &configuration{WebhookSecret: "secret", EnableChildPipelineNotifications: true}, WebhookHandler: fakeWebhookHandler{}}

	mock := &plugintest.API{}
	mock.On("KVGet", "test_gitlabusername").Return([]byte("1"), nil).Once()
	mock.On("PublishWebSocketEvent", WsEventRefresh, map[string]any(nil), &model.WebsocketBroadcast{UserId: "1"}).Return(nil).Once()
	p.SetAPI(mock)
	p.client = pluginapi.NewClient(mock, p.Driver)

	req := httptest.NewRequest("POST", "/", bytes.NewBufferString(`{"user": {"username":"test"}, "object_attributes": {"source":"parent_pipeline"}}`))
	req.Header.Add("X-Gitlab-Token", "secret")
	req.Header.Add("X-Gitlab-Event", string(gitlabLib.EventTypePipeline))
	w := httptest.NewRecorder()

	p.handleWebhook(w, req)
	resp := w.Result()

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	mock.AssertCalled(t, "KVGet", "test_gitlabusername")
	mock.AssertNumberOfCalls(t, "KVGet", 1)
	mock.AssertCalled(t, "PublishWebSocketEvent", WsEventRefresh, map[string]any(nil), &model.WebsocketBroadcast{UserId: "1"})
	mock.AssertNumberOfCalls(t, "PublishWebSocketEvent", 1)
}

const failedPipelineBody = `{
	"object_kind": "pipeline",
	"object_attributes": {"id": 3, "status": "failed", "source": "web"},
	"user": {"username": "author"},
	"project": {"path_with_namespace": "group/repo", "web_url": "https://gitlab.example.com/group/repo"},
	"commit": {"message": "Add CI configuration"}
}`

func TestHandleWebhookFailedPipelineDMsAuthor(t *testing.T) {
	const (
		authorMattermostID = "author-mm-id"
		wantDM             = "[group/repo](https://gitlab.example.com/group/repo) Your pipeline has failed for Add CI configuration [View Pipeline](https://gitlab.example.com/group/repo/-/pipelines/3)"
	)

	run := func(t *testing.T, notifications bool) *plugintest.API {
		infoJSON, err := json.Marshal(&gitlab.UserInfo{
			UserID:   authorMattermostID,
			Settings: &gitlab.UserSettings{Notifications: notifications},
		})
		require.NoError(t, err)

		p := &Plugin{configuration: &configuration{WebhookSecret: "secret", GitlabURL: "https://gitlab.example.com"}}
		p.WebhookHandler = webhook.NewWebhook(&gitlabRetreiver{p: p})

		api := &plugintest.API{}
		api.On("KVGet", "author"+GitlabUsernameKey).Return([]byte(authorMattermostID), nil).Once()
		api.On("KVGet", authorMattermostID+GitlabUserInfoKey).Return(infoJSON, nil)
		api.On("KVGet", SubscriptionsKey).Return(nil, nil)
		api.On("PublishWebSocketEvent", WsEventRefresh, map[string]any(nil), &model.WebsocketBroadcast{UserId: authorMattermostID}).Return(nil).Once()
		api.On("LogInfo", "new msg", "message", mock.Anything, "from", mock.Anything).Return(nil)
		api.On("GetDirectChannel", authorMattermostID, p.BotUserID).Return(&model.Channel{Id: "author-dm"}, nil)
		api.On("CreatePost", mock.MatchedBy(func(post *model.Post) bool {
			return post.ChannelId == "author-dm" && post.Message == wantDM
		})).Return(&model.Post{}, nil)
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		req := httptest.NewRequest("POST", "/", bytes.NewBufferString(failedPipelineBody))
		req.Header.Add("X-Gitlab-Token", "secret")
		req.Header.Add("X-Gitlab-Event", string(gitlabLib.EventTypePipeline))
		w := httptest.NewRecorder()

		p.handleWebhook(w, req)

		require.Equal(t, http.StatusOK, w.Result().StatusCode)
		api.AssertNumberOfCalls(t, "PublishWebSocketEvent", 1)
		return api
	}

	t.Run("author with notifications on gets the DM", func(t *testing.T) {
		api := run(t, true)

		api.AssertNumberOfCalls(t, "CreatePost", 1)
	})

	t.Run("author with notifications off gets no DM", func(t *testing.T) {
		api := run(t, false)

		api.AssertNotCalled(t, "CreatePost", mock.Anything)
	})
}

func TestHandleWebhookFailedPipelineUnconnectedAuthor(t *testing.T) {
	p := &Plugin{configuration: &configuration{WebhookSecret: "secret", GitlabURL: "https://gitlab.example.com"}}
	p.WebhookHandler = webhook.NewWebhook(&gitlabRetreiver{p: p})

	api := &plugintest.API{}
	api.On("KVGet", "author"+GitlabUsernameKey).Return(nil, nil).Once()
	api.On("KVGet", SubscriptionsKey).Return(nil, nil)
	api.On("LogInfo", "new msg", "message", mock.Anything, "from", mock.Anything).Return(nil)
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	req := httptest.NewRequest("POST", "/", bytes.NewBufferString(failedPipelineBody))
	req.Header.Add("X-Gitlab-Token", "secret")
	req.Header.Add("X-Gitlab-Event", string(gitlabLib.EventTypePipeline))
	w := httptest.NewRecorder()

	p.handleWebhook(w, req)

	require.Equal(t, http.StatusOK, w.Result().StatusCode)
	api.AssertNumberOfCalls(t, "KVGet", 2) // username lookup once, plus subscriptions
	api.AssertNotCalled(t, "PublishWebSocketEvent", mock.Anything, mock.Anything, mock.Anything)
	api.AssertNotCalled(t, "CreatePost", mock.Anything)
}

type twoHandlersForOneUserWebhookHandler struct {
	fakeWebhookHandler
}

func (twoHandlersForOneUserWebhookHandler) HandleIssueComment(_ context.Context, _ *gitlabLib.IssueCommentEvent) ([]*webhook.HandleWebhook, []string, error) {
	return []*webhook.HandleWebhook{
		{Message: "commented on your issue", From: "bob", ToUsers: []string{"alice"}},
		{Message: "mentioned you", From: "bob", ToUsers: []string{"alice"}},
	}, nil, nil
}

func TestHandleWebhookUserInMultipleHandlersGetsOneDM(t *testing.T) {
	const aliceMattermostID = "alice-mm-id"

	infoJSON, err := json.Marshal(&gitlab.UserInfo{
		UserID:   aliceMattermostID,
		Settings: &gitlab.UserSettings{Notifications: true},
	})
	require.NoError(t, err)

	p := &Plugin{configuration: &configuration{WebhookSecret: "secret"}, WebhookHandler: twoHandlersForOneUserWebhookHandler{}}

	api := &plugintest.API{}
	api.On("KVGet", "alice"+GitlabUsernameKey).Return([]byte(aliceMattermostID), nil)
	api.On("KVGet", "bob"+GitlabUsernameKey).Return(nil, nil)
	api.On("KVGet", aliceMattermostID+GitlabUserInfoKey).Return(infoJSON, nil)
	api.On("PublishWebSocketEvent", WsEventRefresh, map[string]any(nil), &model.WebsocketBroadcast{UserId: aliceMattermostID}).Return(nil)
	api.On("LogInfo", "new msg", "message", mock.Anything, "from", mock.Anything).Return(nil)
	api.On("GetDirectChannel", aliceMattermostID, p.BotUserID).Return(&model.Channel{Id: "alice-dm"}, nil)
	api.On("CreatePost", mock.Anything).Return(&model.Post{}, nil)
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	req := httptest.NewRequest("POST", "/", bytes.NewBufferString(`{"object_kind":"note","object_attributes":{"noteable_type":"Issue"},"user":{"username":"bob"},"project":{}}`)) //nolint:misspell // noteable_type is GitLab's field name
	req.Header.Add("X-Gitlab-Token", "secret")
	req.Header.Add("X-Gitlab-Event", string(gitlabLib.EventTypeNote))
	w := httptest.NewRecorder()

	p.handleWebhook(w, req)

	require.Equal(t, http.StatusOK, w.Result().StatusCode)
	api.AssertNumberOfCalls(t, "CreatePost", 1)
	api.AssertNumberOfCalls(t, "PublishWebSocketEvent", 1)
}

// A DM that fails to post must not count as delivered, so a later message for
// the same recipient in the same webhook is still sent.
func TestHandleWebhookFailedDMDoesNotBlockLaterMessage(t *testing.T) {
	const aliceMattermostID = "alice-mm-id"

	infoJSON, err := json.Marshal(&gitlab.UserInfo{
		UserID:   aliceMattermostID,
		Settings: &gitlab.UserSettings{Notifications: true},
	})
	require.NoError(t, err)

	p := &Plugin{configuration: &configuration{WebhookSecret: "secret"}, WebhookHandler: twoHandlersForOneUserWebhookHandler{}}

	api := &plugintest.API{}
	api.On("KVGet", "alice"+GitlabUsernameKey).Return([]byte(aliceMattermostID), nil)
	api.On("KVGet", "bob"+GitlabUsernameKey).Return(nil, nil)
	api.On("KVGet", aliceMattermostID+GitlabUserInfoKey).Return(infoJSON, nil)
	api.On("PublishWebSocketEvent", WsEventRefresh, map[string]any(nil), &model.WebsocketBroadcast{UserId: aliceMattermostID}).Return(nil)
	api.On("LogInfo", "new msg", "message", mock.Anything, "from", mock.Anything).Return(nil)
	api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil)
	api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything).Return(nil)
	api.On("GetDirectChannel", aliceMattermostID, p.BotUserID).Return(&model.Channel{Id: "alice-dm"}, nil)
	api.On("CreatePost", mock.MatchedBy(func(post *model.Post) bool { return post.Message == "commented on your issue" })).
		Return(nil, &model.AppError{Message: "boom"})
	api.On("CreatePost", mock.MatchedBy(func(post *model.Post) bool { return post.Message == "mentioned you" })).Return(&model.Post{}, nil)
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	req := httptest.NewRequest("POST", "/", bytes.NewBufferString(`{"object_kind":"note","object_attributes":{"noteable_type":"Issue"},"user":{"username":"bob"},"project":{}}`)) //nolint:misspell // noteable_type is GitLab's field name
	req.Header.Add("X-Gitlab-Token", "secret")
	req.Header.Add("X-Gitlab-Event", string(gitlabLib.EventTypeNote))
	w := httptest.NewRecorder()

	p.handleWebhook(w, req)

	require.Equal(t, http.StatusOK, w.Result().StatusCode)
	api.AssertNumberOfCalls(t, "CreatePost", 2)
}
