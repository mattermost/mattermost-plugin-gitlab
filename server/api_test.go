// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mattermost/mattermost-plugin-gitlab/server/gitlab"
	mocks "github.com/mattermost/mattermost-plugin-gitlab/server/gitlab/mocks"
)

func TestCheckConfigured(t *testing.T) {
	nextHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	t.Run("passes with a KV-only instance", func(t *testing.T) {
		instanceList := []string{"production"}
		instanceConfig := map[string]InstanceConfiguration{
			"production": {
				GitlabURL:               "https://gitlab.example.com",
				GitlabOAuthClientID:     "client-id",
				GitlabOAuthClientSecret: "client-secret",
			},
		}
		instanceListJSON, _ := json.Marshal(instanceList)
		instanceConfigJSON, _ := json.Marshal(instanceConfig)

		p := &Plugin{configuration: &configuration{
			DefaultInstanceName: "production",
			EncryptionKey:       "abcd",
		}}

		api := &plugintest.API{}
		api.On("KVGet", instanceConfigNameListKey).Return(instanceListJSON, nil)
		api.On("KVGet", instanceConfigMapKey).Return(instanceConfigJSON, nil)
		api.On("GetBundlePath").Return("..", nil).Maybe()
		api.On("RegisterCommand", mock.Anything).Return(nil).Maybe()
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/whatever", nil)
		p.checkConfigured(nextHandler).ServeHTTP(w, r)

		assert.Equal(t, http.StatusOK, w.Result().StatusCode)
	})

	t.Run("returns 501 when nothing is configured", func(t *testing.T) {
		p := &Plugin{configuration: &configuration{EncryptionKey: "abcd"}}

		api := &plugintest.API{}
		api.On("KVGet", instanceConfigNameListKey).Return(nil, nil)
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/whatever", nil)
		p.checkConfigured(nextHandler).ServeHTTP(w, r)

		assert.Equal(t, http.StatusNotImplemented, w.Result().StatusCode)
	})
}

func TestGetConnectedIncludesLeftSidebarSetting(t *testing.T) {
	for _, testCase := range []struct {
		description       string
		enableLeftSidebar bool
		expected          bool
	}{
		{
			description:       "enabled",
			enableLeftSidebar: true,
			expected:          true,
		},
		{
			description:       "disabled",
			enableLeftSidebar: false,
			expected:          false,
		},
	} {
		t.Run(testCase.description, func(t *testing.T) {
			config := configuration{
				GitlabURL:               "https://gitlab.example.com",
				GitlabOAuthClientID:     "client-id",
				GitlabOAuthClientSecret: "client-secret",
				EncryptionKey:           "aaaaaaaaaaaaaaaa",
				EnableLeftSidebar:       testCase.enableLeftSidebar,
			}

			plugin := Plugin{configuration: &config}
			plugin.initializeAPI()

			mockAPI := &plugintest.API{}
			plugin.SetAPI(mockAPI)
			plugin.client = pluginapi.NewClient(plugin.API, plugin.Driver)

			mockAPI.On("KVGet", instanceConfigNameListKey).Return(nil, nil)
			mockAPI.On("LogDebug", mock.Anything, mock.Anything, mock.Anything).Return(nil)
			mockAPI.On("KVGet", "user_id"+GitlabUserInfoKey).Return(nil, nil)
			mockAPI.On("KVGet", "user_id"+GitlabMigrationTokenKey).Return(nil, nil)
			mockAPI.On("GetBundlePath").Return("..", nil).Maybe()
			mockAPI.On("RegisterCommand", mock.Anything).Return(nil).Maybe()

			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/api/v1/connected?reminder=false", nil)
			r.Header.Set("Mattermost-User-ID", "user_id")

			plugin.ServeHTTP(nil, w, r)

			result := w.Result()
			defer func() { _ = result.Body.Close() }()
			require.Equal(t, http.StatusOK, result.StatusCode)

			var response map[string]any
			require.NoError(t, json.NewDecoder(result.Body).Decode(&response))
			assert.Equal(t, testCase.expected, response["left_sidebar_enabled"])
		})
	}
}

func TestGetChannelSubscriptions(t *testing.T) {
	setupPlugin := func(t *testing.T) (*Plugin, *plugintest.API) {
		t.Helper()

		config := configuration{
			GitlabURL:               "https://example.com",
			GitlabOAuthClientID:     "client_id",
			GitlabOAuthClientSecret: "secret",
			EncryptionKey:           "aaaaaaaaaaaaaaaa",
		}

		plugin := Plugin{configuration: &config}
		plugin.initializeAPI()

		info := gitlab.UserInfo{
			UserID:         "user_id",
			GitlabUsername: "gitlab_username",
			GitlabUserID:   0,
		}

		jsonInfo, err := json.Marshal(info)
		require.NoError(t, err)

		mockAPI := &plugintest.API{}
		plugin.SetAPI(mockAPI)
		plugin.client = pluginapi.NewClient(plugin.API, plugin.Driver)

		mockAPI.On("KVGet", "user_id_userinfo").Return(jsonInfo, nil).Once()
		// checkConfigured resolves the effective GitLab instance, which first checks the
		// KV-backed instance store before falling back to the legacy config set above.
		mockAPI.On("KVGet", instanceConfigNameListKey).Return(nil, nil)
		mockAPI.On("LogDebug", mock.Anything, mock.Anything, mock.Anything).Return(nil)
		mockAPI.On("GetBundlePath").Return("..", nil).Maybe()
		mockAPI.On("RegisterCommand", mock.Anything).Return(nil).Maybe()

		return &plugin, mockAPI
	}

	t.Run("no permission to channel", func(t *testing.T) {
		plugin, mock := setupPlugin(t)

		mock.On("HasPermissionToChannel", "user_id", "id", model.PermissionReadChannel).Return(false, nil).Once()

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/channel/id/subscriptions", nil)
		r.Header.Set("Mattermost-User-ID", "user_id")

		plugin.ServeHTTP(nil, w, r)

		result := w.Result()
		assert.NotNil(t, result)
		assert.Equal(t, http.StatusUnauthorized, result.StatusCode)
	})

	t.Run("no subscriptions", func(t *testing.T) {
		plugin, mock := setupPlugin(t)

		mock.On("HasPermissionToChannel", "user_id", "id", model.PermissionReadChannel).Return(true, nil).Once()
		mock.On("KVGet", SubscriptionsKey).Return([]byte(`{"Repositories":{"repo1":[]}}`), nil)

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/channel/id/subscriptions", nil)
		r.Header.Set("Mattermost-User-ID", "user_id")

		plugin.ServeHTTP(nil, w, r)

		result := w.Result()
		defer func() { _ = result.Body.Close() }()
		data, err := io.ReadAll(result.Body)
		require.NoError(t, err)

		assert.NotNil(t, result)
		assert.Equal(t, http.StatusOK, result.StatusCode)
		assert.Equal(t, "[]", string(data))
	})

	t.Run("no subscriptions for channel", func(t *testing.T) {
		plugin, mock := setupPlugin(t)

		mock.On("HasPermissionToChannel", "user_id", "id", model.PermissionReadChannel).Return(true, nil).Once()
		mock.On("KVGet", SubscriptionsKey).Return([]byte(`{"Repositories":{"namespace":[{"ChannelID":"other","Repository":"repo1"}]}}`), nil)

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/channel/id/subscriptions", nil)
		r.Header.Set("Mattermost-User-ID", "user_id")

		plugin.ServeHTTP(nil, w, r)

		result := w.Result()
		defer func() { _ = result.Body.Close() }()
		data, err := io.ReadAll(result.Body)
		require.NoError(t, err)

		assert.NotNil(t, result)
		assert.Equal(t, http.StatusOK, result.StatusCode)
		assert.Equal(t, "[]", string(data))
	})

	t.Run("subscriptions for channel", func(t *testing.T) {
		plugin, mock := setupPlugin(t)

		mock.On("HasPermissionToChannel", "user_id", "id", model.PermissionReadChannel).Return(true, nil).Once()
		mock.On("KVGet", SubscriptionsKey).Return([]byte(`{"Repositories":{"namespace":[{"ChannelID":"other","Repository":"repo1","Features":"feature1,feature2","CreatorID":"creator1"},{"ChannelID":"id","Repository":"repo2","Features":"feature3,feature4","CreatorID":"creator2"},{"ChannelID":"id", "Repository":"repo3","Features":"feature5","CreatorID":"creator3"},{"ChannelID":"id","Repository":"repo4-empty"}]}}`), nil)

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/channel/id/subscriptions", nil)
		r.Header.Set("Mattermost-User-ID", "user_id")

		plugin.ServeHTTP(nil, w, r)

		result := w.Result()
		defer func() { _ = result.Body.Close() }()
		data, err := io.ReadAll(result.Body)
		require.NoError(t, err)

		assert.NotNil(t, result)
		assert.Equal(t, http.StatusOK, result.StatusCode)
		assert.Equal(t, `[{"repository_name":"repo2","repository_url":"https://example.com/repo2","features":["feature3","feature4"],"creator_id":"creator2"},{"repository_name":"repo3","repository_url":"https://example.com/repo3","features":["feature5"],"creator_id":"creator3"},{"repository_name":"repo4-empty","repository_url":"https://example.com/repo4-empty","features":[],"creator_id":""}]`, string(data))
	})
}

