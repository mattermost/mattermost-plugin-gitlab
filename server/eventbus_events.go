// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/mattermost/mattermost/server/public/pluginapi/events"
	gitlabLib "github.com/xanzy/go-gitlab"

	"github.com/mattermost/mattermost-plugin-gitlab/server/gitlab"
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
	eventMergeRequestReadyForReview = "merge_request_ready_for_review"
	eventMergeRequestReviewRequest  = "merge_request_review_requested"
	eventMergeRequestAssigned       = "merge_request_assigned"
	eventMergeRequestLabeled        = "merge_request_labeled"
	eventIssueOpened                = "issue_opened"
	eventIssueClosed                = "issue_closed"
	eventIssueReopened              = "issue_reopened"
	eventIssueAssigned              = "issue_assigned"
	eventIssueLabeled               = "issue_labeled"
	eventIssueCommentCreated        = "issue_comment_created"
	eventMergeRequestCommentCreated = "merge_request_comment_created"
	eventPush                       = "push"
	eventBranchCreated              = "branch_created"
	eventBranchDeleted              = "branch_deleted"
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
		boolField("from_automation", "From automation", "True when a GitLab plugin action made this change in the last few minutes."),
	}
	iid := intField("iid", "Number", "Number of the issue or merge request within the project.")
	title := textField("title", "Title", "")
	confidential := boolField("confidential", "Confidential", "Whether the issue or comment is confidential.")
	sourceBranch := textField("source_branch", "Source branch", "")
	targetBranch := textField("target_branch", "Target branch", "")
	draft := boolField("draft", "Draft", "Whether the merge request is a draft.")
	labels := textField("labels", "Labels", "Comma-separated label names.")
	noteFields := []model.EventField{
		intField("note_id", "Comment ID", ""),
		textField("note", "Comment", "Start of the comment."),
		textField("discussion_id", "Discussion ID", "Thread the comment belongs to."),
	}
	mergeRequestFields := withFields(webhookFields, iid, title,
		textField("description", "Description", "Start of the description."),
		textField("state", "State", "opened, closed, locked or merged."),
		draft,
		sourceBranch,
		targetBranch,
		intField("author_gitlab_id", "Author GitLab ID", "GitLab user ID of the merge request author."),
		textField("assignees", "Assignees", "Comma-separated GitLab usernames."),
		textField("reviewers", "Reviewers", "Comma-separated GitLab usernames."),
		labels,
		intField("milestone_id", "Milestone ID", ""),
		textField("detailed_merge_status", "Merge status", "GitLab's detailed merge status, such as mergeable or ci_still_running."),
		textField("merge_commit_sha", "Merge commit SHA", "Set once the merge request is merged."),
		textField("last_commit_sha", "Last commit SHA", ""),
		textField("last_commit_title", "Last commit title", ""),
		intField("head_pipeline_id", "Head pipeline ID", ""),
		boolField("blocking_discussions_resolved", "Blocking threads resolved", ""),
	)
	mergeRequestCommentFields := withFields(webhookFields, iid, title,
		textField("state", "State", "State of the merge request."),
		draft,
		sourceBranch,
		targetBranch,
		labels,
		boolField("confidential", "Internal", "Whether the comment is internal."),
	)
	mergeRequestCommentFields = withFields(mergeRequestCommentFields, noteFields...)
	mergeRequestCommentFields = withFields(mergeRequestCommentFields,
		textField("file_path", "File", "File a diff comment is on."),
		intField("line", "Line", "Line a diff comment is on."),
	)
	issueFields := withFields(webhookFields, iid, title,
		textField("description", "Description", "Start of the description."),
		textField("state", "State", "opened or closed."),
		confidential,
		intField("author_gitlab_id", "Author GitLab ID", "GitLab user ID of the issue author."),
		textField("assignees", "Assignees", "Comma-separated GitLab usernames."),
		labels,
		intField("milestone_id", "Milestone ID", ""),
		textField("due_date", "Due date", "YYYY-MM-DD."),
		intField("weight", "Weight", ""),
	)
	issueCommentFields := withFields(webhookFields, iid, title,
		textField("state", "State", "State of the issue."),
		confidential,
		labels,
	)
	issueCommentFields = withFields(issueCommentFields, noteFields...)
	refField := textField("ref", "Ref", "Branch or tag name.")
	pushFields := withFields(webhookFields, refField,
		intField("commit_count", "Commit count", ""),
		textField("before", "Before", "Commit SHA the branch pointed to before the push."),
		textField("after", "After", "Commit SHA the branch points to after the push."),
		textField("last_commit_title", "Last commit title", ""),
		textField("last_commit_url", "Last commit URL", ""),
		textField("last_commit_author", "Last commit author", "Name of the last commit's author."),
	)
	branchFields := withFields(webhookFields, refField,
		textField("sha", "Commit SHA", "Commit the branch points to, or pointed to before it was deleted."),
	)
	tagFields := withFields(webhookFields, refField,
		textField("sha", "Commit SHA", "Commit the tag points to, or pointed to before it was deleted."),
		textField("message", "Message", "Start of an annotated tag's message."),
	)
	pipelineFields := withFields(webhookFields,
		intField("pipeline_id", "Pipeline ID", ""),
		refField,
		textField("sha", "Commit SHA", ""),
		textField("source", "Source", "What started the pipeline, such as push or schedule."),
		intField("pipeline_iid", "Pipeline number", "Pipeline number within the project."),
		textField("name", "Name", ""),
		boolField("tag", "Tag pipeline", "Whether the pipeline ran for a tag."),
		textField("status", "Status", "success or failed."),
		textField("detailed_status", "Detailed status", ""),
		textField("before_sha", "Previous commit SHA", ""),
		intField("duration", "Duration", "Run time in seconds."),
		intField("queued_duration", "Queued duration", "Time spent waiting in seconds."),
		textField("commit_title", "Commit title", ""),
		textField("commit_url", "Commit URL", ""),
		intField("merge_request_iid", "Merge request IID", "Set when the pipeline ran for a merge request."),
		textField("failed_jobs", "Failed jobs", "Comma-separated names of failed jobs that were not allowed to fail."),
	)
	deploymentFields := withFields(webhookFields,
		textField("environment", "Environment", ""),
		refField,
		textField("short_sha", "Short commit SHA", ""),
		intField("deployment_id", "Deployment ID", ""),
		intField("deployable_id", "Job ID", "ID of the job that ran the deployment."),
		textField("environment_slug", "Environment slug", ""),
		textField("environment_url", "Environment URL", "External URL of the environment."),
		textField("status", "Status", "success or failed."),
		textField("status_changed_at", "Status changed at", ""),
		textField("commit_title", "Commit title", ""),
		textField("commit_url", "Commit URL", ""),
	)
	releaseFields := withFields(webhookFields,
		textField("name", "Name", ""),
		textField("tag", "Tag", ""),
		intField("release_id", "Release ID", ""),
		textField("description", "Description", "Start of the release notes."),
		textField("released_at", "Released at", ""),
		textField("sha", "Commit SHA", "Commit the release tag points to."),
	)
	userFields := []model.EventField{
		idField("user_id", "User ID", "Mattermost user."),
		textField("gitlab_username", "GitLab username", ""),
		intField("gitlab_user_id", "GitLab user ID", ""),
	}
	subscriptionFields := []model.EventField{
		idField("channel_id", "Channel ID", ""),
		idField("team_id", "Team ID", "Team of the channel."),
		textField("project", "Project or group", "Subscribed GitLab path."),
		textField("features", "Features", "Comma-separated subscription features."),
		idField("user_id", "User ID", "Mattermost user who changed the subscription."),
	}

	assigneeFields := []model.EventField{
		textField("assignee_gitlab_username", "Assignee", "GitLab username of the added assignee."),
		idField("assignee_user_id", "Assignee (Mattermost)", "Mattermost user connected to the assignee's GitLab account, when known."),
	}
	labelField := textField("label", "Label", "Name of the added label.")

	return []eventSpec{
		{eventMergeRequestOpened, groupMergeRequests, "Merge request opened", "A merge request was opened.", mergeRequestFields},
		{eventMergeRequestClosed, groupMergeRequests, "Merge request closed", "A merge request was closed without merging.", mergeRequestFields},
		{eventMergeRequestReopened, groupMergeRequests, "Merge request reopened", "A closed merge request was reopened.", mergeRequestFields},
		{eventMergeRequestMerged, groupMergeRequests, "Merge request merged", "A merge request was merged.", mergeRequestFields},
		{eventMergeRequestApproved, groupMergeRequests, "Merge request approved", "A merge request was approved.", mergeRequestFields},
		{eventMergeRequestUnapproved, groupMergeRequests, "Merge request unapproved", "An approval was removed from a merge request.", mergeRequestFields},
		{eventMergeRequestReadyForReview, groupMergeRequests, "Merge request ready for review", "A draft merge request was marked ready.", mergeRequestFields},
		{eventMergeRequestReviewRequest, groupMergeRequests, "Merge request review requested", "Someone was asked to review a merge request.", withFields(mergeRequestFields,
			textField("reviewer_gitlab_username", "Reviewer", "GitLab username of the requested reviewer."),
			idField("reviewer_user_id", "Reviewer (Mattermost)", "Mattermost user connected to the reviewer's GitLab account, when known."),
		)},
		{eventMergeRequestAssigned, groupMergeRequests, "Merge request assigned", "Someone was assigned to a merge request.", withFields(mergeRequestFields, assigneeFields...)},
		{eventMergeRequestLabeled, groupMergeRequests, "Merge request labeled", "A label was added to a merge request.", withFields(mergeRequestFields, labelField)},
		{eventIssueOpened, groupIssues, "Issue opened", "An issue was opened.", issueFields},
		{eventIssueClosed, groupIssues, "Issue closed", "An issue was closed.", issueFields},
		{eventIssueReopened, groupIssues, "Issue reopened", "A closed issue was reopened.", issueFields},
		{eventIssueAssigned, groupIssues, "Issue assigned", "Someone was assigned to an issue.", withFields(issueFields, assigneeFields...)},
		{eventIssueLabeled, groupIssues, "Issue labeled", "A label was added to an issue.", withFields(issueFields, labelField)},
		{eventIssueCommentCreated, groupIssues, "Issue comment added", "A comment was added to an issue.", issueCommentFields},
		{eventMergeRequestCommentCreated, groupMergeRequests, "Merge request comment added", "A comment was added to a merge request.", mergeRequestCommentFields},
		{eventPush, groupRepository, "Commits pushed", "Commits were pushed to a branch.", pushFields},
		{eventBranchCreated, groupRepository, "Branch created", "A branch was created.", branchFields},
		{eventBranchDeleted, groupRepository, "Branch deleted", "A branch was deleted.", branchFields},
		{eventTagCreated, groupRepository, "Tag created", "A tag was pushed.", tagFields},
		{eventTagDeleted, groupRepository, "Tag deleted", "A tag was deleted.", tagFields},
		{eventPipelineSucceeded, groupCICD, "Pipeline succeeded", "A pipeline finished successfully.", pipelineFields},
		{eventPipelineFailed, groupCICD, "Pipeline failed", "A pipeline failed.", pipelineFields},
		{eventReleaseCreated, groupDeployments, "Release created", "A release was created.", releaseFields},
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

func (p *Plugin) emitUserConnected(userID string, info *gitlab.UserInfo) {
	if !p.eventBusReady() {
		return
	}
	p.emitEvent(eventUserConnected, userEventPayload(userID, info), userID)
}

func (p *Plugin) emitUserDisconnected(userID string, info *gitlab.UserInfo, reason string) {
	if !p.eventBusReady() {
		return
	}
	payload := userEventPayload(userID, info)
	payload["reason"] = events.Text(reason)
	p.emitEvent(eventUserDisconnected, payload, userID)
}

func userEventPayload(userID string, info *gitlab.UserInfo) events.Fields {
	payload := events.Fields{}
	setID(payload, "user_id", userID)
	setText(payload, "gitlab_username", info.GitlabUsername)
	setInt(payload, "gitlab_user_id", info.GitlabUserID)
	return payload
}

func (p *Plugin) emitSubscriptionEvent(name, userID, channelID, fullPath, features string) {
	if !p.eventBusReady() {
		return
	}
	payload := events.Fields{}
	setID(payload, "channel_id", channelID)
	if channel, err := p.client.Channel.Get(channelID); err == nil {
		setID(payload, "team_id", channel.TeamId)
	}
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
	mapped, confidential := webhookEvents(event, private, visibilityLevel)
	if len(mapped) == 0 || ((private || confidential) && !p.canEmitPrivate()) {
		return
	}
	var actorUserID string
	if actor := mapped[0].payload.Text("actor_gitlab_username"); actor != "" {
		actorUserID = p.getGitlabToUserIDMapping(actor)
	}
	for _, e := range mapped {
		setID(e.payload, "actor_user_id", actorUserID)
		e.payload["from_automation"] = events.Bool(e.origin != "" && p.isAutomationEcho(e.name, e.payload.Text("project"), e.origin))
		for key, username := range e.users {
			setID(e.payload, key, p.getGitlabToUserIDMapping(username))
		}
		p.emitEvent(e.name, e.payload, "")
	}
}

// busEvent is one event mapped from a webhook. users maps payload keys for Mattermost user IDs
// to the GitLab usernames they are looked up from. origin is set for changes an action can make.
type busEvent struct {
	name    string
	payload events.Fields
	users   map[string]string
	origin  string
}

// webhookEvents maps a parsed GitLab webhook to its events: the main one, followed by one per
// reviewer, assignee or label the webhook added.
func webhookEvents(event any, private bool, visibilityLevel *int) ([]busEvent, bool) {
	name, payload, confidential := webhookEventPayload(event, private, visibilityLevel)
	if payload == nil {
		return nil, false
	}
	var mapped []busEvent
	if name != "" {
		mapped = append(mapped, busEvent{name: name, payload: payload, origin: webhookOrigin(event)})
	}
	return append(mapped, changeEvents(event, payload)...), confidential
}

func webhookOrigin(event any) string {
	switch e := event.(type) {
	case *gitlabLib.IssueEvent:
		return iidOrigin(e.ObjectAttributes.IID)
	case *gitlabLib.IssueCommentEvent:
		return noteOrigin(e.ObjectAttributes.ID)
	case *gitlabLib.MergeCommentEvent:
		return noteOrigin(e.ObjectAttributes.ID)
	case *gitlabLib.PipelineEvent:
		return pipelineOrigin(e.ObjectAttributes.ID)
	}
	return ""
}

// changeEvents derives events from what a webhook added or removed: branches, and the reviewers,
// assignees and labels of merge requests and issues. An opened item's all count as added.
func changeEvents(event any, base events.Fields) []busEvent {
	var mapped []busEvent
	add := func(name string, extra events.Fields, users map[string]string, origin string) {
		payload := maps.Clone(base)
		maps.Copy(payload, extra)
		mapped = append(mapped, busEvent{name: name, payload: payload, users: users, origin: origin})
	}
	// origin is nil for changes no action makes.
	addUsers := func(name, role string, users []*gitlabLib.EventUser, origin func(string) string) {
		for _, u := range users {
			if u == nil || u.Username == "" {
				continue
			}
			extra := events.Fields{}
			setText(extra, role+"_gitlab_username", u.Username)
			var originID string
			if origin != nil {
				originID = origin(u.Username)
			}
			add(name, extra, map[string]string{role + "_user_id": u.Username}, originID)
		}
	}
	addLabels := func(name string, labels []*gitlabLib.EventLabel, origin func(string) string) {
		for _, title := range labelTitles(labels) {
			extra := events.Fields{}
			setText(extra, "label", title)
			var originID string
			if origin != nil {
				originID = origin(title)
			}
			add(name, extra, nil, originID)
		}
	}

	switch e := event.(type) {
	case *gitlabLib.PushEvent:
		name, sha, url := eventBranchCreated, e.After, base.Text("project_url")+"/-/tree/"+base.Text("ref")
		switch {
		case isZeroSHA(e.Before):
		case isZeroSHA(e.After):
			name, sha, url = eventBranchDeleted, e.Before, base.Text("project_url")
		default:
			return nil
		}
		payload := maps.Clone(base)
		for _, key := range []string{"commit_count", "before", "after", "last_commit_title", "last_commit_url", "last_commit_author"} {
			delete(payload, key)
		}
		setText(payload, "sha", sha)
		setText(payload, "url", url)
		mapped = append(mapped, busEvent{name: name, payload: payload})

	case *gitlabLib.MergeEvent:
		changes := e.Changes
		if e.ObjectAttributes.Action == "open" {
			addUsers(eventMergeRequestReviewRequest, "reviewer", e.Reviewers, nil)
			addUsers(eventMergeRequestAssigned, "assignee", e.Assignees, nil)
			addLabels(eventMergeRequestLabeled, firstNonEmpty(e.Labels, e.ObjectAttributes.Labels), nil)
			break
		}
		if changes.Draft.Previous && !changes.Draft.Current {
			add(eventMergeRequestReadyForReview, nil, nil, "")
		}
		addUsers(eventMergeRequestReviewRequest, "reviewer", addedUsers(changes.Reviewers.Previous, changes.Reviewers.Current), nil)
		addUsers(eventMergeRequestAssigned, "assignee", addedUsers(changes.Assignees.Previous, changes.Assignees.Current), nil)
		addLabels(eventMergeRequestLabeled, addedLabels(changes.Labels.Previous, changes.Labels.Current), nil)

	case *gitlabLib.IssueEvent:
		changes := e.Changes
		iid := e.ObjectAttributes.IID
		assigneeOriginOf := func(username string) string { return assigneeOrigin(iid, username) }
		labelOriginOf := func(label string) string { return labelOrigin(iid, label) }
		if e.ObjectAttributes.Action == "open" {
			var assignees []*gitlabLib.EventUser
			if e.Assignees != nil {
				for i := range *e.Assignees {
					assignees = append(assignees, &(*e.Assignees)[i])
				}
			}
			addUsers(eventIssueAssigned, "assignee", assignees, assigneeOriginOf)
			addLabels(eventIssueLabeled, firstNonEmpty(e.Labels, e.ObjectAttributes.Labels), labelOriginOf)
			break
		}
		addUsers(eventIssueAssigned, "assignee", addedUsers(changes.Assignees.Previous, changes.Assignees.Current), assigneeOriginOf)
		addLabels(eventIssueLabeled, addedLabels(changes.Labels.Previous, changes.Labels.Current), labelOriginOf)
	}
	return mapped
}

func firstNonEmpty[T any](lists ...[]T) []T {
	for _, list := range lists {
		if len(list) > 0 {
			return list
		}
	}
	return nil
}

func addedUsers(previous, current []*gitlabLib.EventUser) []*gitlabLib.EventUser {
	var added []*gitlabLib.EventUser
	for _, u := range current {
		if u != nil && !slices.ContainsFunc(previous, func(p *gitlabLib.EventUser) bool { return p != nil && p.Username == u.Username }) {
			added = append(added, u)
		}
	}
	return added
}

func addedLabels(previous, current []*gitlabLib.EventLabel) []*gitlabLib.EventLabel {
	var added []*gitlabLib.EventLabel
	for _, l := range current {
		if l != nil && !slices.ContainsFunc(previous, func(p *gitlabLib.EventLabel) bool { return p != nil && p.Title == l.Title }) {
			added = append(added, l)
		}
	}
	return added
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
		case "update":
			// Only the changes an update makes have events; see changeEvents.
		default:
			return "", nil, false
		}
		setProject(e.Project.ID, e.Project.PathWithNamespace, e.Project.WebURL, e.Project.Visibility)
		setText(payload, "url", e.ObjectAttributes.URL)
		setEventUser(payload, e.User)
		setMergeRequestAttributes(payload, e)

	case *gitlabLib.IssueEvent:
		switch e.ObjectAttributes.Action {
		case "open":
			name = eventIssueOpened
		case "close":
			name = eventIssueClosed
		case "reopen":
			name = eventIssueReopened
		case "update":
		default:
			return "", nil, false
		}
		confidential = e.ObjectAttributes.Confidential || e.EventType == "confidential_issue"
		payload["confidential"] = events.Bool(confidential)
		setProject(e.Project.ID, e.Project.PathWithNamespace, e.Project.WebURL, e.Project.Visibility)
		setText(payload, "url", e.ObjectAttributes.URL)
		setEventUser(payload, e.User)
		setIssueAttributes(payload, e)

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
		setText(payload, "state", e.Issue.State)
		setList(payload, "labels", labelTitles(e.Issue.Labels))
		setNote(payload, e.ObjectAttributes.ID, e.ObjectAttributes.Note, e.ObjectAttributes.DiscussionID)

	case *gitlabLib.MergeCommentEvent:
		name = eventMergeRequestCommentCreated
		confidential = e.EventType == "confidential_note"
		payload["confidential"] = events.Bool(confidential)
		setProject(e.Project.ID, e.Project.PathWithNamespace, e.Project.WebURL, e.Project.Visibility)
		setText(payload, "url", e.ObjectAttributes.URL)
		setEventUser(payload, e.User)
		mr := e.MergeRequest
		payload["iid"] = events.Int(int64(mr.IID))
		setText(payload, "title", mr.Title)
		setText(payload, "state", mr.State)
		payload["draft"] = events.Bool(mr.WorkInProgress)
		setText(payload, "source_branch", mr.SourceBranch)
		setText(payload, "target_branch", mr.TargetBranch)
		setList(payload, "labels", labelTitles(mr.Labels))
		setNote(payload, e.ObjectAttributes.ID, e.ObjectAttributes.Note, e.ObjectAttributes.DiscussionID)
		if position := e.ObjectAttributes.Position; position != nil {
			path, line := position.NewPath, position.NewLine
			if path == "" {
				path, line = position.OldPath, position.OldLine
			}
			setText(payload, "file_path", path)
			setInt(payload, "line", line)
		}

	case *gitlabLib.PushEvent:
		if e.TotalCommitsCount == 0 && !isZeroSHA(e.Before) && !isZeroSHA(e.After) {
			return "", nil, false
		}
		if e.TotalCommitsCount > 0 {
			name = eventPush
		}
		branch := strings.TrimPrefix(e.Ref, "refs/heads/")
		setProject(e.Project.ID, e.Project.PathWithNamespace, e.Project.WebURL, e.Project.Visibility)
		setText(payload, "url", e.Project.WebURL+"/-/commits/"+branch)
		setText(payload, "actor_gitlab_username", e.UserUsername)
		setText(payload, "actor_name", e.UserName)
		setText(payload, "ref", branch)
		payload["commit_count"] = events.Int(int64(e.TotalCommitsCount))
		setText(payload, "before", e.Before)
		setText(payload, "after", e.After)
		if len(e.Commits) > 0 {
			last := e.Commits[len(e.Commits)-1]
			for _, commit := range e.Commits {
				if commit != nil && commit.ID == e.After {
					last = commit
				}
			}
			if last != nil {
				setText(payload, "last_commit_title", last.Title)
				setText(payload, "last_commit_url", last.URL)
				setText(payload, "last_commit_author", last.Author.Name)
			}
		}

	case *gitlabLib.TagEvent:
		name = eventTagCreated
		sha := e.CheckoutSHA
		if sha == "" {
			sha = e.After
		}
		if isZeroSHA(e.After) || (e.After == "" && len(e.Commits) == 0) {
			name, sha = eventTagDeleted, e.Before
		}
		tag := strings.TrimPrefix(e.Ref, "refs/tags/")
		setProject(e.Project.ID, e.Project.PathWithNamespace, e.Project.WebURL, e.Project.Visibility)
		setText(payload, "url", e.Project.WebURL+"/-/tags/"+tag)
		setText(payload, "actor_gitlab_username", e.UserUsername)
		setText(payload, "actor_name", e.UserName)
		setText(payload, "ref", tag)
		setText(payload, "sha", sha)
		setText(payload, "message", e.Message)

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
		setInt(payload, "pipeline_iid", e.ObjectAttributes.IID)
		setText(payload, "name", e.ObjectAttributes.Name)
		payload["tag"] = events.Bool(e.ObjectAttributes.Tag)
		setText(payload, "status", e.ObjectAttributes.Status)
		setText(payload, "detailed_status", e.ObjectAttributes.DetailedStatus)
		if !isZeroSHA(e.ObjectAttributes.BeforeSHA) {
			setText(payload, "before_sha", e.ObjectAttributes.BeforeSHA)
		}
		setInt(payload, "duration", e.ObjectAttributes.Duration)
		setInt(payload, "queued_duration", e.ObjectAttributes.QueuedDuration)
		setText(payload, "commit_title", e.Commit.Title)
		setText(payload, "commit_url", e.Commit.URL)
		setInt(payload, "merge_request_iid", e.MergeRequest.IID)
		var failedJobs []string
		for _, build := range e.Builds {
			if build.Status == "failed" && !build.AllowFailure {
				failedJobs = append(failedJobs, build.Name)
			}
		}
		setList(payload, "failed_jobs", failedJobs)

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
		setInt(payload, "release_id", e.ID)
		setText(payload, "description", e.Description)
		setText(payload, "released_at", e.ReleasedAt)
		setText(payload, "sha", e.Commit.ID)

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
		setInt(payload, "deployment_id", e.DeploymentID)
		setInt(payload, "deployable_id", e.DeployableID)
		setText(payload, "environment_slug", e.EnvironmentSlug)
		setText(payload, "environment_url", e.EnvironmentExternalURL)
		setText(payload, "status", e.Status)
		setText(payload, "status_changed_at", e.StatusChangedAt)
		setText(payload, "commit_title", e.CommitTitle)
		setText(payload, "commit_url", e.CommitURL)

	default:
		return "", nil, false
	}

	return name, payload, confidential
}

