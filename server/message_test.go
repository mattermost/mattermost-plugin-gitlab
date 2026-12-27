// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	gitlabLib "github.com/xanzy/go-gitlab"
	"go.uber.org/mock/gomock"

	"github.com/mattermost/mattermost-plugin-gitlab/server/gitlab"
	mocks "github.com/mattermost/mattermost-plugin-gitlab/server/gitlab/mocks"
)

func TestMessageCommandRejectsNotifyWhenDisabled(t *testing.T) {
	const userID = "mm-user"
	p, _ := newMessageTemplatePlugin(t, userID, []byte(`{"Repositories":{}}`))
	p.configuration.EnableNotify = false

	message, ephemeral := p.messageCommand(context.Background(), []string{"group/proj", "notify"}, "chan", p.configuration, &gitlab.UserInfo{UserID: userID})
	assert.Equal(t, notifyDisabledMessage, message)
	assert.True(t, ephemeral)
}

func TestLoadMessageSubscriptionRequiresReporter(t *testing.T) {
	const (
		userID    = "mm-user"
		channelID = "chan"
	)
	subs := []byte(`{"Repositories":{"group/proj":[{"ChannelID":"chan","Features":"notify","Repository":"group/proj"}],"group/":[{"ChannelID":"chan","Features":"notify","Repository":"group/"}]}}`)

	t.Run("public project without a role is rejected", func(t *testing.T) {
		p, mocked := newMessageTemplatePlugin(t, userID, subs)
		mocked.EXPECT().ResolveNamespaceAndProject(gomock.Any(), gomock.Any(), gomock.Any(), "group/proj", false).Return("group", "proj", false, nil)
		mocked.EXPECT().GetProject(gomock.Any(), gomock.Any(), gomock.Any(), "group", "proj").Return(&gitlabLib.Project{
			Visibility:  gitlabLib.PublicVisibility,
			Permissions: &gitlabLib.Permissions{},
		}, nil)

		_, _, errMsg := p.loadMessageSubscription(context.Background(), &gitlab.UserInfo{UserID: userID}, p.configuration, channelID, "group/proj", "notify")
		assert.Equal(t, templateEditPermissionMessage, errMsg)
	})

	t.Run("planner on a public project is rejected", func(t *testing.T) {
		p, mocked := newMessageTemplatePlugin(t, userID, subs)
		mocked.EXPECT().ResolveNamespaceAndProject(gomock.Any(), gomock.Any(), gomock.Any(), "group/proj", false).Return("group", "proj", false, nil)
		mocked.EXPECT().GetProject(gomock.Any(), gomock.Any(), gomock.Any(), "group", "proj").Return(&gitlabLib.Project{
			Visibility: gitlabLib.PublicVisibility,
			Permissions: &gitlabLib.Permissions{
				ProjectAccess: &gitlabLib.ProjectAccess{AccessLevel: gitlabPlannerAccess},
			},
		}, nil)

		_, _, errMsg := p.loadMessageSubscription(context.Background(), &gitlab.UserInfo{UserID: userID}, p.configuration, channelID, "group/proj", "notify")
		assert.Equal(t, templateEditPermissionMessage, errMsg)
	})

	t.Run("reporter on a public project is allowed", func(t *testing.T) {
		p, mocked := newMessageTemplatePlugin(t, userID, subs)
		mocked.EXPECT().ResolveNamespaceAndProject(gomock.Any(), gomock.Any(), gomock.Any(), "group/proj", false).Return("group", "proj", false, nil)
		mocked.EXPECT().GetProject(gomock.Any(), gomock.Any(), gomock.Any(), "group", "proj").Return(&gitlabLib.Project{
			Visibility: gitlabLib.PublicVisibility,
			Permissions: &gitlabLib.Permissions{
				ProjectAccess: &gitlabLib.ProjectAccess{AccessLevel: gitlabLib.ReporterPermissions},
			},
		}, nil)

		repository, sub, errMsg := p.loadMessageSubscription(context.Background(), &gitlab.UserInfo{UserID: userID}, p.configuration, channelID, "group/proj", "notify")
		require.Empty(t, errMsg)
		assert.Equal(t, "group/proj", repository)
		require.NotNil(t, sub)
		assert.Equal(t, channelID, sub.ChannelID)
	})

	t.Run("planner on a group is rejected", func(t *testing.T) {
		p, mocked := newMessageTemplatePlugin(t, userID, subs)
		mocked.EXPECT().ResolveNamespaceAndProject(gomock.Any(), gomock.Any(), gomock.Any(), "group", false).Return("group", "", false, nil)
		mocked.EXPECT().GroupAccessLevel(gomock.Any(), gomock.Any(), gomock.Any(), "group").Return(gitlabPlannerAccess, nil)

		_, _, errMsg := p.loadMessageSubscription(context.Background(), &gitlab.UserInfo{UserID: userID}, p.configuration, channelID, "group", "notify")
		assert.Equal(t, templateEditPermissionMessage, errMsg)
	})

	t.Run("guest on a group is rejected", func(t *testing.T) {
		p, mocked := newMessageTemplatePlugin(t, userID, subs)
		mocked.EXPECT().ResolveNamespaceAndProject(gomock.Any(), gomock.Any(), gomock.Any(), "group", false).Return("group", "", false, nil)
		mocked.EXPECT().GroupAccessLevel(gomock.Any(), gomock.Any(), gomock.Any(), "group").Return(gitlabLib.GuestPermissions, nil)

		_, _, errMsg := p.loadMessageSubscription(context.Background(), &gitlab.UserInfo{UserID: userID}, p.configuration, channelID, "group", "notify")
		assert.Equal(t, templateEditPermissionMessage, errMsg)
	})

	t.Run("reporter inherited on a group is allowed", func(t *testing.T) {
		p, mocked := newMessageTemplatePlugin(t, userID, subs)
		mocked.EXPECT().ResolveNamespaceAndProject(gomock.Any(), gomock.Any(), gomock.Any(), "group", false).Return("group", "", false, nil)
		mocked.EXPECT().GroupAccessLevel(gomock.Any(), gomock.Any(), gomock.Any(), "group").Return(gitlabLib.ReporterPermissions, nil)

		repository, sub, errMsg := p.loadMessageSubscription(context.Background(), &gitlab.UserInfo{UserID: userID}, p.configuration, channelID, "group", "notify")
		require.Empty(t, errMsg)
		assert.Equal(t, "group/", repository)
		require.NotNil(t, sub)
	})

	t.Run("missing group membership is rejected", func(t *testing.T) {
		p, mocked := newMessageTemplatePlugin(t, userID, subs)
		mocked.EXPECT().ResolveNamespaceAndProject(gomock.Any(), gomock.Any(), gomock.Any(), "group", false).Return("group", "", false, nil)
		mocked.EXPECT().GroupAccessLevel(gomock.Any(), gomock.Any(), gomock.Any(), "group").Return(gitlabLib.NoPermissions, gitlab.ErrNotFound)

		_, _, errMsg := p.loadMessageSubscription(context.Background(), &gitlab.UserInfo{UserID: userID}, p.configuration, channelID, "group", "notify")
		assert.Equal(t, templateEditPermissionMessage, errMsg)
	})

	t.Run("channel non-member is rejected before the gitlab role", func(t *testing.T) {
		p, mocked := newMessageTemplatePlugin(t, userID, subs)
		api := p.API.(*plugintest.API)
		var kept []*mock.Call
		for _, call := range api.ExpectedCalls {
			if call.Method != "GetChannelMember" {
				kept = append(kept, call)
			}
		}
		api.ExpectedCalls = kept
		api.On("GetChannelMember", channelID, userID).Return(nil, model.NewAppError("GetChannelMember", "app.channel.get_member.missing.app_error", nil, "", http.StatusNotFound))
		mocked.EXPECT().ResolveNamespaceAndProject(gomock.Any(), gomock.Any(), gomock.Any(), "group/proj", false).Return("group", "proj", false, nil)

		_, _, errMsg := p.loadMessageSubscription(context.Background(), &gitlab.UserInfo{UserID: userID}, p.configuration, channelID, "group/proj", "notify")
		assert.Equal(t, "You are not a member of this channel.", errMsg)
	})
}

