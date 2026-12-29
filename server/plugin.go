// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/mux"
	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/mattermost/mattermost/server/public/pluginapi/cluster"
	"github.com/mattermost/mattermost/server/public/pluginapi/experimental/bot/poster"
	"github.com/pkg/errors"
	gitlabLib "github.com/xanzy/go-gitlab"
	"golang.org/x/oauth2"

	"github.com/mattermost/mattermost-plugin-gitlab/server/gitlab"
	"github.com/mattermost/mattermost-plugin-gitlab/server/webhook"
)

const (
	GitlabUserInfoKey             = "_userinfo"
	GitlabUserTokenKey            = "_usertoken"
	tokenHostBindingMigratedKey   = "Gitlab_Token_Host_Binding_Migrated" //#nosec G101 -- False positive
	tokenHostBindingMigrated      = "1"                                  // backfill complete; host unchanged
	tokenHostBindingLocked        = "locked"                             // host changed or dangling default repaired
	GitlabMigrationTokenKey       = "_gitlabtoken"
	TokenMutexKey                 = "-oauth-token" //#nosec G101 -- False positive
	ConnectMutexKey               = "-gitlab-connect"
	connectLockTimeout            = 30 * time.Second
	GitlabUsernameKey             = "_gitlabusername"
	GitlabIDUsernameKey           = "_gitlabidusername"
	WsEventConnect                = "gitlab_connect"
	WsEventDisconnect             = "gitlab_disconnect"
	WsEventRefresh                = "gitlab_refresh"
	wsEventCreateIssue            = "create_issue"
	wsEventMessageTemplate        = "message_template"
	SettingNotifications          = "notifications"
	SettingReminders              = "reminders"
	SettingOn                     = "on"
	SettingOff                    = "off"
	WsChannelSubscriptionsUpdated = "gitlab_channel_subscriptions_updated"

	chimeraGitLabAppIdentifier = "plugin-gitlab"

	NotificationActionNameMemberAccessRequest = "member_access_requested"

	invalidTokenError = "401 {error: invalid_token}" //#nosec G101 -- False positive

	// The duration before token expiry when we should refresh the token.
	tokenExpiryBuffer = 5 * time.Minute
)

type Plugin struct {
	plugin.MattermostPlugin
	client *pluginapi.Client

	// configurationLock synchronizes access to the configuration.
	configurationLock sync.RWMutex

	// configuration is the active plugin configuration. Consult getConfiguration and
	// setConfiguration for usage.
	configuration *configuration

	chimeraURL string

	router *mux.Router

	BotUserID   string
	poster      poster.Poster
	flowManager *FlowManager

	oauthBroker *OAuthBroker

	WebhookHandler webhook.Webhook

	// effectiveLock guards the GitLab client and the cached effective instance configuration.
	// Both are rebuilt together by refreshGitlabClient, which runs on configuration changes and
	// on instance install/uninstall, while request goroutines read them concurrently.
	effectiveLock sync.RWMutex
	gitlabClient  gitlab.Gitlab
	// permalinkRegex matches permalinks on the host gitlabClient talks to.
	permalinkRegex *regexp.Regexp
	// effective is the last definitively resolved instance configuration, and is nil once
	// resolution definitively reports that nothing is configured. effectiveResolved
	// distinguishes that from never having resolved successfully.
	effective               *effectiveConfig
	effectiveResolved       bool
	effectiveDirty          bool
	effectiveGeneration     uint64
	pendingCommandRegister  bool
	commandRegisterInFlight bool
	migrationRetryInFlight  atomic.Bool
	nextMigrationRetryUnix  atomic.Int64

	mcpMu     sync.Mutex
	mcpServer mcpServer
}

// newPermalinkRegex returns the regex used to parse permalinks to the given GitLab instance in
// post messages, or nil if the URL is invalid. The URL may include a path, as GitLab can be
// served from a relative URL.
func newPermalinkRegex(gitlabURL string) *regexp.Regexp {
	if gitlabURL == "" {
		gitlabURL = gitlab.Gitlabdotcom
	}

	u, err := url.Parse(gitlabURL)
	if err != nil || u.Host == "" {
		return nil
	}

	host := regexp.QuoteMeta(strings.TrimPrefix(strings.ToLower(u.Host), "www."))
	basePath := regexp.QuoteMeta(strings.TrimRight(u.EscapedPath(), "/"))

	return regexp.MustCompile(`https?://(?P<haswww>www\.)?(?i:` + host + `)` + basePath + `/(?P<user>[\w/.?-]+)/(?P<repo>[\w-]+)/-/blob/(?P<commit>\w+)/(?P<path>[\w-/.]+)#(?P<line>[\w-]+)?`)
}

// NewPlugin returns an instance of a Plugin.
func NewPlugin() *Plugin {
	return &Plugin{}
}

func (p *Plugin) OnActivate() error {
	if p.client == nil {
		p.client = pluginapi.NewClient(p.API, p.Driver)
	}
	siteURL := getSiteURL(p.client)
	if siteURL == "" {
		return errors.New("siteURL is not set. Please set it and restart the plugin")
	}

	err := p.setDefaultConfiguration()
	if err != nil {
		return errors.Wrap(err, "failed to set default configuration")
	}

	p.registerChimeraURL()

	if p.getConfiguration().UsePreregisteredApplication && p.chimeraURL == "" {
		return errors.New("cannot use pre-registered application if Chimera URL is not set or empty. " +
			"For now using pre-registered application is intended for Cloud instances only. " +
			"If you are running on-prem disable the setting and use a custom application, otherwise set PluginSettings.ChimeraOAuthProxyURL " +
			"or MM_PLUGINSETTINGS_CHIMERAOAUTHPROXYURL environment variable")
	}

	p.initializeAPI()

	p.oauthBroker = NewOAuthBroker(p.sendOAuthCompleteEvent)

	botID, err := p.client.Bot.EnsureBot(&model.Bot{
		OwnerId:     manifest.Id, // Workaround to support older server version affected by https://github.com/mattermost/mattermost-server/pull/21560
		Username:    "gitlab",
		DisplayName: "GitLab Plugin",
		Description: "A bot account created by the plugin GitLab.",
	}, pluginapi.ProfileImagePath(filepath.Join("assets", "profile.png")))
	if err != nil {
		return errors.Wrap(err, "can't ensure bot")
	}
	p.BotUserID = botID

	p.WebhookHandler = webhook.NewWebhook(&gitlabRetreiver{p: p})

	p.poster = poster.NewPoster(&p.client.Post, p.BotUserID)
	flowManager, err := p.NewFlowManager()
	if err != nil {
		return errors.Wrap(err, "failed to create flow manager")
	}
	p.flowManager = flowManager

	if err := p.ensureTokenHostBindingMigrated("", false); err != nil {
		p.client.Log.Warn("Failed to backfill user token host bindings during activation; will retry in background and before any URL or default change", "error", err.Error())
	}

	p.startMCP()

	return nil
}

func (p *Plugin) OnDeactivate() error {
	p.stopMCP()
	p.oauthBroker.Close()

	return nil
}

func (p *Plugin) OnInstall(c *plugin.Context, event model.OnInstallEvent) error {
	conf := p.getConfiguration()

	// Don't start wizard if a GitLab instance is already configured
	if p.isConfigured() == nil {
		p.client.Log.Debug("GitLab is already configured, skipping setup wizard",
			"DefaultInstanceName", conf.DefaultInstanceName,
			"GitlabOAuthClientID", lastN(conf.GitlabOAuthClientID, 4),
			"GitlabOAuthClientSecret", lastN(conf.GitlabOAuthClientSecret, 4),
			"UsePreregisteredApplication", conf.UsePreregisteredApplication)
		return nil
	}

	return p.flowManager.StartSetupWizard(event.UserId, "")
}

func (p *Plugin) OnPluginClusterEvent(c *plugin.Context, ev model.PluginClusterEvent) {
	p.HandleClusterEvent(ev)
}

func (p *Plugin) UserHasBeenDeactivated(c *plugin.Context, user *model.User) {
	if info, _ := p.getGitlabUserInfoByMattermostID(user.Id); info != nil {
		p.disconnectGitlabAccount(user.Id)
	}
}

func (p *Plugin) MessageWillBePosted(c *plugin.Context, post *model.Post) (*model.Post, string) {
	// If not enabled in config, ignore.
	if p.getConfiguration().EnableCodePreview == "disable" {
		return nil, ""
	}

	if post.UserId == "" {
		return nil, ""
	}

	msg := post.Message
	replacements := p.getPermalinkReplacements(msg)
	if len(replacements) == 0 {
		return nil, ""
	}
	info, err := p.getGitlabUserInfoByMattermostID(post.UserId)
	if err != nil {
		if err.ID == APIErrorIDNotConnected {
			p.API.LogDebug("Error while processing permalinks in the post", "Error", err.Error())
		} else {
			p.API.LogDebug("Error in getting user info", "Error", err.Error())
		}
		return nil, ""
	}

	var glClient *gitlabLib.Client
	if cErr := p.useGitlabClient(info, func(info *gitlab.UserInfo, client gitlab.Gitlab, token *oauth2.Token) error {
		resp, err := client.GitlabConnect(*token)
		if err != nil {
			return err
		}

		glClient = resp
		return nil
	}); cErr != nil {
		p.API.LogDebug("Error in getting GitLab client", "Error", cErr.Error())
		return nil, ""
	}

	post.Message = p.makeReplacements(msg, replacements, glClient)
	return post, ""
}

