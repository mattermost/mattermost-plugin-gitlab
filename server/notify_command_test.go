// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"context"
	"strings"
	"testing"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/oauth2"

	"github.com/mattermost/mattermost-plugin-gitlab/server/gitlab"
	mocks "github.com/mattermost/mattermost-plugin-gitlab/server/gitlab/mocks"
)

func TestParseNotifyAdd(t *testing.T) {
	_, errText := parseNotifyAdd(nil)
	assert.Equal(t, specifyRepositoryMessage, errText)

	req, errText := parseNotifyAdd([]string{"group/proj"})
	require.Empty(t, errText)
	assert.Equal(t, "group/proj", req.namespace)
	assert.True(t, req.protected)

	req, errText = parseNotifyAdd([]string{"group/proj", "all-branches"})
	require.Empty(t, errText)
	assert.False(t, req.protected)

	req, errText = parseNotifyAdd([]string{"group/proj", "protected"})
	require.Empty(t, errText)
	assert.True(t, req.protected)

	_, errText = parseNotifyAdd([]string{"group/proj", "PipelineEvents"})
	assert.Equal(t, unknownNotifyOptionMessage, errText)
}

func TestNotifyAllBranchesSuggestionWaitsForPath(t *testing.T) {
	command := &notifyCommand{}
	assert.Empty(t, command.allBranchesItems("/gitlab notify add "))
	assert.Empty(t, command.allBranchesItems("/gitlab notify add"))

	items := command.allBranchesItems("/gitlab notify add group/proj ")
	require.Len(t, items, 1)
	assert.Equal(t, "all-branches", items[0].Item)
	assert.Equal(t, allBranchesNotifyHelp, items[0].HelpText)
	assert.NotEmpty(t, command.allBranchesItems("/gitlab notify add group/proj all"))
	assert.Empty(t, command.allBranchesItems("/gitlab notify add group/proj all-branches "))
	assert.Empty(t, command.allBranchesItems("/gitlab notify add group/proj protected "))
}

func TestNotifyMovedFromWebhook(t *testing.T) {
	assert.Empty(t, notifyMovedFromWebhook([]string{"add", "group/proj"}))
	assert.Empty(t, notifyMovedFromWebhook([]string{"add", "group/proj", "PipelineEvents"}))
	assert.Contains(t, notifyMovedFromWebhook([]string{"add", "group/proj", "notify"}), "/gitlab notify add group/proj")
	assert.Contains(t, notifyMovedFromWebhook([]string{"add", "group/proj", "notify", "all-branches"}), "/gitlab notify add group/proj all-branches")
	assert.NotContains(t, notifyMovedFromWebhook([]string{"add", "group/proj", "notify,PipelineEvents"}), "notify add")
}

func TestNotifyAddRejectedWhenDisabled(t *testing.T) {
	p := new(Plugin)
	p.configuration = &configuration{}
	message := p.newNotifyCommand().Execute(context.Background(), []string{"add", "group/proj"}, &gitlab.UserInfo{}, true)
	assert.Equal(t, notifyDisabledMessage, message)
	assert.Contains(t, p.newNotifyCommand().Execute(context.Background(), []string{"help"}, &gitlab.UserInfo{}, true), "Enable Notify Posts")
}

func TestNotifyAddPublishesVariables(t *testing.T) {
	t.Run("protected", func(t *testing.T) {
		message, got := runNotifyAdd(t, []string{"add", "group"})
		require.Contains(t, message, "Notify CI variables set for `group`")
		require.Contains(t, message, "No GitLab webhook was created.")
		require.Contains(t, message, "protected branches and tags")
		require.Contains(t, message, "Channels subscribed to this group")
		require.Contains(t, message, "/gitlab subscriptions add group notify")
		require.Len(t, got, 2)
		assert.True(t, got[0].Protected)
		assert.True(t, got[1].Protected)
	})

	t.Run("all branches", func(t *testing.T) {
		message, got := runNotifyAdd(t, []string{"add", "group", "all-branches"})
		require.Contains(t, message, "every branch")
		require.Len(t, got, 2)
		assert.False(t, got[0].Protected)
		assert.False(t, got[1].Protected)
	})
}

func runNotifyAdd(t *testing.T, parameters []string) (string, []gitlab.CIVariable) {
	t.Helper()
	p := new(Plugin)
	mockCtrl := gomock.NewController(t)
	mockedClient := mocks.NewMockGitlab(mockCtrl)
	mockedClient.EXPECT().ResolveNamespaceAndProject(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), true).Return("group", "", false, nil)
	var got []gitlab.CIVariable
	mockedClient.EXPECT().UpsertGroupCIVariable(gomock.Any(), gomock.Any(), gomock.Any(), "group", gomock.Any()).
		DoAndReturn(func(_ context.Context, _ *gitlab.UserInfo, _ *oauth2.Token, _ string, variable gitlab.CIVariable) error {
			got = append(got, variable)
			return nil
		}).Times(2)
	p.setEffective(&effectiveConfig{GitlabURL: testGitlabInstanceURL}, mockedClient, false)

	conf := &model.Config{}
	siteURL := "https://example.com"
	conf.ServiceSettings.SiteURL = &siteURL
	encryptedToken, err := encrypt([]byte(testEncryptionKey), testGitlabToken)
	require.NoError(t, err)
	p.configuration = &configuration{
		EncryptionKey: testEncryptionKey,
		WebhookSecret: testConfiguredHookValue,
		EnableNotify:  true,
	}
	api := &plugintest.API{}
	api.On("GetConfig", mock.Anything).Return(conf)
	api.On("KVGet", "_usertoken").Return([]byte(encryptedToken), nil)
	api.On("KVGet", mock.MatchedBy(func(key string) bool {
		return strings.HasPrefix(key, notifyScopePrefix)
	})).Return(nil, nil)
	api.On("KVSetWithOptions", mock.Anything, mock.Anything, mock.Anything).Return(true, nil)
	api.On("LogAuditRec", mock.Anything).Maybe()
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	message := p.newNotifyCommand().Execute(context.Background(), parameters, &gitlab.UserInfo{}, true)
	require.Len(t, got, 2)
	assert.Equal(t, mattermostURLVariable, got[0].Key)
	assert.False(t, got[0].Masked)
	assert.Equal(t, "https://example.com/"+inboundWebhookURL, got[0].Value)
	assert.Equal(t, notifyTokenVariable, got[1].Key)
	assert.True(t, got[1].Masked)
	assert.NotEqual(t, testConfiguredHookValue, got[1].Value)
	return message, got
}