func setMergeRequestAttributes(payload events.Fields, e *gitlabLib.MergeEvent) {
	attrs := e.ObjectAttributes
	payload["iid"] = events.Int(int64(attrs.IID))
	setText(payload, "title", attrs.Title)
	setText(payload, "description", attrs.Description)
	setText(payload, "state", attrs.State)
	payload["draft"] = events.Bool(attrs.Draft || attrs.WorkInProgress)
	setText(payload, "source_branch", attrs.SourceBranch)
	setText(payload, "target_branch", attrs.TargetBranch)
	setInt(payload, "author_gitlab_id", attrs.AuthorID)
	setList(payload, "assignees", eventUsernameList(e.Assignees))
	setList(payload, "reviewers", eventUsernameList(e.Reviewers))
	setList(payload, "labels", labelTitles(firstNonEmpty(e.Labels, attrs.Labels)))
	setInt(payload, "milestone_id", attrs.MilestoneID)
	setText(payload, "detailed_merge_status", attrs.DetailedMergeStatus)
	setText(payload, "merge_commit_sha", attrs.MergeCommitSHA)
	setText(payload, "last_commit_sha", attrs.LastCommit.ID)
	setText(payload, "last_commit_title", attrs.LastCommit.Title)
	if attrs.HeadPipelineID != nil {
		setInt(payload, "head_pipeline_id", *attrs.HeadPipelineID)
	}
	payload["blocking_discussions_resolved"] = events.Bool(attrs.BlockingDiscussionsResolved)
}