func (p *Plugin) setDefaultConfiguration() error {
	config := p.getConfiguration()

	changed, err := config.setDefaults(pluginapi.IsCloud(p.client.System.GetLicense()))
	if err != nil {
		return err
	}

	if changed {
		configMap, err := config.ToMap()
		if err != nil {
			return err
		}

		err = p.client.Configuration.SavePluginConfig(configMap)
		if err != nil {
			return err
		}
	}

	return nil
}

func (p *Plugin) getGitlabClient() gitlab.Gitlab {
	p.effectiveLock.RLock()
	defer p.effectiveLock.RUnlock()

	return p.gitlabClient
}

type effectiveSnapshot struct {
	client      gitlab.Gitlab
	effective   *effectiveConfig
	instanceURL string
}

// setEffective stores the resolved instance configuration together with the client built from
// it. A nil effective means resolution definitively reported that nothing is configured, in
// which case the existing client is left alone rather than being rebuilt against a host the
// stored user tokens were never issued for.
//
// A resolution that is not definitive is re-resolved on the next lookup.
func (p *Plugin) setEffective(effective *effectiveConfig, client gitlab.Gitlab, definitive bool) {
	p.effectiveLock.Lock()
	defer p.effectiveLock.Unlock()

	p.effective = effective
	p.effectiveResolved = definitive
	p.effectiveDirty = false
	p.effectiveGeneration++
	if client != nil {
		p.gitlabClient = client
		p.permalinkRegex = newPermalinkRegex(effective.GitlabURL)
	}
}

func (p *Plugin) markEffectiveDirty() {
	p.effectiveLock.Lock()
	defer p.effectiveLock.Unlock()

	p.effectiveDirty = true
	p.effectiveGeneration++
}

func (p *Plugin) maybeRegisterRecoveredCommand() {
	p.effectiveLock.Lock()
	if !p.pendingCommandRegister || p.commandRegisterInFlight {
		p.effectiveLock.Unlock()
		return
	}
	p.commandRegisterInFlight = true
	p.effectiveLock.Unlock()

	regErr := p.registerCommand()

	p.effectiveLock.Lock()
	p.commandRegisterInFlight = false
	if regErr == nil {
		p.pendingCommandRegister = false
	}
	p.effectiveLock.Unlock()

	if regErr != nil {
		p.client.Log.Warn("Failed to re-register slash command after recovering effective instance", "error", regErr.Error())
	}
}

func (p *Plugin) getPermalinkRegex() *regexp.Regexp {
	p.effectiveLock.RLock()
	defer p.effectiveLock.RUnlock()

	return p.permalinkRegex
}

// getEffectiveConfig returns the effective instance configuration, preferring the value cached
// by refreshGitlabClient so that hot paths such as the API middleware and every slash command
// avoid a KV round trip. It falls back to a live lookup while no definitive resolution has been
// cached yet, or after a transient refresh failure marked the cache dirty.
func (p *Plugin) getEffectiveConfig(config *configuration) (*effectiveConfig, error) {
	p.effectiveLock.RLock()
	effective, resolved, dirty, gen, pending := p.effective, p.effectiveResolved, p.effectiveDirty, p.effectiveGeneration, p.pendingCommandRegister
	p.effectiveLock.RUnlock()

	if !resolved || dirty {
		resolvedEffective, err := p.resolveEffectiveConfig(config)
		var newClient gitlab.Gitlab
		if err == nil {
			newClient = gitlab.New(resolvedEffective.GitlabURL, config.GitlabGroup, p.isNamespaceAllowed)
		}

		p.effectiveLock.Lock()
		if p.effectiveGeneration != gen {
			// A newer refresh or markEffectiveDirty superseded this lookup; discard our result.
			curEffective, curResolved := p.effective, p.effectiveResolved
			p.effectiveLock.Unlock()
			if curEffective != nil {
				return curEffective, nil
			}
			if curResolved {
				return nil, ErrNotConfigured
			}
			if err != nil {
				return nil, err
			}
			return resolvedEffective, nil
		}

		if err != nil {
			if dirty && errors.Is(err, ErrNotConfigured) {
				p.effective = nil
				p.effectiveResolved = isDefinitive(config, nil)
				p.effectiveDirty = false
				p.effectiveGeneration++
				p.effectiveLock.Unlock()
				return nil, ErrNotConfigured
			}
			p.effectiveLock.Unlock()
			// Keep serving the last known good configuration while the store is transiently unreadable.
			if resolved && effective != nil {
				return effective, nil
			}
			return nil, err
		}

		// Adopt the fresh resolution and clear the dirty flag so subsequent calls hit the cache.
		wasUnconfigured := !resolved || effective == nil
		p.effective = resolvedEffective
		p.effectiveResolved = isDefinitive(config, resolvedEffective)
		p.effectiveDirty = false
		p.effectiveGeneration++
		if wasUnconfigured {
			p.pendingCommandRegister = true
		}
		if newClient != nil {
			p.gitlabClient = newClient
			p.permalinkRegex = newPermalinkRegex(resolvedEffective.GitlabURL)
		}
		p.effectiveLock.Unlock()

		p.maybeRegisterRecoveredCommand()

		return resolvedEffective, nil
	}

	if pending && effective != nil {
		p.maybeRegisterRecoveredCommand()
	}

	if effective == nil {
		return nil, ErrNotConfigured
	}

	return effective, nil
}

// isDefinitive reports whether a resolution can be cached. A named default instance that wasn't
// found may simply not have reached the database replica yet, so that result must not stick.
func isDefinitive(config *configuration, effective *effectiveConfig) bool {
	return config.DefaultInstanceName == "" || (effective != nil && effective.InstanceName != "")
}

// getEffectiveSnapshot returns one consistent (client, effective, instanceURL) snapshot so
// callers can validate a user's token host, refresh it, and issue API calls against the same host.
func (p *Plugin) getEffectiveSnapshot(config *configuration) (*effectiveSnapshot, error) {
	if config.UsePreregisteredApplication {
		p.effectiveLock.RLock()
		client := p.gitlabClient
		p.effectiveLock.RUnlock()
		return &effectiveSnapshot{
			client:      client,
			effective:   &effectiveConfig{GitlabURL: config.GitlabURL},
			instanceURL: normalizeInstanceURL(config.GitlabURL),
		}, nil
	}

	p.effectiveLock.RLock()
	client, effective, resolved, dirty := p.gitlabClient, p.effective, p.effectiveResolved, p.effectiveDirty
	p.effectiveLock.RUnlock()

	if !resolved && !dirty && client != nil && effective != nil {
		if instanceURL := normalizeInstanceURL(effective.GitlabURL); instanceURL != "" {
			return &effectiveSnapshot{
				client:      client,
				effective:   effective,
				instanceURL: instanceURL,
			}, nil
		}
	}

	// Ensure cache is resolved or retried if dirty before capturing the snapshot atomically.
	_, err := p.getEffectiveConfig(config)

	p.effectiveLock.RLock()
	client, effective = p.gitlabClient, p.effective
	p.effectiveLock.RUnlock()

	if err != nil {
		return nil, err
	}
	if effective == nil {
		return nil, ErrNotConfigured
	}
	instanceURL := normalizeInstanceURL(effective.GitlabURL)
	if instanceURL == "" {
		return nil, ErrNotConfigured
	}
	return &effectiveSnapshot{
		client:      client,
		effective:   effective,
		instanceURL: instanceURL,
	}, nil
}

func (p *Plugin) oauthConfigForSnapshot(snapshot *effectiveSnapshot) (*oauth2.Config, error) {
	config := p.getConfiguration()

	scopes := []string{"api", "read_user"}
	redirectURL := fmt.Sprintf("%s/oauth/complete", getPluginURL(p.client))

	if config.UsePreregisteredApplication {
		p.client.Log.Debug("Using Chimera Proxy OAuth configuration")
		return p.getOAuthConfigForChimeraApp(scopes, redirectURL), nil
	}

	if snapshot == nil || snapshot.effective == nil {
		return nil, fmt.Errorf("failed to resolve OAuth credentials: %w", ErrNotConfigured)
	}

	baseURL, err := url.Parse(snapshot.effective.GitlabURL)
	if err != nil {
		return nil, fmt.Errorf("failed to parse GitLab URL %q: %w", snapshot.effective.GitlabURL, err)
	}

	authURL := *baseURL
	tokenURL := *baseURL
	authURL.Path = path.Join(authURL.Path, "oauth", "authorize")
	tokenURL.Path = path.Join(tokenURL.Path, "oauth", "token")

	return &oauth2.Config{
		ClientID:     snapshot.effective.ClientID,
		ClientSecret: snapshot.effective.ClientSecret,
		Scopes:       scopes,
		RedirectURL:  redirectURL,
		Endpoint: oauth2.Endpoint{
			AuthURL:  authURL.String(),
			TokenURL: tokenURL.String(),
		},
	}, nil
}