const (
	testEncryptionKeyForAPI = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testGitlabTokenForAPI   = `{"access_token":"token","token_type":"Bearer","refresh_token":"refresh","expiry":"3022-10-23T15:14:43.623638795-05:00"}`
)

// fakeGitLabServer returns an httptest.Server that stubs GitLab API endpoints
// used by the namespace-enforcement tests:
//   - GET  /api/v4/projects/:id         → returns a project with the given path_with_namespace
//   - POST /api/v4/projects/:id/issues  → returns a minimal created issue
func fakeGitLabServer(t *testing.T, projectPathWithNamespace string) *httptest.Server {
	t.Helper()
	repoPath := "repo"
	if idx := strings.LastIndex(projectPathWithNamespace, "/"); idx >= 0 {
		repoPath = projectPathWithNamespace[idx+1:]
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/v4/projects/") {
			w.WriteHeader(http.StatusNotFound)
			return
		}

		// GET /api/v4/projects/:id — project metadata (used by ensureProjectInAllowedGroup)
		if r.Method == http.MethodGet {
			project := map[string]any{
				"id":                  123,
				"path":                repoPath,
				"path_with_namespace": projectPathWithNamespace,
				"web_url":             "https://example.com/" + projectPathWithNamespace,
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(project)
			return
		}

		// POST /api/v4/projects/:id/issues/:iid/notes — note creation
		if r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/notes") {
			note := map[string]any{
				"id": 1, "body": "test note",
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(note)
			return
		}

		// POST /api/v4/projects/:id/issues — issue creation
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/issues") {
			issue := map[string]any{
				"id": 1, "iid": 1, "project_id": 123, "title": "Test",
				"web_url": "https://example.com/" + projectPathWithNamespace + "/-/issues/1",
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(issue)
			return
		}

		w.WriteHeader(http.StatusMethodNotAllowed)
	}))
}