// GitLab Planner is access level 15. This client names Guest (10) and Reporter (20) and has no Planner constant.
const gitlabPlannerAccess = gitlabLib.AccessLevelValue(15)

func newMessageTemplatePlugin(t *testing.T, userID string, subscriptions []byte) (*Plugin, *mocks.MockGitlab) {
	t.Helper()
	mockCtrl := gomock.NewController(t)
	mocked := mocks.NewMockGitlab(mockCtrl)

	info := gitlab.UserInfo{UserID: userID, GitlabUserID: 7, GitlabUsername: "git-user"}
	infoJSON, err := json.Marshal(info)
	require.NoError(t, err)
	encryptedToken, err := encrypt([]byte(testEncryptionKey), testGitlabToken)
	require.NoError(t, err)

	p := new(Plugin)
	p.configuration = &configuration{EncryptionKey: testEncryptionKey, GitlabURL: "https://gitlab.example.com/", EnableNotify: true}
	p.setEffective(&effectiveConfig{GitlabURL: testGitlabInstanceURL}, mocked, false)

	api := &plugintest.API{}
	api.On("GetChannelMember", "chan", userID).Return(&model.ChannelMember{ChannelId: "chan", UserId: userID}, nil)
	api.On("KVGet", userID+GitlabUserInfoKey).Return(infoJSON, nil)
	api.On("KVGet", userID+GitlabUserTokenKey).Return([]byte(encryptedToken), nil)
	api.On("KVGet", SubscriptionsKey).Return(subscriptions, nil)
	api.On("LogWarn", mock.AnythingOfType("string"), mock.AnythingOfType("string"), mock.AnythingOfType("string"), mock.AnythingOfType("string"), mock.AnythingOfType("string")).Maybe()
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)
	return p, mocked
}