func setIssueAttributes(payload events.Fields, e *gitlabLib.IssueEvent) {
	attrs := e.ObjectAttributes
	payload["iid"] = events.Int(int64(attrs.IID))
	setText(payload, "title", attrs.Title)
	setText(payload, "description", attrs.Description)
	setText(payload, "state", attrs.State)
	setInt(payload, "author_gitlab_id", attrs.AuthorID)
	if e.Assignees != nil {
		names := make([]string, 0, len(*e.Assignees))
		for _, u := range *e.Assignees {
			names = append(names, u.Username)
		}
		setList(payload, "assignees", names)
	}
	setList(payload, "labels", labelTitles(firstNonEmpty(e.Labels, attrs.Labels)))
	setInt(payload, "milestone_id", attrs.MilestoneID)
	if attrs.DueDate != nil {
		setText(payload, "due_date", attrs.DueDate.String())
	}
	setInt(payload, "weight", attrs.Weight)
}

func setNote(payload events.Fields, id int, note, discussionID string) {
	setInt(payload, "note_id", id)
	setText(payload, "note", note)
	setText(payload, "discussion_id", discussionID)
}

func eventUsernameList(users []*gitlabLib.EventUser) []string {
	names := make([]string, 0, len(users))
	for _, u := range users {
		if u != nil {
			names = append(names, u.Username)
		}
	}
	return names
}

