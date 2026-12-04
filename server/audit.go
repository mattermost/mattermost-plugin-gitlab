// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

// CreateIssueAuditParams holds request audit data for the createIssue transaction.
type CreateIssueAuditParams struct {
	MattermostUserID string   `json:"mattermost_user_id"`
	GitlabUsername   string   `json:"gitlab_username"`
	ProjectID        int      `json:"project_id"`
	Title            string   `json:"title"`
	DescriptionLen   int      `json:"description_length"`
	MilestoneID      int      `json:"milestone_id"`
	AssigneeIDs      []int    `json:"assignee_ids"`
	Labels           []string `json:"labels"`
	PostID           string   `json:"post_id"`
	ChannelID        string   `json:"channel_id"`
}

func (p CreateIssueAuditParams) Auditable() map[string]any {
	return map[string]any{
		"mattermost_user_id": p.MattermostUserID, "gitlab_username": p.GitlabUsername,
		"project_id": p.ProjectID, "title": p.Title, "description_length": p.DescriptionLen,
		"milestone_id": p.MilestoneID, "assignee_ids": p.AssigneeIDs, "labels": p.Labels,
		"post_id": p.PostID, "channel_id": p.ChannelID,
	}
}

// CreateIssueAuditResult holds GitLab response for createIssue (for AddEventResultState).
type CreateIssueAuditResult struct {
	ProjectID int    `json:"project_id"`
	IssueIID  int    `json:"issue_iid"`
	WebURL    string `json:"web_url"`
}

func (p CreateIssueAuditResult) Auditable() map[string]any {
	return map[string]any{"project_id": p.ProjectID, "issue_iid": p.IssueIID, "web_url": p.WebURL}
}

// AttachCommentToIssueAuditParams holds request audit data for the attachCommentToIssue transaction.
type AttachCommentToIssueAuditParams struct {
	MattermostUserID      string `json:"mattermost_user_id"`
	GitlabUsername        string `json:"gitlab_username"`
	ProjectID             int    `json:"project_id"`
	IssueIID              int    `json:"issue_iid"`
	PostID                string `json:"post_id"`
	CommentAuthorUsername string `json:"comment_author_username"`
}

func (p AttachCommentToIssueAuditParams) Auditable() map[string]any {
	return map[string]any{
		"mattermost_user_id": p.MattermostUserID, "gitlab_username": p.GitlabUsername,
		"project_id": p.ProjectID, "issue_iid": p.IssueIID, "post_id": p.PostID,
		"comment_author_username": p.CommentAuthorUsername,
	}
}

// AttachCommentToIssueAuditResult holds GitLab response for attachCommentToIssue (for AddEventResultState).
type AttachCommentToIssueAuditResult struct {
	NoteID int `json:"note_id"`
}

func (p AttachCommentToIssueAuditResult) Auditable() map[string]any {
	return map[string]any{"note_id": p.NoteID}
}

// AddWebhookAuditParams holds request audit data for the webhook add command.
type AddWebhookAuditParams struct {
	MattermostUserID string `json:"mattermost_user_id"`
	GitlabUsername   string `json:"gitlab_username"`
	Namespace        string `json:"namespace"`
	URL              string `json:"url"`
}

func (p AddWebhookAuditParams) Auditable() map[string]any {
	return map[string]any{
		"mattermost_user_id": p.MattermostUserID, "gitlab_username": p.GitlabUsername,
		"namespace": p.Namespace, "url": p.URL,
	}
}

// AddWebhookAuditResult holds GitLab response for the webhook add command (for AddEventResultState).
type AddWebhookAuditResult struct {
	HookID int    `json:"hook_id"`
	URL    string `json:"url"`
	Scope  string `json:"scope"`
}

func (p AddWebhookAuditResult) Auditable() map[string]any {
	return map[string]any{"hook_id": p.HookID, "url": p.URL, "scope": p.Scope}
}

// PublishNotifyAuditParams records /gitlab notify add. The token value is omitted.
type PublishNotifyAuditParams struct {
	MattermostUserID string `json:"mattermost_user_id"`
	GitlabUsername   string `json:"gitlab_username"`
	Namespace        string `json:"namespace"`
	Protected        bool   `json:"protected"`
}

func (p PublishNotifyAuditParams) Auditable() map[string]any {
	return map[string]any{
		"mattermost_user_id": p.MattermostUserID,
		"gitlab_username":    p.GitlabUsername,
		"namespace":          p.Namespace,
		"protected":          p.Protected,
	}
}

// NotifyPostAuditParams holds request audit data for a CI notify post. The body is omitted.
type NotifyPostAuditParams struct {
	Repository string `json:"repository"`
	ChannelID  string `json:"channel_id"`
	TextLength int    `json:"text_length"`
}

func (p NotifyPostAuditParams) Auditable() map[string]any {
	return map[string]any{
		"repository":  p.Repository,
		"channel_id":  p.ChannelID,
		"text_length": p.TextLength,
	}
}

// ReEncryptUserDataAuditParams holds request audit data for the reEncryptUserData operation.
type ReEncryptUserDataAuditParams struct {
	TotalUsers int `json:"total_users"`
}

func (p ReEncryptUserDataAuditParams) Auditable() map[string]any {
	return map[string]any{"total_users": p.TotalUsers}
}

// ReEncryptUserDataAuditResult holds the outcome of the reEncryptUserData operation.
type ReEncryptUserDataAuditResult struct {
	MigratedCount        int `json:"migrated_count"`
	ForceDisconnectCount int `json:"force_disconnect_count"`
}

func (p ReEncryptUserDataAuditResult) Auditable() map[string]any {
	return map[string]any{
		"migrated_count":         p.MigratedCount,
		"force_disconnect_count": p.ForceDisconnectCount,
	}
}
