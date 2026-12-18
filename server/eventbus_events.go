// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/mattermost/mattermost/server/public/pluginapi/events"
	gitlabLib "github.com/xanzy/go-gitlab"

	"github.com/mattermost/mattermost-plugin-gitlab/server/webhook"
)

// Groups are the palette headings subscribers browse; event and action names stay unique per plugin.
const (
	groupMergeRequests = "merge_requests"
	groupIssues        = "issues"
	groupRepository    = "repository"
	groupCICD          = "ci_cd"
	groupDeployments   = "deployments"
	groupAccounts      = "accounts"
	groupSubscriptions = "subscriptions"
	groupSetup         = "setup"
)

// eventBusGroups lists every group in palette order.
var eventBusGroups = []model.EventGroup{
	{Name: groupMergeRequests, Label: "Merge requests"},
	{Name: groupIssues, Label: "Issues"},
	{Name: groupRepository, Label: "Repository"},
	{Name: groupCICD, Label: "CI/CD"},
	{Name: groupDeployments, Label: "Deployments and releases"},
	{Name: groupAccounts, Label: "Accounts"},
	{Name: groupSubscriptions, Label: "Channel subscriptions"},
	{Name: groupSetup, Label: "Webhooks"},
}

const (
	eventMergeRequestOpened         = "merge_request_opened"
	eventMergeRequestClosed         = "merge_request_closed"
	eventMergeRequestReopened       = "merge_request_reopened"
	eventMergeRequestMerged         = "merge_request_merged"
	eventMergeRequestApproved       = "merge_request_approved"
	eventMergeRequestUnapproved     = "merge_request_unapproved"
	eventIssueOpened                = "issue_opened"
	eventIssueClosed                = "issue_closed"
	eventIssueReopened              = "issue_reopened"
	eventIssueCommentCreated        = "issue_comment_created"
	eventMergeRequestCommentCreated = "merge_request_comment_created"
	eventPush                       = "push"
	eventTagCreated                 = "tag_created"
	eventTagDeleted                 = "tag_deleted"
	eventPipelineSucceeded          = "pipeline_succeeded"
	eventPipelineFailed             = "pipeline_failed"
	eventReleaseCreated             = "release_created"
	eventDeploymentSucceeded        = "deployment_succeeded"
	eventDeploymentFailed           = "deployment_failed"
	eventUserConnected              = "user_connected"
	eventUserDisconnected           = "user_disconnected"
	eventSubscriptionCreated        = "subscription_created"
	eventSubscriptionDeleted        = "subscription_deleted"
)

type eventSpec struct {
	name        string
	group       string
	label       string
	description string
	fields      []model.EventField
}

func textField(key, label, description string) model.EventField {
	return model.EventField{Key: key, Label: label, Type: model.EventTypeText, Description: description}
}

func idField(key, label, description string) model.EventField {
	return model.EventField{Key: key, Label: label, Type: model.EventTypeText, Format: model.EventFieldFormatID, Description: description}
}

func intField(key, label, description string) model.EventField {
	return model.EventField{Key: key, Label: label, Type: model.EventTypeInt, Description: description}
}

func boolField(key, label, description string) model.EventField {
	return model.EventField{Key: key, Label: label, Type: model.EventTypeBool, Description: description}
}

func withFields(base []model.EventField, extra ...model.EventField) []model.EventField {
	return append(append([]model.EventField{}, base...), extra...)
}