// setupNamespaceTestPlugin wires up a Plugin backed by the given fake GitLab URL
// and gitlabGroup, with all common mocks pre-configured.
// Use extraMocks to register additional expectations (e.g. SendEphemeralPost, GetPost).
func setupNamespaceTestPlugin(t *testing.T, gitlabURL, gitlabGroup string, extraMocks func(*plugintest.API)) *Plugin {
	t.Helper()
	config := configuration{
		GitlabURL:               gitlabURL,
		GitlabGroup:             gitlabGroup,
		EncryptionKey:           testEncryptionKeyForAPI,
		GitlabOAuthClientID:     "client_id",
		GitlabOAuthClientSecret: "client_secret",
	}
	info := gitlab.UserInfo{UserID: "user_id", GitlabUsername: "gitlab_username", GitlabUserID: 0}
	jsonInfo, err := json.Marshal(info)
	require.NoError(t, err)
	tokenJSON := strings.Replace(testGitlabTokenForAPI, "}", fmt.Sprintf(`,"instance_url":%q}`, gitlabURL), 1)
	encryptedToken, err := encrypt([]byte(testEncryptionKeyForAPI), tokenJSON)
	require.NoError(t, err)

	siteURL := "https://example.com"
	conf := &model.Config{ServiceSettings: model.ServiceSettings{SiteURL: &siteURL}}
	mockAPI := &plugintest.API{}
	mockAPI.On("GetConfig", mock.Anything).Return(conf)
	mockAPI.On("KVGet", "user_id_userinfo").Return(jsonInfo, nil)
	mockAPI.On("KVGet", "user_id_usertoken").Return([]byte(encryptedToken), nil)
	// checkConfigured resolves the effective GitLab instance, which first checks the
	// KV-backed instance store before falling back to the legacy config set above.
	mockAPI.On("KVGet", instanceConfigNameListKey).Return(nil, nil)
	mockAPI.On("LogDebug", mock.Anything, mock.Anything, mock.Anything).Maybe()
	mockAPI.On("LogAuditRec", mock.Anything).Maybe()
	mockAPI.On("LogWarn", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Maybe()
	mockAPI.On("LogWarn", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Maybe()
	mockAPI.On("GetBundlePath").Return("..", nil).Maybe()
	mockAPI.On("RegisterCommand", mock.Anything).Return(nil).Maybe()
	if extraMocks != nil {
		extraMocks(mockAPI)
	}

	p := &Plugin{configuration: &config}
	p.initializeAPI()
	p.SetAPI(mockAPI)
	p.client = pluginapi.NewClient(mockAPI, p.Driver)
	p.setEffective(&effectiveConfig{GitlabURL: config.GitlabURL}, gitlab.New(config.GitlabURL, config.GitlabGroup, p.isNamespaceAllowed), false)
	return p
}

func TestCreateIssueReturns403WhenNamespaceNotAllowed(t *testing.T) {
	fakeGitLab := fakeGitLabServer(t, "othergroup/repo")
	defer fakeGitLab.Close()

	p := setupNamespaceTestPlugin(t, fakeGitLab.URL, "mygroup", nil)

	body := `{"project_id":123,"title":"Test","description":""}`
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/issue", bytes.NewReader([]byte(body)))
	r.Header.Set("Mattermost-User-ID", "user_id")

	p.ServeHTTP(nil, w, r)

	result := w.Result()
	defer func() { _ = result.Body.Close() }()
	data, _ := io.ReadAll(result.Body)
	assert.Equal(t, http.StatusForbidden, result.StatusCode)
	assert.Contains(t, string(data), "only repositories in the mygroup namespace are allowed")
}

func TestCreateIssueAllowsWhenGitlabGroupEmpty(t *testing.T) {
	fakeGitLab := fakeGitLabServer(t, "anygroup/repo")
	defer fakeGitLab.Close()

	p := setupNamespaceTestPlugin(t, fakeGitLab.URL, "", func(m *plugintest.API) {
		m.On("SendEphemeralPost", mock.Anything, mock.Anything).Return(&model.Post{})
	})

	body := `{"project_id":123,"title":"Test","description":""}`
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/issue", bytes.NewReader([]byte(body)))
	r.Header.Set("Mattermost-User-ID", "user_id")

	p.ServeHTTP(nil, w, r)

	result := w.Result()
	defer func() { _ = result.Body.Close() }()
	assert.NotEqual(t, http.StatusForbidden, result.StatusCode)
	assert.Equal(t, http.StatusOK, result.StatusCode)
}

func TestAPIRejectsBodyOverLimit(t *testing.T) {
	p := setupNamespaceTestPlugin(t, "https://gitlab.example.com", "", func(m *plugintest.API) {
		m.On("LogWarn", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Maybe()
	})
	body := `{"pad":"` + strings.Repeat("a", maxAPIRequestBodySize) + `"}`

	for _, route := range []string{"/user", "/prdetails", "/issue", "/attachcommenttoissue", "/settings"} {
		t.Run(route, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/api/v1"+route, strings.NewReader(body))
			r.Header.Set("Mattermost-User-ID", "user_id")

			p.ServeHTTP(nil, w, r)

			assert.Equal(t, http.StatusRequestEntityTooLarge, w.Result().StatusCode)
		})
	}
}

func TestMCPRouteBodyLimit(t *testing.T) {
	p := &Plugin{configuration: &configuration{}}
	p.initializeAPI()

	t.Run("declared length over limit returns 413", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader("{}"))
		r.ContentLength = maxMCPRequestBodySize + 1

		p.ServeHTTP(nil, w, r)

		assert.Equal(t, http.StatusRequestEntityTooLarge, w.Result().StatusCode)
	})

	t.Run("within limit reaches the MCP handler", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader("{}"))

		p.ServeHTTP(nil, w, r)

		assert.Equal(t, http.StatusServiceUnavailable, w.Result().StatusCode)
	})
}

func TestRequestBodyErrorStatus(t *testing.T) {
	assert.Equal(t, http.StatusRequestEntityTooLarge, requestBodyErrorStatus(&http.MaxBytesError{Limit: 1}))
	assert.Equal(t, http.StatusRequestEntityTooLarge, requestBodyErrorStatus(fmt.Errorf("wrapped: %w", &http.MaxBytesError{Limit: 1})))
	assert.Equal(t, http.StatusBadRequest, requestBodyErrorStatus(io.ErrUnexpectedEOF))
}

