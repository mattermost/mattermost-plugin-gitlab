// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	gitLabAPI "github.com/xanzy/go-gitlab"
	"go.uber.org/mock/gomock"
	"golang.org/x/oauth2"

	"github.com/mattermost/mattermost-plugin-gitlab/server/gitlab"
	mocks "github.com/mattermost/mattermost-plugin-gitlab/server/mocks"
	"github.com/mattermost/mattermost-plugin-gitlab/server/subscription"
)

func TestIsNamespaceAllowed(t *testing.T) {
	tests := []struct {
		name            string
		gitlabGroup     string
		namespace       string
		expectAllowed   bool
		expectErrSubstr string
	}{
		{
			name:          "no group lock allows any namespace",
			gitlabGroup:   "",
			namespace:     "any/namespace",
			expectAllowed: true,
		},
		{
			name:          "exact match is allowed",
			gitlabGroup:   "dev-tool",
			namespace:     "dev-tool",
			expectAllowed: true,
		},
		{
			name:          "legitimate subgroup is allowed",
			gitlabGroup:   "dev-tool",
			namespace:     "dev-tool/team-a",
			expectAllowed: true,
		},
		{
			name:            "prefix without slash is rejected",
			gitlabGroup:     "dev-tool",
			namespace:       "dev-tool-foo",
			expectAllowed:   false,
			expectErrSubstr: "only repositories in the dev-tool namespace are allowed",
		},
		{
			name:            "unrelated namespace is rejected",
			gitlabGroup:     "dev-tool",
			namespace:       "other-group",
			expectAllowed:   false,
			expectErrSubstr: "only repositories in the dev-tool namespace are allowed",
		},
		{
			name:          "deeper subgroup is allowed",
			gitlabGroup:   "dev-tool",
			namespace:     "dev-tool/team-a/project",
			expectAllowed: true,
		},
		{
			name:            "group name as prefix of another group is rejected",
			gitlabGroup:     "dev",
			namespace:       "dev-tool",
			expectAllowed:   false,
			expectErrSubstr: "only repositories in the dev namespace are allowed",
		},
		{
			name:          "allowed group with surrounding spaces uses trimmed value",
			gitlabGroup:   "  dev-tool  ",
			namespace:     "dev-tool",
			expectAllowed: true,
		},
		{
			name:          "subgroup allowed when config has surrounding spaces",
			gitlabGroup:   "  dev-tool  ",
			namespace:     "dev-tool/subgroup",
			expectAllowed: true,
		},
		{
			name:            "prefix-with-dash bypass rejected when allowed has no trailing slash",
			gitlabGroup:     "mygroup",
			namespace:       "mygroup-wrong",
			expectAllowed:   false,
			expectErrSubstr: "only repositories in the mygroup namespace are allowed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &Plugin{
				configuration: &configuration{GitlabGroup: tt.gitlabGroup},
			}
			err := p.isNamespaceAllowed(tt.namespace)
			if tt.expectAllowed {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			if tt.expectErrSubstr != "" {
				assert.Contains(t, err.Error(), tt.expectErrSubstr)
			}
		})
	}
}

func TestNotifyUsersOfDisallowedSubscriptions(t *testing.T) {
	const botUserID = "bot-user-id"

	makePlugin := func(t *testing.T, api *plugintest.API, gitlabGroup string) *Plugin {
		t.Helper()
		p := &Plugin{
			configuration: &configuration{GitlabGroup: gitlabGroup},
			BotUserID:     botUserID,
		}
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)
		return p
	}

	t.Run("empty subscriptions", func(t *testing.T) {
		emptySubs := &Subscriptions{Repositories: map[string][]*subscription.Subscription{}}
		payload, err := json.Marshal(emptySubs)
		require.NoError(t, err)

		api := &plugintest.API{}
		api.On("KVGet", SubscriptionsKey).Return(payload, nil).Once()

		p := makePlugin(t, api, "dev-tool")
		p.notifyUsersOfDisallowedSubscriptions()

		api.AssertCalled(t, "KVGet", SubscriptionsKey)
		api.AssertNotCalled(t, "GetDirectChannel", mock.Anything, mock.Anything)
		api.AssertNotCalled(t, "CreatePost", mock.Anything)
	})

	t.Run("existing subscriptions with only allowed namespaces", func(t *testing.T) {
		// dev-tool and dev-tool/team-a are allowed when GitlabGroup is "dev-tool"
		subs := &Subscriptions{
			Repositories: map[string][]*subscription.Subscription{
				"dev-tool":             {{ChannelID: "ch1", CreatorID: "user1", Features: "merges", Repository: "dev-tool"}},
				"dev-tool/team-a/repo": {{ChannelID: "ch2", CreatorID: "user2", Features: "issues", Repository: "dev-tool/team-a/repo"}},
			},
		}
		payload, err := json.Marshal(subs)
		require.NoError(t, err)

		api := &plugintest.API{}
		api.On("KVGet", SubscriptionsKey).Return(payload, nil).Once()

		p := makePlugin(t, api, "dev-tool")
		p.notifyUsersOfDisallowedSubscriptions()

		api.AssertCalled(t, "KVGet", SubscriptionsKey)
		api.AssertNotCalled(t, "GetDirectChannel", mock.Anything, mock.Anything)
		api.AssertNotCalled(t, "CreatePost", mock.Anything)
	})

	t.Run("existing subscriptions with mix of allowed and disallowed namespaces", func(t *testing.T) {
		// dev-tool allowed; other-group and dev-tool-foo disallowed
		subs := &Subscriptions{
			Repositories: map[string][]*subscription.Subscription{
				"dev-tool":     {{ChannelID: "ch1", CreatorID: "user1", Features: "merges", Repository: "dev-tool"}},
				"other-group":  {{ChannelID: "ch2", CreatorID: "user2", Features: "issues", Repository: "other-group"}},
				"dev-tool-foo": {{ChannelID: "ch3", CreatorID: "user2", Features: "pushes", Repository: "dev-tool-foo"}},
			},
		}
		payload, err := json.Marshal(subs)
		require.NoError(t, err)

		api := &plugintest.API{}
		api.On("KVGet", SubscriptionsKey).Return(payload, nil).Once()
		api.On("GetChannel", "ch2").Return(&model.Channel{Id: "ch2", Name: "other-team", Type: model.ChannelTypeOpen}, nil).Once()
		api.On("GetChannel", "ch3").Return(&model.Channel{Id: "ch3", Name: "dev-channel", Type: model.ChannelTypeOpen}, nil).Once()
		api.On("GetDirectChannel", "user2", botUserID).Return(&model.Channel{Id: "dm-user2"}, nil).Once()
		api.On("CreatePost", mock.MatchedBy(func(post *model.Post) bool {
			msg := post.Message
			// DM must list only disallowed repos grouped by channel (other-group, dev-tool-foo), not the allowed one (dev-tool)
			return strings.Contains(msg, "##### ~") && strings.Contains(msg, "other-group") &&
				strings.Contains(msg, "dev-tool-foo") && !strings.Contains(msg, "* dev-tool\n")
		})).Return(&model.Post{}, nil).Once()

		p := makePlugin(t, api, "dev-tool")
		p.notifyUsersOfDisallowedSubscriptions()

		api.AssertExpectations(t)
		api.AssertNumberOfCalls(t, "CreatePost", 1)
	})

	t.Run("failure to send DM", func(t *testing.T) {
		subs := &Subscriptions{
			Repositories: map[string][]*subscription.Subscription{
				"other-group": {{ChannelID: "ch1", CreatorID: "user1", Features: "merges", Repository: "other-group"}},
			},
		}
		payload, err := json.Marshal(subs)
		require.NoError(t, err)

		api := &plugintest.API{}
		api.On("KVGet", SubscriptionsKey).Return(payload, nil).Once()
		api.On("GetChannel", "ch1").Return(&model.Channel{Id: "ch1", Name: "town-square", Type: model.ChannelTypeOpen}, nil).Once()
		api.On("GetDirectChannel", "user1", botUserID).Return(&model.Channel{Id: "dm-user1"}, nil).Once()
		api.On("CreatePost", mock.Anything).Return(nil, &model.AppError{Message: "Unable to save the Post"}).Once()
		// CreateBotDMPost logs first, then notifyUsersOfDisallowedSubscriptions logs
		api.On("LogWarn", "CreateBotDMPost failed", "user_id", "user1", "post_type", "custom_git_group_lock", "err", "Unable to save the Post").Return(nil).Once()
		api.On("LogWarn", "Failed to send group lock change DM to user", "user_id", "user1", "err", "Unable to save the Post").Return(nil).Once()

		p := makePlugin(t, api, "dev-tool")
		p.notifyUsersOfDisallowedSubscriptions()

		api.AssertCalled(t, "KVGet", SubscriptionsKey)
		api.AssertCalled(t, "GetDirectChannel", "user1", botUserID)
		api.AssertCalled(t, "CreatePost", mock.Anything)
	})
}

