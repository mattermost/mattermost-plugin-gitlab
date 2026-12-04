// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/pkg/errors"

	"github.com/mattermost/mattermost/server/public/model"

	"github.com/mattermost/mattermost-plugin-gitlab/server/gitlab"
	"github.com/mattermost/mattermost-plugin-gitlab/server/subscription"
)

func parseMessageArgs(parameters []string) (path, feature string, err error) {
	if len(parameters) < 2 {
		return "", "", errors.New("Usage: `/gitlab subscriptions message owner[/repo] pipeline|deployments|releases|notify`")
	}
	return parameters[0], strings.ToLower(parameters[1]), nil
}

func (p *Plugin) messageCommand(ctx context.Context, parameters []string, channelID string, config *configuration, info *gitlab.UserInfo) (string, bool) {
	path, feature, err := parseMessageArgs(parameters)
	if err != nil {
		return err.Error(), true
	}
	if feature != subscription.TemplateNotify && !subscription.TemplateFeature(feature) {
		return "templates are available for pipeline, deployments, releases, and notify", true
	}
	if feature == subscription.TemplateNotify && !config.EnableNotify {
		return notifyDisabledMessage, true
	}

	repository, sub, errMsg := p.loadMessageSubscription(ctx, info, config, channelID, path, feature)
	if errMsg != "" {
		return errMsg, true
	}

	prefill := sub.Template(feature)
	if prefill == "" {
		prefill = subscription.DefaultTemplate(feature)
	}
	var messages []subscription.JobMessage
	if feature == subscription.TemplateNotify {
		messages = sub.NotifyMessagesForEdit()
	}
	p.openMessageTemplateModal(info.UserID, channelID, strings.Trim(repository, "/"), feature, prefill, subscription.TemplateHelp(feature), messages, subscription.DefaultTemplate(feature))
	return "", true
}

func (p *Plugin) loadMessageSubscription(ctx context.Context, info *gitlab.UserInfo, config *configuration, channelID, path, feature string) (string, *subscription.Subscription, string) {
	if feature == subscription.TemplateNotify && (config == nil || !config.EnableNotify) {
		return "", nil, notifyDisabledMessage
	}
	fullPath := normalizePath(path, config.GitlabURL)
	namespace, project, resolveErr := p.resolveNotifyPath(ctx, info, fullPath, config.EnablePrivateRepo)
	if resolveErr != nil {
		return "", nil, resolveErr.Error()
	}
	repository := fullPathFromNamespaceAndProject(namespace, project)
	if err := p.isNamespaceAllowed(namespace); err != nil {
		return "", nil, err.Error()
	}
	if _, memberErr := p.client.Channel.GetMember(channelID, info.UserID); memberErr != nil {
		return "", nil, "You are not a member of this channel."
	}
	// Subscribe still allows a public project with no role. Editing the bot's wording does not.
	if !p.permissionToEditTemplate(ctx, info.UserID, namespace, project) {
		return "", nil, templateEditPermissionMessage
	}

	sub, findErr := p.findChannelSubscription(channelID, repository)
	if findErr != nil {
		return "", nil, findErr.Error()
	}
	if sub == nil {
		shown := strings.Trim(repository, "/")
		return "", nil, fmt.Sprintf("This channel is not subscribed to `%s`. Run `/gitlab subscriptions add %s` first.", shown, shown)
	}
	if !sub.HasFeature(feature) {
		return "", nil, fmt.Sprintf("This channel is not subscribed to `%s` for `%s`.", feature, strings.Trim(repository, "/"))
	}
	return repository, sub, ""
}

func (p *Plugin) openMessageTemplateModal(userID, channelID, path, feature, template, help string, messages []subscription.JobMessage, defaultTemplate string) {
	encoded, err := json.Marshal(messages)
	if err != nil {
		encoded = []byte("[]")
	}
	p.API.PublishWebSocketEvent(
		wsEventMessageTemplate,
		map[string]any{
			"channel_id":       channelID,
			"path":             path,
			"feature":          feature,
			"template":         template,
			"help":             help,
			"messages":         string(encoded),
			"default_template": defaultTemplate,
		},
		&model.WebsocketBroadcast{UserId: userID},
	)
}