func TestCompleteConnectUserToGitlab_StateValidation(t *testing.T) {
	validUserID := "abcdefghijklmnopqrstuvwxyz"

	setupPlugin := func(t *testing.T) *Plugin {
		t.Helper()

		siteURL := "https://mattermost.example.com"
		mmConfig := &model.Config{}
		mmConfig.ServiceSettings.SiteURL = &siteURL

		config := configuration{
			GitlabURL:               "https://gitlab.example.com",
			GitlabOAuthClientID:     "client_id",
			GitlabOAuthClientSecret: "client_secret",
			EncryptionKey:           "aaaaaaaaaaaaaaaa",
		}

		p := &Plugin{configuration: &config}
		p.initializeAPI()

		api := &plugintest.API{}
		api.On("GetConfig").Return(mmConfig)
		api.On("KVGet", mock.Anything).Return(nil, nil).Maybe()
		api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		api.On("LogDebug", mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		api.On("GetBundlePath").Return("..", nil).Maybe()
		api.On("RegisterCommand", mock.Anything).Return(nil).Maybe()
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)
		p.oauthBroker = NewOAuthBroker(func(_ OAuthCompleteEvent) {})
		return p
	}

	t.Run("rejects state with arbitrary KV key name", func(t *testing.T) {
		p := setupPlugin(t)

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/oauth/complete?code=test&state=Gitlab_Instance_Configuration_Map", nil)
		r.Header.Set("Mattermost-User-ID", validUserID)

		p.ServeHTTP(nil, w, r)

		result := w.Result()
		defer func() { _ = result.Body.Close() }()
		assert.Equal(t, http.StatusBadRequest, result.StatusCode)
		data, _ := io.ReadAll(result.Body)
		assert.Contains(t, string(data), "Invalid OAuth state")
	})

	t.Run("rejects state targeting user token key", func(t *testing.T) {
		p := setupPlugin(t)

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/oauth/complete?code=test&state="+validUserID+"_usertoken", nil)
		r.Header.Set("Mattermost-User-ID", validUserID)

		p.ServeHTTP(nil, w, r)

		result := w.Result()
		defer func() { _ = result.Body.Close() }()
		assert.Equal(t, http.StatusBadRequest, result.StatusCode)
		data, _ := io.ReadAll(result.Body)
		assert.Contains(t, string(data), "Invalid OAuth state")
	})

	t.Run("rejects empty state", func(t *testing.T) {
		p := setupPlugin(t)

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/oauth/complete?code=test&state=", nil)
		r.Header.Set("Mattermost-User-ID", validUserID)

		p.ServeHTTP(nil, w, r)

		result := w.Result()
		defer func() { _ = result.Body.Close() }()
		assert.Equal(t, http.StatusBadRequest, result.StatusCode)
	})

	t.Run("passes validation with correctly formatted state and matching user", func(t *testing.T) {
		state := "abcdefghijklmno_" + validUserID

		siteURL := "https://mattermost.example.com"
		mmConfig := &model.Config{}
		mmConfig.ServiceSettings.SiteURL = &siteURL

		config := configuration{
			GitlabURL:               "https://gitlab.example.com",
			GitlabOAuthClientID:     "client_id",
			GitlabOAuthClientSecret: "client_secret",
			EncryptionKey:           "aaaaaaaaaaaaaaaa",
		}

		p := &Plugin{configuration: &config}
		p.initializeAPI()

		api := &plugintest.API{}
		api.On("GetConfig").Return(mmConfig)
		api.On("KVGet", state).Return([]byte(state), nil)
		api.On("KVSetWithOptions", state, []byte(nil), mock.Anything).Return(true, nil)
		api.On("KVGet", instanceConfigNameListKey).Return(nil, nil)
		api.On("LogDebug", mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		api.On("GetBundlePath").Return("..", nil).Maybe()
		api.On("RegisterCommand", mock.Anything).Return(nil).Maybe()
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)
		p.oauthBroker = NewOAuthBroker(func(_ OAuthCompleteEvent) {})

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/oauth/complete?code=test&state="+state, nil)
		r.Header.Set("Mattermost-User-ID", validUserID)

		p.ServeHTTP(nil, w, r)

		result := w.Result()
		defer func() { _ = result.Body.Close() }()

		// The request passes state validation and proceeds to the token exchange,
		// which fails because there's no real GitLab server — that's an Internal
		// Server Error, not a Bad Request or Unauthorized from the validation gates.
		assert.Equal(t, http.StatusInternalServerError, result.StatusCode)
		data, _ := io.ReadAll(result.Body)
		assert.NotContains(t, string(data), "invalid state")
		assert.NotContains(t, string(data), "not authorized, incorrect user")

		api.AssertCalled(t, "KVGet", state)
		api.AssertCalled(t, "KVSetWithOptions", state, []byte(nil), mock.Anything)
	})

	t.Run("returns error when KV delete of state token fails", func(t *testing.T) {
		state := "abcdefghijklmno_" + validUserID

		siteURL := "https://mattermost.example.com"
		mmConfig := &model.Config{}
		mmConfig.ServiceSettings.SiteURL = &siteURL

		config := configuration{
			GitlabURL:               "https://gitlab.example.com",
			GitlabOAuthClientID:     "client_id",
			GitlabOAuthClientSecret: "client_secret",
			EncryptionKey:           "aaaaaaaaaaaaaaaa",
		}

		p := &Plugin{configuration: &config}
		p.initializeAPI()

		kvDeleteErr := model.NewAppError("KVDelete", "plugin.kv_delete.error", nil, "storage failure", http.StatusInternalServerError)

		api := &plugintest.API{}
		api.On("GetConfig").Return(mmConfig)
		api.On("KVGet", state).Return([]byte(state), nil)
		api.On("KVSetWithOptions", state, []byte(nil), mock.Anything).Return(false, kvDeleteErr)
		api.On("KVGet", instanceConfigNameListKey).Return(nil, nil)
		api.On("LogDebug", mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		api.On("GetBundlePath").Return("..", nil).Maybe()
		api.On("RegisterCommand", mock.Anything).Return(nil).Maybe()
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)
		p.oauthBroker = NewOAuthBroker(func(_ OAuthCompleteEvent) {})

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/oauth/complete?code=test&state="+state, nil)
		r.Header.Set("Mattermost-User-ID", validUserID)

		p.ServeHTTP(nil, w, r)

		result := w.Result()
		defer func() { _ = result.Body.Close() }()

		assert.Equal(t, http.StatusInternalServerError, result.StatusCode)
		data, _ := io.ReadAll(result.Body)
		assert.Contains(t, string(data), "Error completing OAuth connection")

		api.AssertCalled(t, "KVSetWithOptions", state, []byte(nil), mock.Anything)
		api.AssertNotCalled(t, "KVGet", "user_id_usertoken")
	})

	t.Run("rejects state with wrong user ID", func(t *testing.T) {
		p := setupPlugin(t)

		differentUserID := "zyxwvutsrqponmlkjihgfedcba"
		state := "abcdefghijklmno_" + differentUserID

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/oauth/complete?code=test&state="+state, nil)
		r.Header.Set("Mattermost-User-ID", validUserID)

		p.ServeHTTP(nil, w, r)

		result := w.Result()
		defer func() { _ = result.Body.Close() }()
		assert.Equal(t, http.StatusUnauthorized, result.StatusCode)
		data, _ := io.ReadAll(result.Body)
		assert.Contains(t, string(data), "Not authorized")
	})
}

