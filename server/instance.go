// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/pkg/errors"
)

type InstanceConfiguration struct {
	GitlabURL               string `json:"gitlaburl"`
	GitlabOAuthClientID     string `json:"gitlaboauthclientid"`
	GitlabOAuthClientSecret string `json:"gitlaboauthclientsecret"`
}

func (c *InstanceConfiguration) Validate() error {
	if c == nil {
		return errors.New("instance configuration is nil")
	}

	if err := isValidURL(c.GitlabURL); err != nil {
		return errors.Wrap(err, "must have a valid GitLab URL")
	}

	if c.GitlabOAuthClientID == "" {
		return errors.New("must have a GitLab OAuth client ID")
	}

	if c.GitlabOAuthClientSecret == "" {
		return errors.New("must have a GitLab OAuth client secret")
	}

	return nil
}

const (
	instanceConfigMapKey      = "Gitlab_Instance_Configuration_Map"
	instanceConfigNameListKey = "Gitlab_Instance_Configuration_Name_List"
)

// ErrInstanceNotFound reports that the named instance is absent from the instance store, as
// opposed to the store being unreadable. Callers use it to tell a missing instance apart from
// a storage failure, which must not be treated as "nothing is configured".
var ErrInstanceNotFound = errors.New("instance not found")

// ErrOAuthSecretRequiredForURLChange reports that a blank OAuth secret was submitted while
// changing an instance's GitLab URL.
var ErrOAuthSecretRequiredForURLChange = errors.New("Enter the OAuth secret for the new GitLab URL")

func (p *Plugin) installInstance(instanceName string, config *InstanceConfiguration) error {
	if config == nil {
		return errors.New("config is nil")
	}

	if err := config.Validate(); err != nil {
		return fmt.Errorf("invalid instance configuration: %w", err)
	}

	var instanceNameList []string
	err := p.client.KV.Get(instanceConfigNameListKey, &instanceNameList)
	if err != nil {
		p.client.Log.Error("Failed to load instance name list while installing instance", "error", err)
		return fmt.Errorf("failed to load instance name list")
	}

	if slices.Contains(instanceNameList, instanceName) {
		return fmt.Errorf("instance name '%s' already exists", instanceName)
	}

	var instanceConfigMap map[string]InstanceConfiguration
	err = p.client.KV.Get(instanceConfigMapKey, &instanceConfigMap)
	if err != nil {
		p.client.Log.Error("Failed to load instance config map while installing instance", "error", err)
		return fmt.Errorf("failed to load instance config map")
	}

	setAsDefaultInstance := instanceConfigMap == nil
	if setAsDefaultInstance {
		if migErr := p.ensureTokenHostBindingMigrated("", true); migErr != nil {
			return fmt.Errorf("failed to migrate existing user tokens before installing the first instance: %w", migErr)
		}
	}

	updatedConfigMap := maps.Clone(instanceConfigMap)
	if updatedConfigMap == nil {
		updatedConfigMap = make(map[string]InstanceConfiguration)
	}
	updatedConfigMap[instanceName] = *config

	_, err = p.client.KV.Set(instanceConfigMapKey, updatedConfigMap)
	if err != nil {
		p.client.Log.Error("Failed to save updated instance config map while installing instance", "error", err)
		return fmt.Errorf("failed to save updated instance config map")
	}

	updatedNameList := append(slices.Clone(instanceNameList), instanceName)
	_, err = p.client.KV.Set(instanceConfigNameListKey, updatedNameList)
	if err != nil {
		p.client.Log.Error("Failed to save updated instance name list while installing instance", "error", err)
		p.undoInstanceWrite(instanceConfigMapKey, updatedConfigMap, instanceConfigMap)
		return fmt.Errorf("failed to save updated instance name list")
	}

	if setAsDefaultInstance {
		// Skip setDefaultInstance's existence check: KV reads can hit a replica that doesn't have
		// the instance yet.
		if err := p.saveDefaultInstanceName(instanceName); err != nil {
			p.undoInstanceWrite(instanceConfigMapKey, updatedConfigMap, instanceConfigMap)
			p.undoInstanceWrite(instanceConfigNameListKey, updatedNameList, instanceNameList)
			return fmt.Errorf("failed to set default instance: %w", err)
		}
	}

	// installInstance only mutates the KV store; refresh here since OnConfigurationChange won't
	// run unless saveDefaultInstanceName also changed plugin settings.
	if refreshErr := p.refreshEffectiveInstance(); refreshErr != nil {
		p.client.Log.Warn("Installed instance, but refreshing effective instance failed; next request will retry", "error", refreshErr)
	}

	return nil
}