func (p *Plugin) storeSubscriptionTemplate(channelID, repository, feature, template string, clear bool) error {
	_, err := p.updateSubscriptions(func(subs *Subscriptions) error {
		for _, sub := range subs.Repositories[repository] {
			if sub.ChannelID != channelID {
				continue
			}
			if sub.FeatureTemplates == nil {
				sub.FeatureTemplates = map[string]string{}
			}
			if clear {
				delete(sub.FeatureTemplates, feature)
			} else {
				sub.FeatureTemplates[feature] = template
			}
			if len(sub.FeatureTemplates) == 0 {
				sub.FeatureTemplates = nil
			}
			return nil
		}
		return errors.New("subscription not found")
	})
	if err != nil {
		return errors.New("failed to store template")
	}
	return nil
}

func (p *Plugin) storeNotifyMessages(channelID, repository string, messages []subscription.JobMessage, clear bool) error {
	_, err := p.updateSubscriptions(func(subs *Subscriptions) error {
		for _, sub := range subs.Repositories[repository] {
			if sub.ChannelID != channelID {
				continue
			}
			if !clear && !sub.HasFeature(subscription.TemplateNotify) {
				return errors.New("subscription does not include notify")
			}
			if clear {
				sub.NotifyMessages = nil
			} else {
				sub.NotifyMessages = messages
			}
			return nil
		}
		return errors.New("subscription not found")
	})
	if err != nil {
		return errors.New("failed to store template")
	}
	return nil
}

type messageTemplateBody struct {
	ChannelID string                    `json:"channel_id"`
	Path      string                    `json:"path"`
	Feature   string                    `json:"feature"`
	Template  string                    `json:"template"`
	Messages  []subscription.JobMessage `json:"messages"`
	Clear     bool                      `json:"clear"`
}

func (p *Plugin) saveMessageTemplate(c *UserContext, w http.ResponseWriter, r *http.Request) {
	var body messageTemplateBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxAPIRequestBodySize)).Decode(&body); err != nil {
		p.writeAPIError(w, &APIErrorResponse{Message: "invalid body", StatusCode: http.StatusBadRequest})
		return
	}
	body.Feature = strings.ToLower(strings.TrimSpace(body.Feature))
	if body.Feature != subscription.TemplateNotify && !subscription.TemplateFeature(body.Feature) {
		p.writeAPIError(w, &APIErrorResponse{Message: "templates are available for pipeline, deployments, releases, and notify", StatusCode: http.StatusBadRequest})
		return
	}
	switch {
	case body.Feature == subscription.TemplateNotify:
		for i := range body.Messages {
			body.Messages[i].Title = strings.TrimSpace(body.Messages[i].Title)
		}
		body.Messages = subscription.WithDefaultJobMessage(body.Messages, "", subscription.DefaultTemplate(subscription.TemplateNotify))
		if !body.Clear && len(body.Messages) > 0 {
			if err := subscription.ValidateNotifyMessages(body.Messages); err != nil {
				p.writeAPIError(w, &APIErrorResponse{Message: err.Error(), StatusCode: http.StatusBadRequest})
				return
			}
		} else {
			body.Clear = true
		}
	case !body.Clear && strings.TrimSpace(body.Template) != "":
		if err := subscription.ValidateTemplate(body.Feature, body.Template); err != nil {
			p.writeAPIError(w, &APIErrorResponse{Message: err.Error(), StatusCode: http.StatusBadRequest})
			return
		}
	default:
		body.Clear = true
	}

	repository, _, errMsg := p.loadMessageSubscription(c.Ctx, c.GitlabInfo, p.getConfiguration(), body.ChannelID, body.Path, body.Feature)
	if errMsg != "" {
		p.writeAPIError(w, &APIErrorResponse{Message: errMsg, StatusCode: http.StatusForbidden})
		return
	}
	var err error
	switch body.Feature {
	case subscription.TemplateNotify:
		err = p.storeNotifyMessages(body.ChannelID, repository, body.Messages, body.Clear)
	default:
		err = p.storeSubscriptionTemplate(body.ChannelID, repository, body.Feature, body.Template, body.Clear)
	}
	if err != nil {
		p.writeAPIError(w, &APIErrorResponse{Message: "Couldn't store the template. Try again.", StatusCode: http.StatusInternalServerError})
		return
	}
	shown := strings.Trim(repository, "/")
	text := fmt.Sprintf("Saved the `%s` template for `%s`.", body.Feature, shown)
	if body.Feature == subscription.TemplateNotify && !body.Clear {
		text = fmt.Sprintf("Saved %d %s messages for `%s`.", len(body.Messages), body.Feature, shown)
	}
	if body.Clear {
		text = fmt.Sprintf("Cleared the `%s` template for `%s`. Posts use the standard card again.", body.Feature, shown)
	}
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": text})
}