func TestCompleteConnectUserToGitlabUsernameMapping(t *testing.T) {
	const (
		userID      = "abcdefghijklmnopqrstuvwxyz"
		otherUserID = "zyxwvutsrqponmlkjihgfedcba"
		state       = "abcdefghijklmno_" + userID
	)

	tests := []struct {
		name                 string
		oldUsername          string
		oldUsernameOwnerID   string
		newUsername          string
		failUserInfoRead     bool
		failTokenSave        bool
		failMappingDelete    bool
		expectStatus         int
		expectNewMapping     string
		expectOldMapping     string
		expectStoredUsername string
	}{
		{
			name:                 "reconnect with a renamed GitLab account removes the old username mapping",
			oldUsername:          "old-name",
			oldUsernameOwnerID:   userID,
			newUsername:          "new-name",
			expectStatus:         http.StatusOK,
			expectNewMapping:     userID,
			expectOldMapping:     "",
			expectStoredUsername: "new-name",
		},
		{
			name:                 "old username already claimed by another user is left alone",
			oldUsername:          "old-name",
			oldUsernameOwnerID:   otherUserID,
			newUsername:          "new-name",
			expectStatus:         http.StatusOK,
			expectNewMapping:     userID,
			expectOldMapping:     otherUserID,
			expectStoredUsername: "new-name",
		},
		{
			name:                 "reconnect with the same username keeps the mapping",
			oldUsername:          "same-name",
			oldUsernameOwnerID:   userID,
			newUsername:          "same-name",
			expectStatus:         http.StatusOK,
			expectNewMapping:     userID,
			expectOldMapping:     userID,
			expectStoredUsername: "same-name",
		},
		{
			name:                 "failed token save after a rename leaves no mapping for the old username",
			oldUsername:          "old-name",
			oldUsernameOwnerID:   userID,
			newUsername:          "new-name",
			failTokenSave:        true,
			expectStatus:         http.StatusInternalServerError,
			expectNewMapping:     "",
			expectOldMapping:     "",
			expectStoredUsername: "new-name",
		},
		{
			name:                 "failed delete of the old username mapping keeps the previous user info",
			oldUsername:          "old-name",
			oldUsernameOwnerID:   userID,
			newUsername:          "new-name",
			failMappingDelete:    true,
			expectStatus:         http.StatusInternalServerError,
			expectNewMapping:     "",
			expectOldMapping:     userID,
			expectStoredUsername: "old-name",
		},
		{
			name:                 "failed read of the previous user info keeps the previous user info",
			oldUsername:          "old-name",
			oldUsernameOwnerID:   userID,
			newUsername:          "new-name",
			failUserInfoRead:     true,
			expectStatus:         http.StatusInternalServerError,
			expectNewMapping:     "",
			expectOldMapping:     userID,
			expectStoredUsername: "old-name",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/oauth/token" {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"access_token":"new-token","token_type":"Bearer","refresh_token":"refresh","expires_in":7200}`))
			}))
			defer tokenServer.Close()

			oldInfoJSON, err := json.Marshal(&gitlab.UserInfo{
				UserID:         userID,
				GitlabUsername: test.oldUsername,
				GitlabUserID:   42,
				Settings:       &gitlab.UserSettings{Notifications: true},
			})
			require.NoError(t, err)

			var kvMu sync.Mutex
			kv := map[string][]byte{
				state:                                []byte(state),
				userID + GitlabUserInfoKey:           oldInfoJSON,
				test.oldUsername + GitlabUsernameKey: []byte(test.oldUsernameOwnerID),
				"42" + GitlabIDUsernameKey:           []byte(test.oldUsername),
			}

			siteURL := "https://mattermost.example.com"
			mmConfig := &model.Config{}
			mmConfig.ServiceSettings.SiteURL = &siteURL

			mockedClient := mocks.NewMockGitlab(gomock.NewController(t))
			kvErr := model.NewAppError("KV", "kv.error", nil, "", http.StatusInternalServerError)

			mockedClient.EXPECT().GitlabURL().Return(tokenServer.URL).AnyTimes()
			mockedClient.EXPECT().GetCurrentUser(gomock.Any(), userID, gomock.Any()).Return(&gitlab.UserInfo{
				UserID:         userID,
				GitlabUsername: test.newUsername,
				GitlabUserID:   42,
				Settings:       &gitlab.UserSettings{Notifications: true},
			}, nil)

			p := &Plugin{
				configuration: &configuration{
					GitlabURL:               tokenServer.URL,
					GitlabOAuthClientID:     "client_id",
					GitlabOAuthClientSecret: "client_secret",
					EncryptionKey:           "aaaaaaaaaaaaaaaa",
				},
				BotUserID: "bot-id",
			}
			p.setEffective(&effectiveConfig{
				GitlabURL:    tokenServer.URL,
				ClientID:     "client_id",
				ClientSecret: "client_secret",
			}, mockedClient, true)
			p.initializeAPI()

			api := &plugintest.API{}
			allowAnyLogs(api)
			api.On("GetConfig").Return(mmConfig)
			failUserInfoRead := test.failUserInfoRead
			api.On("KVGet", mock.AnythingOfType("string")).Return(func(key string) ([]byte, *model.AppError) {
				kvMu.Lock()
				defer kvMu.Unlock()
				if failUserInfoRead && key == userID+GitlabUserInfoKey {
					return nil, kvErr
				}
				return kv[key], nil
			}).Maybe()
			api.On("KVSetWithOptions", mock.AnythingOfType("string"), mock.Anything, mock.Anything).
				Return(func(key string, value []byte, opts model.PluginKVSetOptions) (bool, *model.AppError) {
					kvMu.Lock()
					defer kvMu.Unlock()
					if test.failTokenSave && key == userID+GitlabUserTokenKey {
						return false, kvErr
					}
					if opts.Atomic && !bytes.Equal(kv[key], opts.OldValue) {
						return false, nil
					}
					if value == nil {
						delete(kv, key)
					} else {
						kv[key] = value
					}
					return true, nil
				}).Maybe()
			api.On("KVDelete", mock.AnythingOfType("string")).Return(func(key string) *model.AppError {
				kvMu.Lock()
				defer kvMu.Unlock()
				delete(kv, key)
				return nil
			}).Maybe()
			api.On("KVCompareAndDelete", mock.AnythingOfType("string"), mock.Anything).
				Return(func(key string, oldValue []byte) (bool, *model.AppError) {
					kvMu.Lock()
					defer kvMu.Unlock()
					if test.failMappingDelete {
						return false, kvErr
					}
					if !bytes.Equal(kv[key], oldValue) {
						return false, nil
					}
					delete(kv, key)
					return true, nil
				}).Maybe()
			api.On("GetDirectChannel", userID, p.BotUserID).Return(&model.Channel{Id: "dm-channel"}, nil).Maybe()
			api.On("CreatePost", mock.Anything).Return(&model.Post{}, nil).Maybe()
			api.On("PublishWebSocketEvent", mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
			p.SetAPI(api)
			p.client = pluginapi.NewClient(api, p.Driver)
			p.oauthBroker = NewOAuthBroker(func(_ OAuthCompleteEvent) {})

			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/oauth/complete?code=test&state="+state, nil)
			r.Header.Set("Mattermost-User-ID", userID)

			p.ServeHTTP(nil, w, r)

			kvMu.Lock()
			failUserInfoRead = false
			kvMu.Unlock()

			require.Equal(t, test.expectStatus, w.Result().StatusCode, w.Body.String())
			if test.newUsername != test.oldUsername {
				assert.Equal(t, test.expectNewMapping, p.getGitlabToUserIDMapping(test.newUsername))
			}
			assert.Equal(t, test.expectOldMapping, p.getGitlabToUserIDMapping(test.oldUsername))

			storedInfo, apiErr := p.getGitlabUserInfoByMattermostID(userID)
			require.Nil(t, apiErr)
			assert.Equal(t, test.expectStoredUsername, storedInfo.GitlabUsername)
		})
	}
}

func TestAttachCommentToIssueReturns403WhenNamespaceNotAllowed(t *testing.T) {
	fakeGitLab := fakeGitLabServer(t, "othergroup/repo")
	defer fakeGitLab.Close()

	post := &model.Post{Id: "post_id", ChannelId: "channel_id", Message: "msg", UserId: "user_id"}
	p := setupNamespaceTestPlugin(t, fakeGitLab.URL, "mygroup", func(m *plugintest.API) {
		m.On("GetPost", "post_id").Return(post, nil)
		m.On("HasPermissionToChannel", "user_id", "channel_id", model.PermissionCreatePost).Return(true)
		m.On("GetUser", "user_id").Return(&model.User{Username: "testuser"}, nil)
	})

	body := fmt.Sprintf(`{"project_id":123,"iid":1,"post_id":"post_id","comment":"a comment","web_url":"%s/othergroup/repo/-/issues/1"}`, fakeGitLab.URL)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/attachcommenttoissue", bytes.NewReader([]byte(body)))
	r.Header.Set("Mattermost-User-ID", "user_id")

	p.ServeHTTP(nil, w, r)

	result := w.Result()
	defer func() { _ = result.Body.Close() }()
	data, _ := io.ReadAll(result.Body)
	assert.Equal(t, http.StatusForbidden, result.StatusCode)
	assert.Contains(t, string(data), "only repositories in the mygroup namespace are allowed")
}

