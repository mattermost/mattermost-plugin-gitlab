// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/mattermost/mattermost/server/public/pluginapi/actions"
	internGitlab "github.com/xanzy/go-gitlab"
	"golang.org/x/oauth2"

	"github.com/mattermost/mattermost-plugin-gitlab/server/gitlab"
)

const (
	actionGetIssue         = "get_issue"
	actionGetMergeRequest  = "get_merge_request"
	actionCreateIssue      = "create_issue"
	actionUpdateIssue      = "update_issue"
	actionAddIssueComment  = "add_issue_comment"
	actionAddMRComment     = "add_merge_request_comment"
	actionGetWebhookStatus = "get_webhook_status"
	actionCreateWebhook    = "create_webhook"
	actionTriggerPipeline  = "trigger_pipeline"

	actionTimeoutSeconds      = 30
	infraActionTimeoutSeconds = 60
)

type actionSpec struct {
	descriptor model.ActionDescriptor
	// allowServiceAccount lets the action run as the configured service account when the
	// acting user has no GitLab connection of their own.
	allowServiceAccount bool
	run                 func(ctx context.Context, call *actions.Context, actor *actionActor, in actions.Fields) (actions.Fields, error)
}

// actionActor is the GitLab identity an action runs as.
type actionActor struct {
	info           *gitlab.UserInfo
	serviceAccount bool
}

func (a *actionActor) resolver(p *Plugin) callerResolver {
	return func(context.Context) (*gitlab.UserInfo, *oauth2.Token, error) {
		// Like MCP calls, an automated caller may retry, so a revoked token doesn't DM the user.
		token, err := p.getOrRefreshToken(a.info, false)
		if err != nil {
			return nil, nil, actionError(http.StatusUnauthorized, "token", "the GitLab connection is no longer valid", err)
		}
		return a.info, token, nil
	}
}

func actionError(status int, id, message string, err error) *model.AppError {
	appErr := model.NewAppError("OnActionCall", "gitlab.action."+id, nil, message, status)
	if err != nil {
		appErr.DetailedError = err.Error()
	}
	return appErr
}

// gitlabActionError maps an error from a GitLab operation to the status the caller sees.
func gitlabActionError(err error) error {
	var appErr *model.AppError
	switch {
	case errors.As(err, &appErr):
		return appErr
	case errors.Is(err, gitlab.ErrNotFound):
		return actionError(http.StatusNotFound, "not_found", "not found in GitLab", err)
	case errors.Is(err, gitlab.ErrForbidden), errors.Is(err, gitlab.ErrPrivateResource), errors.Is(err, ErrNamespaceNotAllowed):
		return actionError(http.StatusForbidden, "forbidden", err.Error(), err)
	default:
		return actionError(http.StatusBadGateway, "gitlab_failed", "the GitLab request failed", err)
	}
}

// OnActionCall serves calls to the actions this plugin registered with the event bus.
func (p *Plugin) OnActionCall(c *plugin.Context, call *model.ActionCall) (*model.ActionResult, error) {
	if p.client == nil {
		return nil, actionError(http.StatusServiceUnavailable, "not_ready", "the GitLab plugin is still starting", nil)
	}
	return p.client.Actions.ServeActionCall(c, call)
}

// eventBusActions returns the actions to register, limited to the trusted plugins.
func (p *Plugin) eventBusActions(config *configuration) []actionSpec {
	trusted := config.TrustedEventBusPlugins()
	// An action without allowed callers is open to every plugin.
	if len(trusted) == 0 {
		return nil
	}
	specs := p.eventBusActionSpecs()
	for i := range specs {
		specs[i].descriptor.Version = 1
		specs[i].descriptor.AllowedCallers = trusted
	}
	return specs
}

func (p *Plugin) registerEventBusActions(specs []actionSpec) error {
	for _, spec := range specs {
		if err := p.client.Actions.Register(spec.descriptor, p.actionHandler(spec)); err != nil {
			return err
		}
	}
	return nil
}