func (p *Plugin) getOAuthConfigWithSnapshot() (*oauth2.Config, *effectiveSnapshot, error) {
	config := p.getConfiguration()

	if config.UsePreregisteredApplication {
		snapshot, err := p.getEffectiveSnapshot(config)
		if err != nil {
			return nil, nil, err
		}
		conf, err := p.oauthConfigForSnapshot(snapshot)
		return conf, snapshot, err
	}

	effective, err := p.getEffectiveConfig(config)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to resolve OAuth credentials: %w", err)
	}

	p.effectiveLock.RLock()
	client := p.gitlabClient
	p.effectiveLock.RUnlock()

	if client == nil || normalizeInstanceURL(client.GitlabURL()) != normalizeInstanceURL(effective.GitlabURL) {
		client = gitlab.New(effective.GitlabURL, config.GitlabGroup, p.isNamespaceAllowed)
	}

	snapshot := &effectiveSnapshot{
		client:      client,
		effective:   effective,
		instanceURL: normalizeInstanceURL(effective.GitlabURL),
	}

	conf, err := p.oauthConfigForSnapshot(snapshot)
	if err != nil {
		return nil, nil, err
	}

	return conf, snapshot, nil
}

func (p *Plugin) getOAuthConfig() (*oauth2.Config, error) {
	conf, _, err := p.getOAuthConfigWithSnapshot()
	return conf, err
}

// canConnect checks whether the plugin has enough configuration to allow a user to connect,
// either via a KV-backed instance (default instance) or via legacy plugin settings.
func (p *Plugin) canConnect() bool {
	return p.isConfigured() == nil
}

// isConfigured reports whether the plugin has enough configuration to serve commands and API
// requests, either via a KV-backed instance (default instance), a preregistered OAuth
// application, or legacy plugin settings.
func (p *Plugin) isConfigured() error {
	config := p.getConfiguration()

	if err := config.IsValid(); err != nil {
		return err
	}

	if config.UsePreregisteredApplication {
		return nil
	}

	_, err := p.getEffectiveConfig(config)
	return err
}

// effectiveConfig holds the GitLab instance details actually in effect, regardless of whether
// they came from the KV-backed instance store or legacy plugin settings.
type effectiveConfig struct {
	InstanceName string
	GitlabURL    string
	ClientID     string
	ClientSecret string
}

// ErrNotConfigured reports that no usable GitLab instance is configured, in either the
// KV-backed instance store or legacy plugin settings. It is deliberately distinct from a
// storage failure, which leaves the effective instance unknown rather than absent.
var ErrNotConfigured = errors.New("no OAuth credentials available: no GitLab instance is configured")

// resolveEffectiveConfig returns the effective GitLab instance configuration by first trying
// the KV-backed instance configuration (the default instance), then falling back to legacy
// plugin settings for backwards compatibility with upgrades from v1.11 and earlier.
func (p *Plugin) resolveEffectiveConfig(config *configuration) (*effectiveConfig, error) {
	var effective effectiveConfig

	instanceConfig, instanceErr := p.getInstance(config.DefaultInstanceName)

	switch {
	case instanceErr == nil:
		effective = effectiveConfig{
			InstanceName: config.DefaultInstanceName,
			GitlabURL:    instanceConfig.GitlabURL,
			ClientID:     instanceConfig.GitlabOAuthClientID,
			ClientSecret: instanceConfig.GitlabOAuthClientSecret,
		}
	case !errors.Is(instanceErr, ErrInstanceNotFound):
		// The instance store is unreadable, so the effective instance is unknown. Falling
		// back to legacy settings here could silently point at a different GitLab host.
		return nil, instanceErr
	case config.GitlabOAuthClientID != "" && config.GitlabOAuthClientSecret != "" && config.GitlabURL != "":
		p.client.Log.Debug(
			"Instance configuration not found, falling back to legacy OAuth credentials from plugin settings",
			"instance_error", instanceErr.Error(),
		)
		effective = effectiveConfig{
			GitlabURL:    config.GitlabURL,
			ClientID:     config.GitlabOAuthClientID,
			ClientSecret: config.GitlabOAuthClientSecret,
		}
	default:
		return nil, fmt.Errorf("%w: %s, and no legacy credentials in plugin settings", ErrNotConfigured, instanceErr.Error())
	}

	if err := isValidURL(effective.GitlabURL); err != nil {
		return nil, fmt.Errorf("%w: invalid GitLab URL %q: %s", ErrNotConfigured, effective.GitlabURL, err.Error())
	}

	return &effective, nil
}

// resolveEffectiveConfigOrDefault is a best-effort variant of getEffectiveConfig for callers
// that only display configuration (e.g. webapp responses) and should degrade gracefully rather
// than error out when nothing is configured yet.
func (p *Plugin) resolveEffectiveConfigOrDefault(config *configuration) *effectiveConfig {
	if config.UsePreregisteredApplication {
		return &effectiveConfig{GitlabURL: config.GitlabURL}
	}

	if effective, err := p.getEffectiveConfig(config); err == nil {
		return effective
	}

	return &effectiveConfig{
		GitlabURL: config.GitlabURL,
		ClientID:  config.GitlabOAuthClientID,
	}
}

func (p *Plugin) getOAuthConfigForChimeraApp(scopes []string, redirectURL string) *oauth2.Config {
	baseURL := fmt.Sprintf("%s/v1/gitlab/%s", p.chimeraURL, chimeraGitLabAppIdentifier)
	authURL, _ := url.Parse(baseURL)
	tokenURL, _ := url.Parse(baseURL)

	authURL.Path = path.Join(authURL.Path, "oauth", "authorize")
	tokenURL.Path = path.Join(tokenURL.Path, "oauth", "token")

	return &oauth2.Config{
		ClientID:     "placeholder",
		ClientSecret: "placeholder",
		Scopes:       scopes,
		RedirectURL:  redirectURL,
		Endpoint: oauth2.Endpoint{
			AuthURL:   authURL.String(),
			TokenURL:  tokenURL.String(),
			AuthStyle: oauth2.AuthStyleInHeader,
		},
	}
}

func (p *Plugin) storeGitlabUserInfo(info *gitlab.UserInfo) error {
	jsonInfo, err := json.Marshal(info)
	if err != nil {
		return err
	}

	if _, err := p.client.KV.Set(info.UserID+GitlabUserInfoKey, jsonInfo); err != nil {
		return err
	}

	return nil
}

type storedUserToken struct {
	*oauth2.Token
	InstanceURL string `json:"instance_url,omitempty"`
}

func normalizeInstanceURL(raw string) string {
	return strings.TrimRight(strings.TrimSpace(raw), "/")
}

func (p *Plugin) currentEffectiveInstanceURL(config *configuration) string {
	if config.UsePreregisteredApplication {
		return normalizeInstanceURL(config.GitlabURL)
	}
	if effective, err := p.getEffectiveConfig(config); err == nil && effective != nil {
		return normalizeInstanceURL(effective.GitlabURL)
	}
	return ""
}

func (p *Plugin) storeGitlabUserToken(userID string, token *oauth2.Token, instanceURL string) error {
	config := p.getConfiguration()

	wrapped := storedUserToken{
		Token:       token,
		InstanceURL: normalizeInstanceURL(instanceURL),
	}

	jsonToken, err := json.Marshal(wrapped)
	if err != nil {
		return err
	}

	encryptedToken, err := encrypt([]byte(config.EncryptionKey), string(jsonToken))
	if err != nil {
		return err
	}

	if _, err := p.client.KV.Set(userID+GitlabUserTokenKey, []byte(encryptedToken)); err != nil {
		return err
	}

	return nil
}

func (p *Plugin) deleteGitlabUserInfo(userID string) error {
	if err := p.client.KV.Delete(userID + GitlabUserInfoKey); err != nil {
		return errors.Wrap(err, "encountered error deleting GitLab user info")
	}
	return nil
}

func (p *Plugin) deleteGitlabUserToken(userID string) error {
	if err := p.client.KV.Delete(userID + GitlabUserTokenKey); err != nil {
		return errors.Wrap(err, "encountered error deleting GitLab user token")
	}
	return nil
}

func (p *Plugin) getGitlabUserInfoByMattermostID(userID string) (*gitlab.UserInfo, *APIErrorResponse) {
	var userInfo gitlab.UserInfo

	var infoBytes []byte
	err := p.client.KV.Get(userID+GitlabUserInfoKey, &infoBytes)

	if err != nil || infoBytes == nil {
		var gitlabTokenBytes []byte
		appErr := p.client.KV.Get(userID+GitlabMigrationTokenKey, &gitlabTokenBytes)
		if appErr != nil || gitlabTokenBytes == nil {
			return nil, &APIErrorResponse{ID: APIErrorIDNotConnected, Message: "Must connect user account to GitLab first.", StatusCode: http.StatusBadRequest}
		}
		if err := json.Unmarshal(gitlabTokenBytes, &userInfo); err != nil {
			return nil, &APIErrorResponse{ID: "", Message: "Unable to parse user info from migration key.", StatusCode: http.StatusInternalServerError}
		}
	} else if err := json.Unmarshal(infoBytes, &userInfo); err != nil {
		return nil, &APIErrorResponse{ID: "", Message: "Unable to parse user info.", StatusCode: http.StatusInternalServerError}
	}

	return &userInfo, nil
}

// loadGitlabUserInfo returns the stored user info, or nil when none is stored.
// Unlike getGitlabUserInfoByMattermostID, read and decode failures are returned
// as errors instead of being reported as not connected.
func (p *Plugin) loadGitlabUserInfo(userID string) (*gitlab.UserInfo, error) {
	for _, key := range []string{userID + GitlabUserInfoKey, userID + GitlabMigrationTokenKey} {
		var infoBytes []byte
		if err := p.client.KV.Get(key, &infoBytes); err != nil {
			return nil, errors.Wrap(err, "unable to read user info")
		}
		if infoBytes == nil {
			continue
		}

		var userInfo gitlab.UserInfo
		if err := json.Unmarshal(infoBytes, &userInfo); err != nil {
			return nil, errors.Wrap(err, "unable to parse user info")
		}
		return &userInfo, nil
	}
	return nil, nil
}

