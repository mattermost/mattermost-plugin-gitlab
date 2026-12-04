// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/mattermost/mattermost-plugin-gitlab/server/subscription"
)

func TestLooksLikeCINotifyRejectsGitLabProjectObject(t *testing.T) {
	assert.False(t, looksLikeCINotify([]byte(`{"project":{"path_with_namespace":"group/proj"}}`)))
	assert.False(t, looksLikeCINotify([]byte(`{}`)))
	assert.True(t, looksLikeCINotify([]byte(`{"project":"group/proj","text":"hi"}`)))
}

func TestParseNotifyRequestRejectsChannelOverride(t *testing.T) {
	_, err := parseNotifyRequest([]byte(`{"text":"hi","channel":"town-square"}`))
	require.Error(t, err)

	req, err := parseNotifyRequest([]byte(`{"project":"group/proj","text":"### Coverage 84.2%","attachments":[{"text":"total: 84.2%"}],"icon_emoji":":bar_chart:"}`))
	require.NoError(t, err)
	assert.Equal(t, "### Coverage 84.2%", req.Text)
	require.Len(t, req.Attachments, 1)
	assert.Equal(t, "total: 84.2%", req.Attachments[0].Text)
}

func TestNotifyPostRejectsSpecialMentionsAndKeepsAttachment(t *testing.T) {
	_, _, err := notifyPost("bot", "channel", &notifyRequest{Text: "hello @channel"})
	require.Error(t, err)

	post, length, err := notifyPost("bot", "channel", &notifyRequest{
		Text:      "### Coverage 84.2%",
		IconEmoji: ":bar_chart:",
		Attachments: []notifyAttachment{{
			Text: "total: 84.2%",
		}},
	})
	require.NoError(t, err)
	assert.Greater(t, length, 0)
	assert.Equal(t, "### Coverage 84.2%", post.Message)
	assert.Equal(t, ":bar_chart:", post.GetProp(model.PostPropsOverrideIconEmoji))
	attachments, ok := post.GetProp(model.PostPropsAttachments).([]*model.MessageAttachment)
	require.True(t, ok)
	require.Len(t, attachments, 1)
	assert.Equal(t, "total: 84.2%", attachments[0].Text)
}

func TestHandleWebhookCINotifyPostsAttachment(t *testing.T) {
	repository := "group/proj"
	channelID := "channel-id"
	subs, err := json.Marshal(&Subscriptions{
		Repositories: map[string][]*subscription.Subscription{
			repository: {{
				ChannelID:  channelID,
				CreatorID:  "user",
				Features:   "notify",
				Repository: repository,
			}},
		},
	})
	require.NoError(t, err)

	api := &plugintest.API{}
	api.On("KVGet", SubscriptionsKey).Return(subs, nil)
	api.On("KVGet", mock.Anything).Return(nil, nil)
	api.On("KVSetWithOptions", mock.Anything, mock.Anything, mock.Anything).Return(true, nil)
	stubBotCanPost(api, channelID)
	var created *model.Post
	api.On("CreatePost", mock.AnythingOfType("*model.Post")).Run(func(args mock.Arguments) {
		created = args.Get(0).(*model.Post).Clone()
	}).Return(&model.Post{}, nil)
	api.On("LogAuditRec", mock.Anything).Return()

	p := &Plugin{configuration: &configuration{WebhookSecret: "hook-secret", EnableNotify: true}, BotUserID: "bot-id"}
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	body := `{"project":"group/proj","text":"### Coverage 84.2%","attachments":[{"text":"total: 84.2%"}],"icon_emoji":":bar_chart:"}`
	req := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(body))
	req.Header.Set("X-Gitlab-Token", "hook-secret")
	rec := httptest.NewRecorder()
	p.handleWebhook(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, created)
	assert.Equal(t, "### Coverage 84.2%", created.Message)
	assert.Equal(t, channelID, created.ChannelId)
	assert.Equal(t, "bot-id", created.UserId)
}

func TestApplyNotifyTemplateFillsTextFromTheRequest(t *testing.T) {
	sub := &subscription.Subscription{
		NotifyMessages: []subscription.JobMessage{{
			Title:    subscription.DefaultJobMessageTitle,
			Template: "Report: {{text}}",
		}},
	}
	req := &notifyRequest{Message: subscription.DefaultJobMessageTitle, Text: "hello"}
	require.NoError(t, applyNotifyTemplate(sub, req))
	assert.Equal(t, "Report: hello", req.Text)

	explicit := &notifyRequest{
		Message: subscription.DefaultJobMessageTitle,
		Text:    "hello",
		Values:  map[string]string{"text": "from-values"},
	}
	require.NoError(t, applyNotifyTemplate(sub, explicit))
	assert.Equal(t, "Report: from-values", explicit.Text)
	assert.Equal(t, "from-values", explicit.Values["text"])
}