func TestGetOAuthConfig(t *testing.T) {
	t.Run("returns error when no instance and no legacy credentials", func(t *testing.T) {
		siteURL := "https://mattermost.example.com"
		mmConfig := &model.Config{}
		mmConfig.ServiceSettings.SiteURL = &siteURL

		p := &Plugin{
			configuration: &configuration{DefaultInstanceName: ""},
		}

		api := &plugintest.API{}
		api.On("KVGet", instanceConfigNameListKey).Return(nil, nil)
		api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything).Return(nil)
		api.On("GetConfig").Return(mmConfig)
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		conf, err := p.getOAuthConfig()
		assert.Nil(t, conf)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "no OAuth credentials available")
	})

	t.Run("falls back to legacy plugin settings when instance not found", func(t *testing.T) {
		siteURL := "https://mattermost.example.com"
		mmConfig := &model.Config{}
		mmConfig.ServiceSettings.SiteURL = &siteURL

		p := &Plugin{
			configuration: &configuration{
				DefaultInstanceName:     "",
				GitlabURL:               "https://gitlab.example.com",
				GitlabOAuthClientID:     "legacy-client-id",
				GitlabOAuthClientSecret: "legacy-client-secret",
			},
		}

		api := &plugintest.API{}
		api.On("KVGet", instanceConfigNameListKey).Return(nil, nil)
		api.On("LogDebug", mock.Anything, mock.Anything, mock.Anything).Return(nil)
		api.On("GetConfig").Return(mmConfig)
		api.On("GetBundlePath").Return("..", nil).Maybe()
		api.On("RegisterCommand", mock.Anything).Return(nil).Maybe()
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		conf, err := p.getOAuthConfig()
		require.NoError(t, err)
		require.NotNil(t, conf)
		assert.Equal(t, "legacy-client-id", conf.ClientID)
		assert.Equal(t, "legacy-client-secret", conf.ClientSecret)
		assert.Contains(t, conf.Endpoint.AuthURL, "gitlab.example.com")
	})

	t.Run("returns error when instance does not exist and no legacy credentials", func(t *testing.T) {
		instanceList := []string{"production"}
		instanceListJSON, _ := json.Marshal(instanceList)

		siteURL := "https://mattermost.example.com"
		mmConfig := &model.Config{}
		mmConfig.ServiceSettings.SiteURL = &siteURL

		p := &Plugin{
			configuration: &configuration{DefaultInstanceName: "nonexistent"},
		}

		api := &plugintest.API{}
		api.On("KVGet", instanceConfigNameListKey).Return(instanceListJSON, nil)
		api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything).Return(nil)
		api.On("GetConfig").Return(mmConfig)
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		conf, err := p.getOAuthConfig()
		assert.Nil(t, conf)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "no OAuth credentials available")
	})

	t.Run("returns error when GitLab URL is malformed", func(t *testing.T) {
		siteURL := "https://mattermost.example.com"
		mmConfig := &model.Config{}
		mmConfig.ServiceSettings.SiteURL = &siteURL

		p := &Plugin{
			configuration: &configuration{
				DefaultInstanceName:     "",
				GitlabURL:               "ht\x7ftp://invalid",
				GitlabOAuthClientID:     "legacy-client-id",
				GitlabOAuthClientSecret: "legacy-client-secret",
			},
		}

		api := &plugintest.API{}
		api.On("KVGet", instanceConfigNameListKey).Return(nil, nil)
		api.On("LogDebug", mock.Anything, mock.Anything, mock.Anything).Return(nil)
		api.On("GetConfig").Return(mmConfig)
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		conf, err := p.getOAuthConfig()
		assert.Nil(t, conf)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid GitLab URL")
	})

	t.Run("returns valid config when instance exists in KV store", func(t *testing.T) {
		instanceList := []string{"production"}
		instanceListJSON, _ := json.Marshal(instanceList)

		instanceConfigMap := map[string]InstanceConfiguration{
			"production": {
				GitlabURL:               "https://gitlab.example.com",
				GitlabOAuthClientID:     "instance-client-id",
				GitlabOAuthClientSecret: "instance-client-secret",
			},
		}
		instanceConfigJSON, _ := json.Marshal(instanceConfigMap)

		siteURL := "https://mattermost.example.com"
		mmConfig := &model.Config{}
		mmConfig.ServiceSettings.SiteURL = &siteURL

		p := &Plugin{
			configuration: &configuration{
				DefaultInstanceName: "production",
				GitlabURL:           "https://gitlab.example.com",
			},
		}

		api := &plugintest.API{}
		api.On("KVGet", instanceConfigNameListKey).Return(instanceListJSON, nil)
		api.On("KVGet", instanceConfigMapKey).Return(instanceConfigJSON, nil)
		api.On("GetConfig").Return(mmConfig)
		api.On("GetBundlePath").Return("..", nil).Maybe()
		api.On("RegisterCommand", mock.Anything).Return(nil).Maybe()
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		conf, err := p.getOAuthConfig()
		require.NoError(t, err)
		require.NotNil(t, conf)
		assert.Equal(t, "instance-client-id", conf.ClientID)
		assert.Equal(t, "instance-client-secret", conf.ClientSecret)
	})

	t.Run("KV store instance takes precedence over legacy credentials", func(t *testing.T) {
		instanceList := []string{"production"}
		instanceListJSON, _ := json.Marshal(instanceList)

		instanceConfigMap := map[string]InstanceConfiguration{
			"production": {
				GitlabURL:               "https://gitlab.example.com",
				GitlabOAuthClientID:     "instance-client-id",
				GitlabOAuthClientSecret: "instance-client-secret",
			},
		}
		instanceConfigJSON, _ := json.Marshal(instanceConfigMap)

		siteURL := "https://mattermost.example.com"
		mmConfig := &model.Config{}
		mmConfig.ServiceSettings.SiteURL = &siteURL

		p := &Plugin{
			configuration: &configuration{
				DefaultInstanceName:     "production",
				GitlabURL:               "https://gitlab.example.com",
				GitlabOAuthClientID:     "legacy-client-id",
				GitlabOAuthClientSecret: "legacy-client-secret",
			},
		}

		api := &plugintest.API{}
		api.On("KVGet", instanceConfigNameListKey).Return(instanceListJSON, nil)
		api.On("KVGet", instanceConfigMapKey).Return(instanceConfigJSON, nil)
		api.On("GetConfig").Return(mmConfig)
		api.On("GetBundlePath").Return("..", nil).Maybe()
		api.On("RegisterCommand", mock.Anything).Return(nil).Maybe()
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		conf, err := p.getOAuthConfig()
		require.NoError(t, err)
		require.NotNil(t, conf)
		assert.Equal(t, "instance-client-id", conf.ClientID)
		assert.Equal(t, "instance-client-secret", conf.ClientSecret)
	})

	t.Run("does not fall back to legacy credentials when the instance store is unreadable", func(t *testing.T) {
		siteURL := "https://mattermost.example.com"
		mmConfig := &model.Config{}
		mmConfig.ServiceSettings.SiteURL = &siteURL

		p := &Plugin{
			configuration: &configuration{
				DefaultInstanceName:     "production",
				GitlabURL:               "https://gitlab.legacy.com",
				GitlabOAuthClientID:     "legacy-client-id",
				GitlabOAuthClientSecret: "legacy-client-secret",
			},
		}

		api := &plugintest.API{}
		api.On("KVGet", instanceConfigNameListKey).
			Return(nil, model.NewAppError("KVGet", "kv.read.error", nil, "boom", http.StatusInternalServerError))
		api.On("LogError", mock.Anything, mock.Anything, mock.Anything).Return(nil)
		api.On("GetConfig").Return(mmConfig)
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		conf, err := p.getOAuthConfig()
		assert.Nil(t, conf)
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrNotConfigured)
	})
}

func TestIsConfigured(t *testing.T) {
	siteURL := "https://mattermost.example.com"
	mmConfig := &model.Config{}
	mmConfig.ServiceSettings.SiteURL = &siteURL

	t.Run("configured via KV-backed instance", func(t *testing.T) {
		instanceList := []string{"production"}
		instanceListJSON, _ := json.Marshal(instanceList)
		instanceConfigMap := map[string]InstanceConfiguration{
			"production": {
				GitlabURL:               "https://gitlab.example.com",
				GitlabOAuthClientID:     "instance-client-id",
				GitlabOAuthClientSecret: "instance-client-secret",
			},
		}
		instanceConfigJSON, _ := json.Marshal(instanceConfigMap)

		p := &Plugin{
			configuration: &configuration{
				DefaultInstanceName: "production",
				EncryptionKey:       "abcd",
			},
		}

		api := &plugintest.API{}
		api.On("KVGet", instanceConfigNameListKey).Return(instanceListJSON, nil)
		api.On("KVGet", instanceConfigMapKey).Return(instanceConfigJSON, nil)
		api.On("GetConfig").Return(mmConfig)
		api.On("GetBundlePath").Return("..", nil).Maybe()
		api.On("RegisterCommand", mock.Anything).Return(nil).Maybe()
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		assert.NoError(t, p.isConfigured())
	})

	t.Run("configured via legacy plugin settings", func(t *testing.T) {
		p := &Plugin{
			configuration: &configuration{
				GitlabURL:               "https://gitlab.example.com",
				GitlabOAuthClientID:     "legacy-client-id",
				GitlabOAuthClientSecret: "legacy-client-secret",
				EncryptionKey:           "abcd",
			},
		}

		api := &plugintest.API{}
		api.On("KVGet", instanceConfigNameListKey).Return(nil, nil)
		api.On("LogDebug", mock.Anything, mock.Anything, mock.Anything).Return(nil)
		api.On("GetConfig").Return(mmConfig)
		api.On("GetBundlePath").Return("..", nil).Maybe()
		api.On("RegisterCommand", mock.Anything).Return(nil).Maybe()
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		assert.NoError(t, p.isConfigured())
	})

	t.Run("configured via preregistered application", func(t *testing.T) {
		p := &Plugin{
			configuration: &configuration{
				GitlabURL:                   gitlab.Gitlabdotcom,
				UsePreregisteredApplication: true,
				EncryptionKey:               "abcd",
			},
		}

		api := &plugintest.API{}
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		assert.NoError(t, p.isConfigured())
	})

	t.Run("not configured when nothing is set", func(t *testing.T) {
		p := &Plugin{
			configuration: &configuration{EncryptionKey: "abcd"},
		}

		api := &plugintest.API{}
		api.On("KVGet", instanceConfigNameListKey).Return(nil, nil)
		api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything).Return(nil)
		api.On("GetConfig").Return(mmConfig)
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		assert.Error(t, p.isConfigured())
	})

	t.Run("not configured when encryption key is missing", func(t *testing.T) {
		p := &Plugin{
			configuration: &configuration{
				GitlabURL:               "https://gitlab.example.com",
				GitlabOAuthClientID:     "legacy-client-id",
				GitlabOAuthClientSecret: "legacy-client-secret",
			},
		}

		api := &plugintest.API{}
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		err := p.isConfigured()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "must have an encryption key")
	})

	t.Run("not configured when preregistered application used off gitlab.com", func(t *testing.T) {
		p := &Plugin{
			configuration: &configuration{
				GitlabURL:                   "https://my-company.gitlab.com",
				UsePreregisteredApplication: true,
				EncryptionKey:               "abcd",
			},
		}

		api := &plugintest.API{}
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		err := p.isConfigured()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "pre-registered application can only be used with official public GitLab")
	})
}