func (p *Plugin) migrateGitlabToken(userID string) (*oauth2.Token, *APIErrorResponse) {
	config := p.getConfiguration()

	var userInfo struct {
		gitlab.UserInfo
		Token *oauth2.Token
	}

	mutex, err := cluster.NewMutex(p.API, userID+TokenMutexKey)
	if err != nil {
		return nil, &APIErrorResponse{ID: "", Message: "Unable to obtain mutex for KV migration.", StatusCode: http.StatusInternalServerError}
	}
	mutex.Lock()
	defer mutex.Unlock()

	var gitlabTokenBytes []byte
	err = p.client.KV.Get(userID+GitlabMigrationTokenKey, &gitlabTokenBytes)
	if err != nil || gitlabTokenBytes == nil {
		return p.getGitlabUserTokenByMattermostID(userID)
	}

	if err = json.Unmarshal(gitlabTokenBytes, &userInfo); err != nil {
		return nil, &APIErrorResponse{ID: "", Message: "Unable to parse user info for KV migration.", StatusCode: http.StatusInternalServerError}
	}

	unencryptedToken, err := decrypt([]byte(config.EncryptionKey), userInfo.Token.AccessToken)
	if err != nil {
		return nil, &APIErrorResponse{ID: "", Message: "Unable to decrypt token for KV migration.", StatusCode: http.StatusInternalServerError}
	}

	userInfo.Token.AccessToken = unencryptedToken

	userInfoWithoutToken := &gitlab.UserInfo{
		UserID:         userInfo.UserID,
		GitlabUserID:   userInfo.GitlabUserID,
		GitlabUsername: userInfo.GitlabUsername,
		LastToDoPostAt: userInfo.LastToDoPostAt,
		Settings:       userInfo.Settings,
	}

	if err = p.storeGitlabUserInfo(userInfoWithoutToken); err != nil {
		return nil, &APIErrorResponse{ID: "", Message: "Unable to store user info for KV migration.", StatusCode: http.StatusInternalServerError}
	}

	// Legacy migration cannot recover which GitLab host issued the token, so leave it unbound
	// rather than guessing the currently configured host.
	if err = p.storeGitlabUserToken(userInfo.UserID, userInfo.Token, ""); err != nil {
		return nil, &APIErrorResponse{ID: "", Message: "Unable to store token for KV migration.", StatusCode: http.StatusInternalServerError}
	}

	if err = p.client.KV.Delete(userInfo.UserID + GitlabMigrationTokenKey); err != nil {
		return nil, &APIErrorResponse{ID: "", Message: "Unable to delete KV entry for migration.", StatusCode: http.StatusInternalServerError}
	}

	return userInfo.Token, nil
}

func (p *Plugin) getStoredGitlabUserTokenByMattermostID(userID string, expectedURL string) (*storedUserToken, *APIErrorResponse) {
	config := p.getConfiguration()
	var token oauth2.Token
	stored := storedUserToken{Token: &token}

	var tokenBytes []byte
	err := p.client.KV.Get(userID+GitlabUserTokenKey, &tokenBytes)
	if err != nil || tokenBytes == nil {
		return nil, &APIErrorResponse{ID: APIErrorIDNotConnected, Message: "Must connect user account to GitLab first.", StatusCode: http.StatusBadRequest}
	}

	unencryptedToken, err := decrypt([]byte(config.EncryptionKey), string(tokenBytes))
	if err != nil {
		prevKey := config.PreviousEncryptionKey
		if prevKey != "" {
			if fallback, fbErr := decrypt([]byte(prevKey), string(tokenBytes)); fbErr == nil {
				unencryptedToken = fallback
				err = nil
			}
		}
		if err != nil {
			p.client.Log.Warn("can't decrypt token", "err", err.Error())
			return nil, &APIErrorResponse{ID: "", Message: "Unable to decrypt access token.", StatusCode: http.StatusInternalServerError}
		}
	}

	if err := json.Unmarshal([]byte(unencryptedToken), &stored); err != nil {
		return nil, &APIErrorResponse{ID: "", Message: "Unable to parse token.", StatusCode: http.StatusInternalServerError}
	}

	normalizedExpected := normalizeInstanceURL(expectedURL)
	normalizedStored := normalizeInstanceURL(stored.InstanceURL)
	if normalizedExpected != "" && normalizedStored != normalizedExpected {
		if normalizedStored != "" {
			return nil, &APIErrorResponse{
				ID:         APIErrorIDNotConnected,
				Message:    "Your GitLab connection was created for a different GitLab URL. Please run `/gitlab disconnect` and `/gitlab connect` to reconnect.",
				StatusCode: http.StatusBadRequest,
			}
		}

		state, stateErr := p.API.KVGet(tokenHostBindingMigratedKey)
		if stateErr != nil {
			p.client.Log.Warn("Failed to read token host binding migration state", "user_id", userID, "error", stateErr.Error())
			return nil, &APIErrorResponse{
				ID:         "",
				Message:    "Unable to verify your GitLab URL. Please try again.",
				StatusCode: http.StatusInternalServerError,
			}
		}

		switch string(state) {
		case "":
			// Backfill has not finished yet (e.g. transient error on activation). Keep
			// existing users connected and retry the backfill in the background.
			p.retryTokenHostBindingMigrationAsync()
		case tokenHostBindingMigrated:
			// Backfill completed and no host change has occurred since, so an unbound
			// token came from a pre-upgrade node during a rolling deploy. Bind it lazily.
			if bindErr := p.bindUnboundUserToken(userID+GitlabUserTokenKey, normalizedExpected); bindErr != nil {
				p.client.Log.Warn("Failed to lazily bind unbound user token", "user_id", userID, "error", bindErr.Error())
			} else {
				stored.InstanceURL = normalizedExpected
			}
		default:
			return nil, &APIErrorResponse{
				ID:         APIErrorIDNotConnected,
				Message:    "Your GitLab connection needs to be updated to verify your GitLab URL. Please run `/gitlab disconnect` and `/gitlab connect` to reconnect.",
				StatusCode: http.StatusBadRequest,
			}
		}
	}

	return &stored, nil
}

func (p *Plugin) getGitlabUserTokenByMattermostID(userID string) (*oauth2.Token, *APIErrorResponse) {
	stored, apiErr := p.getStoredGitlabUserTokenByMattermostID(userID, p.currentEffectiveInstanceURL(p.getConfiguration()))
	if apiErr != nil {
		return nil, apiErr
	}
	return stored.Token, nil
}

func (p *Plugin) storeGitlabToUserIDMapping(gitlabUsername, userID string) error {
	if _, err := p.client.KV.Set(gitlabUsername+GitlabUsernameKey, []byte(userID)); err != nil {
		return errors.Wrap(err, "encountered error saving GitLab username mapping")
	}
	return nil
}

func (p *Plugin) storeGitlabIDToUserIDMapping(gitlabUsername string, gitlabID int) error {
	if _, err := p.client.KV.Set(fmt.Sprintf("%d%s", gitlabID, GitlabIDUsernameKey), []byte(gitlabUsername)); err != nil {
		return errors.Wrap(err, "encountered error saving GitLab id mapping")
	}
	return nil
}

// deleteGitlabToUserIDMappingIfOwned removes the username mapping only while it
// still points at userID, so a username since claimed by another user survives.
func (p *Plugin) deleteGitlabToUserIDMappingIfOwned(gitlabUsername, userID string) error {
	if _, appErr := p.API.KVCompareAndDelete(gitlabUsername+GitlabUsernameKey, []byte(userID)); appErr != nil {
		return errors.Wrap(appErr, "encountered error deleting GitLab username mapping")
	}
	return nil
}

// lockConnect acquires the per-user connect mutex and returns its unlock
// function, or nil if the mutex could not be acquired in time.
func (p *Plugin) lockConnect(userID string) func() {
	mutex, err := cluster.NewMutex(p.API, userID+ConnectMutexKey)
	if err != nil {
		p.client.Log.Warn("Can't create connect mutex", "user_id", userID, "err", err.Error())
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), connectLockTimeout)
	defer cancel()
	if err := mutex.LockWithContext(ctx); err != nil {
		p.client.Log.Warn("Can't acquire connect mutex", "user_id", userID, "err", err.Error())
		return nil
	}
	return mutex.Unlock
}

func (p *Plugin) deleteGitlabIDToUserIDMapping(gitlabID int) error {
	if err := p.client.KV.Delete(fmt.Sprintf("%d%s", gitlabID, GitlabIDUsernameKey)); err != nil {
		return errors.Wrap(err, "encountered error deleting GitLab id mapping")
	}
	return nil
}

func (p *Plugin) getGitlabToUserIDMapping(gitlabUsername string) string {
	var userID []byte
	err := p.client.KV.Get(gitlabUsername+GitlabUsernameKey, &userID)
	if err != nil {
		p.client.Log.Warn("can't get userId from store with username", "err", err.Error(), "username", gitlabUsername)
	}
	return string(userID)
}

func (p *Plugin) getGitlabIDToUsernameMapping(gitlabUserID string) string {
	var gitlabUsername []byte
	err := p.client.KV.Get(gitlabUserID+GitlabIDUsernameKey, &gitlabUsername)
	if err != nil {
		p.client.Log.Warn("can't get user id by login", "err", err.Error())
	}
	return string(gitlabUsername)
}