// eventBusEventSpecs is the catalog of events this plugin emits. Text values are cut to
// model.EventTextMaxRunes, so subscribers fetch full content with the read actions.
func eventBusEventSpecs() []eventSpec {
	webhookFields := []model.EventField{
		textField("project", "Project", "Full project path, such as group/project."),
		intField("project_id", "Project ID", ""),
		textField("namespace", "Namespace", "Path of the group or user that owns the project."),
		textField("project_url", "Project URL", ""),
		textField("visibility", "Visibility", "public, internal or private."),
		boolField("private", "Private project", "Whether the project is private."),
		textField("url", "URL", "Link to the item in GitLab."),
		textField("actor_gitlab_username", "Actor GitLab username", "GitLab user who caused the event."),
		textField("actor_name", "Actor name", "Display name of the GitLab user who caused the event."),
		idField("actor_user_id", "Actor user ID", "Mattermost user connected to the actor's GitLab account, when there is one."),
	}
	iid := intField("iid", "Number", "Number of the issue or merge request within the project.")
	title := textField("title", "Title", "")
	confidential := boolField("confidential", "Confidential", "Whether the issue or comment is confidential.")
	mergeRequestFields := withFields(webhookFields, iid, title,
		textField("source_branch", "Source branch", ""),
		textField("target_branch", "Target branch", ""),
	)
	issueFields := withFields(webhookFields, iid, title, confidential)
	commentFields := withFields(webhookFields, iid, title, confidential, intField("note_id", "Comment ID", ""))
	refField := textField("ref", "Ref", "Branch or tag name.")
	tagFields := withFields(webhookFields, refField)
	pipelineFields := withFields(webhookFields,
		intField("pipeline_id", "Pipeline ID", ""),
		refField,
		textField("sha", "Commit SHA", ""),
		textField("source", "Source", "What started the pipeline, such as push or schedule."),
	)
	deploymentFields := withFields(webhookFields,
		textField("environment", "Environment", ""),
		refField,
		textField("short_sha", "Short commit SHA", ""),
	)
	userFields := []model.EventField{
		idField("user_id", "User ID", "Mattermost user."),
		textField("gitlab_username", "GitLab username", ""),
	}
	subscriptionFields := []model.EventField{
		idField("channel_id", "Channel ID", ""),
		textField("project", "Project or group", "Subscribed GitLab path."),
		textField("features", "Features", "Comma-separated subscription features."),
		idField("user_id", "User ID", "Mattermost user who changed the subscription."),
	}

	return []eventSpec{
		{eventMergeRequestOpened, groupMergeRequests, "Merge request opened", "A merge request was opened.", mergeRequestFields},
		{eventMergeRequestClosed, groupMergeRequests, "Merge request closed", "A merge request was closed without merging.", mergeRequestFields},
		{eventMergeRequestReopened, groupMergeRequests, "Merge request reopened", "A closed merge request was reopened.", mergeRequestFields},
		{eventMergeRequestMerged, groupMergeRequests, "Merge request merged", "A merge request was merged.", mergeRequestFields},
		{eventMergeRequestApproved, groupMergeRequests, "Merge request approved", "A merge request was approved.", mergeRequestFields},
		{eventMergeRequestUnapproved, groupMergeRequests, "Merge request unapproved", "An approval was removed from a merge request.", mergeRequestFields},
		{eventIssueOpened, groupIssues, "Issue opened", "An issue was opened.", issueFields},
		{eventIssueClosed, groupIssues, "Issue closed", "An issue was closed.", issueFields},
		{eventIssueReopened, groupIssues, "Issue reopened", "A closed issue was reopened.", issueFields},
		{eventIssueCommentCreated, groupIssues, "Issue comment added", "A comment was added to an issue.", commentFields},
		{eventMergeRequestCommentCreated, groupMergeRequests, "Merge request comment added", "A comment was added to a merge request.", commentFields},
		{eventPush, groupRepository, "Commits pushed", "Commits were pushed to a branch.", withFields(webhookFields, refField, intField("commit_count", "Commit count", ""))},
		{eventTagCreated, groupRepository, "Tag created", "A tag was pushed.", tagFields},
		{eventTagDeleted, groupRepository, "Tag deleted", "A tag was deleted.", tagFields},
		{eventPipelineSucceeded, groupCICD, "Pipeline succeeded", "A pipeline finished successfully.", pipelineFields},
		{eventPipelineFailed, groupCICD, "Pipeline failed", "A pipeline failed.", pipelineFields},
		{eventReleaseCreated, groupDeployments, "Release created", "A release was created.", withFields(webhookFields, textField("name", "Name", ""), textField("tag", "Tag", ""))},
		{eventDeploymentSucceeded, groupDeployments, "Deployment succeeded", "A deployment finished successfully.", deploymentFields},
		{eventDeploymentFailed, groupDeployments, "Deployment failed", "A deployment failed.", deploymentFields},
		{eventUserConnected, groupAccounts, "GitLab account connected", "A Mattermost user connected their GitLab account.", userFields},
		{eventUserDisconnected, groupAccounts, "GitLab account disconnected", "A Mattermost user's GitLab account was disconnected.", withFields(userFields,
			textField("reason", "Reason", "user, revoked, deactivated or forced."))},
		{eventSubscriptionCreated, groupSubscriptions, "Channel subscription created", "A channel subscribed to a GitLab project or group.", subscriptionFields},
		{eventSubscriptionDeleted, groupSubscriptions, "Channel subscription deleted", "A channel unsubscribed from a GitLab project or group.", subscriptionFields},
	}
}

