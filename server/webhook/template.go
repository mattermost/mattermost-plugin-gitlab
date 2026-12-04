// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package webhook

import (
	"github.com/xanzy/go-gitlab"

	"github.com/mattermost/mattermost-plugin-gitlab/server/subscription"
)

// jobPostsForSubs posts the stock job card to every channel subscribed to jobs.
func jobPostsForSubs(subs []*subscription.Subscription, fallback, from string) []*HandleWebhook {
	var channels []string
	for _, sub := range subs {
		if sub.Jobs() {
			channels = append(channels, sub.ChannelID)
		}
	}
	if len(channels) == 0 {
		return nil
	}
	return handlersFromGrouped(from, []string{fallback}, map[string][]string{fallback: channels})
}

// messagesForSubs posts the hardcoded card to channels with no template and the
// rendered template to channels that have one. Channels with the same text share a post.
func messagesForSubs(subs []*subscription.Subscription, include func(*subscription.Subscription) bool, feature, fallback string, values map[string]string, from string) []*HandleWebhook {
	grouped := map[string][]string{}
	var order []string
	for _, sub := range subs {
		if !include(sub) {
			continue
		}
		message := fallback
		if tmpl := sub.Template(feature); tmpl != "" {
			rendered := subscription.Render(tmpl, values)
			if rendered != "" {
				message = rendered
			}
		}
		if _, ok := grouped[message]; !ok {
			order = append(order, message)
		}
		grouped[message] = append(grouped[message], sub.ChannelID)
	}

	return handlersFromGrouped(from, order, grouped)
}

func handlersFromGrouped(from string, order []string, grouped map[string][]string) []*HandleWebhook {
	handlers := make([]*HandleWebhook, 0, len(order))
	for _, message := range order {
		handlers = append(handlers, &HandleWebhook{
			From:       from,
			Message:    message,
			ToUsers:    []string{},
			ToChannels: grouped[message],
		})
	}
	return handlers
}

func eventUserText(user *gitlab.EventUser, usernameOnly bool) string {
	if user == nil {
		return ""
	}
	if usernameOnly || user.Name == "" {
		return user.Username
	}
	return user.Name
}

func deploymentIcon(status string) string {
	switch status {
	case statusRunning:
		return ":rocket:"
	case statusCreated:
		return ":clock1:"
	case statusCanceled:
		return ":no_entry_sign:"
	case statusSuccess:
		return ":large_green_circle:"
	case statusFailed:
		return ":red_circle:"
	default:
		return ""
	}
}

func releaseIcon(action string) string {
	switch action {
	case statusCreate:
		return ":new:"
	case statusUpdate:
		return ":arrows_counterclockwise:"
	case statusDelete:
		return ":red_circle:"
	default:
		return ""
	}
}

func pipelineIcon(status string) string {
	switch status {
	case statusRunning:
		return ":rocket:"
	case statusSuccess:
		return ":large_green_circle:"
	case statusFailed:
		return ":red_circle:"
	default:
		return ""
	}
}