func (p *Plugin) disconnectGitlabAccount(userID string) {
	if unlock := p.lockConnect(userID); unlock != nil {
		defer unlock()
	}

	p.disconnectGitlabAccountLocked(userID)
}

// disconnectGitlabAccountLocked must be called while holding the connect mutex
// for userID, or after failing to acquire it.
func (p *Plugin) disconnectGitlabAccountLocked(userID string) {
	userInfo, apiErr := p.getGitlabUserInfoByMattermostID(userID)
	if apiErr != nil {
		p.client.Log.Warn("can't get GitLab user info from mattermost id, attempting best-effort cleanup",
			"err", apiErr.Message, "user_id", userID)
		// Fall back to best-effort cleanup using only the userID, in case the user is
		// in a partial state (e.g., _userinfo is missing but a token key still exists).
		p.forceDisconnectUser(userID)
		return
	}
	if userInfo == nil {
		return
	}

	if err := p.deleteGitlabUserInfo(userID); err != nil {
		p.client.Log.Warn("can't delete user info in store", "err", err.Error, "userId", userID)
	}
	if err := p.deleteGitlabUserToken(userID); err != nil {
		p.client.Log.Warn("can't delete token in store", "err", err.Error, "userId", userID)
	}
	if err := p.deleteGitlabToUserIDMappingIfOwned(userInfo.GitlabUsername, userID); err != nil {
		p.client.Log.Warn("can't delete username in store", "err", err.Error, "username", userInfo.GitlabUsername)
	}
	if err := p.deleteGitlabIDToUserIDMapping(userInfo.GitlabUserID); err != nil {
		p.client.Log.Warn("can't delete user id in store", "err", err.Error, "id", userInfo.GitlabUserID)
	}

	if user, err := p.client.User.Get(userID); err == nil && user.Props != nil && len(user.Props["git_user"]) > 0 {
		delete(user.Props, "git_user")
		if err := p.client.User.Update(user); err != nil {
			p.client.Log.Warn("can't update user after delete git account", "err", err.Error())
		}
	}

	p.client.Frontend.PublishWebSocketEvent(
		WsEventDisconnect,
		nil,
		&model.WebsocketBroadcast{UserId: userID},
	)
}

// registerChimeraURL fetches the Chimera URL from server settings or env var and sets it in the plugin object.
func (p *Plugin) registerChimeraURL() {
	chimeraURLSetting := p.client.Configuration.GetConfig().PluginSettings.ChimeraOAuthProxyURL
	if chimeraURLSetting != nil && *chimeraURLSetting != "" {
		p.chimeraURL = *chimeraURLSetting
		return
	}
	// Due to setting name change in v6 (ChimeraOAuthProxyUrl -> ChimeraOAuthProxyURL)
	// fall back to env var to work with older servers.
	p.chimeraURL = os.Getenv("MM_PLUGINSETTINGS_CHIMERAOAUTHPROXYURL")
}

// errDMChannelUnavailable marks a CreateBotDMPost failure that happened
// before any post was attempted (i.e. resolving the bot's DM channel), so
// callers can be sure nothing was persisted.
var errDMChannelUnavailable = errors.New("bot DM channel unavailable")

func (p *Plugin) CreateBotDMPost(userID, message, postType string) error {
	channel, err := p.client.Channel.GetDirect(userID, p.BotUserID)
	if err != nil {
		p.client.Log.Warn("Couldn't get bot's DM channel", "user_id", userID)
		return fmt.Errorf("%w: %w", errDMChannelUnavailable, err)
	}

	post := &model.Post{
		UserId:    p.BotUserID,
		ChannelId: channel.Id,
		Message:   message,
		Type:      postType,
	}

	if err := p.client.Post.CreatePost(post); err != nil {
		p.client.Log.Warn("CreateBotDMPost failed", "user_id", userID, "post_type", postType, "err", err.Error())
		return err
	}

	return nil
}

func (p *Plugin) PostToDo(ctx context.Context, info *gitlab.UserInfo) {
	hasTodo, text, err := p.GetToDo(ctx, info)
	if err != nil {
		p.client.Log.Warn("can't post todo", "err", err.Error())
		return
	}
	if !hasTodo {
		return
	}

	if err := p.CreateBotDMPost(info.UserID, text, "custom_git_todo"); err != nil {
		p.client.Log.Warn("can't create dm post in post todo", "err", err.Error())
	}
}

func (p *Plugin) GetToDo(ctx context.Context, user *gitlab.UserInfo) (bool, string, error) {
	hasTodo := false

	var notificationText, reviewText, assignmentText, mergeRequestText string
	err := p.useGitlabClient(user, func(info *gitlab.UserInfo, client gitlab.Gitlab, token *oauth2.Token) error {
		resp, err := client.GetLHSData(ctx, info, token)
		if err != nil {
			return err
		}

		todos := resp.Todos
		notificationCount := 0
		var notificationContent strings.Builder

		for _, n := range todos {
			if n == nil {
				continue
			}

			if n.Project != nil && p.isNamespaceAllowed(n.Project.NameWithNamespace) != nil {
				continue
			}
			notificationCount++

			switch n.ActionName {
			// Handle special cases where the provided "Title" value is blank
			case NotificationActionNameMemberAccessRequest:
				fmt.Fprintf(&notificationContent, "* %v : [%v](%v) has requested access to [%v](%v)\n", n.ActionName, n.Author.Name, n.Author.WebURL, n.Body, n.TargetURL)
			default:
				fmt.Fprintf(&notificationContent, "* %v : [%v](%v)\n", n.ActionName, n.Target.Title, n.TargetURL)
			}
		}

		if notificationCount == 0 {
			notificationText += "You don't have any todos.\n"
		} else {
			notificationText += fmt.Sprintf("You have %v todos:\n", notificationCount)
			notificationText += notificationContent.String()

			hasTodo = true
		}

		reviews := resp.Reviews
		if len(reviews) == 0 {
			reviewText += "You don't have any merge requests awaiting your review.\n"
		} else {
			reviewText += fmt.Sprintf("You have %v merge requests awaiting your review:\n", len(reviews))

			for _, pr := range reviews {
				reviewText += fmt.Sprintf("* [%v](%v)\n", pr.Title, pr.WebURL)
			}

			hasTodo = true
		}

		yourAssignedIssues := resp.AssignedIssues
		if len(yourAssignedIssues) == 0 {
			assignmentText += "You don't have any issues awaiting your dev.\n"
		} else {
			assignmentText += fmt.Sprintf("You have %v issues awaiting dev:\n", len(yourAssignedIssues))

			for _, pr := range yourAssignedIssues {
				assignmentText += fmt.Sprintf("* [%v](%v)\n", pr.Title, pr.WebURL)
			}

			hasTodo = true
		}

		mergeRequests := resp.AssignedPRs
		if len(mergeRequests) == 0 {
			mergeRequestText += "You don't have any merge requests assigned.\n"
		} else {
			mergeRequestText += fmt.Sprintf("You have %v merge requests assigned:\n", len(mergeRequests))

			for _, pr := range mergeRequests {
				mergeRequestText += fmt.Sprintf("* [%v](%v)\n", pr.Title, pr.WebURL)
			}

			hasTodo = true
		}

		return nil
	})
	if err != nil {
		return false, "", err
	}

	text := "##### To-Do list\n"
	text += notificationText

	text += "##### Review Requests\n"
	text += reviewText

	text += "##### Issues\n"
	text += assignmentText

	text += "##### Merge Requests Assigned\n"
	text += mergeRequestText

	return hasTodo, text, nil
}

var ErrNamespaceNotAllowed = errors.New("namespace not allowed")

func (p *Plugin) isNamespaceAllowed(namespace string) error {
	allowedNamespace := strings.TrimSpace(p.getConfiguration().GitlabGroup)
	if allowedNamespace == "" {
		return nil
	}

	if namespace != allowedNamespace && !strings.HasPrefix(namespace, allowedNamespace+"/") {
		return errors.Wrapf(ErrNamespaceNotAllowed, "only repositories in the %s namespace are allowed", allowedNamespace)
	}
	return nil
}

// notifyUsersOfDisallowedSubscriptions finds subscriptions that are no longer in the allowed
// GitLab group (after a config change) and sends a DM to each affected subscription creator.
func (p *Plugin) notifyUsersOfDisallowedSubscriptions() {
	subs, err := p.GetSubscriptions()
	if err != nil {
		p.client.Log.Warn("notifyUsersOfDisallowedSubscriptions: failed to get subscriptions", "err", err.Error())
		return
	}

	if subs == nil {
		return
	}

	// Populating map of subscriptions by creator and gather channelIDs for metadata fetching
	type reposByChannel map[string][]string
	affectedByCreator := make(map[string]reposByChannel)
	channelIDs := make(map[string]bool)
	for repoPath, repoSubs := range subs.Repositories {
		if p.isNamespaceAllowed(repoPath) != nil {
			for _, sub := range repoSubs {
				if sub.CreatorID != "" {
					if affectedByCreator[sub.CreatorID] == nil {
						affectedByCreator[sub.CreatorID] = make(reposByChannel)
					}
					affectedByCreator[sub.CreatorID][sub.ChannelID] = append(affectedByCreator[sub.CreatorID][sub.ChannelID], repoPath)
					channelIDs[sub.ChannelID] = true
				}
			}
		}
	}

	// Fetching channel names for each channelID
	channelNames := make(map[string]string, len(channelIDs))
	for channelID := range channelIDs {
		ch, err := p.client.Channel.Get(channelID)
		if err != nil {
			p.client.Log.Warn("Failed to get channel when notifying users of disallowed subscriptions", "channelID", channelID, "err", err.Error())
			continue
		}

		// DM & Group channels can't be linked via markdown so we'll only display non-DM subscriptions
		if ch.Type != model.ChannelTypeDirect && ch.Type != model.ChannelTypeGroup && ch.Name != "" {
			channelNames[channelID] = "~" + ch.Name
		} else {
			channelNames[channelID] = ""
		}
	}

	for creatorID, reposByChannel := range affectedByCreator {
		message := formatGroupLockChangeMessage(reposByChannel, channelNames)
		if err := p.CreateBotDMPost(creatorID, message, "custom_git_group_lock"); err != nil {
			p.client.Log.Warn("Failed to send group lock change DM to user", "user_id", creatorID, "err", err.Error())
		}
	}
}