func TestRefreshTokenReturnsErrorWhenOAuthConfigFails(t *testing.T) {
	siteURL := "https://mattermost.example.com"
	mmConfig := &model.Config{}
	mmConfig.ServiceSettings.SiteURL = &siteURL

	p := &Plugin{
		configuration: &configuration{DefaultInstanceName: ""},
	}

	api := &plugintest.API{}
	api.On("KVGet", instanceConfigNameListKey).Return(nil, nil)
	api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything).Return(nil)
	api.On("GetConfig").Return(mmConfig)
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	userInfo := &gitlab.UserInfo{UserID: "test-user"}
	token := &oauth2.Token{
		AccessToken:  "old-access-token",
		RefreshToken: "refresh-token",
		Expiry:       time.Now().Add(-1 * time.Hour),
	}

	newToken, err := p.refreshToken(userInfo, &storedUserToken{Token: token}, nil, true)
	assert.Nil(t, newToken)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "unable to get OAuth config for token refresh")
}

// setupRevokedTokenTest stores user info and testGitlabToken as the user's
// current token, and returns that token alongside the plugin.
func setupRevokedTokenTest(t *testing.T) (*Plugin, *plugintest.API, *gitlab.UserInfo, *oauth2.Token) {
	t.Helper()
	const userID = "test-user"
	info := &gitlab.UserInfo{
		UserID:         userID,
		GitlabUsername: "gitlab-user",
		GitlabUserID:   42,
	}
	infoJSON, err := json.Marshal(info)
	require.NoError(t, err)

	var storedToken oauth2.Token
	require.NoError(t, json.Unmarshal([]byte(testGitlabToken), &storedToken))
	encryptedToken, err := encrypt([]byte(testEncryptionKey), testGitlabToken)
	require.NoError(t, err)

	p := &Plugin{configuration: &configuration{EncryptionKey: testEncryptionKey}, BotUserID: "bot-id"}

	api := &plugintest.API{}
	api.On("KVGet", userID+GitlabUserInfoKey).Return(infoJSON, nil).Maybe()
	api.On("KVGet", userID+GitlabUserTokenKey).Return([]byte(encryptedToken), nil).Maybe()
	api.On("KVGet", instanceConfigNameListKey).Return(nil, nil).Maybe()
	// pluginapi KV.Delete is implemented via KVSetWithOptions with a nil value.
	api.On("KVSetWithOptions", mock.AnythingOfType("string"), []byte(nil), mock.Anything).Return(true, nil).Maybe()
	api.On("KVSetWithOptions", "mutex_"+userID+ConnectMutexKey, mock.Anything, mock.Anything).Return(true, nil).Maybe()
	api.On("KVCompareAndDelete", "gitlab-user"+GitlabUsernameKey, []byte(userID)).Return(true, nil).Maybe()
	api.On("GetUser", userID).Return(nil, &model.AppError{Message: "not found"}).Maybe()
	api.On("PublishWebSocketEvent", WsEventDisconnect, mock.Anything, mock.Anything).Return().Maybe()
	api.On("LogDebug", mock.Anything, mock.Anything, mock.Anything).Maybe()
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	return p, api, info, &storedToken
}

func TestHandleRevokedTokenWithoutNotifyDisconnectsSilently(t *testing.T) {
	p, api, info, storedToken := setupRevokedTokenTest(t)

	p.handleRevokedToken(info, storedToken, false)

	// The revoke/disconnect still happens: stored user info and token are removed.
	api.AssertCalled(t, "KVSetWithOptions", info.UserID+GitlabUserInfoKey, []byte(nil), mock.Anything)
	api.AssertCalled(t, "KVSetWithOptions", info.UserID+GitlabUserTokenKey, []byte(nil), mock.Anything)

	// No DM/notification is sent when notifyOnRevoke is false.
	api.AssertNotCalled(t, "GetDirectChannel", mock.Anything, mock.Anything)
	api.AssertNotCalled(t, "CreatePost", mock.Anything)
}

