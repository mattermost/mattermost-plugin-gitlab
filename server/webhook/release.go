// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package webhook

import (
	"context"
	"fmt"

	"github.com/xanzy/go-gitlab"

	"github.com/mattermost/mattermost-plugin-gitlab/server/subscription"
)

func (w *webhook) HandleRelease(ctx context.Context, event *gitlab.ReleaseEvent) ([]*HandleWebhook, error) {
	handlers, err := w.handleChannelRelease(ctx, event)
	if err != nil {
		return nil, err
	}
	return cleanWebhookHandlers(handlers), nil
}

func (w *webhook) handleChannelRelease(ctx context.Context, event *gitlab.ReleaseEvent) ([]*HandleWebhook, error) {
	project := event.Project
	res := []*HandleWebhook{}
	message := fmt.Sprintf("### Release: **%s**\n", event.Action)

	switch event.Action {
	case statusCreate:
		message += fmt.Sprintf(":new: **Status**: %s\n", event.Action)
	case statusUpdate:
		message += fmt.Sprintf(":arrows_counterclockwise: **Status**: %s\n", event.Action)
	case statusDelete:
		message += fmt.Sprintf(":red_circle: **Status**: %s\n", event.Action)
	default:
		return res, nil
	}

	namespaceMetadata, err := normalizeNamespacedProjectByHomepage(event.Project.Homepage)
	if err != nil {
		return nil, err
	}

	fullNamespacePath := fmt.Sprintf("%s/%s", namespaceMetadata.Namespace, namespaceMetadata.Project)
	message += fmt.Sprintf("**Repository**: [%s](%s)\n", fullNamespacePath, event.Project.GitHTTPURL)
	if event.Action != statusDelete {
		message += fmt.Sprintf("**Release**: [%s](%s)\n", event.Name, event.URL)
	} else {
		message += fmt.Sprintf("**Release**: %s\n", event.Name)
	}

	subs := w.gitlabRetreiver.GetSubscribedChannelsForProject(
		ctx, namespaceMetadata.Namespace,
		namespaceMetadata.Project,
		project.VisibilityLevel == PublicVisibilityLevel,
		false,
	)
	values := map[string]string{
		"name":        event.Name,
		"tag":         event.Tag,
		"action":      event.Action,
		"url":         event.URL,
		"project":     fullNamespacePath,
		"project_url": event.Project.WebURL,
		"icon":        releaseIcon(event.Action),
	}
	return messagesForSubs(subs, (*subscription.Subscription).Releases, subscription.TemplateReleases, message, values, ""), nil
}