// formatGroupLockChangeMessage builds the DM body for one creator from their repos grouped by channel.
func formatGroupLockChangeMessage(reposByChannel map[string][]string, channelNames map[string]string) string {
	chIDs := make([]string, 0, len(reposByChannel))
	for chID := range reposByChannel {
		chIDs = append(chIDs, chID)
	}

	// Sort: named channels first (by name), then empty-name (DM/group) channels last, by id
	sort.Slice(chIDs, func(i, j int) bool {
		key := func(idx int) string {
			if n := channelNames[chIDs[idx]]; n != "" {
				return n
			}
			return "\xff" + chIDs[idx] // \xff sorts after any "~channel" name
		}
		return key(i) < key(j)
	})

	var lines []string
	othersHeaderEmitted := false
	for _, chID := range chIDs {
		if channelNames[chID] == "" && !othersHeaderEmitted {
			lines = append(lines, "##### Others (DM & Group channels)")
			othersHeaderEmitted = true
		} else if channelNames[chID] != "" {
			lines = append(lines, "##### "+channelNames[chID])
		}
		repos := reposByChannel[chID]
		sort.Strings(repos)
		for _, repoPath := range repos {
			lines = append(lines, "* `"+repoPath+"`")
		}
	}
	return "The GitLab plugin's configuration has been updated and the following subscription(s) you created will no longer receive events:\n\n" + strings.Join(lines, "\n") + "\n\nPlease contact your system administrator if you need these subscriptions to be restored."
}

func (p *Plugin) sendRefreshEvent(userID string) {
	p.client.Frontend.PublishWebSocketEvent(
		WsEventRefresh,
		nil,
		&model.WebsocketBroadcast{UserId: userID},
	)
}

func (p *Plugin) openIssueCreateModal(userID, channelID, title string) {
	p.API.PublishWebSocketEvent(
		wsEventCreateIssue,
		map[string]any{
			"title":      title,
			"channel_id": channelID,
		},
		&model.WebsocketBroadcast{UserId: userID},
	)
}

func (p *Plugin) sendChannelSubscriptionsUpdated(subs *Subscriptions, channelID string) {
	config := p.getConfiguration()

	subscriptions := filterSubscriptionsByChannel(subs, channelID)

	var payload struct {
		ChannelID     string                 `json:"channel_id"`
		Subscriptions []SubscriptionResponse `json:"subscriptions"`
	}
	payload.ChannelID = channelID
	payload.Subscriptions = subscriptionsToResponse(config, subscriptions)

	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		p.client.Log.Warn(
			"unable to marshal payload for updated channel subscriptions",
			"err", err.Error(),
		)
		return
	}

	p.client.Frontend.PublishWebSocketEvent(
		WsChannelSubscriptionsUpdated,
		map[string]any{"payload": string(payloadJSON)},
		&model.WebsocketBroadcast{ChannelId: channelID},
	)
}

// HasProjectHook checks if the subscribed GitLab Project or its parrent Group has a webhook
// with a URL that matches the Mattermost Site URL.
func (p *Plugin) HasProjectHook(ctx context.Context, user *gitlab.UserInfo, namespace string, project string) (bool, error) {
	var hooks []*gitlab.WebhookInfo
	err := p.useGitlabClient(user, func(info *gitlab.UserInfo, client gitlab.Gitlab, token *oauth2.Token) error {
		resp, err := client.GetProjectHooks(ctx, info, token, namespace, project)
		if err != nil {
			return err
		}
		hooks = resp
		return nil
	})
	if err != nil {
		return false, errors.New("unable to connect to GitLab")
	}

	// ignore error because many project won't be part of groups
	hasGroupHook, _ := p.HasGroupHook(ctx, user, namespace)

	if hasGroupHook {
		return true, err
	}

	siteURL := getSiteURL(p.client)
	found := false
	for _, hook := range hooks {
		if strings.Contains(hook.URL, siteURL) {
			found = true
		}
	}
	return found, nil
}

// HasGroupHook checks if the subscribed GitLab Group has a webhook
// with a URL that matches the Mattermost Site URL.
func (p *Plugin) HasGroupHook(ctx context.Context, user *gitlab.UserInfo, namespace string) (bool, error) {
	var hooks []*gitlab.WebhookInfo
	err := p.useGitlabClient(user, func(info *gitlab.UserInfo, client gitlab.Gitlab, token *oauth2.Token) error {
		resp, err := client.GetGroupHooks(ctx, info, token, namespace)
		if err != nil {
			return err
		}
		hooks = resp
		return nil
	})
	if err != nil {
		return false, errors.New("unable to connect to GitLab")
	}

	siteURL := getSiteURL(p.client)
	found := false
	for _, hook := range hooks {
		if strings.Contains(hook.URL, siteURL) {
			found = true
		}
	}

	return found, err
}

// getUsername returns the GitLab username for a given Mattermost user,
// if the user is connected to GitLab via this plugin.
// Otherwise it returns the Mattermost username.
// One use of this function is to include an at-mention username in the GitLab comment itself.
func (p *Plugin) getUsername(userID string) (string, *APIErrorResponse) {
	info, err := p.getGitlabUserInfoByMattermostID(userID)
	if err != nil && err.ID != APIErrorIDNotConnected {
		return "", err
	} else if err != nil {
		user, appErr := p.API.GetUser(userID)
		if appErr != nil {
			return "", &APIErrorResponse{
				StatusCode: appErr.StatusCode,
				Message:    appErr.Message,
			}
		}

		return user.Username, nil
	}

	return info.GitlabUsername, nil
}

func (p *Plugin) refreshToken(userInfo *gitlab.UserInfo, stored *storedUserToken, snapshot *effectiveSnapshot, notifyOnRevoke bool) (*oauth2.Token, error) {
	conf, err := p.oauthConfigForSnapshot(snapshot)
	if err != nil {
		return nil, errors.Wrap(err, "unable to get OAuth config for token refresh")
	}

	token := stored.Token

	// Use ReuseTokenSourceWithExpiry to ensure the oauth2 library uses the same expiry buffer
	// as our plugin's check. This prevents a race condition where our check decides to refresh
	// but oauth2's default 10-second buffer says the token is still valid.
	src := oauth2.ReuseTokenSourceWithExpiry(token, conf.TokenSource(context.Background(), token), tokenExpiryBuffer)

	newToken, err := src.Token() // this actually goes and renews the tokens
	if err != nil {
		if strings.Contains(err.Error(), "\"error\":\"invalid_grant\"") {
			p.client.Log.Warn("Failed to refresh OAuth token as the existing one has an invalid grant. Revoking the token.", "userInfo", userInfo, "error", err.Error())
			p.handleRevokedToken(userInfo, token, notifyOnRevoke)
		}
		return nil, errors.Wrap(err, "unable to get the new refreshed token")
	}

	if newToken.AccessToken != token.AccessToken {
		p.client.Log.Debug("Gitlab token refreshed.", "UserID", userInfo.UserID)

		instanceURL := stored.InstanceURL
		if instanceURL == "" && snapshot != nil {
			instanceURL = snapshot.instanceURL
		}
		if err := p.storeGitlabUserToken(userInfo.UserID, newToken, instanceURL); err != nil {
			return nil, errors.Wrap(err, "unable to store user info with refreshed token")
		}

		return newToken, nil
	}

	return token, nil
}

// handleRevokedToken disconnects the user only while revokedToken is still the
// stored token, so a connection completed in the meantime is kept. If the
// connect mutex is unavailable nothing is removed; the next use of the revoked
// token retries.
func (p *Plugin) handleRevokedToken(info *gitlab.UserInfo, revokedToken *oauth2.Token, notify bool) {
	unlock := p.lockConnect(info.UserID)
	if unlock == nil {
		p.client.Log.Warn("Skipping disconnect for revoked token", "user_id", info.UserID)
		return
	}

	storedToken, apiErr := p.getGitlabUserTokenByMattermostID(info.UserID)
	if apiErr == nil && revokedToken != nil && storedToken.AccessToken != revokedToken.AccessToken {
		unlock()
		p.client.Log.Debug("Revoked token was already replaced, keeping the current connection", "user_id", info.UserID)
		return
	}

	p.disconnectGitlabAccountLocked(info.UserID)
	unlock()

	if !notify {
		return
	}
	err := p.CreateBotDMPost(info.UserID, "Your GitLab account was disconnected due to an invalid or revoked authorization token. Reconnect your account using the `/gitlab connect` command.", "custom_git_revoked_token")
	if err != nil {
		p.client.Log.Warn("Error sending revoked token DM post", "err", err.Error())
	}
}