func TestCreateIssueReturns403WhenChannelNotAuthorized(t *testing.T) {
	fakeGitLab := fakeGitLabServer(t, "mygroup/repo")
	defer fakeGitLab.Close()

	post := &model.Post{Id: "post_id", ChannelId: "private_channel_id", Message: "msg", UserId: "other_user_id"}
	p := setupNamespaceTestPlugin(t, fakeGitLab.URL, "", func(m *plugintest.API) {
		m.On("GetPost", "post_id").Return(post, nil)
		m.On("HasPermissionToChannel", "user_id", "private_channel_id", model.PermissionCreatePost).Return(false)
	})

	body := `{"project_id":123,"title":"Test","description":"","post_id":"post_id"}`
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/issue", bytes.NewReader([]byte(body)))
	r.Header.Set("Mattermost-User-ID", "user_id")

	p.ServeHTTP(nil, w, r)

	result := w.Result()
	defer func() { _ = result.Body.Close() }()
	data, _ := io.ReadAll(result.Body)
	assert.Equal(t, http.StatusForbidden, result.StatusCode)
	assert.Contains(t, string(data), "Not authorized to post in this channel")
}

func TestCreateIssueAllowsWhenChannelAuthorized(t *testing.T) {
	fakeGitLab := fakeGitLabServer(t, "mygroup/repo")
	defer fakeGitLab.Close()

	post := &model.Post{Id: "post_id", ChannelId: "channel_id", Message: "msg", UserId: "user_id"}
	p := setupNamespaceTestPlugin(t, fakeGitLab.URL, "", func(m *plugintest.API) {
		m.On("GetPost", "post_id").Return(post, nil)
		m.On("HasPermissionToChannel", "user_id", "channel_id", model.PermissionCreatePost).Return(true)
		m.On("CreatePost", mock.Anything).Return(&model.Post{}, nil)
	})

	body := `{"project_id":123,"title":"Test","description":"","post_id":"post_id"}`
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/issue", bytes.NewReader([]byte(body)))
	r.Header.Set("Mattermost-User-ID", "user_id")

	p.ServeHTTP(nil, w, r)

	result := w.Result()
	defer func() { _ = result.Body.Close() }()
	assert.Equal(t, http.StatusOK, result.StatusCode)
}

func TestAttachCommentToIssueReturns403WhenChannelNotAuthorized(t *testing.T) {
	fakeGitLab := fakeGitLabServer(t, "mygroup/repo")
	defer fakeGitLab.Close()

	post := &model.Post{Id: "post_id", ChannelId: "private_channel_id", Message: "msg", UserId: "other_user_id"}
	p := setupNamespaceTestPlugin(t, fakeGitLab.URL, "", func(m *plugintest.API) {
		m.On("GetPost", "post_id").Return(post, nil)
		m.On("HasPermissionToChannel", "user_id", "private_channel_id", model.PermissionCreatePost).Return(false)
	})

	body := fmt.Sprintf(`{"project_id":123,"iid":1,"post_id":"post_id","comment":"a comment","web_url":"%s/mygroup/repo/-/issues/1"}`, fakeGitLab.URL)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/attachcommenttoissue", bytes.NewReader([]byte(body)))
	r.Header.Set("Mattermost-User-ID", "user_id")

	p.ServeHTTP(nil, w, r)

	result := w.Result()
	defer func() { _ = result.Body.Close() }()
	data, _ := io.ReadAll(result.Body)
	assert.Equal(t, http.StatusForbidden, result.StatusCode)
	assert.Contains(t, string(data), "Not authorized to post in this channel")
}

func TestAttachCommentToIssueReturns400ForInvalidWebURL(t *testing.T) {
	fakeGitLab := fakeGitLabServer(t, "mygroup/repo")
	defer fakeGitLab.Close()

	t.Run("rejects URL from different host", func(t *testing.T) {
		p := setupNamespaceTestPlugin(t, fakeGitLab.URL, "", nil)

		body := `{"project_id":123,"iid":1,"post_id":"post_id","comment":"a comment","web_url":"https://evil.attacker/phish"}`
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/attachcommenttoissue", bytes.NewReader([]byte(body)))
		r.Header.Set("Mattermost-User-ID", "user_id")

		p.ServeHTTP(nil, w, r)

		result := w.Result()
		defer func() { _ = result.Body.Close() }()
		data, _ := io.ReadAll(result.Body)
		assert.Equal(t, http.StatusBadRequest, result.StatusCode)
		assert.Contains(t, string(data), "web_url must be a URL under the configured GitLab instance")
	})

	t.Run("rejects URL with matching host but wrong path prefix", func(t *testing.T) {
		config := configuration{
			GitlabURL:               "https://gitlab.com/myinstance",
			GitlabOAuthClientID:     "client_id",
			GitlabOAuthClientSecret: "client_secret",
			EncryptionKey:           testEncryptionKeyForAPI,
		}
		info := gitlab.UserInfo{UserID: "user_id", GitlabUsername: "gitlab_username", GitlabUserID: 0}
		jsonInfo, err := json.Marshal(info)
		require.NoError(t, err)

		mockAPI := &plugintest.API{}
		siteURL := "https://example.com"
		conf := &model.Config{ServiceSettings: model.ServiceSettings{SiteURL: &siteURL}}
		mockAPI.On("GetConfig", mock.Anything).Return(conf)
		mockAPI.On("KVGet", "user_id_userinfo").Return(jsonInfo, nil)
		// checkConfigured resolves the effective GitLab instance, which first checks the
		// KV-backed instance store before falling back to the legacy config set above.
		mockAPI.On("KVGet", instanceConfigNameListKey).Return(nil, nil)
		mockAPI.On("LogDebug", mock.Anything, mock.Anything, mock.Anything).Maybe()
		mockAPI.On("GetBundlePath").Return("..", nil).Maybe()
		mockAPI.On("RegisterCommand", mock.Anything).Return(nil).Maybe()

		p := &Plugin{configuration: &config}
		p.initializeAPI()
		p.SetAPI(mockAPI)
		p.client = pluginapi.NewClient(mockAPI, p.Driver)

		body := `{"project_id":123,"iid":1,"post_id":"post_id","comment":"a comment","web_url":"https://gitlab.com/otherpath/repo/-/issues/1"}`
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/attachcommenttoissue", bytes.NewReader([]byte(body)))
		r.Header.Set("Mattermost-User-ID", "user_id")

		p.ServeHTTP(nil, w, r)

		result := w.Result()
		defer func() { _ = result.Body.Close() }()
		data, _ := io.ReadAll(result.Body)
		assert.Equal(t, http.StatusBadRequest, result.StatusCode)
		assert.Contains(t, string(data), "web_url must be a URL under the configured GitLab instance")
	})

	t.Run("rejects URL with invalid characters", func(t *testing.T) {
		p := setupNamespaceTestPlugin(t, fakeGitLab.URL, "", nil)

		body := fmt.Sprintf(`{"project_id":123,"iid":1,"post_id":"post_id","comment":"a comment","web_url":"%s/mygroup/repo) name [1]"}`, fakeGitLab.URL)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/attachcommenttoissue", bytes.NewReader([]byte(body)))
		r.Header.Set("Mattermost-User-ID", "user_id")

		p.ServeHTTP(nil, w, r)

		result := w.Result()
		defer func() { _ = result.Body.Close() }()
		data, _ := io.ReadAll(result.Body)
		assert.Equal(t, http.StatusBadRequest, result.StatusCode)
		assert.Contains(t, string(data), "invalid web_url")
	})

	t.Run("accepts valid GitLab URL", func(t *testing.T) {
		post := &model.Post{Id: "post_id", ChannelId: "channel_id", Message: "msg", UserId: "user_id"}
		p := setupNamespaceTestPlugin(t, fakeGitLab.URL, "", func(m *plugintest.API) {
			m.On("GetPost", "post_id").Return(post, nil)
			m.On("HasPermissionToChannel", "user_id", "channel_id", model.PermissionCreatePost).Return(true)
			m.On("GetUser", "user_id").Return(&model.User{Username: "testuser"}, nil)
		})

		body := fmt.Sprintf(`{"project_id":123,"iid":1,"post_id":"post_id","comment":"a comment","web_url":"%s/mygroup/repo/-/issues/1"}`, fakeGitLab.URL)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/attachcommenttoissue", bytes.NewReader([]byte(body)))
		r.Header.Set("Mattermost-User-ID", "user_id")

		p.ServeHTTP(nil, w, r)

		result := w.Result()
		defer func() { _ = result.Body.Close() }()
		assert.NotEqual(t, http.StatusBadRequest, result.StatusCode)
	})
}