func TestUserTokenHostBinding(t *testing.T) {
	const userID = "user-123"
	tok := &oauth2.Token{AccessToken: "secret-access-token"}

	t.Run("records issuing URL and rejects token when effective URL changes", func(t *testing.T) {
		p := &Plugin{
			configuration: &configuration{
				EncryptionKey:               testEncryptionKey,
				UsePreregisteredApplication: true,
				GitlabURL:                   "https://gitlab-old.example.com/",
			},
		}
		var savedBytes []byte
		api := &plugintest.API{}
		api.On("KVSetWithOptions", userID+GitlabUserTokenKey, mock.MatchedBy(func(b []byte) bool {
			savedBytes = b
			return true
		}), mock.Anything).Return(true, nil).Once()
		api.On("KVGet", userID+GitlabUserTokenKey).Return(func(string) []byte { return savedBytes }, nil)
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		require.NoError(t, p.storeGitlabUserToken(userID, tok, "https://gitlab-old.example.com/"))

		// Matching URL (ignoring trailing slash) succeeds.
		p.configuration.GitlabURL = "https://gitlab-old.example.com"
		got, apiErr := p.getGitlabUserTokenByMattermostID(userID)
		assert.Nil(t, apiErr)
		require.NotNil(t, got)
		assert.Equal(t, "secret-access-token", got.AccessToken)

		// Different host rejects without returning the token.
		p.configuration.GitlabURL = "https://gitlab-new.example.com"
		got, apiErr = p.getGitlabUserTokenByMattermostID(userID)
		assert.Nil(t, got)
		require.NotNil(t, apiErr)
		assert.Equal(t, APIErrorIDNotConnected, apiErr.ID)
		assert.Contains(t, apiErr.Message, "different GitLab URL")
	})

	t.Run("rejects legacy token without instance_url when migration state is locked", func(t *testing.T) {
		p := &Plugin{
			configuration: &configuration{
				EncryptionKey:               testEncryptionKey,
				UsePreregisteredApplication: true,
				GitlabURL:                   "https://gitlab-new.example.com",
			},
		}
		raw, err := json.Marshal(tok)
		require.NoError(t, err)
		encrypted, err := encrypt([]byte(testEncryptionKey), string(raw))
		require.NoError(t, err)

		api := &plugintest.API{}
		api.On("KVGet", userID+GitlabUserTokenKey).Return([]byte(encrypted), nil)
		api.On("KVGet", tokenHostBindingMigratedKey).Return([]byte(tokenHostBindingLocked), nil).Once()
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		got, apiErr := p.getGitlabUserTokenByMattermostID(userID)
		assert.Nil(t, got)
		require.NotNil(t, apiErr)
		assert.Equal(t, APIErrorIDNotConnected, apiErr.ID)
		assert.Contains(t, apiErr.Message, "needs to be updated to verify your GitLab URL")
		assert.NotContains(t, apiErr.Message, "different GitLab URL")
	})

	t.Run("allows unbound token while backfill is incomplete and triggers background retry", func(t *testing.T) {
		p := &Plugin{
			configuration: &configuration{
				EncryptionKey:               testEncryptionKey,
				UsePreregisteredApplication: true,
				GitlabURL:                   "https://gitlab.example.com",
			},
		}
		raw, err := json.Marshal(tok)
		require.NoError(t, err)
		encrypted, err := encrypt([]byte(testEncryptionKey), string(raw))
		require.NoError(t, err)

		retryDone := make(chan struct{})
		api := &plugintest.API{}
		api.On("KVGet", userID+GitlabUserTokenKey).Return([]byte(encrypted), nil)
		api.On("KVGet", tokenHostBindingMigratedKey).Return(nil, nil).Maybe()
		api.On("KVSetWithOptions", "mutex_gitlab-reencrypt-lock", mock.Anything, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Maybe()
		api.On("KVList", 0, 1000).Return(nil, &model.AppError{Message: "still down"}).Once()
		api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Run(func(mock.Arguments) {
			close(retryDone)
		}).Return().Once()
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		got, apiErr := p.getGitlabUserTokenByMattermostID(userID)
		assert.Nil(t, apiErr)
		require.NotNil(t, got)
		assert.Equal(t, "secret-access-token", got.AccessToken)
		select {
		case <-retryDone:
		case <-time.After(2 * time.Second):
			t.Fatal("expected background backfill retry")
		}
		require.Eventually(t, func() bool {
			return !p.migrationRetryInFlight.Load()
		}, 2*time.Second, 5*time.Millisecond)

		// Second read during cooldown must not start another KVList scan.
		got, apiErr = p.getGitlabUserTokenByMattermostID(userID)
		assert.Nil(t, apiErr)
		require.NotNil(t, got)
		api.AssertNumberOfCalls(t, "KVList", 1)
	})

	t.Run("lazily binds unbound token when backfill completed with no host change", func(t *testing.T) {
		p := &Plugin{
			configuration: &configuration{
				EncryptionKey:               testEncryptionKey,
				UsePreregisteredApplication: true,
				GitlabURL:                   "https://gitlab.example.com/",
			},
		}
		raw, err := json.Marshal(tok)
		require.NoError(t, err)
		encrypted, err := encrypt([]byte(testEncryptionKey), string(raw))
		require.NoError(t, err)

		var updatedBytes []byte
		api := &plugintest.API{}
		api.On("KVGet", userID+GitlabUserTokenKey).Return([]byte(encrypted), nil)
		api.On("KVGet", tokenHostBindingMigratedKey).Return([]byte(tokenHostBindingMigrated), nil).Once()
		api.On("KVCompareAndSet", userID+GitlabUserTokenKey, []byte(encrypted), mock.MatchedBy(func(b []byte) bool {
			updatedBytes = b
			return true
		})).Return(true, nil).Once()
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		stored, apiErr := p.getStoredGitlabUserTokenByMattermostID(userID, "https://gitlab.example.com/")
		assert.Nil(t, apiErr)
		require.NotNil(t, stored)
		assert.Equal(t, "secret-access-token", stored.AccessToken)
		assert.Equal(t, "https://gitlab.example.com", stored.InstanceURL)

		require.NotEmpty(t, updatedBytes)
		plain, decErr := decrypt([]byte(testEncryptionKey), string(updatedBytes))
		require.NoError(t, decErr)
		assert.Contains(t, plain, `"instance_url":"https://gitlab.example.com"`)
	})

	t.Run("allows unbound token when current URL is unknown", func(t *testing.T) {
		p := &Plugin{
			configuration: &configuration{
				EncryptionKey: testEncryptionKey,
			},
		}
		raw, err := json.Marshal(tok)
		require.NoError(t, err)
		encrypted, err := encrypt([]byte(testEncryptionKey), string(raw))
		require.NoError(t, err)

		api := &plugintest.API{}
		api.On("KVGet", userID+GitlabUserTokenKey).Return([]byte(encrypted), nil)
		api.On("KVGet", instanceConfigNameListKey).Return(nil, nil)
		api.On("LogDebug", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		got, apiErr := p.getGitlabUserTokenByMattermostID(userID)
		assert.Nil(t, apiErr)
		require.NotNil(t, got)
		assert.Equal(t, "secret-access-token", got.AccessToken)
	})
}

func TestEffectiveConfigRecoveryAfterRefreshFailure(t *testing.T) {
	oldEffective := &effectiveConfig{GitlabURL: "https://old.gitlab.example.com"}
	newListJSON, _ := json.Marshal([]string{"prod"})
	newMapJSON, _ := json.Marshal(map[string]InstanceConfiguration{
		"prod": {
			GitlabURL:               "https://new.gitlab.example.com",
			GitlabOAuthClientID:     strings.Repeat("a", 64),
			GitlabOAuthClientSecret: strings.Repeat("b", 64),
		},
	})

	p := &Plugin{
		configuration: &configuration{DefaultInstanceName: "prod"},
	}
	p.setEffective(oldEffective, nil, true)

	api := &plugintest.API{}
	// First refresh fails transiently.
	api.On("KVGet", instanceConfigNameListKey).Return(nil, &model.AppError{Message: "kv down"}).Once()
	api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
	api.On("LogError", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	err := p.refreshGitlabClient()
	require.Error(t, err)
	assert.True(t, p.effectiveDirty)

	// Store recovers: next getEffectiveConfig retries and updates the cache.
	api.On("KVGet", instanceConfigNameListKey).Return(newListJSON, nil).Once()
	api.On("KVGet", instanceConfigMapKey).Return(newMapJSON, nil).Once()

	eff, err := p.getEffectiveConfig(p.configuration)
	require.NoError(t, err)
	assert.Equal(t, "https://new.gitlab.example.com", eff.GitlabURL)
	assert.False(t, p.effectiveDirty)
	assert.Empty(t, p.getPermalinkReplacements("https://old.gitlab.example.com/group/repo/-/blob/main/file.go#L1"))
	assert.Len(t, p.getPermalinkReplacements("https://new.gitlab.example.com/group/repo/-/blob/main/file.go#L1"), 1)
}

func TestEffectiveConfigStaleRetryDoesNotOverwriteNewerResolution(t *testing.T) {
	oldListJSON, _ := json.Marshal([]string{"prod"})
	oldMapJSON, _ := json.Marshal(map[string]InstanceConfiguration{
		"prod": {
			GitlabURL:               "https://old.gitlab.example.com",
			GitlabOAuthClientID:     strings.Repeat("a", 64),
			GitlabOAuthClientSecret: strings.Repeat("b", 64),
		},
	})
	newEffective := &effectiveConfig{
		InstanceName: "prod",
		GitlabURL:    "https://new.gitlab.example.com",
		ClientID:     strings.Repeat("c", 64),
		ClientSecret: strings.Repeat("d", 64),
	}

	p := &Plugin{
		configuration: &configuration{DefaultInstanceName: "prod"},
	}
	p.setEffective(&effectiveConfig{GitlabURL: "https://old.gitlab.example.com"}, nil, true)
	p.markEffectiveDirty()

	enteredRead := make(chan struct{})
	releaseRead := make(chan struct{})

	api := &plugintest.API{}
	api.On("KVGet", instanceConfigNameListKey).Run(func(mock.Arguments) {
		close(enteredRead)
		<-releaseRead
	}).Return(oldListJSON, nil).Once()
	api.On("KVGet", instanceConfigMapKey).Return(oldMapJSON, nil).Once()
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	done := make(chan *effectiveConfig, 1)
	go func() {
		eff, err := p.getEffectiveConfig(p.configuration)
		assert.NoError(t, err)
		done <- eff
	}()

	<-enteredRead
	// Simulate a newer edit finishing while the stale retry is paused mid-lookup.
	p.setEffective(newEffective, nil, true)
	close(releaseRead)

	got := <-done
	assert.Equal(t, "https://new.gitlab.example.com", got.GitlabURL)
	assert.Equal(t, "https://new.gitlab.example.com", p.effective.GitlabURL)
	assert.False(t, p.effectiveDirty)
}

func TestUninstallInstanceReconcilesConcurrentDefault(t *testing.T) {
	initialListJSON, _ := json.Marshal([]string{"a", "b", "c"})
	afterConcurrentDeleteListJSON, _ := json.Marshal([]string{"c"})
	initialMapJSON, _ := json.Marshal(map[string]InstanceConfiguration{
		"a": {GitlabURL: "https://a.example.com"},
		"b": {GitlabURL: "https://b.example.com"},
		"c": {GitlabURL: "https://c.example.com"},
	})

	p := &Plugin{
		configuration: &configuration{DefaultInstanceName: "a"},
	}

	var savedDefaults []string
	api := &plugintest.API{}
	// Initial list read chooses "b" as replacement default.
	api.On("KVGet", instanceConfigNameListKey).Return(initialListJSON, nil).Once()
	api.On("KVGet", instanceConfigMapKey).Return(initialMapJSON, nil)
	api.On("KVSetWithOptions", instanceConfigMapKey, mock.Anything, mock.Anything).Return(true, nil)
	api.On("KVGet", instanceConfigNameListKey).Return(initialListJSON, nil).Once()
	api.On("KVSetWithOptions", instanceConfigNameListKey, mock.Anything, mock.Anything).Return(true, nil)
	// Post-removal reconciliation read sees "b" was also concurrently removed, leaving only "c".
	api.On("KVGet", instanceConfigNameListKey).Return(afterConcurrentDeleteListJSON, nil)
	api.On("KVGet", tokenHostBindingMigratedKey).Return([]byte(tokenHostBindingLocked), nil).Maybe()
	api.On("SavePluginConfig", mock.MatchedBy(func(m map[string]any) bool {
		if v, ok := m["defaultinstancename"].(string); ok {
			savedDefaults = append(savedDefaults, v)
		}
		return true
	})).Return(nil)
	api.On("RegisterCommand", mock.Anything).Return(nil).Maybe()
	api.On("GetBundlePath").Return("", nil).Maybe()
	api.On("PublishPluginClusterEvent", mock.Anything, mock.Anything).Return(nil).Maybe()
	api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
	api.On("LogError", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	changed, newDefault, err := p.uninstallInstance("a")
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, "c", newDefault)
	assert.Equal(t, []string{"b", "c"}, savedDefaults)
}

func TestGetEffectiveConfigReregistersCommandWhenRecoveringFromNil(t *testing.T) {
	listJSON, _ := json.Marshal([]string{"prod"})
	mapJSON, _ := json.Marshal(map[string]InstanceConfiguration{
		"prod": {
			GitlabURL:               "https://gitlab.example.com",
			GitlabOAuthClientID:     strings.Repeat("a", 64),
			GitlabOAuthClientSecret: strings.Repeat("b", 64),
		},
	})

	p := &Plugin{
		configuration: &configuration{DefaultInstanceName: "prod"},
	}
	// Cache previously resolved definitively as not configured, then marked dirty.
	p.setEffective(nil, nil, true)
	p.markEffectiveDirty()

	api := &plugintest.API{}
	api.On("KVGet", instanceConfigNameListKey).Return(listJSON, nil)
	api.On("KVGet", instanceConfigMapKey).Return(mapJSON, nil).Once()
	api.On("GetBundlePath").Return("..", nil).Once()
	api.On("RegisterCommand", mock.Anything).Return(nil).Once()
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	eff, err := p.getEffectiveConfig(p.configuration)
	require.NoError(t, err)
	assert.Equal(t, "https://gitlab.example.com", eff.GitlabURL)
	api.AssertNumberOfCalls(t, "RegisterCommand", 1)
}

func TestCreateHookUsesProvidedSnapshot(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	pinnedClient := mocks.NewMockGitlab(mockCtrl)
	switchedClient := mocks.NewMockGitlab(mockCtrl)

	p := &Plugin{
		configuration: &configuration{EncryptionKey: testEncryptionKey},
	}
	// Simulate the active plugin instance switching to B after namespace resolution happened on A.
	p.setEffective(&effectiveConfig{GitlabURL: "https://gitlab-b.example.com"}, switchedClient, true)

	rawToken := `{"access_token":"tok-a","token_type":"Bearer","expiry":"3022-10-23T15:14:43.623638795-05:00","instance_url":"https://gitlab-a.example.com"}`
	encryptedToken, err := encrypt([]byte(testEncryptionKey), rawToken)
	require.NoError(t, err)

	api := &plugintest.API{}
	api.On("KVGet", "user_id"+GitlabUserTokenKey).Return([]byte(encryptedToken), nil)
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	snapshotA := &effectiveSnapshot{
		client:      pinnedClient,
		effective:   &effectiveConfig{GitlabURL: "https://gitlab-a.example.com"},
		instanceURL: "https://gitlab-a.example.com",
	}

	pinnedClient.EXPECT().GetProject(gomock.Any(), gomock.Any(), gomock.Any(), "group", "project").Return(&gitLabAPI.Project{ID: 42}, nil).Times(1)
	pinnedClient.EXPECT().NewProjectHook(gomock.Any(), gomock.Any(), gomock.Any(), 42, gomock.Any()).Return(&gitlab.WebhookInfo{ID: 7}, nil).Times(1)

	hook, err := p.createHook(context.Background(), snapshotA, &gitlab.UserInfo{UserID: "user_id"}, "group", "project", &gitlab.AddWebhookOptions{})
	require.NoError(t, err)
	require.NotNil(t, hook)
	assert.Equal(t, 7, hook.ID)
}

func TestHandleRevokedTokenKeepsReplacedConnection(t *testing.T) {
	p, api, info, _ := setupRevokedTokenTest(t)
	revokedToken := &oauth2.Token{AccessToken: "token-replaced-by-a-reconnect"}

	p.handleRevokedToken(info, revokedToken, true)

	api.AssertNotCalled(t, "KVSetWithOptions", info.UserID+GitlabUserInfoKey, []byte(nil), mock.Anything)
	api.AssertNotCalled(t, "KVSetWithOptions", info.UserID+GitlabUserTokenKey, []byte(nil), mock.Anything)
	api.AssertNotCalled(t, "KVCompareAndDelete", mock.Anything, mock.Anything)
	api.AssertNotCalled(t, "GetDirectChannel", mock.Anything, mock.Anything)
}

func TestGetEffectiveSnapshotIncludesLegacyFallback(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	legacyClient := mocks.NewMockGitlab(mockCtrl)

	legacyEffective := &effectiveConfig{
		GitlabURL:    "https://legacy.gitlab.example.com/",
		ClientID:     strings.Repeat("a", 64),
		ClientSecret: strings.Repeat("b", 64),
	}

	p := &Plugin{
		configuration: &configuration{
			EncryptionKey:       testEncryptionKey,
			DefaultInstanceName: "missing-instance",
			GitlabURL:           "https://legacy.gitlab.example.com/",
		},
	}
	// When DefaultInstanceName points to a missing instance and legacy settings exist,
	// isDefinitive returns false, leaving resolved=false, dirty=false, client!=nil, effective!=nil.
	p.setEffective(legacyEffective, legacyClient, false)

	siteURL := "https://mattermost.example.com"
	mmConfig := &model.Config{}
	mmConfig.ServiceSettings.SiteURL = &siteURL

	mismatchedToken, err := encrypt([]byte(testEncryptionKey), `{"access_token":"tok-b","instance_url":"https://other.gitlab.example.com"}`)
	require.NoError(t, err)

	api := &plugintest.API{}
	api.On("GetConfig").Return(mmConfig).Maybe()
	api.On("KVGet", "user-b"+GitlabUserTokenKey).Return([]byte(mismatchedToken), nil).Once()
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	snapshot, err := p.getEffectiveSnapshot(p.configuration)
	require.NoError(t, err)
	require.NotNil(t, snapshot)
	assert.Equal(t, legacyClient, snapshot.client)
	assert.Equal(t, legacyEffective, snapshot.effective)
	assert.Equal(t, "https://legacy.gitlab.example.com", snapshot.instanceURL)

	oauthCfg, err := p.oauthConfigForSnapshot(snapshot)
	require.NoError(t, err)
	assert.Equal(t, legacyEffective.ClientID, oauthCfg.ClientID)
	assert.Equal(t, legacyEffective.ClientSecret, oauthCfg.ClientSecret)
	assert.Equal(t, "https://legacy.gitlab.example.com/oauth/token", oauthCfg.Endpoint.TokenURL)

	// Token bound to another host must be rejected against the legacy fallback snapshot.
	gotTok, apiErr := p.getStoredGitlabUserTokenByMattermostID("user-b", snapshot.instanceURL)
	assert.Nil(t, gotTok)
	require.NotNil(t, apiErr)
	assert.Contains(t, apiErr.Message, "different GitLab URL")
}

func TestGetEffectiveSnapshotRejectsRetainedClientWhenEffectiveNil(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	retainedClientA := mocks.NewMockGitlab(mockCtrl)

	p := &Plugin{
		configuration: &configuration{
			EncryptionKey:       testEncryptionKey,
			DefaultInstanceName: "missing-instance",
		},
	}
	// Retain client A, then simulate refreshGitlabClient hitting ErrNotConfigured for missing default.
	p.setEffective(&effectiveConfig{GitlabURL: "https://gitlab-a.example.com"}, retainedClientA, true)
	p.setEffective(nil, nil, false)

	api := &plugintest.API{}
	api.On("KVGet", instanceConfigNameListKey).Return(nil, nil).Once()
	api.On("LogDebug", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	snapshot, err := p.getEffectiveSnapshot(p.configuration)
	assert.Nil(t, snapshot)
	assert.ErrorIs(t, err, ErrNotConfigured)
}

func TestGetEffectiveSnapshotReturnsNotConfiguredIfEffectiveClearedConcurrently(t *testing.T) {
	listJSON, _ := json.Marshal([]string{"prod"})
	mapJSON, _ := json.Marshal(map[string]InstanceConfiguration{
		"prod": {
			GitlabURL:               "https://gitlab-a.example.com",
			GitlabOAuthClientID:     strings.Repeat("a", 64),
			GitlabOAuthClientSecret: strings.Repeat("b", 64),
		},
	})

	p := &Plugin{
		configuration: &configuration{
			DefaultInstanceName: "prod",
		},
	}
	// Force getEffectiveSnapshot past the fast path into getEffectiveConfig, then
	// clear effective via a concurrent update right after getEffectiveConfig finishes.
	p.markEffectiveDirty()

	api := &plugintest.API{}
	api.On("KVGet", instanceConfigNameListKey).Return(listJSON, nil).Once()
	api.On("KVGet", instanceConfigMapKey).Run(func(mock.Arguments) {
		p.setEffective(nil, nil, true)
	}).Return(mapJSON, nil).Once()
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	snapshot, err := p.getEffectiveSnapshot(p.configuration)
	assert.Nil(t, snapshot)
	assert.ErrorIs(t, err, ErrNotConfigured)
}

func TestEnsureTokenHostBindingMigrated(t *testing.T) {
	mockMigrationMutex := func(api *plugintest.API) {
		api.On("KVSetWithOptions", "mutex_gitlab-reencrypt-lock", mock.MatchedBy(func(b []byte) bool {
			return b != nil
		}), mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Maybe()
		api.On("KVSetWithOptions", "mutex_gitlab-reencrypt-lock", mock.MatchedBy(func(b []byte) bool {
			return b == nil
		}), mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Maybe()
	}

	encryptRaw := func(t *testing.T, key, raw string) []byte {
		t.Helper()
		enc, err := encrypt([]byte(key), raw)
		require.NoError(t, err)
		return []byte(enc)
	}

	t.Run("binds unbound tokens, preserves bound tokens and extra fields, skips KVList after sentinel set", func(t *testing.T) {
		unboundKey := "user-unbound" + GitlabUserTokenKey
		boundKey := "user-bound" + GitlabUserTokenKey
		corruptKey := "user-corrupt" + GitlabUserTokenKey
		otherKey := "some_unrelated_key"

		unboundBytes := encryptRaw(t, testEncryptionKey, `{"access_token":"tok-1","token_type":"Bearer","extra_field":"keep-me"}`)
		boundBytes := encryptRaw(t, testEncryptionKey, `{"access_token":"tok-2","instance_url":"https://other.example.com"}`)
		corruptBytes := []byte("not-valid-ciphertext")

		var updatedUnbound []byte
		var sentinelSet bool

		api := &plugintest.API{}
		mockMigrationMutex(api)
		api.On("KVGet", tokenHostBindingMigratedKey).Return(func(string) []byte {
			if sentinelSet {
				return []byte("1")
			}
			return nil
		}, nil)
		api.On("KVList", 0, 1000).Return([]string{otherKey, unboundKey, boundKey, corruptKey}, nil).Once()
		api.On("KVGet", unboundKey).Return(unboundBytes, nil).Once()
		api.On("KVGet", boundKey).Return(boundBytes, nil).Once()
		api.On("KVGet", corruptKey).Return(corruptBytes, nil).Once()
		api.On("KVCompareAndSet", unboundKey, unboundBytes, mock.MatchedBy(func(b []byte) bool {
			updatedUnbound = b
			return true
		})).Return(true, nil).Once()
		api.On("KVSet", tokenHostBindingMigratedKey, []byte("1")).Run(func(mock.Arguments) {
			sentinelSet = true
		}).Return(nil).Once()
		api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return().Once()

		p := &Plugin{
			configuration: &configuration{
				EncryptionKey:               testEncryptionKey,
				UsePreregisteredApplication: true,
				GitlabURL:                   "https://gitlab.example.com/",
			},
		}
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		require.NoError(t, p.ensureTokenHostBindingMigrated("", false))
		assert.True(t, sentinelSet)

		plain, err := decrypt([]byte(testEncryptionKey), string(updatedUnbound))
		require.NoError(t, err)
		var decoded map[string]any
		require.NoError(t, json.Unmarshal([]byte(plain), &decoded))
		assert.Equal(t, "https://gitlab.example.com", decoded["instance_url"])
		assert.Equal(t, "tok-1", decoded["access_token"])
		assert.Equal(t, "keep-me", decoded["extra_field"])

		api.AssertNotCalled(t, "KVCompareAndSet", boundKey, mock.Anything, mock.Anything)
		api.AssertNotCalled(t, "KVCompareAndSet", corruptKey, mock.Anything, mock.Anything)

		// Second call hits sentinel fast-path without listing keys again.
		require.NoError(t, p.ensureTokenHostBindingMigrated("", false))
		api.AssertNumberOfCalls(t, "KVList", 1)
	})

	t.Run("paginates past full page of non-token keys", func(t *testing.T) {
		page0 := make([]string, 1000)
		for i := range page0 {
			page0[i] = fmt.Sprintf("non_token_%d", i)
		}
		tokenKey := "user-page1" + GitlabUserTokenKey
		tokenBytes := encryptRaw(t, testEncryptionKey, `{"access_token":"tok-p1"}`)

		api := &plugintest.API{}
		mockMigrationMutex(api)
		api.On("KVGet", tokenHostBindingMigratedKey).Return(nil, nil)
		api.On("KVList", 0, 1000).Return(page0, nil).Once()
		api.On("KVList", 1, 1000).Return([]string{tokenKey}, nil).Once()
		api.On("KVGet", tokenKey).Return(tokenBytes, nil).Once()
		api.On("KVCompareAndSet", tokenKey, tokenBytes, mock.Anything).Return(true, nil).Once()
		api.On("KVSet", tokenHostBindingMigratedKey, []byte("1")).Return(nil).Once()

		p := &Plugin{
			configuration: &configuration{
				EncryptionKey:               testEncryptionKey,
				UsePreregisteredApplication: true,
				GitlabURL:                   "https://gitlab.example.com",
			},
		}
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		require.NoError(t, p.ensureTokenHostBindingMigrated("", false))
		api.AssertCalled(t, "KVList", 0, 1000)
		api.AssertCalled(t, "KVList", 1, 1000)
	})

	t.Run("retries CAS conflict and does not clobber concurrent reconnect", func(t *testing.T) {
		tokenKey := "user-race" + GitlabUserTokenKey
		oldBytes := encryptRaw(t, testEncryptionKey, `{"access_token":"old-tok"}`)
		reconnectedBytes := encryptRaw(t, testEncryptionKey, `{"access_token":"new-tok","instance_url":"https://reconnected.example.com"}`)

		api := &plugintest.API{}
		mockMigrationMutex(api)
		api.On("KVGet", tokenHostBindingMigratedKey).Return(nil, nil)
		api.On("KVList", 0, 1000).Return([]string{tokenKey}, nil).Once()
		api.On("KVGet", tokenKey).Return(oldBytes, nil).Once()
		api.On("KVCompareAndSet", tokenKey, oldBytes, mock.Anything).Return(false, nil).Once()
		api.On("KVGet", tokenKey).Return(reconnectedBytes, nil).Once()
		api.On("KVSet", tokenHostBindingMigratedKey, []byte("1")).Return(nil).Once()

		p := &Plugin{
			configuration: &configuration{
				EncryptionKey:               testEncryptionKey,
				UsePreregisteredApplication: true,
				GitlabURL:                   "https://gitlab.example.com",
			},
		}
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		require.NoError(t, p.ensureTokenHostBindingMigrated("", false))
		api.AssertNumberOfCalls(t, "KVCompareAndSet", 1)
	})

	t.Run("leaves sentinel unset on transient KVList error", func(t *testing.T) {
		api := &plugintest.API{}
		mockMigrationMutex(api)
		api.On("KVGet", tokenHostBindingMigratedKey).Return(nil, nil)
		api.On("KVList", 0, 1000).Return(nil, &model.AppError{Message: "kv unavailable"}).Once()

		p := &Plugin{
			configuration: &configuration{
				EncryptionKey:               testEncryptionKey,
				UsePreregisteredApplication: true,
				GitlabURL:                   "https://gitlab.example.com",
			},
		}
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		err := p.ensureTokenHostBindingMigrated("", false)
		require.Error(t, err)
		api.AssertNotCalled(t, "KVSet", tokenHostBindingMigratedKey, mock.Anything)
	})

	t.Run("leaves sentinel unset on transient KVGet error for a user token", func(t *testing.T) {
		tokenKey := "user-err" + GitlabUserTokenKey

		api := &plugintest.API{}
		mockMigrationMutex(api)
		api.On("KVGet", tokenHostBindingMigratedKey).Return(nil, nil)
		api.On("KVList", 0, 1000).Return([]string{tokenKey}, nil).Once()
		api.On("KVGet", tokenKey).Return(nil, &model.AppError{Message: "read failed"}).Once()

		p := &Plugin{
			configuration: &configuration{
				EncryptionKey:               testEncryptionKey,
				UsePreregisteredApplication: true,
				GitlabURL:                   "https://gitlab.example.com",
			},
		}
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		err := p.ensureTokenHostBindingMigrated("", false)
		require.Error(t, err)
		api.AssertNotCalled(t, "KVSet", tokenHostBindingMigratedKey, mock.Anything)
	})

	t.Run("sets sentinel when not configured and no tokens exist", func(t *testing.T) {
		api := &plugintest.API{}
		mockMigrationMutex(api)
		api.On("KVGet", tokenHostBindingMigratedKey).Return(nil, nil)
		api.On("KVList", 0, 1000).Return([]string{}, nil).Once()
		api.On("KVSet", tokenHostBindingMigratedKey, []byte("1")).Return(nil).Once()

		p := &Plugin{
			configuration: &configuration{EncryptionKey: testEncryptionKey},
		}
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		require.NoError(t, p.ensureTokenHostBindingMigrated("", false))
		api.AssertCalled(t, "KVSet", tokenHostBindingMigratedKey, []byte("1"))
	})

	t.Run("does not set sentinel when not configured and tokens exist", func(t *testing.T) {
		tokenKey := "user-1" + GitlabUserTokenKey

		api := &plugintest.API{}
		mockMigrationMutex(api)
		api.On("KVGet", tokenHostBindingMigratedKey).Return(nil, nil)
		api.On("KVList", 0, 1000).Return([]string{tokenKey}, nil).Once()
		api.On("KVGet", instanceConfigNameListKey).Return(nil, nil).Once()

		p := &Plugin{
			configuration: &configuration{EncryptionKey: testEncryptionKey},
		}
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		err := p.ensureTokenHostBindingMigrated("", false)
		require.Error(t, err)
		api.AssertNotCalled(t, "KVSet", tokenHostBindingMigratedKey, mock.Anything)
	})

	t.Run("re-encrypts unrotated token with current EncryptionKey under shared rotation lock", func(t *testing.T) {
		prevKey := strings.Repeat("p", 32)
		tokenKey := "user-prev" + GitlabUserTokenKey
		prevBytes := encryptRaw(t, prevKey, `{"access_token":"tok-prev"}`)

		var updatedBytes []byte
		api := &plugintest.API{}
		mockMigrationMutex(api)
		api.On("KVGet", tokenHostBindingMigratedKey).Return(nil, nil)
		api.On("KVList", 0, 1000).Return([]string{tokenKey}, nil).Once()
		api.On("KVGet", tokenKey).Return(prevBytes, nil).Once()
		api.On("KVCompareAndSet", tokenKey, prevBytes, mock.MatchedBy(func(b []byte) bool {
			updatedBytes = b
			return true
		})).Return(true, nil).Once()
		api.On("KVSet", tokenHostBindingMigratedKey, []byte("1")).Return(nil).Once()

		p := &Plugin{
			configuration: &configuration{
				EncryptionKey:               testEncryptionKey,
				PreviousEncryptionKey:       prevKey,
				UsePreregisteredApplication: true,
				GitlabURL:                   "https://gitlab.example.com",
			},
		}
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		require.NoError(t, p.ensureTokenHostBindingMigrated("", false))

		// Must be encrypted with current testEncryptionKey so it cannot be stranded when PreviousEncryptionKey is cleared.
		plain, err := decrypt([]byte(testEncryptionKey), string(updatedBytes))
		require.NoError(t, err)
		assert.Contains(t, plain, `"instance_url":"https://gitlab.example.com"`)
		_, err = decrypt([]byte(prevKey), string(updatedBytes))
		assert.Error(t, err)
		api.AssertCalled(t, "KVSetWithOptions", "mutex_gitlab-reencrypt-lock", mock.Anything, mock.AnythingOfType("model.PluginKVSetOptions"))
	})
}

func TestUpdateInstanceMigratesUnboundTokensBeforeURLChange(t *testing.T) {
	const userID = "user-upgrade"
	tokenKey := userID + GitlabUserTokenKey
	validID := strings.Repeat("a", 64)
	validSecret := strings.Repeat("b", 64)
	newSecret := strings.Repeat("d", 64)

	listJSON, _ := json.Marshal([]string{"prod"})
	oldMapJSON, _ := json.Marshal(map[string]InstanceConfiguration{
		"prod": {
			GitlabURL:               "https://gitlab-a.example.com/",
			GitlabOAuthClientID:     validID,
			GitlabOAuthClientSecret: validSecret,
		},
	})

	enc, err := encrypt([]byte(testEncryptionKey), `{"access_token":"tok-a"}`)
	require.NoError(t, err)
	storedBytes := []byte(enc)
	currentMapJSON := oldMapJSON
	var sentinelState string

	api := &plugintest.API{}
	api.On("KVSetWithOptions", "mutex_gitlab-reencrypt-lock", mock.Anything, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Maybe()
	api.On("KVGet", instanceConfigNameListKey).Return(listJSON, nil)
	api.On("KVGet", instanceConfigMapKey).Return(func(string) []byte { return currentMapJSON }, nil)
	api.On("KVGet", tokenHostBindingMigratedKey).Return(func(string) []byte {
		if sentinelState == "" {
			return nil
		}
		return []byte(sentinelState)
	}, nil)
	api.On("KVList", 0, 1000).Return([]string{tokenKey}, nil).Once()
	api.On("KVGet", tokenKey).Return(func(string) []byte { return storedBytes }, nil)
	api.On("KVCompareAndSet", tokenKey, mock.Anything, mock.MatchedBy(func(b []byte) bool {
		storedBytes = b
		return true
	})).Return(true, nil).Once()
	api.On("KVSet", tokenHostBindingMigratedKey, []byte(tokenHostBindingLocked)).Run(func(mock.Arguments) {
		sentinelState = tokenHostBindingLocked
	}).Return(nil).Once()
	api.On("KVSetWithOptions", instanceConfigMapKey, mock.MatchedBy(func(b []byte) bool {
		currentMapJSON = b
		return true
	}), mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("GetBundlePath").Return("..", nil).Maybe()
	api.On("RegisterCommand", mock.Anything).Return(nil).Maybe()
	api.On("PublishPluginClusterEvent", mock.Anything, mock.Anything).Return(nil).Maybe()
	api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
	api.On("LogError", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()

	p := &Plugin{
		configuration: &configuration{
			EncryptionKey:       testEncryptionKey,
			DefaultInstanceName: "prod",
		},
	}
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	err = p.updateInstance("prod", &InstanceConfiguration{
		GitlabURL:               "https://gitlab-b.example.com",
		GitlabOAuthClientID:     validID,
		GitlabOAuthClientSecret: newSecret,
	})
	require.NoError(t, err)
	assert.Equal(t, tokenHostBindingLocked, sentinelState)

	// Token must now be bound to A, so it succeeds for A and is rejected for B.
	tokA, apiErr := p.getStoredGitlabUserTokenByMattermostID(userID, "https://gitlab-a.example.com")
	assert.Nil(t, apiErr)
	require.NotNil(t, tokA)
	assert.Equal(t, "https://gitlab-a.example.com", tokA.InstanceURL)

	tokB, apiErr := p.getStoredGitlabUserTokenByMattermostID(userID, "https://gitlab-b.example.com")
	assert.Nil(t, tokB)
	require.NotNil(t, apiErr)
	assert.Contains(t, apiErr.Message, "different GitLab URL")
}

func TestUpdateInstanceLocksSentinelWhenAlreadyMigrated(t *testing.T) {
	validID := strings.Repeat("a", 64)
	validSecret := strings.Repeat("b", 64)
	newSecret := strings.Repeat("d", 64)

	listJSON, _ := json.Marshal([]string{"prod"})
	oldMapJSON, _ := json.Marshal(map[string]InstanceConfiguration{
		"prod": {
			GitlabURL:               "https://gitlab-a.example.com/",
			GitlabOAuthClientID:     validID,
			GitlabOAuthClientSecret: validSecret,
		},
	})

	sentinelState := tokenHostBindingMigrated
	api := &plugintest.API{}
	api.On("KVGet", instanceConfigNameListKey).Return(listJSON, nil)
	api.On("KVGet", instanceConfigMapKey).Return(oldMapJSON, nil)
	api.On("KVGet", tokenHostBindingMigratedKey).Return(func(string) []byte {
		return []byte(sentinelState)
	}, nil)
	api.On("KVSet", tokenHostBindingMigratedKey, []byte(tokenHostBindingLocked)).Run(func(mock.Arguments) {
		sentinelState = tokenHostBindingLocked
	}).Return(nil).Once()
	api.On("KVSetWithOptions", instanceConfigMapKey, mock.Anything, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("GetBundlePath").Return("..", nil).Maybe()
	api.On("RegisterCommand", mock.Anything).Return(nil).Maybe()
	api.On("PublishPluginClusterEvent", mock.Anything, mock.Anything).Return(nil).Maybe()
	api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
	api.On("LogError", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()

	p := &Plugin{
		configuration: &configuration{
			EncryptionKey:       testEncryptionKey,
			DefaultInstanceName: "prod",
		},
	}
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	require.NoError(t, p.updateInstance("prod", &InstanceConfiguration{
		GitlabURL:               "https://gitlab-b.example.com",
		GitlabOAuthClientID:     validID,
		GitlabOAuthClientSecret: newSecret,
	}))
	assert.Equal(t, tokenHostBindingLocked, sentinelState)
	api.AssertNotCalled(t, "KVList", mock.Anything, mock.Anything)
}

func TestInstallInstanceMigratesUnboundLegacyTokensBeforeFirstInstall(t *testing.T) {
	const userID = "user-legacy"
	tokenKey := userID + GitlabUserTokenKey

	enc, err := encrypt([]byte(testEncryptionKey), `{"access_token":"tok-a"}`)
	require.NoError(t, err)
	storedBytes := []byte(enc)
	var sentinelState string

	api := &plugintest.API{}
	api.On("KVSetWithOptions", "mutex_gitlab-reencrypt-lock", mock.Anything, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Maybe()
	api.On("KVGet", tokenHostBindingMigratedKey).Return(func(string) []byte {
		if sentinelState == "" {
			return nil
		}
		return []byte(sentinelState)
	}, nil)
	api.On("KVGet", instanceConfigNameListKey).Return(nil, nil)
	api.On("KVGet", instanceConfigMapKey).Return(nil, nil)
	api.On("KVList", 0, 1000).Return([]string{tokenKey}, nil).Once()
	api.On("KVGet", tokenKey).Return(func(string) []byte { return storedBytes }, nil)
	api.On("KVCompareAndSet", tokenKey, mock.Anything, mock.MatchedBy(func(b []byte) bool {
		storedBytes = b
		return true
	})).Return(true, nil).Once()
	api.On("KVSet", tokenHostBindingMigratedKey, []byte(tokenHostBindingLocked)).Run(func(mock.Arguments) {
		sentinelState = tokenHostBindingLocked
	}).Return(nil).Once()
	api.On("KVSetWithOptions", instanceConfigMapKey, mock.Anything, mock.Anything).Return(true, nil).Once()
	api.On("KVSetWithOptions", instanceConfigNameListKey, mock.Anything, mock.Anything).Return(true, nil).Once()
	api.On("SavePluginConfig", mock.Anything).Return(nil).Once()
	api.On("GetBundlePath").Return("..", nil).Maybe()
	api.On("RegisterCommand", mock.Anything).Return(nil).Maybe()
	api.On("PublishPluginClusterEvent", mock.Anything, mock.Anything).Return(nil).Maybe()
	api.On("LogDebug", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
	api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
	api.On("LogError", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()

	p := &Plugin{
		configuration: &configuration{
			EncryptionKey:           testEncryptionKey,
			GitlabURL:               "https://gitlab-a.example.com/",
			GitlabOAuthClientID:     strings.Repeat("a", 64),
			GitlabOAuthClientSecret: strings.Repeat("b", 64),
		},
	}
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	require.NoError(t, p.installInstance("prod", &InstanceConfiguration{
		GitlabURL:               "https://gitlab-b.example.com",
		GitlabOAuthClientID:     strings.Repeat("c", 64),
		GitlabOAuthClientSecret: strings.Repeat("d", 64),
	}))
	assert.Equal(t, tokenHostBindingLocked, sentinelState)

	tokA, apiErr := p.getStoredGitlabUserTokenByMattermostID(userID, "https://gitlab-a.example.com")
	assert.Nil(t, apiErr)
	require.NotNil(t, tokA)
	assert.Equal(t, "https://gitlab-a.example.com", tokA.InstanceURL)
}

func TestOnConfigurationChangeMigratesUnboundTokensBeforeLegacyURLChange(t *testing.T) {
	const userID = "user-settings"
	tokenKey := userID + GitlabUserTokenKey

	enc, err := encrypt([]byte(testEncryptionKey), `{"access_token":"tok-a"}`)
	require.NoError(t, err)
	storedBytes := []byte(enc)
	var sentinelState string

	newCfg := map[string]any{
		"gitlaburl":               "https://gitlab-b.example.com",
		"gitlaboauthclientid":     strings.Repeat("c", 64),
		"gitlaboauthclientsecret": strings.Repeat("d", 64),
		"encryptionkey":           testEncryptionKey,
	}

	siteURL := "https://mattermost.example.com"
	mmConfig := &model.Config{}
	mmConfig.ServiceSettings.SiteURL = &siteURL

	api := &plugintest.API{}
	api.On("LoadPluginConfiguration", mock.AnythingOfType("*main.configuration")).Run(func(args mock.Arguments) {
		cfg := args.Get(0).(*configuration)
		cfg.GitlabURL = newCfg["gitlaburl"].(string)
		cfg.GitlabOAuthClientID = newCfg["gitlaboauthclientid"].(string)
		cfg.GitlabOAuthClientSecret = newCfg["gitlaboauthclientsecret"].(string)
		cfg.EncryptionKey = newCfg["encryptionkey"].(string)
	}).Return(nil)
	api.On("GetConfig").Return(mmConfig).Maybe()
	api.On("KVSetWithOptions", "mutex_gitlab-reencrypt-lock", mock.Anything, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Maybe()
	api.On("KVGet", tokenHostBindingMigratedKey).Return(func(string) []byte {
		if sentinelState == "" {
			return nil
		}
		return []byte(sentinelState)
	}, nil)
	api.On("KVGet", instanceConfigNameListKey).Return(nil, nil).Maybe()
	api.On("KVList", 0, 1000).Return([]string{tokenKey}, nil).Once()
	api.On("KVGet", tokenKey).Return(func(string) []byte { return storedBytes }, nil)
	api.On("KVCompareAndSet", tokenKey, mock.Anything, mock.MatchedBy(func(b []byte) bool {
		storedBytes = b
		return true
	})).Return(true, nil).Once()
	api.On("KVSet", tokenHostBindingMigratedKey, []byte(tokenHostBindingLocked)).Run(func(mock.Arguments) {
		sentinelState = tokenHostBindingLocked
	}).Return(nil).Once()
	api.On("GetBundlePath").Return("..", nil).Maybe()
	api.On("RegisterCommand", mock.Anything).Return(nil).Maybe()
	api.On("LogDebug", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()

	p := &Plugin{
		configuration: &configuration{
			EncryptionKey:           testEncryptionKey,
			GitlabURL:               "https://gitlab-a.example.com/",
			GitlabOAuthClientID:     strings.Repeat("a", 64),
			GitlabOAuthClientSecret: strings.Repeat("b", 64),
		},
	}
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	require.NoError(t, p.OnConfigurationChange())
	assert.Equal(t, tokenHostBindingLocked, sentinelState)
	assert.Equal(t, "https://gitlab-b.example.com", p.getConfiguration().GitlabURL)

	tokA, apiErr := p.getStoredGitlabUserTokenByMattermostID(userID, "https://gitlab-a.example.com")
	assert.Nil(t, apiErr)
	require.NotNil(t, tokA)
	assert.Equal(t, "https://gitlab-a.example.com", tokA.InstanceURL)
}

func TestRepairDanglingDefaultWithExistingTokens(t *testing.T) {
	const userID = "user-dangling"
	tokenKey := userID + GitlabUserTokenKey
	listJSON, _ := json.Marshal([]string{"good"})
	mapJSON, _ := json.Marshal(map[string]InstanceConfiguration{
		"good": {
			GitlabURL:               "https://good.gitlab.example.com",
			GitlabOAuthClientID:     strings.Repeat("a", 64),
			GitlabOAuthClientSecret: strings.Repeat("b", 64),
		},
	})
	enc, err := encrypt([]byte(testEncryptionKey), `{"access_token":"tok-old"}`)
	require.NoError(t, err)
	storedBytes := []byte(enc)

	t.Run("setDefaultInstance succeeds and locks unknown-origin tokens", func(t *testing.T) {
		var sentinelState string
		var savedDefault string

		api := &plugintest.API{}
		api.On("KVSetWithOptions", "mutex_gitlab-reencrypt-lock", mock.Anything, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Maybe()
		api.On("KVGet", instanceConfigNameListKey).Return(listJSON, nil)
		api.On("KVGet", instanceConfigMapKey).Return(mapJSON, nil)
		api.On("KVGet", tokenHostBindingMigratedKey).Return(func(string) []byte {
			if sentinelState == "" {
				return nil
			}
			return []byte(sentinelState)
		}, nil)
		api.On("KVList", 0, 1000).Return([]string{tokenKey}, nil).Once()
		api.On("KVGet", tokenKey).Return(storedBytes, nil)
		api.On("KVSet", tokenHostBindingMigratedKey, []byte(tokenHostBindingLocked)).Run(func(mock.Arguments) {
			sentinelState = tokenHostBindingLocked
		}).Return(nil).Once()
		api.On("SavePluginConfig", mock.MatchedBy(func(m map[string]any) bool {
			savedDefault, _ = m["defaultinstancename"].(string)
			return true
		})).Return(nil).Once()
		api.On("LogDebug", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
		api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return().Maybe()

		p := &Plugin{
			configuration: &configuration{
				EncryptionKey:       testEncryptionKey,
				DefaultInstanceName: "missing",
			},
		}
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		require.NoError(t, p.setDefaultInstance("good"))
		assert.Equal(t, "good", savedDefault)
		assert.Equal(t, tokenHostBindingLocked, sentinelState)
		api.AssertNotCalled(t, "KVCompareAndSet", mock.Anything, mock.Anything, mock.Anything)

		got, apiErr := p.getStoredGitlabUserTokenByMattermostID(userID, "https://good.gitlab.example.com")
		assert.Nil(t, got)
		require.NotNil(t, apiErr)
		assert.Contains(t, apiErr.Message, "needs to be updated to verify your GitLab URL")
	})

	t.Run("OnConfigurationChange succeeds and locks unknown-origin tokens", func(t *testing.T) {
		var sentinelState string
		siteURL := "https://mattermost.example.com"
		mmConfig := &model.Config{}
		mmConfig.ServiceSettings.SiteURL = &siteURL

		api := &plugintest.API{}
		api.On("LoadPluginConfiguration", mock.AnythingOfType("*main.configuration")).Run(func(args mock.Arguments) {
			cfg := args.Get(0).(*configuration)
			cfg.EncryptionKey = testEncryptionKey
			cfg.DefaultInstanceName = "good"
		}).Return(nil)
		api.On("GetConfig").Return(mmConfig).Maybe()
		api.On("KVSetWithOptions", "mutex_gitlab-reencrypt-lock", mock.Anything, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Maybe()
		api.On("KVGet", instanceConfigNameListKey).Return(listJSON, nil)
		api.On("KVGet", instanceConfigMapKey).Return(mapJSON, nil)
		api.On("KVGet", tokenHostBindingMigratedKey).Return(func(string) []byte {
			if sentinelState == "" {
				return nil
			}
			return []byte(sentinelState)
		}, nil)
		api.On("KVList", 0, 1000).Return([]string{tokenKey}, nil).Once()
		api.On("KVGet", tokenKey).Return(storedBytes, nil)
		api.On("KVSet", tokenHostBindingMigratedKey, []byte(tokenHostBindingLocked)).Run(func(mock.Arguments) {
			sentinelState = tokenHostBindingLocked
		}).Return(nil).Once()
		api.On("GetBundlePath").Return("..", nil).Maybe()
		api.On("RegisterCommand", mock.Anything).Return(nil).Maybe()
		api.On("LogDebug", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
		api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return().Maybe()

		p := &Plugin{
			configuration: &configuration{
				EncryptionKey:       testEncryptionKey,
				DefaultInstanceName: "missing",
			},
		}
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		require.NoError(t, p.OnConfigurationChange())
		assert.Equal(t, "good", p.getConfiguration().DefaultInstanceName)
		assert.Equal(t, tokenHostBindingLocked, sentinelState)
		api.AssertNotCalled(t, "KVCompareAndSet", mock.Anything, mock.Anything, mock.Anything)

		got, apiErr := p.getStoredGitlabUserTokenByMattermostID(userID, "https://good.gitlab.example.com")
		assert.Nil(t, got)
		require.NotNil(t, apiErr)
		assert.Contains(t, apiErr.Message, "needs to be updated to verify your GitLab URL")
	})
}
