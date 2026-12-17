// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"github.com/mattermost/mattermost/server/public/model"
)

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
		textField("project_url", "Project URL", ""),
		boolField("private", "Private project", "Whether the project is private."),
		textField("url", "URL", "Link to the item in GitLab."),
		textField("actor_gitlab_username", "Actor GitLab username", "GitLab user who caused the event."),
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
		{eventMergeRequestOpened, "Merge request opened", "A merge request was opened.", mergeRequestFields},
		{eventMergeRequestClosed, "Merge request closed", "A merge request was closed without merging.", mergeRequestFields},
		{eventMergeRequestReopened, "Merge request reopened", "A closed merge request was reopened.", mergeRequestFields},
		{eventMergeRequestMerged, "Merge request merged", "A merge request was merged.", mergeRequestFields},
		{eventMergeRequestApproved, "Merge request approved", "A merge request was approved.", mergeRequestFields},
		{eventMergeRequestUnapproved, "Merge request unapproved", "An approval was removed from a merge request.", mergeRequestFields},
		{eventIssueOpened, "Issue opened", "An issue was opened.", issueFields},
		{eventIssueClosed, "Issue closed", "An issue was closed.", issueFields},
		{eventIssueReopened, "Issue reopened", "A closed issue was reopened.", issueFields},
		{eventIssueCommentCreated, "Issue comment added", "A comment was added to an issue.", commentFields},
		{eventMergeRequestCommentCreated, "Merge request comment added", "A comment was added to a merge request.", commentFields},
		{eventPush, "Commits pushed", "Commits were pushed to a branch.", withFields(webhookFields, refField, intField("commit_count", "Commit count", ""))},
		{eventTagCreated, "Tag created", "A tag was pushed.", tagFields},
		{eventTagDeleted, "Tag deleted", "A tag was deleted.", tagFields},
		{eventPipelineSucceeded, "Pipeline succeeded", "A pipeline finished successfully.", pipelineFields},
		{eventPipelineFailed, "Pipeline failed", "A pipeline failed.", pipelineFields},
		{eventReleaseCreated, "Release created", "A release was created.", withFields(webhookFields, textField("name", "Name", ""), textField("tag", "Tag", ""))},
		{eventDeploymentSucceeded, "Deployment succeeded", "A deployment finished successfully.", deploymentFields},
		{eventDeploymentFailed, "Deployment failed", "A deployment failed.", deploymentFields},
		{eventUserConnected, "GitLab account connected", "A Mattermost user connected their GitLab account.", userFields},
		{eventUserDisconnected, "GitLab account disconnected", "A Mattermost user's GitLab account was disconnected.", withFields(userFields,
			textField("reason", "Reason", "user, revoked, deactivated or forced."))},
		{eventSubscriptionCreated, "Channel subscription created", "A channel subscribed to a GitLab project or group.", subscriptionFields},
		{eventSubscriptionDeleted, "Channel subscription deleted", "A channel unsubscribed from a GitLab project or group.", subscriptionFields},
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
			Group:              eventBusGroupName,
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