func TestHasInvalidURLChars(t *testing.T) {
	for name, tc := range map[string]struct {
		url     string
		invalid bool
	}{
		"plain URL":             {"https://gitlab.com/group/repo/-/issues/1", false},
		"percent-encoded space": {"https://gitlab.com/group/repo%20name/-/issues/1", false},
		"query and fragment":    {"https://gitlab.com/group/repo/-/issues/1?foo=bar#note_1", false},
		"raw space":             {"https://gitlab.com/group/repo name", true},
		"open paren":            {"https://gitlab.com/group/repo(", true},
		"close paren":           {"https://gitlab.com/group/repo)", true},
		"square brackets":       {"https://gitlab.com/group/repo[1]", true},
		"angle brackets":        {"https://gitlab.com/group/repo<b>", true},
		"backtick":              {"https://gitlab.com/group/repo`", true},
		"double quote":          {"https://gitlab.com/group/repo\"", true},
		"backslash":             {"https://gitlab.com/group\\repo", true},
		"newline":               {"https://gitlab.com/group/repo\nx", true},
		"tab":                   {"https://gitlab.com/group/repo\tx", true},
		"non-breaking space":    {"https://gitlab.com/group/repo\u00a0x", true},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.invalid, hasInvalidURLChars(tc.url))
		})
	}
}