// undoInstanceWrite puts back the previous value of a key after a failed install, unless another
// operation has changed it since this install wrote it.
func (p *Plugin) undoInstanceWrite(key string, written, previous any) {
	if reflect.ValueOf(previous).IsNil() {
		previous = nil // an untyped nil deletes the key
	}

	restored, err := p.client.KV.Set(key, previous, pluginapi.SetAtomic(written))
	if err != nil {
		p.client.Log.Error("Failed to undo instance write after failed install", "key", key, "error", err)
	} else if !restored {
		p.client.Log.Warn("Skipped undoing instance write after failed install, the value has since changed", "key", key)
	}
}

func (p *Plugin) getInstance(instanceName string) (*InstanceConfiguration, error) {
	var instanceNameList []string
	err := p.client.KV.Get(instanceConfigNameListKey, &instanceNameList)
	if err != nil {
		p.client.Log.Error("Failed to load instance name list while getting instance", "error", err)
		return nil, fmt.Errorf("failed to load instance name list")
	}

	if !slices.Contains(instanceNameList, instanceName) {
		return nil, fmt.Errorf("instance name '%s' does not exist: %w", instanceName, ErrInstanceNotFound)
	}

	var instanceConfigMap map[string]InstanceConfiguration
	err = p.client.KV.Get(instanceConfigMapKey, &instanceConfigMap)
	if err != nil {
		p.client.Log.Error("Failed to load instance config map while getting instance", "error", err)
		return nil, fmt.Errorf("failed to load instance config map")
	}

	config, ok := instanceConfigMap[instanceName]
	if !ok {
		return nil, fmt.Errorf("instance config for '%s' not found: %w", instanceName, ErrInstanceNotFound)
	}

	return &config, nil
}

