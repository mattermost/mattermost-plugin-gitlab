// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"testing"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// laggingKV mimics the server's KV store: writes go to the primary, reads come from a replica
// that only catches up when sync is called.
type laggingKV struct {
	primary map[string][]byte
	replica map[string][]byte
	failSet map[string]bool

	// beforeSet, when set, runs once before the next write to the given key.
	beforeSet map[string]func()
}

func (kv *laggingKV) sync() {
	kv.replica = maps.Clone(kv.primary)
}

func setupInstallInstanceTest(t *testing.T) (*Plugin, *laggingKV, *model.AppError) {
	t.Helper()

	kv := &laggingKV{
		primary: map[string][]byte{},
		replica: map[string][]byte{},
		failSet: map[string]bool{},

		beforeSet: map[string]func(){},
	}
	saveConfigErr := new(model.AppError)
	siteURL := "https://mattermost.example.com"
	serverConfig := &model.Config{}
	serverConfig.ServiceSettings.SiteURL = &siteURL

	p := &Plugin{configuration: &configuration{EncryptionKey: testEncryptionKey}}

	api := &plugintest.API{}
	allowAnyLogs(api)
	api.On("GetConfig").Return(serverConfig)
	api.On("GetBundlePath").Return("..", nil)
	api.On("RegisterCommand", mock.Anything).Return(nil)
	api.On("PublishPluginClusterEvent", mock.Anything, mock.Anything).Return(nil)
	api.On("KVGet", tokenHostBindingMigratedKey).Return([]byte(tokenHostBindingLocked), nil).Maybe()
	api.On("KVGet", mock.Anything).Return(func(key string) ([]byte, *model.AppError) {
		return kv.replica[key], nil
	})
	api.On("KVSetWithOptions", mock.Anything, mock.Anything, mock.Anything).Return(
		func(key string, value []byte, opts model.PluginKVSetOptions) (bool, *model.AppError) {
			if hook := kv.beforeSet[key]; hook != nil {
				delete(kv.beforeSet, key)
				hook()
			}
			if kv.failSet[key] {
				return false, model.NewAppError("KVSet", "kv.set.error", nil, "", http.StatusInternalServerError)
			}
			if opts.Atomic && !bytes.Equal(kv.primary[key], opts.OldValue) {
				return false, nil
			}
			if value == nil {
				delete(kv.primary, key)
			} else {
				kv.primary[key] = value
			}
			return true, nil
		})
	api.On("SavePluginConfig", mock.Anything).Return(func(saved map[string]any) *model.AppError {
		if saveConfigErr.Id != "" {
			return saveConfigErr
		}
		data, err := json.Marshal(saved)
		require.NoError(t, err)
		updated := new(configuration)
		require.NoError(t, json.Unmarshal(data, updated))
		p.setConfiguration(updated, nil)
		return nil
	})

	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)

	return p, kv, saveConfigErr
}

func TestInstallInstance(t *testing.T) {
	config := &InstanceConfiguration{
		GitlabURL:               "https://gitlab.instance.com",
		GitlabOAuthClientID:     "client-id",
		GitlabOAuthClientSecret: "client-secret",
	}

	t.Run("first install succeeds when reads lag behind writes", func(t *testing.T) {
		p, kv, _ := setupInstallInstanceTest(t)

		require.NoError(t, p.installInstance("production", config))
		assert.Equal(t, "production", p.getConfiguration().DefaultInstanceName)

		kv.sync()

		assert.Equal(t, []string{"production"}, p.getInstanceList())
		require.NoError(t, p.isConfigured())
		assert.Contains(t, gitlabClientBaseURL(t, p.getGitlabClient()), "gitlab.instance.com")
	})

	t.Run("lagging reads do not pin the legacy settings", func(t *testing.T) {
		p, kv, _ := setupInstallInstanceTest(t)
		p.configuration.GitlabURL = "https://gitlab.legacy.com"
		p.configuration.GitlabOAuthClientID = "legacy-id"
		p.configuration.GitlabOAuthClientSecret = "legacy-secret"

		require.NoError(t, p.installInstance("production", config))
		kv.sync()

		effective, err := p.getEffectiveConfig(p.getConfiguration())
		require.NoError(t, err)
		assert.Equal(t, "https://gitlab.instance.com", effective.GitlabURL)
	})

	t.Run("failing to save the default leaves nothing behind and can be retried", func(t *testing.T) {
		p, kv, saveConfigErr := setupInstallInstanceTest(t)
		saveConfigErr.Id = "save.error"

		require.ErrorContains(t, p.installInstance("production", config), "failed to set default instance")
		assert.Empty(t, kv.primary)
		assert.Empty(t, p.getConfiguration().DefaultInstanceName)

		saveConfigErr.Id = ""
		kv.sync()

		require.NoError(t, p.installInstance("production", config))
		kv.sync()
		assert.Equal(t, []string{"production"}, p.getInstanceList())
		assert.Equal(t, "production", p.getConfiguration().DefaultInstanceName)
	})

	t.Run("failing to save the name list keeps existing instances intact", func(t *testing.T) {
		p, kv, _ := setupInstallInstanceTest(t)
		require.NoError(t, p.installInstance("production", config))
		kv.sync()
		before := maps.Clone(kv.primary)

		kv.failSet[instanceConfigNameListKey] = true
		require.ErrorContains(t, p.installInstance("staging", config), "failed to save updated instance name list")

		assert.Equal(t, before, kv.primary)
		assert.Equal(t, "production", p.getConfiguration().DefaultInstanceName)
	})

	t.Run("a failed install keeps an instance saved by an overlapping install", func(t *testing.T) {
		p, kv, _ := setupInstallInstanceTest(t)
		kv.beforeSet[instanceConfigNameListKey] = func() {
			kv.sync()
			require.NoError(t, p.installInstance("staging", config))
			kv.failSet[instanceConfigNameListKey] = true
		}

		require.ErrorContains(t, p.installInstance("production", config), "failed to save updated instance name list")

		kv.sync()
		assert.Equal(t, []string{"staging"}, p.getInstanceList())
		_, err := p.getInstance("staging")
		require.NoError(t, err)
	})
}
