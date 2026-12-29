// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"context"
	"fmt"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/mattermost/mattermost/server/public/pluginapi/experimental/command"
	"github.com/pkg/errors"
	gitlabLib "github.com/xanzy/go-gitlab"
	"golang.org/x/oauth2"

	"github.com/mattermost/mattermost-plugin-gitlab/server/gitlab"
	"github.com/mattermost/mattermost-plugin-gitlab/server/subscription"
)

const commandHelp = `* |/gitlab connect| - Connect your Mattermost account to your GitLab account
* |/gitlab disconnect| - Disconnect your Mattermost account from your GitLab account
* |/gitlab todo| - Get a list of todos, assigned issues, assigned merge requests and merge requests awaiting your review
* |/gitlab subscriptions list| - Will list the current channel subscriptions
* |/gitlab subscriptions add owner[/repo] [features]| - Subscribe the current channel to receive notifications about opened merge requests and issues for a group or repository
  * |features| is a comma-delimited list of one or more the following:
    * issues - includes new and closed issues
	* confidential_issues - includes new and closed confidential issues
	* jobs - includes jobs status updates
	* merges - includes new and closed merge requests
    * pushes - includes pushes
	* issue_comments - includes new issue comments
	* merge_request_comments - include new merge-request comments
	* merge_request_assigns - includes merge request assignment and unassignment notifications
	* issue_assigns - includes issue assignment and unassignment notifications
	* pipeline - includes pipeline runs
	* tag - include tag creation
    * pull_reviews - includes merge request reviews
	* label:"<label-1-name>","<label-2-name>" - must include "merges" or "issues" in feature list when using labels
	* deployments - includes deployments
	* releases - includes releases
	* notify - lets a CI job post its own message to this channel. Not a GitLab hook event
    * |*| - every feature above, including notify. Opens the notify editor
    * Defaults to "merges,issues,tag"
* |/gitlab subscriptions help| - What each subscription feature posts, including notify
* |/gitlab subscriptions examples| - Copy-paste setups. |examples notify| is the CI post setup
* |/gitlab subscriptions delete owner/repo| - Unsubscribe the current channel from a repository
* |/gitlab subscriptions message owner[/repo] pipeline|deployments|releases|notify| - Open the dialog that edits the {{key}} wording. Requires Reporter or higher on that GitLab project or group. A public project does not waive the role. Notify can hold several titled messages. The command never saves the wording itself. Jobs always use the standard card.
* |/gitlab pipelines run [owner]/repo [ref]| - Run a pipeline for specific repository and ref (branch/tag)
* |/gitlab me| - Display the connected GitLab account
* |/gitlab settings [setting] [value]| - Update your user settings
  * |setting| can be "notifications" or "reminders"
  * |value| can be "on" or "off"
* |/gitlab webhook list [owner]/repo| - Will list associated group or project hooks.
* |/gitlab webhook add owner[/repo] [options] [url] [token]|
  * |options| is a comma-delimited list of one or more the following:
	 * |*| - or missing defaults to all with SSL verification enabled
	 * *noSSL - all triggers with SSL verification not enabled.
	 * PushEvents
	 * TagPushEvents
	 * Comments
	 * ConfidentialComments
	 * IssuesEvents
	 * ConfidentialIssuesEvents
	 * MergeRequestsEvents
	 * JobEvents
	 * PipelineEvents
	 * WikiPageEvents
	 * DeploymentEvents
	 * ReleaseEvents
	 * SSLverification
  * |url| is the URL that will be called when triggered. Defaults to this plugins URL
  * |token| Secret token. Required when |url| is set to a custom URL. Defaults to secret token used in plugin's settings when using this plugins URL.
* |/gitlab webhook help| - What each hook option delivers, and how that lines up with a subscription feature
* |/gitlab notify add owner[/repo] [all-branches]| - Publish MATTERMOST_URL and a notify token for a CI job. Does not create a GitLab hook. |all-branches| publishes them for every branch. Leave it out for protected branches and tags. Running it again replaces the token.
* |/gitlab notify help| - How the CI job posts a report
* |/gitlab about| - Display build information about the plugin
`

const (
	inboundWebhookURL                 = "plugins/com.github.manland.mattermost-plugin-gitlab/webhook"
	specifyRepositoryMessage          = "Please specify a repository."
	specifyRepositoryAndBranchMessage = "Please specify a repository and a branch."
	unknownActionMessage              = "Unknown action, please use `/gitlab help` to see all actions available."
	newWebhookEmptySiteURLmessage     = "Unable to create webhook. The Mattermot Site URL is not set. " +
		"Set it in the Admin Console or rerun /gitlab webhook add group/project URL including the desired URL."
	customWebhookURLTokenRequiredMessage = "A token is required when using a custom URL. " +
		"Rerun /gitlab webhook add group/project options URL token including the desired token."
)

const (
	groupNotFoundMessage = "Unable to find GitLab group: "

	projectNotFoundMessage = "Unable to find project with namespace: "

	invalidSubscribeSubCommand           = "Invalid subscribe command. Available commands are add, delete, list, message, help, and examples"
	missingOrgOrRepoFromSubscribeCommand = "Please provide the owner[/repo]"

	invalidPipelinesSubCommand = "Invalid pipelines command. Available commands are run, list"
)

const (
	commandAdd     = "add"
	commandDelete  = "delete"
	commandList    = "list"
	commandMessage = "message"

	commandRun = "run"
)

const (
	commandTimeout = 30 * time.Second
)

func (p *Plugin) getCommand(config *configuration) (*model.Command, error) {
	iconData, err := command.GetIconData(&p.client.System, "assets/icon.svg")
	if err != nil {
		return nil, errors.Wrap(err, "failed to get icon data")
	}

	return &model.Command{
		Trigger:              "gitlab",
		AutoComplete:         true,
		AutoCompleteDesc:     "Available commands: connect, disconnect, instance, todo, subscriptions, me, pipelines, settings, webhook, notify, setup, help, about",
		AutoCompleteHint:     "[command]",
		AutocompleteData:     p.getAutocompleteData(config),
		AutocompleteIconData: iconData,
	}, nil
}

func (p *Plugin) postCommandResponse(args *model.CommandArgs, text string, isEphemeralPost bool) {
	post := &model.Post{
		UserId:    p.BotUserID,
		ChannelId: args.ChannelId,
		RootId:    args.RootId,
		Message:   text,
	}

	if isEphemeralPost {
		p.client.Post.SendEphemeralPost(args.UserId, post)
		return
	}

	if err := p.client.Post.CreatePost(post); err != nil {
		p.client.Log.Error("Failed to create post", "error", err.Error())
	}
}

func (p *Plugin) getCommandResponse(args *model.CommandArgs, text string, isEphemeralPost bool) *model.CommandResponse {
	p.postCommandResponse(args, text, isEphemeralPost)
	return &model.CommandResponse{}
}

type authenticatedCommandHandlerFunc func(ctx context.Context, args *model.CommandArgs, parameters []string, info *gitlab.UserInfo) (*model.CommandResponse, *model.AppError)

type unauthenticatedCommandHandlerFunc func(args *model.CommandArgs, parameters []string) (*model.CommandResponse, *model.AppError)