func labelTitles(labels []*gitlabLib.EventLabel) []string {
	titles := make([]string, 0, len(labels))
	for _, l := range labels {
		if l != nil {
			titles = append(titles, l.Title)
		}
	}
	return titles
}

// isZeroSHA reports the all-zero SHA GitLab sends for the missing side of a created or deleted ref.
func isZeroSHA(sha string) bool {
	return sha != "" && strings.Trim(sha, "0") == ""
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

// setInt sets an int value, leaving out zero, which GitLab sends for unset IDs and counts.
func setInt(payload events.Fields, key string, value int) {
	if value != 0 {
		payload[key] = events.Int(int64(value))
	}
}

// setList sets a comma-separated list, cut after the last item that fits the event text limit
// so no name is split.
func setList(payload events.Fields, key string, items []string) {
	setText(payload, key, joinWithinLimit(items, model.EventTextMaxRunes))
}

// joinWithinLimit joins the items with commas, dropping the ones past maxRunes. An item that
// alone exceeds the limit is cut, so the result is never empty when an item is not.
func joinWithinLimit(items []string, maxRunes int) string {
	var b strings.Builder
	used := 0
	for _, item := range items {
		if item == "" {
			continue
		}
		length := utf8.RuneCountInString(item)
		if used == 0 && length > maxRunes {
			return string([]rune(item)[:maxRunes])
		}
		if used > 0 {
			length++
		}
		if used+length > maxRunes {
			break
		}
		if used > 0 {
			b.WriteByte(',')
		}
		b.WriteString(item)
		used += length
	}
	return b.String()
}

// setID sets an ID value, leaving out anything that isn't a valid Mattermost ID.
func setID(payload events.Fields, key, value string) {
	if model.IsValidId(value) {
		payload[key] = events.Text(value)
	}
}