func (p *Plugin) uninstallInstance(instanceName string) (defaultChanged bool, newDefault string, err error) {
	var instanceNameList []string
	if getErr := p.client.KV.Get(instanceConfigNameListKey, &instanceNameList); getErr != nil {
		p.client.Log.Error("Failed to load instance name list while uninstalling instance", "error", getErr)
		return false, "", fmt.Errorf("failed to load instance name list")
	}

	if !slices.Contains(instanceNameList, instanceName) {
		return false, "", fmt.Errorf("instance name '%s' not found in the list", instanceName)
	}

	remaining := slices.DeleteFunc(slices.Clone(instanceNameList), func(s string) bool { return s == instanceName })

	// Update DefaultInstanceName before mutating KV so a SavePluginConfig failure leaves the
	// instance intact and allows the admin to retry uninstall cleanly.
	if p.getConfiguration().DefaultInstanceName == instanceName {
		if migErr := p.ensureTokenHostBindingMigrated("", true); migErr != nil {
			return false, "", fmt.Errorf("failed to migrate existing user tokens before changing default instance: %w", migErr)
		}
		defaultChanged = true
		if len(remaining) > 0 {
			newDefault = remaining[0]
		}
		if saveErr := p.saveDefaultInstanceName(newDefault); saveErr != nil {
			return false, "", fmt.Errorf("failed to update default instance: %w", saveErr)
		}
	}

	err = p.client.KV.SetAtomicWithRetries(instanceConfigMapKey, func(oldValue []byte) (any, error) {
		var instanceConfigMap map[string]InstanceConfiguration
		if len(oldValue) > 0 {
			if unmarshalErr := json.Unmarshal(oldValue, &instanceConfigMap); unmarshalErr != nil {
				return nil, fmt.Errorf("failed to unmarshal instance config map: %w", unmarshalErr)
			}
		}
		if instanceConfigMap == nil {
			return nil, fmt.Errorf("instance config map is empty")
		}
		// Delete if present; if already absent (e.g. retrying after a list-save failure),
		// continue so instanceConfigNameListKey can still be cleaned up.
		delete(instanceConfigMap, instanceName)
		return instanceConfigMap, nil
	})
	if err != nil {
		p.client.Log.Error("Failed to save updated instance config map while uninstalling instance", "error", err)
		return false, "", err
	}

	err = p.client.KV.SetAtomicWithRetries(instanceConfigNameListKey, func(oldValue []byte) (any, error) {
		var currentList []string
		if len(oldValue) > 0 {
			if unmarshalErr := json.Unmarshal(oldValue, &currentList); unmarshalErr != nil {
				return nil, fmt.Errorf("failed to unmarshal instance name list: %w", unmarshalErr)
			}
		}
		return slices.DeleteFunc(currentList, func(s string) bool { return s == instanceName }), nil
	})
	if err != nil {
		p.client.Log.Error("Failed to save updated instance name list while uninstalling instance", "error", err)
		return false, "", fmt.Errorf("failed to save updated instance name list")
	}

	// Re-read the name list after both removals so a concurrent uninstall of the chosen
	// replacement default does not leave DefaultInstanceName pointing at a deleted instance.
	currentDefault := p.getConfiguration().DefaultInstanceName
	if defaultChanged {
		currentDefault = newDefault
	}
	if currentDefault != "" {
		var latestList []string
		if listErr := p.client.KV.Get(instanceConfigNameListKey, &latestList); listErr != nil {
			p.client.Log.Warn("Failed to verify default instance after uninstall", "error", listErr)
		} else if !slices.Contains(latestList, currentDefault) {
			reconciled := ""
			if len(latestList) > 0 {
				reconciled = latestList[0]
			}
			if saveErr := p.saveDefaultInstanceName(reconciled); saveErr != nil {
				p.client.Log.Warn("Failed to reconcile default instance after concurrent uninstall", "error", saveErr)
			} else {
				defaultChanged = true
				newDefault = reconciled
			}
		}
	}

	// uninstallInstance only mutates the KV store; refresh in case the uninstalled instance was
	// the default one.
	if refreshErr := p.refreshEffectiveInstance(); refreshErr != nil {
		p.client.Log.Warn("Uninstalled instance, but refreshing effective instance failed; next request will retry", "error", refreshErr)
	}

	return defaultChanged, newDefault, nil
}