// ExecuteCommand is the entrypoint for /gitlab commands. It returns a message to display to the user or an error.
func (p *Plugin) ExecuteCommand(c *plugin.Context, args *model.CommandArgs) (res *model.CommandResponse, appErr *model.AppError) {
	var (
		split      = strings.Fields(args.Command)
		cmd        = split[0]
		action     string
		parameters []string
	)
	if len(split) > 1 {
		action = split[1]
	}
	if len(split) > 2 {
		parameters = split[2:]
	}
	if cmd != "/gitlab" {
		return &model.CommandResponse{}, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()

	defer p.recoverFromPanic(args)

	unauthenticatedHandlers := map[string]unauthenticatedCommandHandlerFunc{
		"about":    p.handleAbout,
		"setup":    p.handleSetup,
		"instance": p.handleInstance,
		"connect":  p.handleConnect,
		"help":     p.handleHelp,
		"":         p.handleHelp,
	}
	if handler, ok := unauthenticatedHandlers[action]; ok {
		return handler(args, parameters)
	}

	if err := p.isConfigured(); err != nil {
		return p.handleConfigError(args, err)
	}

	info, apiErr := p.getGitlabUserInfoByMattermostID(args.UserId)
	if apiErr != nil {
		return p.handleUserNotConnected(args, apiErr)
	}

	authenticatedHandlers := map[string]authenticatedCommandHandlerFunc{
		"subscriptions": p.handleSubscribe,
		"subscription":  p.handleSubscribe,
		"subscribe":     p.handleSubscribe,
		"unsubscribe":   p.handleUnsubscribe,
		"disconnect":    p.handleDisconnect,
		"todo":          p.handleTodo,
		"issue":         p.handleIssue,
		"me":            p.handleMe,
		"settings":      p.handleSettings,
		"webhook":       p.handleWebhookHandler,
		"notify":        p.handleNotify,
		"pipelines":     p.handlePipelines,
	}
	if handler, ok := authenticatedHandlers[action]; ok {
		return handler(ctx, args, parameters, info)
	}

	return p.getCommandResponse(args, unknownActionMessage, true), nil
}

func (p *Plugin) handleConfigError(args *model.CommandArgs, err error) (*model.CommandResponse, *model.AppError) {
	isSysAdmin, sysErr := p.isAuthorizedSysAdmin(args.UserId)
	var text string
	switch {
	case sysErr != nil:
		text = "Error checking user's permissions"
		p.client.Log.Warn(text, "error", sysErr.Error())
	case isSysAdmin:
		text = "Before using this plugin, you'll need to configure it by running `/gitlab setup`"
	default:
		text = "Please contact your system administrator to configure the GitLab plugin."
	}

	p.postCommandResponse(args, text, true)
	return &model.CommandResponse{}, nil
}

func (p *Plugin) handleInstance(args *model.CommandArgs, parameters []string) (*model.CommandResponse, *model.AppError) {
	isSysAdmin, sysErr := p.isAuthorizedSysAdmin(args.UserId)
	if sysErr != nil {
		p.client.Log.Warn("Failed to check if user is System Admin", "error", sysErr.Error())
		return p.getCommandResponse(args, "Error checking user's permissions", true), nil
	}

	if !isSysAdmin {
		return p.getCommandResponse(args, "Only System Admins are allowed to manage instances.", true), nil
	}
	if len(parameters) < 1 {
		return p.getCommandResponse(args, "Please specify the instance command.", true), nil
	}

	switch parameters[0] {
	case "install":
		return p.handleInstallInstance(args, parameters[1:])
	case "edit":
		return p.handleEditInstance(args, parameters[1:])
	case "uninstall":
		return p.handleUnInstallInstance(args, parameters[1:])
	case "set-default":
		return p.handleSetDefaultInstance(args, parameters[1:])
	case "list":
		return p.handleListInstance(args, parameters[1:])
	default:
		return p.getCommandResponse(args, "Unknown instance command. Available commands: install, edit, uninstall, set-default, list", true), nil
	}
}

func (p *Plugin) handleInstallInstance(args *model.CommandArgs, parameters []string) (*model.CommandResponse, *model.AppError) {
	err := p.flowManager.StartOauthWizard(args.UserId)
	if err != nil {
		return p.getCommandResponse(args, err.Error(), true), nil
	}

	return &model.CommandResponse{}, nil
}

func (p *Plugin) handleEditInstance(args *model.CommandArgs, parameters []string) (*model.CommandResponse, *model.AppError) {
	if len(parameters) < 1 {
		return p.getCommandResponse(args, "Please specify the instance name.", true), nil
	}
	instanceName := strings.TrimSpace(strings.Join(parameters, " "))

	existing, err := p.getInstance(instanceName)
	if err != nil {
		return p.getCommandResponse(args, err.Error(), true), nil
	}

	dialogReq := model.OpenDialogRequest{
		TriggerId: args.TriggerId,
		URL:       fmt.Sprintf("/plugins/%s/api/v1/instance/edit", manifest.Id),
		Dialog: model.Dialog{
			CallbackId:       "edit_instance",
			Title:            "Edit GitLab Instance",
			IntroductionText: fmt.Sprintf("Editing instance **%s**.\n\n*Note: If you change the GitLab URL, you must enter the OAuth secret for the new host. Connected users will need to run `/gitlab disconnect` and reconnect, as existing tokens are only valid for the previous host.*", instanceName),
			State:            instanceName,
			SubmitLabel:      "Save",
			Elements: []model.DialogElement{
				{
					DisplayName: "GitLab URL",
					Name:        "gitlab_url",
					Type:        "text",
					SubType:     "url",
					Default:     existing.GitlabURL,
					Placeholder: "https://gitlab.example.com",
				},
				{
					DisplayName: "GitLab OAuth Application ID",
					Name:        "client_id",
					Type:        "text",
					SubType:     "text",
					Default:     existing.GitlabOAuthClientID,
					Placeholder: "Enter GitLab OAuth Application ID",
				},
				{
					DisplayName: "GitLab OAuth Secret",
					Name:        "client_secret",
					Type:        "text",
					SubType:     "password",
					Optional:    true,
					Placeholder: "Leave blank to keep existing secret (URL unchanged)",
				},
			},
		},
	}

	if err := p.client.Frontend.OpenInteractiveDialog(dialogReq); err != nil {
		p.client.Log.Warn("Failed to open edit instance dialog", "instance", instanceName, "error", err.Error())
		return p.getCommandResponse(args, "Failed to open edit instance dialog.", true), nil
	}

	return &model.CommandResponse{}, nil
}

func (p *Plugin) handleUnInstallInstance(args *model.CommandArgs, parameters []string) (*model.CommandResponse, *model.AppError) {
	if len(parameters) < 1 {
		return p.getCommandResponse(args, "Please specify the instance name.", true), nil
	}
	instanceName := strings.TrimSpace(strings.Join(parameters, " "))

	defaultChanged, newDefault, err := p.uninstallInstance(instanceName)
	if err != nil {
		return p.getCommandResponse(args, err.Error(), true), nil
	}

	msg := fmt.Sprintf("Instance '%s' has been uninstalled.", instanceName)
	if defaultChanged {
		if newDefault != "" {
			msg = fmt.Sprintf("Instance '%s' has been uninstalled. '%s' is now the default instance.", instanceName, newDefault)
		} else {
			msg = fmt.Sprintf("Instance '%s' has been uninstalled. No instances remain.", instanceName)
		}
	}

	return p.getCommandResponse(args, msg, true), nil
}

func (p *Plugin) handleSetDefaultInstance(args *model.CommandArgs, parameters []string) (*model.CommandResponse, *model.AppError) {
	if len(parameters) < 1 {
		return p.getCommandResponse(args, "Please specify the instance name.", true), nil
	}

	instanceName := strings.TrimSpace(strings.Join(parameters, " "))
	err := p.setDefaultInstance(instanceName)
	if err != nil {
		return p.getCommandResponse(args, err.Error(), true), nil
	}

	return p.getCommandResponse(args, fmt.Sprintf("Instance '%s' has been set as the default.", instanceName), true), nil
}

func (p *Plugin) handleListInstance(args *model.CommandArgs, parameters []string) (*model.CommandResponse, *model.AppError) {
	instanceDetailMap, err := p.getInstanceConfigMap()
	if err != nil {
		p.client.Log.Warn("Failed to get instance list", "error", err.Error())
		return p.getCommandResponse(args, "Error retrieving instance list.", true), nil
	}

	if len(instanceDetailMap) == 0 {
		return p.getCommandResponse(args, "No GitLab instances are currently installed.", true), nil
	}

	var builder strings.Builder
	builder.WriteString("### Installed GitLab Instances\n")
	builder.WriteString("| Instance Name | Instance URL |\n")
	builder.WriteString("|--------------|--------------|\n")
	for name, instanceConfiguration := range instanceDetailMap {
		builder.WriteString(fmt.Sprintf("| %s | %s |\n", name, instanceConfiguration.GitlabURL))
	}

	return p.getCommandResponse(args, builder.String(), true), nil
}

func (p *Plugin) handleUserNotConnected(args *model.CommandArgs, apiErr *APIErrorResponse) (*model.CommandResponse, *model.AppError) {
	text := "Unknown error."
	if apiErr.ID == APIErrorIDNotConnected {
		text = "You must connect your account to GitLab first. Either click on the GitLab logo in the bottom left of the screen or enter `/gitlab connect`."
	}
	return p.getCommandResponse(args, text, true), nil
}

func (p *Plugin) handleAbout(args *model.CommandArgs, parameters []string) (*model.CommandResponse, *model.AppError) {
	text, err := command.BuildInfo(model.Manifest{
		Id:      manifest.Id,
		Version: manifest.Version,
		Name:    manifest.Name,
	})
	if err != nil {
		text = errors.Wrap(err, "failed to get build info").Error()
	}
	p.postCommandResponse(args, text, true)
	return &model.CommandResponse{}, nil
}

func (p *Plugin) handleConnect(args *model.CommandArgs, parameters []string) (*model.CommandResponse, *model.AppError) {
	if !p.canConnect() {
		return p.getCommandResponse(args, "No instance is configured. Please specify an instance name or ask your system administrator to configure the plugin.", true), nil
	}

	if info, err := p.getGitlabUserInfoByMattermostID(args.UserId); err == nil && info != nil {
		target := "."
		if info.GitlabUsername != "" {
			target = fmt.Sprintf(" as `%s`.", info.GitlabUsername)
		}
		message := fmt.Sprintf("You are already connected to GitLab%s To view your profile run `/gitlab me`, or to connect to a different account run `/gitlab disconnect` first.", target)
		return p.getCommandResponse(args, message, true), nil
	}

	pluginURL := getPluginURL(p.client)
	if pluginURL == "" {
		return p.getCommandResponse(args, "Encountered an error connecting to GitLab.", true), nil
	}
	resp := p.getCommandResponse(args, fmt.Sprintf("[Click here to link your GitLab account.](%s/oauth/connect)", pluginURL), true)
	return resp, nil
}

func (p *Plugin) handleHelp(args *model.CommandArgs, parameters []string) (*model.CommandResponse, *model.AppError) {
	text := "###### Mattermost GitLab Plugin - Slash Command Help\n" + strings.ReplaceAll(commandHelp, "|", "`")
	return p.getCommandResponse(args, text, true), nil
}

func (p *Plugin) recoverFromPanic(args *model.CommandArgs) {
	if r := recover(); r != nil {
		p.client.Log.Warn("Recovered from a panic",
			"Command", args.Command,
			"UserId", args.UserId,
			"error", r,
			"stack", string(debug.Stack()))
		p.postCommandResponse(args, "An unexpected error occurred. Please try again later.", true)
		if *p.client.Configuration.GetConfig().ServiceSettings.EnableDeveloper {
			p.postCommandResponse(args, fmt.Sprintf("error: %v, \nstack:\n```%s```", r, string(debug.Stack())), true)
		}
	}
}

func (p *Plugin) handleSetup(args *model.CommandArgs, parameters []string) (*model.CommandResponse, *model.AppError) {
	userID := args.UserId
	isSysAdmin, err := p.isAuthorizedSysAdmin(userID)
	if err != nil {
		p.client.Log.Warn("Failed to check if user is System Admin", "error", err.Error())
		p.postCommandResponse(args, "Error checking user's permissions", true)
		return &model.CommandResponse{}, nil
	}

	if !isSysAdmin {
		p.postCommandResponse(args, "Only System Admins are allowed to set up the plugin.", true)
		return &model.CommandResponse{}, nil
	}

	if len(parameters) == 0 {
		err = p.flowManager.StartSetupWizard(userID, "")
	} else {
		switch parameters[0] {
		case "oauth":
			err = p.flowManager.StartOauthWizard(userID)
		case "webhook":
			err = p.flowManager.StartWebhookWizard(userID)
		case "announcement":
			err = p.flowManager.StartAnnouncementWizard(userID)
		default:
			p.postCommandResponse(args, fmt.Sprintf("Unknown subcommand %v", parameters[0]), true)
			return &model.CommandResponse{}, nil
		}
	}

	if err != nil {
		p.postCommandResponse(args, err.Error(), true)
	}

	return &model.CommandResponse{}, nil
}

func (p *Plugin) handleSubscribe(ctx context.Context, args *model.CommandArgs, parameters []string, info *gitlab.UserInfo) (*model.CommandResponse, *model.AppError) {
	config := p.getConfiguration()
	message, isEphemeralPost := p.subscribeCommand(ctx, parameters, args.ChannelId, config, info)
	if message == "" {
		return &model.CommandResponse{}, nil
	}
	return p.getCommandResponse(args, message, isEphemeralPost), nil
}

func (p *Plugin) handleUnsubscribe(ctx context.Context, args *model.CommandArgs, parameters []string, info *gitlab.UserInfo) (*model.CommandResponse, *model.AppError) {
	config := p.getConfiguration()
	var message string
	var err error
	var isEphemeralPost bool
	if len(parameters) == 0 {
		message = specifyRepositoryMessage
	} else {
		message, isEphemeralPost, err = p.subscriptionDelete(info, config, parameters[0], args.ChannelId)
		if err != nil {
			message = err.Error()
		}
	}
	return p.getCommandResponse(args, message, isEphemeralPost), nil
}

func (p *Plugin) handleDisconnect(ctx context.Context, args *model.CommandArgs, parameters []string, info *gitlab.UserInfo) (*model.CommandResponse, *model.AppError) {
	p.disconnectGitlabAccount(args.UserId)
	return p.getCommandResponse(args, "Disconnected your GitLab account.", true), nil
}

func (p *Plugin) handleTodo(ctx context.Context, args *model.CommandArgs, parameters []string, info *gitlab.UserInfo) (*model.CommandResponse, *model.AppError) {
	_, text, err := p.GetToDo(ctx, info)
	if err != nil {
		p.client.Log.Warn("can't get todo in command", "err", err.Error())
		return p.getCommandResponse(args, "Encountered an error getting your todo items.", true), nil
	}
	return p.getCommandResponse(args, text, true), nil
}

func (p *Plugin) handleIssue(ctx context.Context, args *model.CommandArgs, parameters []string, info *gitlab.UserInfo) (*model.CommandResponse, *model.AppError) {
	message := p.handleIssueHelper(nil, args, parameters)
	if message != "" {
		p.postCommandResponse(args, message, true)
	}
	return &model.CommandResponse{}, nil
}

func (p *Plugin) handleMe(ctx context.Context, args *model.CommandArgs, parameters []string, info *gitlab.UserInfo) (*model.CommandResponse, *model.AppError) {
	var gitUser *gitlabLib.User
	err := p.useGitlabClient(info, func(info *gitlab.UserInfo, client gitlab.Gitlab, token *oauth2.Token) error {
		resp, err := client.GetUserDetails(ctx, info, token)
		if err != nil {
			return err
		}
		gitUser = resp
		return nil
	})
	if err != nil {
		return p.getCommandResponse(args, "Encountered an error getting your GitLab profile.", true), nil
	}

	text := fmt.Sprintf("You are connected to GitLab as:\n# [![image](%s =40x40)](%s) [%s](%s)", gitUser.AvatarURL, gitUser.WebURL, gitUser.Username, gitUser.WebsiteURL)
	return p.getCommandResponse(args, text, true), nil
}

func (p *Plugin) handleSettings(ctx context.Context, args *model.CommandArgs, parameters []string, info *gitlab.UserInfo) (*model.CommandResponse, *model.AppError) {
	if len(parameters) < 2 {
		return p.getCommandResponse(args, "Please specify both a setting and value. Use `/gitlab help` for more usage information.", true), nil
	}

	setting := parameters[0]
	strValue := parameters[1]
	value := false
	if strValue == SettingOn {
		value = true
	} else if strValue != SettingOff {
		return p.getCommandResponse(args, "Invalid value. Accepted values are: \"on\" or \"off\".", true), nil
	}

	switch setting {
	case SettingNotifications:
		if value {
			if err := p.storeGitlabToUserIDMapping(info.GitlabUsername, info.UserID); err != nil {
				p.client.Log.Warn("can't store GitLab to user id mapping", "err", err.Error())
				return p.getCommandResponse(args, "Unknown error please retry or ask to an administrator to look at logs", true), nil
			}
			if err := p.storeGitlabIDToUserIDMapping(info.GitlabUsername, info.GitlabUserID); err != nil {
				p.client.Log.Warn("can't store GitLab to GitLab id mapping", "err", err.Error())
				return p.getCommandResponse(args, "Unknown error please retry or ask to an administrator to look at logs", true), nil
			}
		} else if err := p.deleteGitlabToUserIDMappingIfOwned(info.GitlabUsername, info.UserID); err != nil {
			p.client.Log.Warn("can't delete GitLab username in kvstore", "err", err.Error())
			return p.getCommandResponse(args, "Unknown error please retry or ask to an administrator to look at logs", true), nil
		}
		info.Settings.Notifications = value
	case SettingReminders:
		info.Settings.DailyReminder = value
	default:
		return p.getCommandResponse(args, "Unknown setting.", true), nil
	}

	if err := p.storeGitlabUserInfo(info); err != nil {
		p.client.Log.Warn("can't store user info after update by command", "err", err.Error())
		return p.getCommandResponse(args, "Unknown error please retry or ask to an administrator to look at logs", true), nil
	}

	return p.getCommandResponse(args, fmt.Sprintf("Settings updated: %s set to %s.", setting, strValue), true), nil
}

func (p *Plugin) handleWebhookHandler(ctx context.Context, args *model.CommandArgs, parameters []string, info *gitlab.UserInfo) (*model.CommandResponse, *model.AppError) {
	config := p.getConfiguration()
	message := p.webhookCommand(ctx, parameters, info, config.EnablePrivateRepo)
	return p.getCommandResponse(args, message, true), nil
}

func (p *Plugin) handlePipelines(ctx context.Context, args *model.CommandArgs, parameters []string, info *gitlab.UserInfo) (*model.CommandResponse, *model.AppError) {
	message := p.pipelinesCommand(ctx, parameters, args.ChannelId, info)
	return p.getCommandResponse(args, message, true), nil
}

func (p *Plugin) handleIssueHelper(_ *plugin.Context, args *model.CommandArgs, parameters []string) string {
	if len(parameters) == 0 {
		return "Invalid issue command. Available command is 'create'."
	}

	command := parameters[0]
	parameters = parameters[1:]

	switch command {
	case "create":
		p.openIssueCreateModal(args.UserId, args.ChannelId, strings.Join(parameters, " "))
		return ""
	default:
		return fmt.Sprintf("This command is not implemented yet. Command: %v", command)
	}
}

// webhookPermissionMessage builds a user-friendly message for GitLab permission
// failures when managing webhooks, naming the scope and the access required.
func webhookPermissionMessage(group, project string) string {
	scope := "group"
	if project != "" {
		scope = "repository"
	}
	return fmt.Sprintf("You don't have permission to manage webhooks for the %s `%s`. You need Maintainer or Owner access in GitLab.", scope, namespaceFromGroupAndProject(group, project))
}

// webhookCommand processes the /gitlab webhook commands
func (p *Plugin) webhookCommand(ctx context.Context, parameters []string, info *gitlab.UserInfo, enablePrivateRepo bool) string {
	if len(parameters) < 1 {
		return unknownActionMessage
	}
	subCommand := parameters[0]

	switch subCommand {
	case "help":
		return webhookHelpText()
	case commandList:
		if len(parameters) != 2 {
			return unknownActionMessage
		}

		namespace := parameters[1]
		var group, project string
		err := p.useGitlabClient(info, func(info *gitlab.UserInfo, client gitlab.Gitlab, token *oauth2.Token) error {
			respGroup, respProject, _, err := client.ResolveNamespaceAndProject(ctx, info, token, namespace, enablePrivateRepo)
			if err != nil {
				return err
			}
			group = respGroup
			project = respProject
			return nil
		})
		if err != nil {
			return err.Error()
		}

		if err := p.isNamespaceAllowed(namespaceFromGroupAndProject(group, project)); err != nil {
			return err.Error()
		}

		var webhookInfo []*gitlab.WebhookInfo
		if project != "" {
			err := p.useGitlabClient(info, func(info *gitlab.UserInfo, client gitlab.Gitlab, token *oauth2.Token) error {
				resp, err := client.GetProjectHooks(ctx, info, token, group, project)
				if err != nil {
					return err
				}
				webhookInfo = resp
				return nil
			})
			if err != nil {
				if errors.Is(err, gitlab.ErrForbidden) {
					return webhookPermissionMessage(group, project)
				}
				if errors.Is(err, gitlab.ErrNotFound) {
					return projectNotFoundMessage + namespace
				}
				return err.Error()
			}
		} else {
			err := p.useGitlabClient(info, func(info *gitlab.UserInfo, client gitlab.Gitlab, token *oauth2.Token) error {
				resp, err := client.GetGroupHooks(ctx, info, token, group)
				if err != nil {
					return err
				}
				webhookInfo = resp
				return nil
			})
			if err != nil {
				if errors.Is(err, gitlab.ErrForbidden) {
					return webhookPermissionMessage(group, project)
				}
				if errors.Is(err, gitlab.ErrNotFound) {
					return groupNotFoundMessage + group
				}
				return err.Error()
			}
		}
		if len(webhookInfo) == 0 {
			return fmt.Sprintf("No webhooks found in %s", namespace)
		}
		var sb strings.Builder
		for _, hook := range webhookInfo {
			sb.WriteString(hook.String())
		}
		return sb.String()

	case commandAdd:
		if len(parameters) < 2 {
			return unknownActionMessage
		}
		if moved := notifyMovedFromWebhook(parameters); moved != "" {
			return moved
		}

		siteURL := getSiteURL(p.client)
		if siteURL == "" {
			return newWebhookEmptySiteURLmessage
		}
		if len(parameters) > 5 {
			return unknownActionMessage
		}

		var triggers, hookURL, hookToken string
		if len(parameters) > 2 {
			triggers = parameters[2]
		}
		if len(parameters) > 3 {
			hookURL = parameters[3]
		}
		if len(parameters) > 4 {
			hookToken = parameters[4]
		}

		defaultURL := fmt.Sprintf("%v/%s", siteURL, inboundWebhookURL)
		urlPath := defaultURL
		if hookURL != "" {
			urlPath = hookURL
		}

		// See MM-71596
		if strings.TrimSuffix(urlPath, "/") == defaultURL {
			urlPath = defaultURL
		} else if hookToken == "" {
			return customWebhookURLTokenRequiredMessage
		}

		// default to all triggers unless specified
		triggersCsv := "*"
		if triggers != "" {
			triggersCsv = triggers
		}
		hookOptions := parseTriggers(triggersCsv)
		hookOptions.URL = urlPath

		if hookToken != "" {
			hookOptions.Token = hookToken
		} else {
			hookOptions.Token = p.getConfiguration().WebhookSecret
		}

		snapshot, snapErr := p.getEffectiveSnapshot(p.getConfiguration())
		if snapErr != nil {
			return snapErr.Error()
		}

		namespace := parameters[1]
		var group, project string
		namespaceErr := p.useGitlabClientSnapshot(snapshot, info, func(info *gitlab.UserInfo, client gitlab.Gitlab, token *oauth2.Token) error {
			respGroup, respProject, _, err := client.ResolveNamespaceAndProject(ctx, info, token, namespace, enablePrivateRepo)
			if err != nil {
				return err
			}
			group = respGroup
			project = respProject
			return nil
		})
		if namespaceErr != nil {
			return namespaceErr.Error()
		}

		resolvedNamespace := namespaceFromGroupAndProject(group, project)

		auditRec := plugin.MakeAuditRecord("addWebhook", model.AuditStatusFail)
		defer p.API.LogAuditRec(auditRec)
		auditRec.Actor.UserId = info.UserID

		auditParams := AddWebhookAuditParams{
			MattermostUserID: info.UserID,
			GitlabUsername:   info.GitlabUsername,
			Namespace:        resolvedNamespace,
			URL:              hookOptions.URL,
		}
		model.AddEventParameterAuditableToAuditRec(auditRec, "add_webhook", auditParams)

		if err := p.isNamespaceAllowed(resolvedNamespace); err != nil {
			auditRec.AddErrorDesc(err.Error())
			return err.Error()
		}

		newWebhook, err := p.createHook(ctx, snapshot, info, group, project, hookOptions)
		if err != nil {
			auditRec.AddErrorDesc(err.Error())
			if errors.Is(err, gitlab.ErrForbidden) {
				return webhookPermissionMessage(group, project)
			}
			return err.Error()
		}

		auditRec.Success()
		auditRec.AddEventResultState(AddWebhookAuditResult{
			HookID: newWebhook.ID,
			URL:    newWebhook.URL,
			Scope:  newWebhook.Scope.String(),
		})
		return fmt.Sprintf("Webhook Created:\n%s", newWebhook.String())

	default:
		return fmt.Sprintf("Unknown webhook command: %s", subCommand)
	}
}

func parseTriggers(triggersCsv string) *gitlab.AddWebhookOptions {
	var sslVerification, pushEvents, tagPushEvents, issuesEvents, confidentialIssuesEvents, noteEvents bool
	var confidentialNoteEvents, mergeRequestsEvents, jobEvents, pipelineEvents, wikiPageEvents, deploymentEvents, releaseEvents bool
	var all bool
	if triggersCsv == "*" {
		all = true
		sslVerification = true
	}
	if strings.EqualFold(triggersCsv, "*noSSL") {
		all = true
		sslVerification = false
	}
	for trigger := range strings.SplitSeq(triggersCsv, ",") {
		if strings.EqualFold(trigger, "SSLverification") {
			sslVerification = true
		}
		if all || strings.EqualFold(trigger, "PushEvents") {
			pushEvents = true
		}
		if all || strings.EqualFold(trigger, "TagPushEvents") {
			tagPushEvents = true
		}
		if all || strings.EqualFold(trigger, "IssuesEvents") {
			issuesEvents = true
		}
		if all || strings.EqualFold(trigger, "ConfidentialIssuesEvents") {
			confidentialIssuesEvents = true
		}
		if all || strings.EqualFold(trigger, "Comments") {
			noteEvents = true
		}
		if all || strings.EqualFold(trigger, "ConfidentialComments") {
			confidentialNoteEvents = true
		}
		if all || strings.EqualFold(trigger, "MergeRequestsEvents") {
			mergeRequestsEvents = true
		}
		if all || strings.EqualFold(trigger, "JobEvents") {
			jobEvents = true
		}
		if all || strings.EqualFold(trigger, "PipelineEvents") {
			pipelineEvents = true
		}
		if all || strings.EqualFold(trigger, "WikiPageEvents") {
			wikiPageEvents = true
		}
		if all || strings.EqualFold(trigger, "DeploymentEvents") {
			deploymentEvents = true
		}
		if all || strings.EqualFold(trigger, "ReleaseEvents") {
			releaseEvents = true
		}
	}

	return &gitlab.AddWebhookOptions{
		EnableSSLVerification:    sslVerification,
		ConfidentialNoteEvents:   confidentialNoteEvents,
		PushEvents:               pushEvents,
		IssuesEvents:             issuesEvents,
		ConfidentialIssuesEvents: confidentialIssuesEvents,
		MergeRequestsEvents:      mergeRequestsEvents,
		TagPushEvents:            tagPushEvents,
		NoteEvents:               noteEvents,
		JobEvents:                jobEvents,
		PipelineEvents:           pipelineEvents,
		WikiPageEvents:           wikiPageEvents,
		DeploymentEvents:         deploymentEvents,
		ReleaseEvents:            releaseEvents,
	}
}

func (p *Plugin) subscriptionDelete(userInfo *gitlab.UserInfo, config *configuration, fullPath, channelID string) (string, bool, error) {
	normalizedPath := normalizePath(fullPath, config.GitlabURL)
	deleted, updatedSubscriptions, err := p.Unsubscribe(channelID, normalizedPath)
	if err != nil {
		p.client.Log.Warn("can't unsubscribe channel in command", "err", err.Error())
		return "Encountered an error trying to unsubscribe. Please try again.", true, nil
	}

	if !deleted {
		return "Subscription not found, please check repository name.", true, nil
	}

	p.sendChannelSubscriptionsUpdated(updatedSubscriptions, channelID)

	baseURL := config.GitlabURL
	if !strings.HasSuffix(baseURL, "/") {
		baseURL += "/"
	}

	owner := strings.Split(normalizedPath, "/")[0]
	remainingPath := strings.Split(normalizedPath, "/")[1:]

	ctx, cancel := context.WithTimeout(context.Background(), webhookTimeout)
	defer cancel()

	var project *gitlabLib.Project
	var getProjectError error
	err = p.useGitlabClient(userInfo, func(info *gitlab.UserInfo, client gitlab.Gitlab, token *oauth2.Token) error {
		//nolint:govet // Ignore variable shadowing warning
		resp, err := client.GetProject(ctx, info, token, owner, strings.Join(remainingPath, "/"))
		if err != nil {
			getProjectError = err
		} else {
			project = resp
		}
		return nil
	})
	if project == nil || err != nil {
		if err != nil {
			p.client.Log.Warn("Can't get group in subscription delete", "err", err.Error(), "group", normalizedPath)
		}
	}

	var webhookMsg string
	if getProjectError == nil && project != nil {
		webhookMsg = fmt.Sprintf("\n Please delete the [webhook](%s) for this subscription unless it's required for other subscriptions.", fmt.Sprintf("%s%s/-/hooks", baseURL, normalizedPath))
	} else {
		var group *gitlabLib.Group
		var getGroupError error
		err = p.useGitlabClient(userInfo, func(info *gitlab.UserInfo, client gitlab.Gitlab, token *oauth2.Token) error {
			//nolint:govet // Ignore variable shadowing warning
			resp, err := client.GetGroup(ctx, info, token, owner, strings.Join(remainingPath, "/"))
			if err != nil {
				getGroupError = err
			} else {
				group = resp
			}
			return nil
		})
		if group == nil || err != nil {
			if err != nil {
				p.client.Log.Warn("Can't get project in subscription delete", "err", err.Error(), "project", normalizedPath)
			}
		}
		if getGroupError == nil && group != nil {
			webhookMsg = fmt.Sprintf("\n Please delete the [webhook](%s) for this subscription unless it's required for other subscriptions.", fmt.Sprintf("%sgroups/%s/-/hooks", baseURL, normalizedPath))
		} else {
			webhookMsg = "\n Please delete the webhook for this subscription unless it's required for other subscriptions."
		}
	}

	unsubscribeMessage := fmt.Sprintf("Successfully deleted subscription for %s.", fmt.Sprintf("[%s](%s)", normalizedPath, baseURL+normalizedPath))
	unsubscribeMessage += webhookMsg

	return unsubscribeMessage, false, nil
}

// subscriptionsListCommand list GitLab subscriptions in a channel
func (p *Plugin) subscriptionsListCommand(channelID string) string {
	var txt string
	subs, err := p.GetSubscriptionsByChannel(channelID)
	if err != nil {
		return err.Error()
	}

	if len(subs) == 0 {
		txt = "Currently there are no subscriptions in this channel"
	} else {
		txt = "### Subscriptions in this channel\n"
	}
	for _, sub := range subs {
		txt += fmt.Sprintf("* `%s` - %s\n", strings.Trim(sub.Repository, "/"), sub.Features)
		notifyState := "off"
		if sub.Notify() {
			notifyState = "on"
		}
		txt += fmt.Sprintf("  notify: %s\n", notifyState)
		if len(sub.NotifyMessages) > 0 {
			txt += "  notify messages:\n"
			for _, message := range sub.NotifyMessages {
				txt += fmt.Sprintf("  * %s\n", message.Title)
			}
		}
		for _, feature := range []string{subscription.TemplatePipeline, subscription.TemplateDeployments, subscription.TemplateReleases} {
			if tmpl := sub.Template(feature); tmpl != "" {
				txt += fmt.Sprintf("  %s: `%s`\n", feature, tmpl)
			}
		}
	}
	return txt
}

// notifySubscriptionRefusal stops a notify subscription that the channel cannot
// receive, or that the admin has not turned on. The delivery check in
// ensureBotInChannel stays in place for a subscription that already exists.
func (p *Plugin) notifySubscriptionRefusal(channelID, features, rawFeatures string, config *configuration) string {
	if !explicitNotifyFeature(features) {
		return ""
	}
	if config == nil || !config.EnableNotify {
		return notifyDisabledMessage
	}
	channel, err := p.client.Channel.Get(channelID)
	if err != nil || channel == nil {
		return "Couldn't check this channel, so the notify subscription was not saved."
	}
	switch channel.Type {
	case model.ChannelTypeOpen, model.ChannelTypePrivate:
		return ""
	case model.ChannelTypeDirect, model.ChannelTypeGroup:
		message := notifyChannelMessage
		if strings.TrimSpace(rawFeatures) == "*" {
			message += " * includes notify, so list the other features you want instead."
		}
		return message
	default:
		return notifyChannelMessage
	}
}

func notifyFeatureSuggestions(config *configuration, items []model.AutocompleteListItem) []model.AutocompleteListItem {
	if config != nil && config.EnableNotify {
		return items
	}
	kept := make([]model.AutocompleteListItem, 0, len(items))
	for _, item := range items {
		if item.Item == subscription.TemplateNotify {
			continue
		}
		kept = append(kept, item)
	}
	return kept
}

func explicitNotifyFeature(features string) bool {
	for feature := range strings.SplitSeq(features, ",") {
		if strings.TrimSpace(feature) == subscription.TemplateNotify {
			return true
		}
	}
	return false
}

func omitNotifyFeature(features string) string {
	kept := make([]string, 0)
	for feature := range strings.SplitSeq(features, ",") {
		feature = strings.TrimSpace(feature)
		if feature == "" || feature == subscription.TemplateNotify {
			continue
		}
		kept = append(kept, feature)
	}
	return strings.Join(kept, ",")
}

// featuresNeedGitLabHook reports whether the feature list includes anything GitLab must deliver.
// notify is a CI post into Mattermost and does not use the project hook.
func featuresNeedGitLabHook(features string) bool {
	for feature := range strings.SplitSeq(features, ",") {
		feature = strings.TrimSpace(feature)
		if feature == "" || feature == "notify" || strings.HasPrefix(feature, "label:") {
			continue
		}
		return true
	}
	return false
}

// subscriptionsAddCommand subscripes to A GitLab Project
func (p *Plugin) subscriptionsAddCommand(ctx context.Context, info *gitlab.UserInfo, config *configuration, fullPath, channelID, features string) string {
	// Pin one snapshot for the whole operation so a concurrent instance change can't resolve the
	// target against one GitLab host and validate or send tokens against another.
	snapshot, snapErr := p.getEffectiveSnapshot(config)
	if snapErr != nil {
		return snapErr.Error()
	}
	var namespace, project string
	var isUser bool
	err := p.useGitlabClientSnapshot(snapshot, info, func(info *gitlab.UserInfo, gitlabClient gitlab.Gitlab, token *oauth2.Token) error {
		respGroup, respProject, respIsUser, err := gitlabClient.ResolveNamespaceAndProject(ctx, info, token, fullPath, config.EnablePrivateRepo)
		if err != nil {
			return err
		}
		namespace = respGroup
		project = respProject
		isUser = respIsUser
		return nil
	})
	if err != nil {
		if errors.Is(err, gitlab.ErrNotFound) {
			return "Resource with such path is not found."
		} else if errors.Is(err, gitlab.ErrPrivateResource) {
			return "Requested resource is private."
		}
		p.client.Log.Warn(
			"unable to resolve subscription namespace and project name",
			"err", err.Error(),
		)
		return err.Error()
	}

	wantsConfidential := strings.Contains(features, "confidential_issues")

	// Only check the permissions for a project if the project subscription is created (Not a group or a subgroup subscription)
	if project != "" {
		if hasPermission := p.permissionToSubscribe(ctx, snapshot, info.UserID, namespace, project, wantsConfidential); !hasPermission {
			msg := "You don't have the permissions to create subscriptions for this project."
			if wantsConfidential {
				msg = "You don't have the permissions to subscribe to confidential issues for this project."
			}
			p.client.Log.Warn(msg)
			return msg
		}
	} else if wantsConfidential {
		groupAccessErr := p.useGitlabClientSnapshot(snapshot, info, func(info *gitlab.UserInfo, gitlabClient gitlab.Gitlab, token *oauth2.Token) error {
			_, groupErr := gitlabClient.GetGroup(ctx, info, token, namespace, "")
			return groupErr
		})
		if groupAccessErr != nil {
			msg := "You don't have the permissions to subscribe to confidential issues for this group."
			p.client.Log.Warn(msg, "err", groupAccessErr.Error())
			return msg
		}
	}

	if labelErr := p.validateSubscriptionLabels(ctx, snapshot, info, project, namespaceFromGroupAndProject(namespace, project), features, isUser); labelErr != nil {
		return labelErr.Error()
	}

	updatedSubscriptions, subscribeErr, instanceChanged := func() (*Subscriptions, error, bool) {
		p.effectiveLock.RLock()
		defer p.effectiveLock.RUnlock()

		if (p.effectiveResolved && p.effective == nil) || p.gitlabClient != snapshot.client {
			return nil, nil, true
		}

		subs, subErr := p.Subscribe(info, namespace, project, channelID, features)
		return subs, subErr, false
	}()

	if instanceChanged {
		p.client.Log.Warn("GitLab instance configuration changed while processing the subscription")
		return "GitLab instance configuration changed while processing the subscription. Please try again."
	}
	if subscribeErr != nil {
		p.client.Log.Warn(
			"failed to subscribe",
			"namespace", namespace,
			"project", project,
			"err", subscribeErr.Error(),
		)
		return subscribeErr.Error()
	}

	var hasHook bool
	hasHookError := false
	// A notify-only subscription has nothing for GitLab to deliver.
	switch {
	case featuresNeedGitLabHook(features) && project != "":
		hasHook, err = p.HasProjectHook(ctx, info, namespace, project)
		if err != nil {
			p.client.Log.Debug("Unable to fetch project webhook data", "Error", err.Error())
			hasHookError = true
		}
	case featuresNeedGitLabHook(features):
		hasHook, err = p.HasGroupHook(ctx, info, namespace)
		if err != nil {
			p.client.Log.Debug("Unable to fetch group webhook data", "Error", err.Error())
			hasHookError = true
		}
	default:
		hasHook = true
	}

	hookErrorMessage := ""
	if hasHookError {
		hookErrorMessage = "\n**Note:** We are unable to determine the webhook status for this project. Please contact your project administrator"
	}

	var hookStatusMessage string
	if !hasHook {
		// no web hook found
		hookStatusMessage = fmt.Sprintf("\nA Webhook is needed, run ```/gitlab webhook add %s``` to create one now.%s", fullPath, hookErrorMessage)
	}

	p.sendChannelSubscriptionsUpdated(updatedSubscriptions, channelID)

	probe := &subscription.Subscription{Features: features}
	// Hook cards and notify cards are both posted as the GitLab bot.
	if featuresNeedGitLabHook(features) || probe.HasFeature(subscription.TemplateNotify) {
		if joinErr := p.ensureBotInChannel(channelID); joinErr != nil {
			p.client.Log.Warn("gitlab bot could not join subscribed channel", "channel_id", channelID, "err", joinErr.Error())
			hookStatusMessage += "\nThe GitLab bot could not join this channel, so posts will fail until that is fixed: " + joinErr.Error()
		}
	}

	repository := fullPathFromNamespaceAndProject(namespace, project)
	shown := strings.Trim(repository, "/")
	if probe.HasFeature(subscription.TemplateNotify) {
		if !p.permissionToEditTemplate(ctx, info.UserID, namespace, project) {
			hookStatusMessage += "\n" + templateEditPermissionMessage
		} else {
			sub, findErr := p.findChannelSubscription(channelID, repository)
			if findErr != nil {
				p.client.Log.Warn("subscribed, but could not open the notify message dialog", "err", findErr.Error())
			} else {
				if sub == nil {
					sub = &subscription.Subscription{}
				}
				p.openMessageTemplateModal(info.UserID, channelID, shown, subscription.TemplateNotify, subscription.DefaultTemplate(subscription.TemplateNotify), subscription.TemplateHelp(subscription.TemplateNotify), sub.NotifyMessagesForEdit(), subscription.DefaultTemplate(subscription.TemplateNotify))
			}
		}
	}

	return fmt.Sprintf("Successfully subscribed to %s.%s", fullPath, hookStatusMessage)
}

// validateSubscriptionLabels verifies that all labels specified in features exist in the target project or group.
// For confirmed personal user namespaces (which have no group-level labels in GitLab), label validation is skipped.
func (p *Plugin) validateSubscriptionLabels(ctx context.Context, snapshot *effectiveSnapshot, info *gitlab.UserInfo, project, fullPath, features string, isUser bool) error {
	if isUser || !strings.Contains(features, "label:") {
		return nil
	}

	sub, err := subscription.New("", info.UserID, features, fullPath)
	if err != nil {
		return err
	}

	labels, err := sub.Labels()
	if err != nil || len(labels) == 0 {
		return err
	}

	var existingLabels []string
	if err := p.useGitlabClientSnapshot(snapshot, info, func(info *gitlab.UserInfo, gitlabClient gitlab.Gitlab, token *oauth2.Token) error {
		if project != "" {
			glLabels, fetchErr := gitlabClient.GetLabels(ctx, info, fullPath, token)
			if fetchErr != nil {
				return fetchErr
			}
			for _, l := range glLabels {
				existingLabels = append(existingLabels, l.Name)
			}
		} else {
			groupLabels, fetchErr := gitlabClient.GetGroupLabels(ctx, info, fullPath, token)
			if fetchErr != nil {
				return fetchErr
			}
			for _, l := range groupLabels {
				existingLabels = append(existingLabels, l.Name)
			}
		}
		return nil
	}); err != nil {
		return errors.Wrapf(err, "failed to verify labels for %s, please try again", fullPath)
	}

	for _, label := range labels {
		if !slices.Contains(existingLabels, label) {
			return fmt.Errorf("the label \"%s\" does not exist in %s", label, fullPath)
		}
	}

	return nil
}

// subscribeCommand process the /gitlab subscribe command.
// It returns a message and handles all errors my including helpful information in the message
func (p *Plugin) subscribeCommand(ctx context.Context, parameters []string, channelID string, config *configuration, info *gitlab.UserInfo) (string, bool) {
	if len(parameters) == 0 {
		return invalidSubscribeSubCommand, true
	}

	subcommand := parameters[0]

	switch subcommand {
	case "help":
		if subscriptionHelpFocus(parameters[1:]) == "notify" {
			return subscriptionExamplesText(true), true
		}
		return subscriptionHelpText(), true
	case "examples":
		return subscriptionExamplesText(subscriptionHelpFocus(parameters[1:]) == "notify"), true
	case commandList:
		return p.subscriptionsListCommand(channelID), true
	case commandAdd:
		if len(parameters) >= 2 && (parameters[1] == "help" || parameters[1] == "examples") {
			focusNotify := subscriptionHelpFocus(parameters[2:]) == "notify"
			if parameters[1] == "help" && !focusNotify {
				return subscriptionHelpText(), true
			}
			return subscriptionExamplesText(focusNotify), true
		}
		features := "merges,issues,tag"
		rawFeatures := ""
		if len(parameters) < 2 {
			return missingOrgOrRepoFromSubscribeCommand, true
		} else if len(parameters) > 2 {
			rawFeatures = strings.Join(parameters[2:], " ")
			features = subscription.NormalizeFeatures(rawFeatures)
		}
		// * means every feature. With notify turned off, that still subscribes
		// the other features instead of refusing the whole command.
		if strings.TrimSpace(rawFeatures) == "*" && !config.EnableNotify {
			features = omitNotifyFeature(features)
		}
		if refusal := p.notifySubscriptionRefusal(channelID, features, rawFeatures, config); refusal != "" {
			return refusal, true
		}
		// Resolve namespace and project name
		fullPath := normalizePath(parameters[1], config.GitlabURL)

		return p.subscriptionsAddCommand(ctx, info, config, fullPath, channelID, features), false
	case commandMessage:
		return p.messageCommand(ctx, parameters[1:], channelID, config, info)
	case commandDelete:
		if len(parameters) < 2 {
			return specifyRepositoryMessage, true
		}

		message, isEphemeralPost, err := p.subscriptionDelete(info, config, parameters[1], channelID)
		if err != nil {
			return err.Error(), true
		}
		return message, isEphemeralPost
	default:
		return invalidSubscribeSubCommand, true
	}
}

func (p *Plugin) pipelinesCommand(ctx context.Context, parameters []string, channelID string, info *gitlab.UserInfo) string {
	if len(parameters) == 0 {
		return invalidPipelinesSubCommand
	}
	subcommand := parameters[0]
	switch subcommand {
	case commandRun:
		if len(parameters) < 3 {
			return specifyRepositoryAndBranchMessage
		}
		namespace := parameters[1]
		ref := parameters[2]
		return p.pipelineRunCommand(ctx, namespace, ref, channelID, info)
	default:
		return unknownActionMessage
	}
}

// pipelineRunCommand run a pipeline in a project
func (p *Plugin) pipelineRunCommand(ctx context.Context, namespace, ref, channelID string, info *gitlab.UserInfo) string {
	var pipelineInfo *gitlab.PipelineInfo
	err := p.useGitlabClient(info, func(info *gitlab.UserInfo, gitlabClient gitlab.Gitlab, token *oauth2.Token) error {
		groupName, projectName, _, err := gitlabClient.ResolveNamespaceAndProject(ctx, info, token, namespace, true)
		if err != nil {
			return err
		}
		project, err := gitlabClient.GetProject(ctx, info, token, groupName, projectName)
		if err != nil {
			return err
		}
		projectID := fmt.Sprintf("%d", project.ID)
		pipelineInfo, err = gitlabClient.TriggerProjectPipeline(info, token, projectID, ref)
		if err != nil {
			return errors.Wrapf(err, "failed to run pipeline for Project: :%s", projectName)
		}
		return nil
	})
	if err != nil {
		return err.Error()
	}

	var txt string
	if pipelineInfo == nil {
		txt = "Currently there is no pipeline info"
		return txt
	}
	txt = "### Pipeline info\n"
	txt += fmt.Sprintf("**Status**: %s\n", pipelineInfo.Status)
	txt += fmt.Sprintf("**SHA**: %s\n", pipelineInfo.SHA)
	txt += fmt.Sprintf("**Ref**: %s\n", pipelineInfo.Ref)
	txt += fmt.Sprintf("**Triggered By**: %s\n", pipelineInfo.User)
	txt += fmt.Sprintf("**Visit pipeline [here](%s)** \n\n", pipelineInfo.WebURL)

	foundPipelineSubscription := false
	subs, err := p.GetSubscriptionsByChannel(channelID)
	if err != nil {
		p.client.Log.Warn("Failed to get subscriptions for the channel", "channel_id", channelID, "error", err.Error())
		return txt
	}

	for _, sub := range subs {
		if sub.Repository == namespace && sub.Pipeline() {
			foundPipelineSubscription = true
			break
		}
	}

	if !foundPipelineSubscription {
		txt += fmt.Sprintf("\n\n**Note:** This channel is currently not subscribed to pipeline event for `%s`. Run the command below if would you like to create a subscription.\n\n`/gitlab subscriptions add %s pipeline`", namespace, namespace)
	}

	return txt
}

func (p *Plugin) isAuthorizedSysAdmin(userID string) (bool, error) {
	user, err := p.client.User.Get(userID)
	if err != nil {
		return false, err
	}
	if !strings.Contains(user.Roles, "system_admin") {
		return false, nil
	}
	return true, nil
}

func (p *Plugin) getAutocompleteData(config *configuration) *model.AutocompleteData {
	if p.isConfigured() != nil {
		gitlab := model.NewAutocompleteData("gitlab", "[command]", "Available commands: setup, about")

		setup := model.NewAutocompleteData("setup", "", "Set up the GitLab plugin")
		gitlab.AddCommand(setup)

		about := command.BuildInfoAutocomplete("about")
		gitlab.AddCommand(about)

		return gitlab
	}

	gitlab := model.NewAutocompleteData("gitlab", "[command]", "Available commands: connect, disconnect, todo, subscriptions, me, pipelines, settings, webhook, instance, setup, help, about")

	connect := model.NewAutocompleteData("connect", "", "Connect your GitLab account")
	connect.AddStaticListArgument("Instance Name", true, p.getConnectInstanceAutoCompleteData())
	gitlab.AddCommand(connect)

	disconnect := model.NewAutocompleteData("disconnect", "", "disconnect your GitLab account")
	gitlab.AddCommand(disconnect)

	instance := model.NewAutocompleteData("instance", "[command]", "Install, Edit, Uninstall, List, Set-Default Instance")
	instance.RoleID = model.SystemAdminRoleId

	install := model.NewAutocompleteData("install", "", "Install GitLab Instance")
	instance.AddCommand(install)

	edit := model.NewAutocompleteData("edit", "", "Edit GitLab Instance")
	edit.AddStaticListArgument("Instance Name", true, p.getEditInstanceAutoCompleteData())
	instance.AddCommand(edit)

	setDefault := model.NewAutocompleteData("set-default", "", "Set the default GitLab instance to use")
	setDefault.AddStaticListArgument("Instance Name", true, p.getDefaultInstanceAutoCompleteData())
	instance.AddCommand(setDefault)

	uninstall := model.NewAutocompleteData("uninstall", "", "Uninstall GitLab Instance")
	uninstall.AddStaticListArgument("Instance Name", true, p.getUninstallInstanceAutoCompleteData())
	instance.AddCommand(uninstall)

	list := model.NewAutocompleteData("list", "", "List all installed GitLab instances")
	instance.AddCommand(list)

	gitlab.AddCommand(instance)

	todo := model.NewAutocompleteData("todo", "", "Get a list of todos, assigned issues, assigned merge requests and merge requests awaiting your review")
	gitlab.AddCommand(todo)

	issue := model.NewAutocompleteData("issue", "[command]", "Available commands: create")
	gitlab.AddCommand(issue)

	issueCreate := model.NewAutocompleteData("create", "[title]", "Open a dialog to create a new issue in Gitlab, using the title if provided")
	issue.AddCommand(issueCreate)

	subscriptions := model.NewAutocompleteData("subscriptions", "[command]", "Available commands: Add, List, Delete, Message, Help, Examples")

	subscriptionsList := model.NewAutocompleteData(commandList, "", "List current channel subscriptions")
	subscriptions.AddCommand(subscriptionsList)

	subscriptionsAdd := model.NewAutocompleteData(commandAdd, "owner[/repo] [features]", "Subscribe the current channel to receive notifications from a project")
	subscriptionsAdd.AddTextArgument("Project path: includes user or group name with optional slash project name", "owner[/repo]", "")
	subscriptionsAdd.AddStaticListArgument("", false, notifyFeatureSuggestions(config, []model.AutocompleteListItem{
		{Item: "notify"},
		{Item: "jobs"},
		{Item: "merges,issues,tag"},
		{Item: "pipeline"},
		{Item: "deployments"},
		{Item: "releases"},
		{Item: "pushes"},
		{Item: "issues"},
		{Item: "merges"},
		{Item: "tag"},
		{Item: "issue_comments"},
		{Item: "merge_request_comments"},
		{Item: "pull_reviews"},
		{Item: "confidential_issues"},
		{Item: "merge_request_assigns"},
		{Item: "issue_assigns"},
		{Item: "*"},
	}))
	subscriptions.AddCommand(subscriptionsAdd)

	subscriptionsDelete := model.NewAutocompleteData(commandDelete, "owner[/repo]", "Unsubscribe the current channel from a repository")
	subscriptionsDelete.AddTextArgument("Project path: includes user or group name with optional slash project name", "owner[/repo]", "")
	subscriptions.AddCommand(subscriptionsDelete)

	subscriptionsMessage := model.NewAutocompleteData(commandMessage, "owner[/repo] feature", "Open the message editor for a subscribed feature")
	subscriptionsMessage.AddTextArgument("Project path", "owner[/repo]", "")
	subscriptionsMessage.AddStaticListArgument("", true, notifyFeatureSuggestions(config, []model.AutocompleteListItem{
		{Item: "notify"},
		{Item: "pipeline"},
		{Item: "deployments"},
		{Item: "releases"},
	}))
	subscriptions.AddCommand(subscriptionsMessage)

	subscriptionsHelp := model.NewAutocompleteData("help", "[notify]", "What each subscription feature posts. Add notify for the CI post setup.")
	subscriptions.AddCommand(subscriptionsHelp)
	subscriptionsExamples := model.NewAutocompleteData("examples", "[notify]", "Copy-paste setups. notify shows the CI post setup.")
	subscriptions.AddCommand(subscriptionsExamples)

	gitlab.AddCommand(subscriptions)

	me := model.NewAutocompleteData("me", "", "Displays the connected GitLab account")
	gitlab.AddCommand(me)

	pipelines := model.NewAutocompleteData("pipelines", "[command]", "Available commands: Run, Trigger")
	pipelineRun := model.NewAutocompleteData(commandRun, "owner[/repo] [ref]", "Run a pipeline for the provided project")
	pipelineRun.AddTextArgument("Project path: includes user or group name with optional slash project name", "", "owner[/repo] [ref]")
	pipelines.AddCommand(pipelineRun)

	gitlab.AddCommand(pipelines)

	settings := model.NewAutocompleteData("settings", "[setting]", "Update your user settings")
	settingOptions := []model.AutocompleteListItem{{
		HelpText: "Turn notifications on/off",
		Item:     "notifications",
	}, {
		HelpText: "Turn reminders on/off",
		Item:     "reminders",
	}}
	settings.AddStaticListArgument("Setting to update", true, settingOptions)

	value := []model.AutocompleteListItem{{
		HelpText: "Turn setting on",
		Item:     "on",
	}, {
		HelpText: "Turn setting off",
		Item:     "off",
	}}
	settings.AddStaticListArgument("New value", true, value)
	gitlab.AddCommand(settings)

	webhook := model.NewAutocompleteData("webhook", "[command]", "Available Commands: list, add, help")
	webhookList := model.NewAutocompleteData(commandList, "owner/[repo]", "List existing project or group webhooks")
	webhookList.AddTextArgument("Project path: includes user or group name with optional slash project name", "owner[/repo]", "")
	webhook.AddCommand(webhookList)

	webhookAdd := model.NewAutocompleteData(commandAdd, "owner/[repo] [options] [url] [token]", "Add a project or group webhook")
	webhookAdd.AddTextArgument("Group or Project path: includes user or group name with optional slash project name", "owner[/repo]", "")
	// Loaded from the plugin so the event list closes once * or *noSSL is finished.
	webhookAdd.AddDynamicListArgument("", "plugins/"+manifest.Id+"/api/v1/autocomplete/webhook-add/events", true)
	webhookAdd.AddTextArgument("Where GitLab sends the hook. Leave this out to use this plugin's webhook URL. Set it only to send the hook somewhere else.", "[url]", "")
	webhookAdd.AddTextArgument("Secret sent with a custom URL. Required only when the URL above is not this plugin.", "[token]", "")
	webhook.AddCommand(webhookAdd)
	webhook.AddCommand(model.NewAutocompleteData("help", "", "What each webhook option delivers, and how it lines up with a subscription"))

	gitlab.AddCommand(webhook)

	if config.EnableNotify {
		notify := model.NewAutocompleteData("notify", "[command]", "Publish the CI variables a job uses to post a report")
		notifyAdd := model.NewAutocompleteData(commandAdd, "owner[/repo] [all-branches]", "Publish MATTERMOST_URL and a notify token. Does not create a GitLab hook.")
		notifyAdd.AddTextArgument("Group or Project path: includes user or group name with optional slash project name", "owner[/repo]", "")
		notifyAdd.AddDynamicListArgument("", "plugins/"+manifest.Id+"/api/v1/autocomplete/notify-add/all-branches", false)
		notify.AddCommand(notifyAdd)
		notify.AddCommand(model.NewAutocompleteData("help", "", "How a CI job posts a report, and how that differs from a GitLab hook"))
		gitlab.AddCommand(notify)
	}

	setup := model.NewAutocompleteData("setup", "[command]", "Available commands: oauth, webhook, announcement")
	setup.RoleID = model.SystemAdminRoleId
	setup.AddCommand(model.NewAutocompleteData("oauth", "", "Set up the OAuth2 Application in GitLab"))
	setup.AddCommand(model.NewAutocompleteData("webhook", "", "Create a webhook from GitLab to Mattermost"))
	setup.AddCommand(model.NewAutocompleteData("announcement", "", "Announce to your team that they can use GitLab integration"))
	gitlab.AddCommand(setup)

	help := model.NewAutocompleteData("help", "", "Display GiLab Plug Help.")
	gitlab.AddCommand(help)

	about := command.BuildInfoAutocomplete("about")
	gitlab.AddCommand(about)

	return gitlab
}

func (p *Plugin) getDefaultInstanceAutoCompleteData() []model.AutocompleteListItem {
	return buildInstanceAutocompleteItems(p.getInstanceList(), "Set '%s' as the default instance")
}

func (p *Plugin) getEditInstanceAutoCompleteData() []model.AutocompleteListItem {
	return buildInstanceAutocompleteItems(p.getInstanceList(), "Edit '%s' instance")
}

func (p *Plugin) getUninstallInstanceAutoCompleteData() []model.AutocompleteListItem {
	return buildInstanceAutocompleteItems(p.getInstanceList(), "Uninstall '%s' instance")
}

func (p *Plugin) getConnectInstanceAutoCompleteData() []model.AutocompleteListItem {
	return buildInstanceAutocompleteItems(p.getInstanceList(), "Connect your Mattermost account to '%s' instance")
}