func TestHandleEditInstanceDialog(t *testing.T) {
	validID := strings.Repeat("a", 64)
	validSecret := strings.Repeat("b", 64)
	newID := strings.Repeat("c", 64)
	newSecret := strings.Repeat("d", 64)

	setupPlugin := func(t *testing.T, isAdmin bool) (*Plugin, *plugintest.API) {
		t.Helper()
		siteURL := "https://mattermost.example.com"
		mmConfig := &model.Config{}
		mmConfig.ServiceSettings.SiteURL = &siteURL

		instanceListJSON, _ := json.Marshal([]string{"production"})
		instanceConfigJSON, _ := json.Marshal(map[string]InstanceConfiguration{
			"production": {
				GitlabURL:               "https://gitlab.example.com",
				GitlabOAuthClientID:     validID,
				GitlabOAuthClientSecret: validSecret,
			},
		})

		p := &Plugin{configuration: &configuration{DefaultInstanceName: "production"}}
		p.initializeAPI()

		roles := "system_user"
		if isAdmin {
			roles = "system_admin system_user"
		}

		api := &plugintest.API{}
		api.On("GetUser", "user_id").Return(&model.User{Id: "user_id", Roles: roles}, nil)
		api.On("GetConfig").Return(mmConfig).Maybe()
		api.On("KVGet", instanceConfigNameListKey).Return(instanceListJSON, nil).Maybe()
		api.On("KVGet", instanceConfigMapKey).Return(instanceConfigJSON, nil).Maybe()
		api.On("KVGet", tokenHostBindingMigratedKey).Return([]byte(tokenHostBindingLocked), nil).Maybe()
		api.On("GetBundlePath").Return("..", nil).Maybe()
		api.On("RegisterCommand", mock.AnythingOfType("*model.Command")).Return(nil).Maybe()
		api.On("PublishPluginClusterEvent", mock.Anything, mock.Anything).Return(nil).Maybe()
		api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		api.On("LogDebug", mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		api.On("LogError", mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		p.SetAPI(api)
		p.client = pluginapi.NewClient(api, p.Driver)
		return p, api
	}

	t.Run("rejects non-admin user", func(t *testing.T) {
		p, _ := setupPlugin(t, false)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/instance/edit", strings.NewReader(`{}`))
		r.Header.Set("Mattermost-User-ID", "user_id")

		p.ServeHTTP(nil, w, r)
		assert.Equal(t, http.StatusForbidden, w.Result().StatusCode)
	})

	t.Run("returns field errors on invalid submission", func(t *testing.T) {
		p, api := setupPlugin(t, true)
		body, _ := json.Marshal(model.SubmitDialogRequest{
			State: "production",
			Submission: map[string]any{
				"gitlab_url":    "not-a-url",
				"client_id":     "short",
				"client_secret": "short",
			},
		})
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/instance/edit", bytes.NewReader(body))
		r.Header.Set("Mattermost-User-ID", "user_id")

		p.ServeHTTP(nil, w, r)
		require.Equal(t, http.StatusOK, w.Result().StatusCode)

		var resp model.SubmitDialogResponse
		require.NoError(t, json.NewDecoder(w.Result().Body).Decode(&resp))
		assert.Contains(t, resp.Errors, "gitlab_url")
		assert.Contains(t, resp.Errors, "client_id")
		assert.Contains(t, resp.Errors, "client_secret")
		api.AssertNotCalled(t, "KVSetWithOptions", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("preserves existing secret when client_secret is blank and URL is unchanged", func(t *testing.T) {
		p, api := setupPlugin(t, true)
		var savedMap map[string]InstanceConfiguration
		api.On("KVSetWithOptions", instanceConfigMapKey, mock.MatchedBy(func(raw []byte) bool {
			return json.Unmarshal(raw, &savedMap) == nil
		}), mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
		api.On("SendEphemeralPost", "user_id", mock.Anything).Return(&model.Post{}).Once()

		body, _ := json.Marshal(model.SubmitDialogRequest{
			State:     "production",
			ChannelId: "channel_id",
			Submission: map[string]any{
				"gitlab_url":    "https://gitlab.example.com",
				"client_id":     newID,
				"client_secret": "",
			},
		})
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/instance/edit", bytes.NewReader(body))
		r.Header.Set("Mattermost-User-ID", "user_id")

		p.ServeHTTP(nil, w, r)
		require.Equal(t, http.StatusOK, w.Result().StatusCode)
		assert.Equal(t, "https://gitlab.example.com", savedMap["production"].GitlabURL)
		assert.Equal(t, newID, savedMap["production"].GitlabOAuthClientID)
		assert.Equal(t, validSecret, savedMap["production"].GitlabOAuthClientSecret)
	})

	t.Run("requires client_secret when gitlab_url changes", func(t *testing.T) {
		p, api := setupPlugin(t, true)
		body, _ := json.Marshal(model.SubmitDialogRequest{
			State:     "production",
			ChannelId: "channel_id",
			Submission: map[string]any{
				"gitlab_url":    "https://gitlab.new.example.com",
				"client_id":     newID,
				"client_secret": "",
			},
		})
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/instance/edit", bytes.NewReader(body))
		r.Header.Set("Mattermost-User-ID", "user_id")

		p.ServeHTTP(nil, w, r)
		require.Equal(t, http.StatusOK, w.Result().StatusCode)

		var resp model.SubmitDialogResponse
		require.NoError(t, json.NewDecoder(w.Result().Body).Decode(&resp))
		assert.Equal(t, ErrOAuthSecretRequiredForURLChange.Error(), resp.Errors["client_secret"])
		api.AssertNotCalled(t, "KVSetWithOptions", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("updates secret when new client_secret is provided", func(t *testing.T) {
		p, api := setupPlugin(t, true)
		var savedMap map[string]InstanceConfiguration
		api.On("KVSetWithOptions", instanceConfigMapKey, mock.MatchedBy(func(raw []byte) bool {
			return json.Unmarshal(raw, &savedMap) == nil
		}), mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
		api.On("SendEphemeralPost", "user_id", mock.Anything).Return(&model.Post{}).Once()

		body, _ := json.Marshal(model.SubmitDialogRequest{
			State:     "production",
			ChannelId: "channel_id",
			Submission: map[string]any{
				"gitlab_url":    "https://gitlab.new.example.com",
				"client_id":     newID,
				"client_secret": newSecret,
			},
		})
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/instance/edit", bytes.NewReader(body))
		r.Header.Set("Mattermost-User-ID", "user_id")

		p.ServeHTTP(nil, w, r)
		require.Equal(t, http.StatusOK, w.Result().StatusCode)
		assert.Equal(t, newSecret, savedMap["production"].GitlabOAuthClientSecret)
	})

	t.Run("cancels without modifying KV", func(t *testing.T) {
		p, api := setupPlugin(t, true)
		body, _ := json.Marshal(model.SubmitDialogRequest{
			State:     "production",
			Cancelled: true,
		})
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/instance/edit", bytes.NewReader(body))
		r.Header.Set("Mattermost-User-ID", "user_id")

		p.ServeHTTP(nil, w, r)
		assert.Equal(t, http.StatusOK, w.Result().StatusCode)
		api.AssertNotCalled(t, "KVSetWithOptions", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("returns dialog error when instance does not exist", func(t *testing.T) {
		p, api := setupPlugin(t, true)
		body, _ := json.Marshal(model.SubmitDialogRequest{
			State: "nonexistent",
			Submission: map[string]any{
				"gitlab_url":    "https://gitlab.new.example.com",
				"client_id":     newID,
				"client_secret": "",
			},
		})
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/instance/edit", bytes.NewReader(body))
		r.Header.Set("Mattermost-User-ID", "user_id")

		p.ServeHTTP(nil, w, r)
		require.Equal(t, http.StatusOK, w.Result().StatusCode)

		var resp model.SubmitDialogResponse
		require.NoError(t, json.NewDecoder(w.Result().Body).Decode(&resp))
		assert.Contains(t, resp.Error, "does not exist")
		api.AssertNotCalled(t, "KVSetWithOptions", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("retries on CAS conflict and preserves concurrent edit to another instance", func(t *testing.T) {
		p, api := setupPlugin(t, true)

		initialMapJSON, _ := json.Marshal(map[string]InstanceConfiguration{
			"production": {
				GitlabURL:               "https://gitlab.example.com",
				GitlabOAuthClientID:     validID,
				GitlabOAuthClientSecret: validSecret,
			},
			"staging": {
				GitlabURL:               "https://staging-v1.gitlab.example.com",
				GitlabOAuthClientID:     validID,
				GitlabOAuthClientSecret: validSecret,
			},
		})
		concurrentMapJSON, _ := json.Marshal(map[string]InstanceConfiguration{
			"production": {
				GitlabURL:               "https://gitlab.example.com",
				GitlabOAuthClientID:     validID,
				GitlabOAuthClientSecret: validSecret,
			},
			"staging": {
				GitlabURL:               "https://staging-v2.gitlab.example.com",
				GitlabOAuthClientID:     validID,
				GitlabOAuthClientSecret: validSecret,
			},
		})

		api.ExpectedCalls = slices.DeleteFunc(api.ExpectedCalls, func(c *mock.Call) bool {
			return c.Method == "KVGet" && len(c.Arguments) > 0 && c.Arguments[0] == instanceConfigMapKey
		})
		api.On("KVGet", instanceConfigMapKey).Return(initialMapJSON, nil).Once()
		api.On("KVGet", instanceConfigMapKey).Return(concurrentMapJSON, nil).Once()
		api.On("KVGet", instanceConfigMapKey).Return(concurrentMapJSON, nil).Maybe()

		var savedMap map[string]InstanceConfiguration
		api.On("KVSetWithOptions", instanceConfigMapKey, mock.Anything, mock.AnythingOfType("model.PluginKVSetOptions")).Return(false, nil).Once()
		api.On("KVSetWithOptions", instanceConfigMapKey, mock.MatchedBy(func(raw []byte) bool {
			return json.Unmarshal(raw, &savedMap) == nil
		}), mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
		api.On("SendEphemeralPost", "user_id", mock.Anything).Return(&model.Post{}).Once()

		body, _ := json.Marshal(model.SubmitDialogRequest{
			State:     "production",
			ChannelId: "channel_id",
			Submission: map[string]any{
				"gitlab_url":    "https://gitlab.new.example.com",
				"client_id":     newID,
				"client_secret": newSecret,
			},
		})
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/instance/edit", bytes.NewReader(body))
		r.Header.Set("Mattermost-User-ID", "user_id")

		p.ServeHTTP(nil, w, r)
		require.Equal(t, http.StatusOK, w.Result().StatusCode)
		assert.Equal(t, "https://gitlab.new.example.com", savedMap["production"].GitlabURL)
		assert.Equal(t, newSecret, savedMap["production"].GitlabOAuthClientSecret)
		assert.Equal(t, "https://staging-v2.gitlab.example.com", savedMap["staging"].GitlabURL)
	})
}