// eventBusEventDescriptors returns the events to register. While private repositories are
// enabled, events may name private projects, so only trusted plugins may receive them.
func eventBusEventDescriptors(config *configuration) []model.EventDescriptor {
	visibility := model.EventVisibilityAny
	var allowed []string
	if config.EnablePrivateRepo {
		visibility = model.EventVisibilityAllowlist
		allowed = config.TrustedEventBusPlugins()
	}

	specs := eventBusEventSpecs()
	descriptors := make([]model.EventDescriptor, 0, len(specs))
	for _, spec := range specs {
		descriptors = append(descriptors, model.EventDescriptor{
			Name:               spec.name,
			Group:              spec.group,
			Label:              spec.label,
			Description:        spec.description,
			Version:            1,
			Fields:             spec.fields,
			Visibility:         visibility,
			AllowedSubscribers: allowed,
		})
	}
	return descriptors
}

const (
	disconnectReasonUser        = "user"
	disconnectReasonRevoked     = "revoked"
	disconnectReasonDeactivated = "deactivated"
	disconnectReasonForced      = "forced"
)

// emitEvent starts a new event chain. originUserID names the Mattermost user who caused the
// event; the server refuses it unless an admin lets this plugin act on behalf of users, in
// which case the event is emitted without it.
func (p *Plugin) emitEvent(name string, payload events.Fields, originUserID string) {
	var opts *model.EmitOptions
	if originUserID != "" {
		opts = &model.EmitOptions{OriginUserID: originUserID}
	}
	_, err := p.client.Events.EmitRoot(name, payload, opts)
	if opts != nil && errors.Is(err, model.ErrActingUserNotAllowed) {
		_, err = p.client.Events.EmitRoot(name, payload, nil)
	}
	switch {
	case err == nil:
	case errors.Is(err, model.ErrEventRootRateLimited):
		p.client.Log.Debug("Dropped event bus event: rate limited", "event", name)
	case errors.Is(err, model.ErrEventBusDisabled), errors.Is(err, model.ErrEventNotRegistered), errors.Is(err, pluginapi.ErrEventBusUnsupported):
		p.markEventBusUnavailable(err)
	default:
		p.client.Log.Debug("Failed to emit event bus event", "event", name, "error", err.Error())
	}
}

// canEmitPrivate reports whether private or confidential content may be emitted: the setting
// must be on and the events must be registered for trusted plugins only.
func (p *Plugin) canEmitPrivate() bool {
	return p.getConfiguration().EnablePrivateRepo && p.bus.privateRegistered.Load()
}

func (p *Plugin) emitUserConnected(userID, gitlabUsername string) {
	if !p.eventBusReady() {
		return
	}
	p.emitEvent(eventUserConnected, userEventPayload(userID, gitlabUsername), userID)
}

func (p *Plugin) emitUserDisconnected(userID, gitlabUsername, reason string) {
	if !p.eventBusReady() {
		return
	}
	payload := userEventPayload(userID, gitlabUsername)
	payload["reason"] = events.Text(reason)
	p.emitEvent(eventUserDisconnected, payload, userID)
}

func userEventPayload(userID, gitlabUsername string) events.Fields {
	payload := events.Fields{}
	setID(payload, "user_id", userID)
	setText(payload, "gitlab_username", gitlabUsername)
	return payload
}

func (p *Plugin) emitSubscriptionEvent(name, userID, channelID, fullPath, features string) {
	if !p.eventBusReady() {
		return
	}
	payload := events.Fields{}
	setID(payload, "channel_id", channelID)
	setText(payload, "project", fullPath)
	setText(payload, "features", features)
	setID(payload, "user_id", userID)
	p.emitEvent(name, payload, userID)
}

// emitWebhookEvent emits the bus event for a GitLab webhook that passed the plugin's secret,
// private repository and group lock checks. GitLab events have no Mattermost origin user.
// visibilityLevel is the project's numeric level, which most webhooks send instead of a name.
func (p *Plugin) emitWebhookEvent(event any, private bool, visibilityLevel *int) {
	if !p.eventBusReady() {
		return
	}
	name, payload, confidential := webhookEventPayload(event, private, visibilityLevel)
	if name == "" || ((private || confidential) && !p.canEmitPrivate()) {
		return
	}
	if actor := payload.Text("actor_gitlab_username"); actor != "" {
		setID(payload, "actor_user_id", p.getGitlabToUserIDMapping(actor))
	}
	p.emitEvent(name, payload, "")
}