// reEncryptUserData re-encrypts all stored user tokens from previousEncryptionKey to newEncryptionKey.
// It is safe to call concurrently; a cluster mutex prevents parallel executions.
func (p *Plugin) reEncryptUserData(newEncryptionKey, previousEncryptionKey string) {
	auditRec := plugin.MakeAuditRecord("reEncryptUserData", model.AuditStatusFail)
	defer p.API.LogAuditRec(auditRec)

	mutex, err := cluster.NewMutex(p.API, "gitlab-reencrypt-lock")
	if err != nil {
		p.client.Log.Warn("Failed to acquire re-encryption mutex", "error", err.Error())
		auditRec.AddErrorDesc(err.Error())
		return
	}
	mutex.Lock()
	defer mutex.Unlock()

	p.client.Log.Info("Encryption key changed, re-encrypting user tokens")

	const keysPerPage = 1000
	var allKeys []string
	for page := 0; ; page++ {
		keys, listErr := p.client.KV.ListKeys(page, keysPerPage, pluginapi.WithChecker(func(key string) (bool, error) {
			return strings.HasSuffix(key, GitlabUserTokenKey), nil
		}))
		if listErr != nil {
			p.client.Log.Warn("Failed to list KV keys during re-encryption, continuing with already-collected keys",
				"page", page, "error", listErr.Error())
			break
		}
		allKeys = append(allKeys, keys...)
		if len(keys) < keysPerPage {
			break
		}
	}

	params := ReEncryptUserDataAuditParams{TotalUsers: len(allKeys)}
	model.AddEventParameterAuditableToAuditRec(auditRec, "re_encrypt_user_data", params)

	result := ReEncryptUserDataAuditResult{}

	for _, key := range allKeys {
		migrated, reErr := p.reEncryptUserToken(key, newEncryptionKey, previousEncryptionKey)
		if reErr != nil {
			result.ForceDisconnectCount++
			continue
		}
		if migrated {
			result.MigratedCount++
		}
	}

	auditRec.AddEventResultState(result)

	if result.ForceDisconnectCount > 0 {
		auditRec.AddErrorDesc(fmt.Sprintf("%d users were force-disconnected during re-encryption", result.ForceDisconnectCount))
	} else {
		auditRec.Success()
	}

	// Clear the fallback key now that all tokens have been migrated.
	p.configurationLock.Lock()
	if p.configuration != nil && p.configuration.PreviousEncryptionKey == previousEncryptionKey {
		p.configuration.PreviousEncryptionKey = ""
	}
	p.configurationLock.Unlock()
}

// reEncryptUserToken re-encrypts a single user token KV entry from previousEncryptionKey to newEncryptionKey.
// Returns true if the token was re-encrypted, false if it was already migrated (idempotent).
// On failure, calls forceDisconnectUser and returns an error.
func (p *Plugin) reEncryptUserToken(kvKey, newEncryptionKey, previousEncryptionKey string) (bool, error) {
	userID := strings.TrimSuffix(kvKey, GitlabUserTokenKey)

	var tokenBytes []byte
	if err := p.client.KV.Get(kvKey, &tokenBytes); err != nil {
		p.client.Log.Warn("Failed to read token during re-encryption, force-disconnecting user",
			"user_id", userID, "error", err.Error())
		p.forceDisconnectUser(userID)
		return false, err
	}
	if tokenBytes == nil {
		return false, nil
	}

	tokenStr := string(tokenBytes)

	// Idempotency check: if the token can already be decrypted with the new key, it was already migrated.
	if plain, decErr := decrypt([]byte(newEncryptionKey), tokenStr); decErr == nil {
		var tok oauth2.Token
		if json.Unmarshal([]byte(plain), &tok) == nil {
			return false, nil
		}
	}

	plainJSON, err := decrypt([]byte(previousEncryptionKey), tokenStr)
	if err != nil {
		p.client.Log.Warn("Failed to decrypt token with previous key during re-encryption, force-disconnecting user",
			"user_id", userID, "error", err.Error())
		p.forceDisconnectUser(userID)
		return false, err
	}

	var tok oauth2.Token
	if err = json.Unmarshal([]byte(plainJSON), &tok); err != nil {
		p.client.Log.Warn("Decrypted token is not valid JSON, force-disconnecting user",
			"user_id", userID, "error", err.Error())
		p.forceDisconnectUser(userID)
		return false, err
	}

	reEncrypted, err := encrypt([]byte(newEncryptionKey), plainJSON)
	if err != nil {
		p.client.Log.Warn("Failed to re-encrypt token with new key, force-disconnecting user",
			"user_id", userID, "error", err.Error())
		p.forceDisconnectUser(userID)
		return false, err
	}

	swapped, appErr := p.API.KVCompareAndSet(kvKey, tokenBytes, []byte(reEncrypted))
	if appErr != nil {
		p.client.Log.Warn("Failed to store re-encrypted token, force-disconnecting user",
			"user_id", userID, "error", appErr.Error())
		p.forceDisconnectUser(userID)
		return false, appErr
	}
	if !swapped {
		p.client.Log.Info("Token was modified concurrently during re-encryption, skipping user",
			"user_id", userID)
		return false, nil
	}

	return true, nil
}

// forceDisconnectUser performs a best-effort cleanup of a user's encrypted data and notifies them to reconnect.
func (p *Plugin) forceDisconnectUser(userID string) {
	// Fetch user info for GitLab-specific mapping cleanup. User info is not encrypted,
	// so this should succeed even after a key rotation.
	userInfo, apiErr := p.getGitlabUserInfoByMattermostID(userID)
	if apiErr != nil {
		p.client.Log.Warn("Failed to load user info for force-disconnect",
			"user_id", userID, "error", apiErr.Message)
	}

	if err := p.client.KV.Delete(userID + GitlabUserTokenKey); err != nil {
		p.client.Log.Warn("Failed to delete user token during force-disconnect", "user_id", userID, "error", err.Error())
	}
	if err := p.client.KV.Delete(userID + GitlabUserInfoKey); err != nil {
		p.client.Log.Warn("Failed to delete user info during force-disconnect", "user_id", userID, "error", err.Error())
	}

	if userInfo != nil {
		if userInfo.GitlabUsername != "" {
			if err := p.deleteGitlabToUserIDMappingIfOwned(userInfo.GitlabUsername, userID); err != nil {
				p.client.Log.Warn("Failed to delete GitLab username mapping during force-disconnect",
					"user_id", userID, "gitlab_username", userInfo.GitlabUsername, "error", err.Error())
			}
		}
		if userInfo.GitlabUserID != 0 {
			if err := p.deleteGitlabIDToUserIDMapping(userInfo.GitlabUserID); err != nil {
				p.client.Log.Warn("Failed to delete GitLab ID mapping during force-disconnect",
					"user_id", userID, "gitlab_user_id", userInfo.GitlabUserID, "error", err.Error())
			}
		}
	}

	if user, err := p.client.User.Get(userID); err == nil && user.Props != nil && len(user.Props["git_user"]) > 0 {
		delete(user.Props, "git_user")
		if err := p.client.User.Update(user); err != nil {
			p.client.Log.Warn("Failed to update user props during force-disconnect", "user_id", userID, "error", err.Error())
		}
	}

	p.client.Frontend.PublishWebSocketEvent(
		WsEventDisconnect,
		nil,
		&model.WebsocketBroadcast{UserId: userID},
	)

	if err := p.CreateBotDMPost(
		userID,
		"Your GitLab account has been disconnected because the encryption key was rotated and your token could not be re-encrypted. Please reconnect your account using the `/gitlab connect` command.",
		"custom_git_disconnected",
	); err != nil {
		p.client.Log.Warn("Failed to send force-disconnect DM", "user_id", userID, "error", err.Error())
	}
}

// getOrRefreshTokenForSnapshot validates the stored token against snapshot.instanceURL,
// refreshes it against the same snapshot if near expiry, and returns it.
func (p *Plugin) getOrRefreshTokenForSnapshot(info *gitlab.UserInfo, snapshot *effectiveSnapshot, notifyOnRevoke bool) (*oauth2.Token, error) {
	stored, apiErr := p.getStoredGitlabUserTokenByMattermostID(info.UserID, snapshot.instanceURL)
	if apiErr != nil {
		if _, migErr := p.migrateGitlabToken(info.UserID); migErr != nil {
			return nil, migErr
		}
		// Re-load through the host-binding check so an unbound migrated token is rejected
		// whenever the current instance URL is known.
		stored, apiErr = p.getStoredGitlabUserTokenByMattermostID(info.UserID, snapshot.instanceURL)
		if apiErr != nil {
			return nil, apiErr
		}
	}

	if time.Until(stored.Expiry) > tokenExpiryBuffer {
		return stored.Token, nil
	}

	mutex, err := cluster.NewMutex(p.API, info.UserID+TokenMutexKey)
	if err != nil {
		return nil, err
	}

	mutex.Lock()
	defer mutex.Unlock()

	lockedStored, apiErr := p.getStoredGitlabUserTokenByMattermostID(info.UserID, snapshot.instanceURL)
	if apiErr != nil {
		return nil, apiErr
	}

	if time.Until(lockedStored.Expiry) > tokenExpiryBuffer {
		return lockedStored.Token, nil
	}

	newToken, err := p.refreshToken(info, lockedStored, snapshot, notifyOnRevoke)
	if err != nil {
		return nil, err
	}

	return newToken, nil
}

