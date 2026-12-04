// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"golang.org/x/oauth2"

	"github.com/mattermost/mattermost-plugin-gitlab/server/gitlab"
)

const (
	invalidNotifySubCommand    = "Invalid notify command. Available commands are add and help"
	unknownNotifyOptionMessage = "Unknown notify option. The only option is all-branches."
	notifyEmptySiteURLMessage  = "Unable to publish notify variables. The Mattermost Site URL is not set. Set it in the Admin Console."
	notifyDisabledMessage      = "Notify posts are turned off. A system admin can turn on Enable Notify Posts in the GitLab plugin settings."
	notifyChannelMessage       = "Notify subscriptions are only available in public and private channels. Direct messages and group messages cannot receive them."
)

// notifyCommand is /gitlab notify. It publishes the CI variables a job uses to
// post a report. It does not create a GitLab hook.
type notifyCommand struct {
	plugin *Plugin
}

func (p *Plugin) newNotifyCommand() *notifyCommand {
	return &notifyCommand{plugin: p}
}

type notifyAddRequest struct {
	namespace string
	protected bool
}

// Execute runs one notify subcommand and returns the message to show the user.
func (c *notifyCommand) Execute(ctx context.Context, parameters []string, info *gitlab.UserInfo, enablePrivateRepo bool) string {
	if len(parameters) < 1 {
		return invalidNotifySubCommand
	}
	switch parameters[0] {
	case "help":
		return notifyHelpText()
	case commandAdd:
		if !c.plugin.getConfiguration().EnableNotify {
			return notifyDisabledMessage
		}
		return c.add(ctx, parameters[1:], info, enablePrivateRepo)
	default:
		return invalidNotifySubCommand
	}
}

func (c *notifyCommand) add(ctx context.Context, args []string, info *gitlab.UserInfo, enablePrivateRepo bool) string {
	req, errText := parseNotifyAdd(args)
	if errText != "" {
		return errText
	}

	siteURL := getSiteURL(c.plugin.client)
	if siteURL == "" {
		return notifyEmptySiteURLMessage
	}

	group, project, err := c.resolve(ctx, info, req.namespace, enablePrivateRepo)
	if err != nil {
		return err.Error()
	}
	resolved := namespaceFromGroupAndProject(group, project)

	auditRec := plugin.MakeAuditRecord("publishNotify", model.AuditStatusFail)
	defer c.plugin.API.LogAuditRec(auditRec)
	auditRec.Actor.UserId = info.UserID
	model.AddEventParameterAuditableToAuditRec(auditRec, "publish_notify", PublishNotifyAuditParams{
		MattermostUserID: info.UserID,
		GitlabUsername:   info.GitlabUsername,
		Namespace:        resolved,
		Protected:        req.protected,
	})

	if err = c.plugin.isNamespaceAllowed(resolved); err != nil {
		auditRec.AddErrorDesc(err.Error())
		return err.Error()
	}

	webhookURL := fmt.Sprintf("%s/%s", siteURL, inboundWebhookURL)
	note, publishErr := c.plugin.publishNotifyCIVariables(ctx, info, group, project, webhookURL, req.protected)
	if publishErr != nil {
		auditRec.AddErrorDesc(publishErr.Error())
		return "Notify CI variables were not set: " + publishErr.Error()
	}
	auditRec.Success()
	return "This did not create a GitLab hook.\n" + note
}

func (c *notifyCommand) resolve(ctx context.Context, info *gitlab.UserInfo, namespace string, enablePrivateRepo bool) (group, project string, err error) {
	err = c.plugin.useGitlabClient(info, func(info *gitlab.UserInfo, token *oauth2.Token) error {
		respGroup, respProject, _, resolveErr := c.plugin.getGitlabClient().ResolveNamespaceAndProject(ctx, info, token, namespace, enablePrivateRepo)
		if resolveErr != nil {
			return resolveErr
		}
		group = respGroup
		project = respProject
		return nil
	})
	return group, project, err
}

// allBranchesItems offers all-branches once, in the slot after the path.
// A finished all-branches or protected word closes the list so a third argument is not offered.
func (c *notifyCommand) allBranchesItems(userInput string) []model.AutocompleteListItem {
	if !notifyAddOffersAllBranches(userInput) {
		return []model.AutocompleteListItem{}
	}
	return []model.AutocompleteListItem{{
		Item:     "all-branches",
		HelpText: allBranchesNotifyHelp,
	}}
}

func (p *Plugin) autocompleteNotifyAllBranches(w http.ResponseWriter, r *http.Request) {
	writeAutocompleteItems(w, p.newNotifyCommand().allBranchesItems(r.URL.Query().Get("user_input")))
}

func (p *Plugin) handleNotify(ctx context.Context, args *model.CommandArgs, parameters []string, info *gitlab.UserInfo) (*model.CommandResponse, *model.AppError) {
	message := p.newNotifyCommand().Execute(ctx, parameters, info, p.getConfiguration().EnablePrivateRepo)
	return p.getCommandResponse(args, message, true), nil
}

func parseNotifyAdd(args []string) (notifyAddRequest, string) {
	if len(args) < 1 || strings.TrimSpace(args[0]) == "" {
		return notifyAddRequest{}, specifyRepositoryMessage
	}
	if len(args) > 2 {
		return notifyAddRequest{}, unknownNotifyOptionMessage
	}
	req := notifyAddRequest{namespace: args[0], protected: true}
	if len(args) == 2 {
		switch strings.ToLower(args[1]) {
		case "all-branches":
			req.protected = false
		case "protected":
			req.protected = true
		default:
			return notifyAddRequest{}, unknownNotifyOptionMessage
		}
	}
	return req, ""
}

func notifyAddOffersAllBranches(userInput string) bool {
	fields := strings.Fields(userInput)
	addAt := -1
	for i, field := range fields {
		if strings.EqualFold(field, "add") {
			addAt = i
			break
		}
	}
	if addAt < 0 || addAt+1 >= len(fields) {
		return false
	}
	if notifyOptionWord(fields[addAt+1]) {
		return false
	}
	// The option slot is already filled. Hide the suggestion so it is not offered again.
	if addAt+2 < len(fields) && (strings.HasSuffix(userInput, " ") || strings.HasSuffix(userInput, "\t")) && notifyOptionWord(fields[addAt+2]) {
		return false
	}
	return true
}

func notifyOptionWord(word string) bool {
	switch strings.ToLower(word) {
	case "all-branches", "protected":
		return true
	default:
		return false
	}
}

// notifyMovedFromWebhook tells people who still pass notify to webhook add
// which command publishes the variables. A standalone notify word is required.
// notify,PipelineEvents stays one trigger word and is not this command.
func notifyMovedFromWebhook(parameters []string) string {
	if len(parameters) < 3 {
		return ""
	}
	found := false
	allBranches := false
	for _, word := range parameters[2:] {
		switch strings.ToLower(word) {
		case "notify":
			found = true
		case "all-branches":
			allBranches = true
		}
	}
	if !found {
		return ""
	}
	command := "/gitlab notify add " + parameters[1]
	if allBranches {
		command += " all-branches"
	}
	return "Notify variables are published with `" + command + "`. /gitlab webhook add only creates a GitLab hook. Run notify add, then webhook add with the events you want."
}
