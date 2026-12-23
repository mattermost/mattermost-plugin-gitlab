// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"fmt"
	"maps"
	"reflect"
	"slices"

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
	p.refreshEffectiveInstance()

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

func (p *Plugin) uninstallInstance(instanceName string) error {
	var instanceNameList []string
	if err := p.client.KV.Get(instanceConfigNameListKey, &instanceNameList); err != nil {
		p.client.Log.Error("Failed to load instance name list while uninstalling instance", "error", err)
		return fmt.Errorf("failed to load instance name list")
	}

	if !slices.Contains(instanceNameList, instanceName) {
		return fmt.Errorf("instance name '%s' not found in the list", instanceName)
	}

	var instanceConfigMap map[string]InstanceConfiguration
	if err := p.client.KV.Get(instanceConfigMapKey, &instanceConfigMap); err != nil {
		p.client.Log.Error("Failed to load instance config map while uninstalling instance", "error", err)
		return fmt.Errorf("failed to load instance config map")
	}
	if instanceConfigMap == nil {
		return fmt.Errorf("instance config map is empty")
	}

	if _, ok := instanceConfigMap[instanceName]; !ok {
		return fmt.Errorf("instance config for '%s' does not exist", instanceName)
	}

	delete(instanceConfigMap, instanceName)

	if _, err := p.client.KV.Set(instanceConfigMapKey, instanceConfigMap); err != nil {
		p.client.Log.Error("Failed to save updated instance config map while uninstalling instance", "error", err)
		return fmt.Errorf("failed to save updated config map")
	}

	instanceNameList = slices.DeleteFunc(instanceNameList, func(s string) bool { return s == instanceName })

	if _, err := p.client.KV.Set(instanceConfigNameListKey, instanceNameList); err != nil {
		p.client.Log.Error("Failed to save updated instance name list while uninstalling instance", "error", err)
		return fmt.Errorf("failed to save updated instance name list")
	}

	// uninstallInstance only mutates the KV store; refresh in case the uninstalled instance was
	// the default one.
	p.refreshEffectiveInstance()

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

	return p.saveDefaultInstanceName(instanceName)
}

func (p *Plugin) saveDefaultInstanceName(instanceName string) error {
	config := p.getConfiguration().Clone()
	config.DefaultInstanceName = instanceName
	config.sanitize()

	configMap, err := config.ToMap()
	if err != nil {
		p.client.Log.Error("Failed to convert config to map while setting default instance", "error", err)
		return err
	}

	err = p.client.Configuration.SavePluginConfig(configMap)
	if err != nil {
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