// webhookEventPayload maps a parsed GitLab webhook to an event name and payload. It returns an
// empty name for webhooks that have no event.
func webhookEventPayload(event any, private bool, visibilityLevel *int) (name string, payload events.Fields, confidential bool) {
	payload = events.Fields{"private": events.Bool(private)}
	setProject := func(id int, path, webURL string, visibility gitlabLib.VisibilityValue) {
		setText(payload, "project", path)
		if id > 0 {
			payload["project_id"] = events.Int(int64(id))
		}
		namespace, _ := splitProjectPathParts(path)
		setText(payload, "namespace", namespace)
		setText(payload, "project_url", webURL)
		setText(payload, "visibility", webhookVisibility(visibility, visibilityLevel, private))
	}

	switch e := event.(type) {
	case *gitlabLib.MergeEvent:
		switch e.ObjectAttributes.Action {
		case "open":
			name = eventMergeRequestOpened
		case "close":
			name = eventMergeRequestClosed
		case "reopen":
			name = eventMergeRequestReopened
		case "merge":
			name = eventMergeRequestMerged
		case "approved":
			name = eventMergeRequestApproved
		case "unapproved":
			name = eventMergeRequestUnapproved
		default:
			return "", nil, false
		}
		setProject(e.Project.ID, e.Project.PathWithNamespace, e.Project.WebURL, e.Project.Visibility)
		setText(payload, "url", e.ObjectAttributes.URL)
		setEventUser(payload, e.User)
		payload["iid"] = events.Int(int64(e.ObjectAttributes.IID))
		setText(payload, "title", e.ObjectAttributes.Title)
		setText(payload, "source_branch", e.ObjectAttributes.SourceBranch)
		setText(payload, "target_branch", e.ObjectAttributes.TargetBranch)

	case *gitlabLib.IssueEvent:
		switch e.ObjectAttributes.Action {
		case "open":
			name = eventIssueOpened
		case "close":
			name = eventIssueClosed
		case "reopen":
			name = eventIssueReopened
		default:
			return "", nil, false
		}
		confidential = e.ObjectAttributes.Confidential || e.EventType == "confidential_issue"
		payload["confidential"] = events.Bool(confidential)
		setProject(e.Project.ID, e.Project.PathWithNamespace, e.Project.WebURL, e.Project.Visibility)
		setText(payload, "url", e.ObjectAttributes.URL)
		setEventUser(payload, e.User)
		payload["iid"] = events.Int(int64(e.ObjectAttributes.IID))
		setText(payload, "title", e.ObjectAttributes.Title)

	case *gitlabLib.IssueCommentEvent:
		name = eventIssueCommentCreated
		confidential = e.Issue.Confidential || e.EventType == "confidential_note"
		payload["confidential"] = events.Bool(confidential)
		setProject(e.ProjectID, e.Project.PathWithNamespace, e.Project.WebURL, e.Project.Visibility)
		setText(payload, "url", e.ObjectAttributes.URL)
		if e.User != nil {
			setText(payload, "actor_gitlab_username", e.User.Username)
			setText(payload, "actor_name", e.User.Name)
		}
		payload["iid"] = events.Int(int64(e.Issue.IID))
		setText(payload, "title", e.Issue.Title)
		payload["note_id"] = events.Int(int64(e.ObjectAttributes.ID))

	case *gitlabLib.MergeCommentEvent:
		name = eventMergeRequestCommentCreated
		confidential = e.EventType == "confidential_note"
		payload["confidential"] = events.Bool(confidential)
		setProject(e.Project.ID, e.Project.PathWithNamespace, e.Project.WebURL, e.Project.Visibility)
		setText(payload, "url", e.ObjectAttributes.URL)
		setEventUser(payload, e.User)
		payload["iid"] = events.Int(int64(e.MergeRequest.IID))
		setText(payload, "title", e.MergeRequest.Title)
		payload["note_id"] = events.Int(int64(e.ObjectAttributes.ID))

	case *gitlabLib.PushEvent:
		if e.TotalCommitsCount == 0 {
			return "", nil, false
		}
		name = eventPush
		branch := strings.TrimPrefix(e.Ref, "refs/heads/")
		setProject(e.Project.ID, e.Project.PathWithNamespace, e.Project.WebURL, e.Project.Visibility)
		setText(payload, "url", e.Project.WebURL+"/-/commits/"+branch)
		setText(payload, "actor_gitlab_username", e.UserUsername)
		setText(payload, "actor_name", e.UserName)
		setText(payload, "ref", branch)
		payload["commit_count"] = events.Int(int64(e.TotalCommitsCount))

	case *gitlabLib.TagEvent:
		name = eventTagDeleted
		if len(e.Commits) > 0 {
			name = eventTagCreated
		}
		tag := strings.TrimPrefix(e.Ref, "refs/tags/")
		setProject(e.Project.ID, e.Project.PathWithNamespace, e.Project.WebURL, e.Project.Visibility)
		setText(payload, "url", e.Project.WebURL+"/-/tags/"+tag)
		setText(payload, "actor_gitlab_username", e.UserUsername)
		setText(payload, "actor_name", e.UserName)
		setText(payload, "ref", tag)

	case *gitlabLib.PipelineEvent:
		switch e.ObjectAttributes.Status {
		case "success":
			name = eventPipelineSucceeded
		case "failed":
			name = eventPipelineFailed
		default:
			return "", nil, false
		}
		setProject(e.Project.ID, e.Project.PathWithNamespace, e.Project.WebURL, e.Project.Visibility)
		setText(payload, "url", fmt.Sprintf("%s/-/pipelines/%d", e.Project.WebURL, e.ObjectAttributes.ID))
		setEventUser(payload, e.User)
		payload["pipeline_id"] = events.Int(int64(e.ObjectAttributes.ID))
		setText(payload, "ref", e.ObjectAttributes.Ref)
		setText(payload, "sha", e.ObjectAttributes.SHA)
		setText(payload, "source", e.ObjectAttributes.Source)

	case *gitlabLib.ReleaseEvent:
		if e.Action != "create" {
			return "", nil, false
		}
		name = eventReleaseCreated
		visibilityLevel = &e.Project.VisibilityLevel
		setProject(e.Project.ID, e.Project.PathWithNamespace, e.Project.WebURL, "")
		setText(payload, "url", e.URL)
		setText(payload, "name", e.Name)
		setText(payload, "tag", e.Tag)

	case *gitlabLib.DeploymentEvent:
		switch e.Status {
		case "success":
			name = eventDeploymentSucceeded
		case "failed":
			name = eventDeploymentFailed
		default:
			return "", nil, false
		}
		visibilityLevel = &e.Project.VisibilityLevel
		setProject(e.Project.ID, e.Project.PathWithNamespace, e.Project.WebURL, "")
		setText(payload, "url", e.DeployableURL)
		setEventUser(payload, e.User)
		setText(payload, "environment", e.Environment)
		setText(payload, "ref", e.Ref)
		setText(payload, "short_sha", e.ShortSHA)

	default:
		return "", nil, false
	}

	return name, payload, confidential
}