// updateInstance updates the URL and OAuth credentials of an existing named instance.
// If config.GitlabOAuthClientSecret is empty, the existing secret is preserved atomically only
// when GitlabURL is unchanged.
func (p *Plugin) updateInstance(instanceName string, config *InstanceConfiguration) error {
	if config == nil {
		return errors.New("config is nil")
	}

	var instanceNameList []string
	if err := p.client.KV.Get(instanceConfigNameListKey, &instanceNameList); err != nil {
		p.client.Log.Error("Failed to load instance name list while updating instance", "error", err)
		return fmt.Errorf("failed to load instance name list")
	}

	if !slices.Contains(instanceNameList, instanceName) {
		return fmt.Errorf("instance name '%s' does not exist: %w", instanceName, ErrInstanceNotFound)
	}

	if p.getConfiguration().DefaultInstanceName == instanceName {
		var instanceConfigMap map[string]InstanceConfiguration
		if err := p.client.KV.Get(instanceConfigMapKey, &instanceConfigMap); err != nil {
			p.client.Log.Error("Failed to load instance config map while updating instance", "error", err)
			return fmt.Errorf("failed to load instance config map")
		}
		if existing, ok := instanceConfigMap[instanceName]; ok && normalizeInstanceURL(existing.GitlabURL) != normalizeInstanceURL(config.GitlabURL) {
			if config.GitlabOAuthClientSecret == "" {
				return ErrOAuthSecretRequiredForURLChange
			}
			if validateErr := config.Validate(); validateErr != nil {
				return fmt.Errorf("invalid instance configuration: %w", validateErr)
			}
			if err := p.ensureTokenHostBindingMigrated(existing.GitlabURL, true); err != nil {
				return fmt.Errorf("failed to migrate existing user tokens before updating GitLab URL: %w", err)
			}
		}
	}

	err := p.client.KV.SetAtomicWithRetries(instanceConfigMapKey, func(oldValue []byte) (any, error) {
		var instanceConfigMap map[string]InstanceConfiguration
		if len(oldValue) > 0 {
			if unmarshalErr := json.Unmarshal(oldValue, &instanceConfigMap); unmarshalErr != nil {
				return nil, fmt.Errorf("failed to unmarshal instance config map: %w", unmarshalErr)
			}
		}

		existing, ok := instanceConfigMap[instanceName]
		if !ok {
			return nil, fmt.Errorf("instance config for '%s' not found: %w", instanceName, ErrInstanceNotFound)
		}

		updated := *config
		if updated.GitlabOAuthClientSecret == "" {
			if strings.TrimRight(updated.GitlabURL, "/") != strings.TrimRight(existing.GitlabURL, "/") {
				return nil, ErrOAuthSecretRequiredForURLChange
			}
			updated.GitlabOAuthClientSecret = existing.GitlabOAuthClientSecret
		}
		if validateErr := updated.Validate(); validateErr != nil {
			return nil, fmt.Errorf("invalid instance configuration: %w", validateErr)
		}

		instanceConfigMap[instanceName] = updated
		return instanceConfigMap, nil
	})
	if err != nil {
		p.client.Log.Error("Failed to save updated instance config map while updating instance", "error", err)
		return err
	}

	if err := p.refreshEffectiveInstance(); err != nil {
		return fmt.Errorf("instance updated, but failed to refresh active configuration (will retry automatically): %w", err)
	}

	return nil
}

func (p *Plugin) setDefaultInstance(instanceName string) error {
	instanceList := p.getInstanceList()
	if instanceList == nil {
		return fmt.Errorf("failed to load instance list")
	}

	if !slices.Contains(instanceList, instanceName) {
		return fmt.Errorf("instance '%s' does not exist", instanceName)
	}

	if p.getConfiguration().DefaultInstanceName != instanceName {
		if err := p.ensureTokenHostBindingMigrated("", true); err != nil {
			return fmt.Errorf("failed to migrate existing user tokens before changing default instance: %w", err)
		}
	}

	return p.saveDefaultInstanceName(instanceName)
}

func (p *Plugin) saveDefaultInstanceName(instanceName string) error {
	config := p.getConfiguration().Clone()
	config.DefaultInstanceName = instanceName
	config.sanitize()

	configMap, err := config.ToMap()
	if err != nil {
		p.client.Log.Error("Failed to convert config to map while updating default instance", "error", err)
		return err
	}

	if err := p.client.Configuration.SavePluginConfig(configMap); err != nil {
		p.client.Log.Error("Failed to save default instance in plugin config", "error", err)
		return errors.Wrap(err, "failed to save default instance in plugin config")
	}

	return nil
}

func (p *Plugin) getInstanceList() []string {
	var instanceList []string
	err := p.client.KV.Get(instanceConfigNameListKey, &instanceList)
	if err != nil {
		p.client.Log.Error("Failed to load instance name list", "error", err)
		return nil
	}

	return instanceList
}

func (p *Plugin) getInstanceConfigMap() (map[string]InstanceConfiguration, error) {
	var instanceConfigMap map[string]InstanceConfiguration
	err := p.client.KV.Get(instanceConfigMapKey, &instanceConfigMap)
	if err != nil {
		return nil, errors.Wrap(err, "failed to load instance config map")
	}

	if instanceConfigMap == nil {
		return nil, fmt.Errorf("instance config map is empty")
	}

	return instanceConfigMap, nil
}