func (p *Plugin) actionHandler(spec actionSpec) actions.Handler {
	return func(call *actions.Context, in actions.Fields) (actions.Fields, error) {
		// Trust is rechecked per call: removing a plugin from the setting can't unregister an
		// action until the next activation.
		if !p.getConfiguration().IsTrustedEventBusPlugin(call.CallerPluginID) {
			return nil, actionError(http.StatusForbidden, "caller_not_trusted", "this plugin is not trusted to call GitLab actions", nil)
		}
		actor, err := p.resolveActionActor(call, spec.allowServiceAccount)
		if err != nil {
			return nil, err
		}
		timeout := time.Duration(spec.descriptor.TimeoutSeconds)*time.Second - 2*time.Second
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		return spec.run(ctx, call, actor, in)
	}
}

// resolveActionActor decides which GitLab account an action runs as. A call on behalf of the
// chain's origin user uses that user's own connection. Otherwise, or when that user isn't
// connected, the service account is used if one is configured and the action allows it.
// Caller attributes are unvalidated and never decide identity.
func (p *Plugin) resolveActionActor(call *actions.Context, allowServiceAccount bool) (*actionActor, error) {
	if call.ActingAs == model.ActingAsOriginUser && call.ActingUserID != "" {
		if info, apiErr := p.getGitlabUserInfoByMattermostID(call.ActingUserID); apiErr == nil && info != nil {
			return &actionActor{info: info}, nil
		}
	}

	username := p.getConfiguration().EventBusServiceUsername()
	if !allowServiceAccount || username == "" {
		return nil, actionError(http.StatusForbidden, "not_connected", "the acting user has not connected a GitLab account", nil)
	}
	user, err := p.client.User.GetByUsername(username)
	if err != nil {
		return nil, actionError(http.StatusForbidden, "service_account_missing", "the configured GitLab service account does not exist", err)
	}
	info, apiErr := p.getGitlabUserInfoByMattermostID(user.Id)
	if apiErr != nil || info == nil {
		return nil, actionError(http.StatusForbidden, "service_account_not_connected", "the configured GitLab service account has not connected a GitLab account", nil)
	}
	return &actionActor{info: info, serviceAccount: true}, nil
}

// checkActionProject applies the group lock and, while private repositories are disabled,
// refuses private projects. The slash commands and webhooks enforce the same rules.
func (p *Plugin) checkActionProject(ctx context.Context, actor *actionActor, projectPath string) error {
	owner, repo, err := splitProjectPath(projectPath)
	if err != nil {
		return actionError(http.StatusBadRequest, "invalid_project", err.Error(), nil)
	}
	if err = p.isNamespaceAllowed(projectPath); err != nil {
		return gitlabActionError(err)
	}
	info, token, err := actor.resolver(p)(ctx)
	if err != nil {
		return err
	}
	project, err := p.getGitlabClient().GetProject(ctx, info, token, owner, repo)
	if err != nil {
		return gitlabActionError(err)
	}
	if project.Visibility == internGitlab.PrivateVisibility && !p.getConfiguration().EnablePrivateRepo {
		return actionError(http.StatusForbidden, "private_project", "private repositories are disabled in the GitLab plugin", nil)
	}
	return nil
}

// checkConfidential refuses confidential content while private repositories are disabled,
// matching what the plugin emits as events.
func (p *Plugin) checkConfidential(confidential bool) error {
	if confidential && !p.getConfiguration().EnablePrivateRepo {
		return actionError(http.StatusForbidden, "confidential", "confidential issues are only available while private repositories are enabled", nil)
	}
	return nil
}

func requireText(in actions.Fields, key string) (string, error) {
	value := strings.TrimSpace(in.Text(key))
	if value == "" {
		return "", actionError(http.StatusBadRequest, "missing_field", key+" is required", nil)
	}
	return value, nil
}

func requirePositive(in actions.Fields, key string) (int, error) {
	value := in.Int(key)
	if value <= 0 {
		return 0, actionError(http.StatusBadRequest, "missing_field", key+" must be a positive number", nil)
	}
	return int(value), nil
}