func TestHandleNotifyRendersNamedMessage(t *testing.T) {
	repository := "group/proj"
	channelID := "channel-id"

	subs, err := json.Marshal(&Subscriptions{
		Repositories: map[string][]*subscription.Subscription{
			repository: {{
				ChannelID:  channelID,
				CreatorID:  "user",
				Features:   "notify",
				Repository: repository,
				NotifyMessages: []subscription.JobMessage{{
					Title:    "Coverage Report",
					Template: "### Coverage {{coverage}}\n**Package**: {{package}}",
				}},
			}},
		},
	})
	require.NoError(t, err)

	api := &plugintest.API{}
	api.On("KVGet", SubscriptionsKey).Return(subs, nil)
	api.On("KVGet", mock.Anything).Return(nil, nil)
	api.On("KVSetWithOptions", mock.Anything, mock.Anything, mock.Anything).Return(true, nil)
	stubBotCanPost(api, channelID)
	var created *model.Post
	api.On("CreatePost", mock.AnythingOfType("*model.Post")).Run(func(args mock.Arguments) {
		created = args.Get(0).(*model.Post).Clone()
	}).Return(&model.Post{}, nil)
	api.On("LogAuditRec", mock.Anything).Return()

	p := &Plugin{configuration: &configuration{WebhookSecret: "hook-secret", EnableNotify: true}, BotUserID: "bot-id"}
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	body := `{"project":"group/proj","message":"Coverage Report","icon_emoji":":bar_chart:","values":{"coverage":"84.2%","package":"server","attachment_text":"total: 84.2%"}}`
	req := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(body))
	req.Header.Set("X-Gitlab-Token", "hook-secret")
	rec := httptest.NewRecorder()
	p.handleWebhook(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, created)
	assert.Equal(t, "### Coverage 84.2%\n**Package**: server", created.Message)
	assert.Equal(t, "bot-id", created.UserId)
	attachments, ok := created.GetProp(model.PostPropsAttachments).([]*model.MessageAttachment)
	require.True(t, ok)
	require.Len(t, attachments, 1)
	assert.Equal(t, "total: 84.2%", attachments[0].Text)
}

func TestAllowNotifyResetsAStuckCounter(t *testing.T) {
	store := map[string][]byte{}
	key := notifyRateKey("project-hash")
	store[key] = []byte("20")

	var lastOpts model.PluginKVSetOptions
	api := &plugintest.API{}
	api.On("KVGet", key).Return(func(string) []byte { return store[key] }, nil)
	api.On("KVSetWithOptions", key, mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
		store[key] = append([]byte(nil), args.Get(1).([]byte)...)
		lastOpts = args.Get(2).(model.PluginKVSetOptions)
	}).Return(true, nil)
	api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything).Return()

	p := &Plugin{}
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	require.True(t, p.allowNotify("project-hash"), "a leftover integer counter must not block the next post")
	for i := 1; i < notifyRateLimit; i++ {
		require.True(t, p.allowNotify("project-hash"))
	}
	require.Positive(t, lastOpts.ExpireInSeconds)
	require.False(t, p.allowNotify("project-hash"))
}

func TestAllowNotifyOpensANewWindow(t *testing.T) {
	store := map[string][]byte{}
	key := notifyRateKey("project-hash")
	stale, err := json.Marshal(notifyRateState{Count: notifyRateLimit, Start: time.Now().Add(-2 * notifyRateWindow).UnixMilli()})
	require.NoError(t, err)
	store[key] = stale

	api := &plugintest.API{}
	api.On("KVGet", key).Return(func(string) []byte { return store[key] }, nil)
	api.On("KVSetWithOptions", key, mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
		store[key] = append([]byte(nil), args.Get(1).([]byte)...)
	}).Return(true, nil)

	p := &Plugin{}
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	require.True(t, p.allowNotify("project-hash"))
}