func setEventUser(payload events.Fields, user *gitlabLib.EventUser) {
	if user != nil {
		setText(payload, "actor_gitlab_username", user.Username)
		setText(payload, "actor_name", user.Name)
	}
}

// webhookVisibility names the project's visibility from the name GitLab sent, else its numeric
// level, else the plugin's own private check.
func webhookVisibility(value gitlabLib.VisibilityValue, level *int, private bool) string {
	switch {
	case value != "":
		return string(value)
	case level != nil && *level == webhook.PrivateVisibilityLevel:
		return string(gitlabLib.PrivateVisibility)
	case level != nil && *level == webhook.InternalVisibilityLevel:
		return string(gitlabLib.InternalVisibility)
	case level != nil && *level == webhook.PublicVisibilityLevel:
		return string(gitlabLib.PublicVisibility)
	case private:
		return string(gitlabLib.PrivateVisibility)
	}
	return ""
}

// setText sets a text value, cut to the event text limit, and leaves empty values out.
func setText(payload events.Fields, key, value string) {
	if value == "" {
		return
	}
	if utf8.RuneCountInString(value) > model.EventTextMaxRunes {
		value = string([]rune(value)[:model.EventTextMaxRunes])
	}
	payload[key] = events.Text(value)
}

// setID sets an ID value, leaving out anything that isn't a valid Mattermost ID.
func setID(payload events.Fields, key, value string) {
	if model.IsValidId(value) {
		payload[key] = events.Text(value)
	}
}