func splitList(value string) []string {
	var out []string
	for item := range strings.SplitSeq(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

func eventUsernames(users []*internGitlab.BasicUser) string {
	names := make([]string, 0, len(users))
	for _, u := range users {
		if u != nil {
			names = append(names, u.Username)
		}
	}
	return strings.Join(names, ",")
}

// eventBusActionSpecs is built in a function: a package-level table would create an
// initialization cycle through the handlers and the registration code.
func (p *Plugin) eventBusActionSpecs() []actionSpec {
	projectField := model.EventField{Key: "project", Label: "Project", Type: model.EventTypeText, Description: "Full project path, such as group/project."}
	iidField := model.EventField{Key: "iid", Label: "Number", Type: model.EventTypeInt}
	urlResult := model.EventField{Key: "url", Label: "URL", Type: model.EventTypeText}
	commentBodyField := model.EventField{Key: "body", Label: "Comment", Type: model.EventTypeTextarea}
	commentResults := []model.EventField{{Key: "note_id", Label: "Comment ID", Type: model.EventTypeInt}, urlResult}
	namespaceField := model.EventField{Key: "namespace", Label: "Project or group", Type: model.EventTypeText, Description: "Full path of the project or group."}

	return []actionSpec{
		{
			descriptor: model.ActionDescriptor{
				Type:        actionGetIssue,
				Group:       groupIssues,
				Label:       "Get issue",
				Description: "Fetch a GitLab issue, including its description.",
				Fields:      []model.EventField{projectField, iidField},
				Results: []model.EventField{
					iidField,
					{Key: "title", Label: "Title", Type: model.EventTypeText},
					{Key: "state", Label: "State", Type: model.EventTypeText},
					{Key: "description", Label: "Description", Type: model.EventTypeTextarea},
					{Key: "labels", Label: "Labels", Type: model.EventTypeText},
					{Key: "assignees", Label: "Assignees", Type: model.EventTypeText},
					{Key: "author", Label: "Author", Type: model.EventTypeText},
					{Key: "milestone", Label: "Milestone", Type: model.EventTypeText},
					{Key: "confidential", Label: "Confidential", Type: model.EventTypeBool},
					urlResult,
				},
				TimeoutSeconds: actionTimeoutSeconds,
			},
			allowServiceAccount: true,
			run:                 p.runGetIssue,
		},
		{
			descriptor: model.ActionDescriptor{
				Type:        actionGetMergeRequest,
				Group:       groupMergeRequests,
				Label:       "Get merge request",
				Description: "Fetch a GitLab merge request, including its description.",
				Fields:      []model.EventField{projectField, iidField},
				Results: []model.EventField{
					iidField,
					{Key: "title", Label: "Title", Type: model.EventTypeText},
					{Key: "state", Label: "State", Type: model.EventTypeText},
					{Key: "description", Label: "Description", Type: model.EventTypeTextarea},
					{Key: "source_branch", Label: "Source branch", Type: model.EventTypeText},
					{Key: "target_branch", Label: "Target branch", Type: model.EventTypeText},
					{Key: "author", Label: "Author", Type: model.EventTypeText},
					{Key: "assignees", Label: "Assignees", Type: model.EventTypeText},
					{Key: "reviewers", Label: "Reviewers", Type: model.EventTypeText},
					{Key: "labels", Label: "Labels", Type: model.EventTypeText},
					{Key: "merge_status", Label: "Merge status", Type: model.EventTypeText},
					urlResult,
				},
				TimeoutSeconds: actionTimeoutSeconds,
			},
			allowServiceAccount: true,
			run:                 p.runGetMergeRequest,
		},
		{
			descriptor: model.ActionDescriptor{
				Type:        actionCreateIssue,
				Group:       groupIssues,
				Label:       "Create issue",
				Description: "Open a GitLab issue.",
				Fields: []model.EventField{
					projectField,
					{Key: "title", Label: "Title", Type: model.EventTypeText},
					{Key: "description", Label: "Description", Type: model.EventTypeTextarea},
					{Key: "labels", Label: "Labels", Type: model.EventTypeText, Description: "Comma-separated label names."},
					{Key: "assignee_usernames", Label: "Assignees", Type: model.EventTypeText, Description: "Comma-separated GitLab usernames of project members."},
					{Key: "milestone_id", Label: "Milestone ID", Type: model.EventTypeInt},
				},
				Results:        []model.EventField{iidField, urlResult},
				Emits:          []string{eventIssueOpened},
				TimeoutSeconds: actionTimeoutSeconds,
			},
			allowServiceAccount: true,
			run:                 p.runCreateIssue,
		},
		{
			descriptor: model.ActionDescriptor{
				Type:        actionUpdateIssue,
				Group:       groupIssues,
				Label:       "Update issue",
				Description: "Change a GitLab issue's title, description or labels, or close or reopen it. Omitted fields are left unchanged.",
				Fields: []model.EventField{
					projectField,
					iidField,
					{Key: "title", Label: "Title", Type: model.EventTypeText},
					{Key: "description", Label: "Description", Type: model.EventTypeTextarea},
					{Key: "labels", Label: "Labels", Type: model.EventTypeText, Description: "Comma-separated label names that replace the current ones. Empty clears them."},
					{Key: "state_event", Label: "State change", Type: model.EventTypeText, Description: "close or reopen."},
				},
				Results:        []model.EventField{{Key: "state", Label: "State", Type: model.EventTypeText}, urlResult},
				Emits:          []string{eventIssueClosed, eventIssueReopened},
				TimeoutSeconds: actionTimeoutSeconds,
			},
			allowServiceAccount: true,
			run:                 p.runUpdateIssue,
		},
		{
			descriptor: model.ActionDescriptor{
				Type:           actionAddIssueComment,
				Group:          groupIssues,
				Label:          "Comment on issue",
				Description:    "Add a comment to a GitLab issue.",
				Fields:         []model.EventField{projectField, iidField, commentBodyField},
				Results:        commentResults,
				Emits:          []string{eventIssueCommentCreated},
				TimeoutSeconds: actionTimeoutSeconds,
			},
			allowServiceAccount: true,
			run:                 p.commentRunner("issue"),
		},
		{
			descriptor: model.ActionDescriptor{
				Type:           actionAddMRComment,
				Group:          groupMergeRequests,
				Label:          "Comment on merge request",
				Description:    "Add a comment to a GitLab merge request.",
				Fields:         []model.EventField{projectField, iidField, commentBodyField},
				Results:        commentResults,
				Emits:          []string{eventMergeRequestCommentCreated},
				TimeoutSeconds: actionTimeoutSeconds,
			},
			allowServiceAccount: true,
			run:                 p.commentRunner("merge_request"),
		},
		{
			descriptor: model.ActionDescriptor{
				Type:        actionGetWebhookStatus,
				Group:       groupSetup,
				Label:       "Get webhook status",
				Description: "Check whether a GitLab project or group sends webhooks to this Mattermost server, which GitLab events need.",
				Fields:      []model.EventField{namespaceField},
				Results: []model.EventField{
					{Key: "configured", Label: "Configured", Type: model.EventTypeBool, Description: "Whether a webhook points at this server."},
					{Key: "hook_count", Label: "Webhooks", Type: model.EventTypeInt},
					{Key: "missing_events", Label: "Missing events", Type: model.EventTypeText, Description: "Comma-separated GitLab triggers no webhook to this server enables."},
				},
				TimeoutSeconds: actionTimeoutSeconds,
			},
			allowServiceAccount: true,
			run:                 p.runGetWebhookStatus,
		},
		{
			descriptor: model.ActionDescriptor{
				Type:        actionCreateWebhook,
				Group:       groupSetup,
				Label:       "Create webhook",
				Description: "Create a webhook in a GitLab project or group that sends every event to this Mattermost server. Requires a system admin with a connected GitLab account.",
				Fields:      []model.EventField{namespaceField},
				Results: []model.EventField{
					{Key: "created", Label: "Created", Type: model.EventTypeBool, Description: "False when a complete webhook already existed."},
					{Key: "hook_id", Label: "Webhook ID", Type: model.EventTypeInt},
				},
				TimeoutSeconds: infraActionTimeoutSeconds,
			},
			run: p.runCreateWebhook,
		},
		{
			descriptor: model.ActionDescriptor{
				Type:        actionTriggerPipeline,
				Group:       groupCICD,
				Label:       "Run pipeline",
				Description: "Run a GitLab CI pipeline for a branch or tag.",
				Fields: []model.EventField{
					projectField,
					{Key: "ref", Label: "Ref", Type: model.EventTypeText, Description: "Branch or tag name."},
				},
				Results: []model.EventField{
					{Key: "pipeline_id", Label: "Pipeline ID", Type: model.EventTypeInt},
					{Key: "status", Label: "Status", Type: model.EventTypeText},
					urlResult,
				},
				Emits:          []string{eventPipelineSucceeded, eventPipelineFailed},
				TimeoutSeconds: infraActionTimeoutSeconds,
			},
			run: p.runTriggerPipeline,
		},
	}
}

func (p *Plugin) runGetIssue(ctx context.Context, _ *actions.Context, actor *actionActor, in actions.Fields) (actions.Fields, error) {
	projectPath, err := requireText(in, "project")
	if err != nil {
		return nil, err
	}
	iid, err := requirePositive(in, "iid")
	if err != nil {
		return nil, err
	}
	if err = p.checkActionProject(ctx, actor, projectPath); err != nil {
		return nil, err
	}
	issue, err := p.getIssue(ctx, actor.resolver(p), GetIssueInput{ProjectPath: projectPath, IssueIID: iid})
	if err != nil {
		return nil, gitlabActionError(err)
	}
	if err = p.checkConfidential(issue.Confidential); err != nil {
		return nil, err
	}

	summary := issueToSummary(issue)
	out := actions.Fields{
		"iid":          actions.Int(int64(issue.IID)),
		"title":        actions.Text(issue.Title),
		"state":        actions.Text(issue.State),
		"description":  actions.Textarea(issue.Description),
		"labels":       actions.Text(strings.Join(issue.Labels, ",")),
		"assignees":    actions.Text(strings.Join(summary.Assignees, ",")),
		"milestone":    actions.Text(summary.Milestone),
		"confidential": actions.Bool(issue.Confidential),
		"url":          actions.Text(issue.WebURL),
	}
	if issue.Author != nil {
		out["author"] = actions.Text(issue.Author.Username)
	}
	return out, nil
}

func (p *Plugin) runGetMergeRequest(ctx context.Context, _ *actions.Context, actor *actionActor, in actions.Fields) (actions.Fields, error) {
	projectPath, err := requireText(in, "project")
	if err != nil {
		return nil, err
	}
	iid, err := requirePositive(in, "iid")
	if err != nil {
		return nil, err
	}
	if err = p.checkActionProject(ctx, actor, projectPath); err != nil {
		return nil, err
	}
	mr, err := p.getMergeRequest(ctx, actor.resolver(p), GetMergeRequestInput{ProjectPath: projectPath, MergeRequestID: iid})
	if err != nil {
		return nil, gitlabActionError(err)
	}

	summary := mrToSummary(mr)
	return actions.Fields{
		"iid":           actions.Int(int64(mr.IID)),
		"title":         actions.Text(mr.Title),
		"state":         actions.Text(mr.State),
		"description":   actions.Textarea(mr.Description),
		"source_branch": actions.Text(mr.SourceBranch),
		"target_branch": actions.Text(mr.TargetBranch),
		"author":        actions.Text(summary.Author),
		"assignees":     actions.Text(eventUsernames(mr.Assignees)),
		"reviewers":     actions.Text(eventUsernames(mr.Reviewers)),
		"labels":        actions.Text(strings.Join(mr.Labels, ",")),
		"merge_status":  actions.Text(mr.DetailedMergeStatus),
		"url":           actions.Text(mr.WebURL),
	}, nil
}

func (p *Plugin) runCreateIssue(ctx context.Context, _ *actions.Context, actor *actionActor, in actions.Fields) (actions.Fields, error) {
	projectPath, err := requireText(in, "project")
	if err != nil {
		return nil, err
	}
	title, err := requireText(in, "title")
	if err != nil {
		return nil, err
	}
	if err = p.checkActionProject(ctx, actor, projectPath); err != nil {
		return nil, err
	}

	input := CreateIssueInput{
		ProjectPath: projectPath,
		Title:       title,
		Description: in.Textarea("description"),
		Labels:      splitList(in.Text("labels")),
		MilestoneID: int(in.Int("milestone_id")),
	}
	if usernames := splitList(in.Text("assignee_usernames")); len(usernames) > 0 {
		input.AssigneeIDs, err = p.projectMemberIDs(ctx, actor, projectPath, usernames)
		if err != nil {
			return nil, err
		}
	}

	issue, err := p.createIssueFromInput(ctx, actor.resolver(p), input)
	if err != nil {
		return nil, gitlabActionError(err)
	}
	return actions.Fields{
		"iid": actions.Int(int64(issue.IID)),
		"url": actions.Text(issue.WebURL),
	}, nil
}

func (p *Plugin) projectMemberIDs(ctx context.Context, actor *actionActor, projectPath string, usernames []string) ([]int, error) {
	info, token, err := actor.resolver(p)(ctx)
	if err != nil {
		return nil, err
	}
	members, err := p.getGitlabClient().GetProjectMembers(ctx, info, projectPath, token)
	if err != nil {
		return nil, gitlabActionError(err)
	}
	ids := make([]int, 0, len(usernames))
	for _, username := range usernames {
		index := slices.IndexFunc(members, func(m *internGitlab.ProjectMember) bool {
			return m != nil && strings.EqualFold(m.Username, strings.TrimPrefix(username, "@"))
		})
		if index < 0 {
			return nil, actionError(http.StatusBadRequest, "unknown_assignee", fmt.Sprintf("%s is not a member of %s", username, projectPath), nil)
		}
		ids = append(ids, members[index].ID)
	}
	return ids, nil
}

func (p *Plugin) runUpdateIssue(ctx context.Context, _ *actions.Context, actor *actionActor, in actions.Fields) (actions.Fields, error) {
	projectPath, err := requireText(in, "project")
	if err != nil {
		return nil, err
	}
	iid, err := requirePositive(in, "iid")
	if err != nil {
		return nil, err
	}

	input := UpdateIssueInput{ProjectPath: projectPath, IssueIID: iid}
	if in.Has("title") {
		title := in.Text("title")
		input.Title = &title
	}
	if in.Has("description") {
		description := in.Textarea("description")
		input.Description = &description
	}
	if in.Has("labels") {
		input.Labels = splitList(in.Text("labels"))
		if input.Labels == nil {
			input.Labels = []string{}
		}
	}
	if in.Has("state_event") {
		stateEvent := in.Text("state_event")
		if stateEvent != "close" && stateEvent != "reopen" {
			return nil, actionError(http.StatusBadRequest, "invalid_state_event", "state_event must be close or reopen", nil)
		}
		input.StateEvent = &stateEvent
	}

	if err = p.checkActionProject(ctx, actor, projectPath); err != nil {
		return nil, err
	}
	existing, err := p.getIssue(ctx, actor.resolver(p), GetIssueInput{ProjectPath: projectPath, IssueIID: iid})
	if err != nil {
		return nil, gitlabActionError(err)
	}
	if err = p.checkConfidential(existing.Confidential); err != nil {
		return nil, err
	}

	issue, err := p.updateIssue(ctx, actor.resolver(p), input)
	if err != nil {
		return nil, gitlabActionError(err)
	}
	return actions.Fields{
		"state": actions.Text(issue.State),
		"url":   actions.Text(issue.WebURL),
	}, nil
}

// commentRunner comments on an issue or a merge request, as targetType names.
func (p *Plugin) commentRunner(targetType string) func(context.Context, *actions.Context, *actionActor, actions.Fields) (actions.Fields, error) {
	return func(ctx context.Context, _ *actions.Context, actor *actionActor, in actions.Fields) (actions.Fields, error) {
		return p.runAddComment(ctx, actor, targetType, in)
	}
}

func (p *Plugin) runAddComment(ctx context.Context, actor *actionActor, targetType string, in actions.Fields) (actions.Fields, error) {
	projectPath, err := requireText(in, "project")
	if err != nil {
		return nil, err
	}
	iid, err := requirePositive(in, "iid")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Textarea("body")) == "" {
		return nil, actionError(http.StatusBadRequest, "missing_field", "body is required", nil)
	}
	if err = p.checkActionProject(ctx, actor, projectPath); err != nil {
		return nil, err
	}
	if targetType == "issue" {
		issue, getErr := p.getIssue(ctx, actor.resolver(p), GetIssueInput{ProjectPath: projectPath, IssueIID: iid})
		if getErr != nil {
			return nil, gitlabActionError(getErr)
		}
		if err = p.checkConfidential(issue.Confidential); err != nil {
			return nil, err
		}
	}

	out, err := p.addComment(ctx, actor.resolver(p), AddCommentInput{
		TargetType:  targetType,
		ProjectPath: projectPath,
		TargetIID:   iid,
		Body:        in.Textarea("body"),
	})
	if err != nil {
		return nil, gitlabActionError(err)
	}
	return actions.Fields{
		"note_id": actions.Int(int64(out.NoteID)),
		"url":     actions.Text(out.WebURL),
	}, nil
}

// resolveActionNamespace resolves a project or group path the way /gitlab webhook does.
func (p *Plugin) resolveActionNamespace(ctx context.Context, actor *actionActor, namespace string) (group, project string, err error) {
	enablePrivateRepo := p.getConfiguration().EnablePrivateRepo
	err = p.useGitlabClient(actor.info, func(info *gitlab.UserInfo, token *oauth2.Token) error {
		var resolveErr error
		group, project, _, resolveErr = p.getGitlabClient().ResolveNamespaceAndProject(ctx, info, token, namespace, enablePrivateRepo)
		return resolveErr
	})
	if err != nil {
		return "", "", gitlabActionError(err)
	}
	if err = p.isNamespaceAllowed(namespaceFromGroupAndProject(group, project)); err != nil {
		return "", "", gitlabActionError(err)
	}
	return group, project, nil
}

// pluginWebhookStatus summarizes the hooks that deliver to this plugin.
func (p *Plugin) pluginWebhookStatus(hooks []*gitlab.WebhookInfo) (matching []*gitlab.WebhookInfo, missing []string) {
	target := strings.TrimSuffix(allEventsWebhookOptions(getPluginURL(p.client), "").URL, "/")
	enabled := map[string]bool{}
	for _, hook := range hooks {
		if hook == nil || strings.TrimSuffix(hook.URL, "/") != target {
			continue
		}
		matching = append(matching, hook)
		enabled["push"] = enabled["push"] || hook.PushEvents
		enabled["tag_push"] = enabled["tag_push"] || hook.TagPushEvents
		enabled["issues"] = enabled["issues"] || hook.IssuesEvents
		enabled["confidential_issues"] = enabled["confidential_issues"] || hook.ConfidentialIssuesEvents
		enabled["note"] = enabled["note"] || hook.NoteEvents
		enabled["confidential_note"] = enabled["confidential_note"] || hook.ConfidentialNoteEvents
		enabled["merge_requests"] = enabled["merge_requests"] || hook.MergeRequestsEvents
		enabled["job"] = enabled["job"] || hook.JobEvents
		enabled["pipeline"] = enabled["pipeline"] || hook.PipelineEvents
		enabled["wiki_page"] = enabled["wiki_page"] || hook.WikiPageEvents
		enabled["deployment"] = enabled["deployment"] || hook.DeploymentEvents
		enabled["release"] = enabled["release"] || hook.ReleaseEvents
	}
	for _, trigger := range []string{"push", "tag_push", "issues", "confidential_issues", "note", "confidential_note", "merge_requests", "job", "pipeline", "wiki_page", "deployment", "release"} {
		if !enabled[trigger] {
			missing = append(missing, trigger)
		}
	}
	return matching, missing
}

func (p *Plugin) runGetWebhookStatus(ctx context.Context, _ *actions.Context, actor *actionActor, in actions.Fields) (actions.Fields, error) {
	namespace, err := requireText(in, "namespace")
	if err != nil {
		return nil, err
	}
	group, project, err := p.resolveActionNamespace(ctx, actor, namespace)
	if err != nil {
		return nil, err
	}
	hooks, err := p.listHooks(ctx, actor.info, group, project)
	if err != nil {
		return nil, gitlabActionError(err)
	}
	matching, missing := p.pluginWebhookStatus(hooks)
	return actions.Fields{
		"configured":     actions.Bool(len(matching) > 0),
		"hook_count":     actions.Int(int64(len(matching))),
		"missing_events": actions.Text(strings.Join(missing, ",")),
	}, nil
}

func (p *Plugin) runCreateWebhook(ctx context.Context, call *actions.Context, actor *actionActor, in actions.Fields) (actions.Fields, error) {
	isAdmin, err := p.isAuthorizedSysAdmin(call.ActingUserID)
	if err != nil || !isAdmin {
		return nil, actionError(http.StatusForbidden, "admin_required", "creating webhooks requires a system admin", err)
	}
	namespace, err := requireText(in, "namespace")
	if err != nil {
		return nil, err
	}
	group, project, err := p.resolveActionNamespace(ctx, actor, namespace)
	if err != nil {
		return nil, err
	}

	hooks, err := p.listHooks(ctx, actor.info, group, project)
	if err != nil {
		return nil, gitlabActionError(err)
	}
	if matching, missing := p.pluginWebhookStatus(hooks); len(matching) > 0 && len(missing) == 0 {
		return actions.Fields{"created": actions.Bool(false), "hook_id": actions.Int(int64(matching[0].ID))}, nil
	}

	hook, err := p.createHook(ctx, p.getGitlabClient(), actor.info, group, project, allEventsWebhookOptions(getPluginURL(p.client), p.getConfiguration().WebhookSecret))
	if err != nil {
		return nil, gitlabActionError(err)
	}
	return actions.Fields{"created": actions.Bool(true), "hook_id": actions.Int(int64(hook.ID))}, nil
}

func (p *Plugin) runTriggerPipeline(ctx context.Context, _ *actions.Context, actor *actionActor, in actions.Fields) (actions.Fields, error) {
	projectPath, err := requireText(in, "project")
	if err != nil {
		return nil, err
	}
	ref, err := requireText(in, "ref")
	if err != nil {
		return nil, err
	}
	if err = p.isNamespaceAllowed(projectPath); err != nil {
		return nil, gitlabActionError(err)
	}
	pipeline, err := p.triggerPipeline(ctx, actor.info, projectPath, ref, p.getConfiguration().EnablePrivateRepo)
	if err != nil {
		return nil, gitlabActionError(err)
	}
	if pipeline == nil {
		return nil, actionError(http.StatusBadGateway, "gitlab_failed", "GitLab did not return the pipeline", nil)
	}
	return actions.Fields{
		"pipeline_id": actions.Int(int64(pipeline.PipelineID)),
		"status":      actions.Text(pipeline.Status),
		"url":         actions.Text(pipeline.WebURL),
	}, nil
}