func stubBotCanPost(api *plugintest.API, channelID string) {
	api.On("GetChannel", channelID).Return(&model.Channel{Id: channelID, TeamId: "team-id", Type: model.ChannelTypeOpen}, nil)
	api.On("GetTeamMember", "team-id", "bot-id").Return(&model.TeamMember{TeamId: "team-id", UserId: "bot-id"}, nil)
	api.On("GetChannelMember", channelID, "bot-id").Return(&model.ChannelMember{ChannelId: channelID, UserId: "bot-id"}, nil)
	api.On("HasPermissionToChannel", "bot-id", channelID, model.PermissionCreatePost).Return(true, nil)
}

func TestGroupNotifyTokenPostsToTheGroupSubscriptionOnly(t *testing.T) {
	const token = "grouptoken"
	groupChannel := "group-channel"
	childChannel := "child-channel"
	subs, err := json.Marshal(&Subscriptions{
		Repositories: map[string][]*subscription.Subscription{
			"group": {{
				ChannelID:  groupChannel,
				CreatorID:  "user",
				Features:   "notify",
				Repository: "group",
			}},
			"group/sensitive": {{
				ChannelID:  childChannel,
				CreatorID:  "user",
				Features:   "notify",
				Repository: "group/sensitive",
			}},
		},
	})
	require.NoError(t, err)
	scopeRecord, err := json.Marshal(notifyScopeRecord{Token: token, Scope: "group"})
	require.NoError(t, err)

	api := &plugintest.API{}
	api.On("KVGet", notifyTokenPrefix+hashNotifyKey(token)).Return([]byte(`"group"`), nil)
	api.On("KVGet", notifyScopePrefix+hashNotifyKey("group")).Return(scopeRecord, nil)
	api.On("KVGet", SubscriptionsKey).Return(subs, nil)
	api.On("KVGet", mock.Anything).Return(nil, nil)
	api.On("KVSetWithOptions", mock.Anything, mock.Anything, mock.Anything).Return(true, nil)
	stubBotCanPost(api, groupChannel)
	var channels []string
	api.On("CreatePost", mock.AnythingOfType("*model.Post")).Run(func(args mock.Arguments) {
		channels = append(channels, args.Get(0).(*model.Post).ChannelId)
	}).Return(&model.Post{}, nil)
	api.On("LogAuditRec", mock.Anything).Return()

	p := &Plugin{configuration: &configuration{WebhookSecret: "hook-secret", EnableNotify: true}, BotUserID: "bot-id"}
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	req := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(`{"project":"group/sensitive","text":"from a sibling"}`))
	req.Header.Set("X-Gitlab-Token", token)
	rec := httptest.NewRecorder()
	p.handleWebhook(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []string{groupChannel}, channels)
}

func TestStoreNotifyMessagesRejectsSubscriptionWithoutNotify(t *testing.T) {
	initial, err := json.Marshal(&Subscriptions{
		Repositories: map[string][]*subscription.Subscription{
			"group/proj": {{
				ChannelID:  "channel",
				Features:   "jobs",
				Repository: "group/proj",
			}},
		},
	})
	require.NoError(t, err)
	api := &plugintest.API{}
	api.On("KVGet", SubscriptionsKey).Return(initial, nil)
	api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything).Return()
	p := &Plugin{}
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	err = p.storeNotifyMessages("channel", "group/proj", []subscription.JobMessage{{
		Title:    "Coverage Report",
		Template: "{{coverage}}",
	}}, false)
	require.Error(t, err)
}

func TestNotifyScopeStillUsedIsExact(t *testing.T) {
	subs := &Subscriptions{
		Repositories: map[string][]*subscription.Subscription{
			"group/proj": {{
				Features:   "notify",
				Repository: "group/proj",
			}},
		},
	}
	assert.False(t, notifyScopeStillUsed(subs, "group"))
	assert.True(t, notifyScopeStillUsed(subs, "group/proj"))
}

func TestHandleWebhookCINotifyRejectsWhenDisabled(t *testing.T) {
	p := &Plugin{configuration: &configuration{WebhookSecret: "hook-secret"}}
	req := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(`{"project":"group/proj","text":"hi"}`))
	req.Header.Set("X-Gitlab-Token", "hook-secret")
	rec := httptest.NewRecorder()
	p.handleWebhook(rec, req)

	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "turned off")
}

func TestHandleWebhookCINotifyRejectsBearerWithoutWebhookSecret(t *testing.T) {
	p := &Plugin{configuration: &configuration{WebhookSecret: "hook-secret", EnableNotify: true}}
	req := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(`{"project":"group/proj","text":"hi"}`))
	req.Header.Set("Authorization", "Bearer mmgln_secret")
	rec := httptest.NewRecorder()
	p.handleWebhook(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}