func (p *Plugin) useGitlabClientSnapshot(snapshot *effectiveSnapshot, info *gitlab.UserInfo, toRun func(info *gitlab.UserInfo, client gitlab.Gitlab, token *oauth2.Token) error) error {
	if snapshot == nil || snapshot.client == nil {
		return ErrNotConfigured
	}

	token, err := p.getOrRefreshTokenForSnapshot(info, snapshot, true)
	if err != nil {
		return err
	}

	err = toRun(info, snapshot.client, token)

	if err != nil && strings.Contains(err.Error(), invalidTokenError) {
		p.client.Log.Warn("Revoking OAuth token while using Gitlab client as it is invalid", "userInfo", info, "error", err.Error())
		p.handleRevokedToken(info, token, true)
	}

	return err
}

func (p *Plugin) useGitlabClient(info *gitlab.UserInfo, toRun func(info *gitlab.UserInfo, client gitlab.Gitlab, token *oauth2.Token) error) error {
	snapshot, err := p.getEffectiveSnapshot(p.getConfiguration())
	if err != nil {
		return err
	}
	return p.useGitlabClientSnapshot(snapshot, info, toRun)
}

func (p *Plugin) logWarnings(warnings []string) {
	for _, warning := range warnings {
		p.client.Log.Warn(warning)
	}
}

const migrationRetryCooldown = time.Minute

func (p *Plugin) retryTokenHostBindingMigrationAsync() {
	if time.Now().Unix() < p.nextMigrationRetryUnix.Load() {
		return
	}
	if !p.migrationRetryInFlight.CompareAndSwap(false, true) {
		return
	}
	p.nextMigrationRetryUnix.Store(time.Now().Add(migrationRetryCooldown).Unix())
	go func() {
		defer p.migrationRetryInFlight.Store(false)
		if err := p.ensureTokenHostBindingMigrated("", false); err != nil {
			p.client.Log.Warn("Background retry of token host binding backfill failed", "error", err.Error())
		}
	}()
}

// ensureTokenHostBindingMigrated performs a one-time backfill that binds existing
// tokens lacking instance_url to the current effective GitLab URL (or overrideURL
// when provided prior to a URL edit).
//
// The sentinel stores one of two values:
//   - "1" (tokenHostBindingMigrated): backfill finished and no host change has
//     occurred since, so unbound tokens written by pre-upgrade nodes during a
//     rolling deploy can be lazily bound on read.
//   - "locked" (tokenHostBindingLocked): a host change or dangling-default repair
//     has occurred, so any remaining unbound tokens must reconnect.
//
// When lockForHostChange is true and the current host cannot be resolved because
// of ErrNotConfigured (e.g. repairing a dangling DefaultInstanceName), it writes
// "locked" and returns nil so the admin operation is not blocked.
func (p *Plugin) ensureTokenHostBindingMigrated(overrideURL string, lockForHostChange bool) error {
	targetState := tokenHostBindingMigrated
	if lockForHostChange {
		targetState = tokenHostBindingLocked
	}

	handleExisting := func(data []byte) error {
		if !lockForHostChange || string(data) == tokenHostBindingLocked {
			return nil
		}
		if setErr := p.API.KVSet(tokenHostBindingMigratedKey, []byte(tokenHostBindingLocked)); setErr != nil {
			return fmt.Errorf("failed to lock token host binding migration state: %w", setErr)
		}
		return nil
	}

	data, appErr := p.API.KVGet(tokenHostBindingMigratedKey)
	if appErr != nil {
		return fmt.Errorf("failed to check token host binding migration state: %w", appErr)
	}
	if data != nil {
		return handleExisting(data)
	}

	mutex, err := cluster.NewMutex(p.API, "gitlab-reencrypt-lock")
	if err != nil {
		return fmt.Errorf("failed to create token host binding migration mutex: %w", err)
	}
	mutex.Lock()
	defer mutex.Unlock()

	data, appErr = p.API.KVGet(tokenHostBindingMigratedKey)
	if appErr != nil {
		return fmt.Errorf("failed to re-check token host binding migration state: %w", appErr)
	}
	if data != nil {
		return handleExisting(data)
	}

	const keysPerPage = 1000
	var allKeys []string
	for page := 0; ; page++ {
		rawKeys, listErr := p.API.KVList(page, keysPerPage)
		if listErr != nil {
			return fmt.Errorf("failed to list KV keys during token host binding migration: %w", listErr)
		}
		for _, key := range rawKeys {
			if strings.HasSuffix(key, GitlabUserTokenKey) {
				allKeys = append(allKeys, key)
			}
		}
		if len(rawKeys) < keysPerPage {
			break
		}
	}

	if len(allKeys) > 0 {
		targetURL := normalizeInstanceURL(overrideURL)
		var resErr error
		if targetURL == "" {
			config := p.getConfiguration()
			if config.UsePreregisteredApplication {
				targetURL = normalizeInstanceURL(config.GitlabURL)
			} else {
				var effective *effectiveConfig
				effective, resErr = p.resolveEffectiveConfig(config)
				if resErr != nil && (!lockForHostChange || !errors.Is(resErr, ErrNotConfigured)) {
					return fmt.Errorf("failed to resolve current GitLab instance URL for token host binding migration: %w", resErr)
				}
				if effective != nil {
					targetURL = normalizeInstanceURL(effective.GitlabURL)
				}
			}
		}
		if targetURL == "" {
			if lockForHostChange {
				if resErr != nil {
					p.client.Log.Warn("Could not resolve current GitLab URL while changing default instance; leaving existing unbound tokens to reconnect", "error", resErr.Error())
				} else {
					p.client.Log.Warn("Current GitLab URL is empty while changing default instance; leaving existing unbound tokens to reconnect")
				}
				if setErr := p.API.KVSet(tokenHostBindingMigratedKey, []byte(tokenHostBindingLocked)); setErr != nil {
					return fmt.Errorf("failed to lock token host binding migration state: %w", setErr)
				}
				return nil
			}
			return errors.New("cannot backfill token host bindings without a configured GitLab URL")
		}

		var firstErr error
		for _, key := range allKeys {
			if bindErr := p.bindUnboundUserToken(key, targetURL); bindErr != nil && firstErr == nil {
				firstErr = bindErr
			}
		}
		if firstErr != nil {
			return firstErr
		}
	}

	if setErr := p.API.KVSet(tokenHostBindingMigratedKey, []byte(targetState)); setErr != nil {
		return fmt.Errorf("failed to mark token host binding migration complete: %w", setErr)
	}

	return nil
}

// bindUnboundUserToken sets instance_url on a single stored user token if it is
// currently unset, preserving all existing JSON fields. It re-encrypts with the
// current EncryptionKey so it cannot strand tokens on PreviousEncryptionKey
// during key rotation.
func (p *Plugin) bindUnboundUserToken(kvKey, normalizedURL string) error {
	const maxRetries = 5
	userID := strings.TrimSuffix(kvKey, GitlabUserTokenKey)

	for range maxRetries {
		tokenBytes, appErr := p.API.KVGet(kvKey)
		if appErr != nil {
			return fmt.Errorf("failed to read token for user %s: %w", userID, appErr)
		}
		if tokenBytes == nil {
			return nil
		}

		config := p.getConfiguration()
		if config.EncryptionKey == "" {
			return errors.New("encryption key is empty")
		}
		tokenStr := string(tokenBytes)

		plainJSON, decErr := decrypt([]byte(config.EncryptionKey), tokenStr)
		if decErr != nil && config.PreviousEncryptionKey != "" {
			if fallback, fbErr := decrypt([]byte(config.PreviousEncryptionKey), tokenStr); fbErr == nil {
				plainJSON = fallback
				decErr = nil
			}
		}
		if decErr != nil {
			p.client.Log.Warn("Skipping token host binding backfill for undecryptable token", "user_id", userID, "error", decErr.Error())
			return nil
		}

		var raw map[string]any
		if err := json.Unmarshal([]byte(plainJSON), &raw); err != nil || raw == nil {
			errMsg := "token JSON is null"
			if err != nil {
				errMsg = err.Error()
			}
			p.client.Log.Warn("Skipping token host binding backfill for invalid token JSON", "user_id", userID, "error", errMsg)
			return nil
		}

		if existingURL, ok := raw["instance_url"].(string); ok && normalizeInstanceURL(existingURL) != "" {
			return nil
		}

		raw["instance_url"] = normalizedURL
		updatedJSON, err := json.Marshal(raw)
		if err != nil {
			p.client.Log.Warn("Skipping token host binding backfill due to JSON marshal failure", "user_id", userID, "error", err.Error())
			return nil
		}

		reEncrypted, err := encrypt([]byte(config.EncryptionKey), string(updatedJSON))
		if err != nil {
			return fmt.Errorf("failed to encrypt updated token for user %s: %w", userID, err)
		}

		swapped, appErr := p.API.KVCompareAndSet(kvKey, tokenBytes, []byte(reEncrypted))
		if appErr != nil {
			return fmt.Errorf("failed to update token for user %s: %w", userID, appErr)
		}
		if swapped {
			return nil
		}
	}

	return fmt.Errorf("exceeded retries updating token host binding for user %s", userID)
}
