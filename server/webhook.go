// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"strings"
	"time"

	gitlabLib "github.com/xanzy/go-gitlab"
	"golang.org/x/oauth2"

	"github.com/mattermost/mattermost-plugin-gitlab/server/gitlab"
	"github.com/mattermost/mattermost-plugin-gitlab/server/subscription"
	"github.com/mattermost/mattermost-plugin-gitlab/server/webhook"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/pluginapi"
)

const (
	webhookTimeout            = 10 * time.Second
	eventSourceParentPipeline = "parent_pipeline"

	webhookDedupTTL         = 30 * time.Second
	notificationDedupKeyFmt = "notif_dedup_%s"
	channelPostDedupKeyFmt  = "chan_dedup_%s"
)

type gitlabRetreiver struct {
	p *Plugin
}

func (g *gitlabRetreiver) GetPipelineURL(pathWithNamespace string, pipelineID int) string {
	config := g.p.getConfiguration()
	return fmt.Sprintf("%s/%s/-/pipelines/%d", config.GitlabURL, pathWithNamespace, pipelineID)
}

func (g *gitlabRetreiver) GetJobURL(pathWithNamespace string, jobID int) string {
	config := g.p.getConfiguration()
	return fmt.Sprintf("%s/%s/-/jobs/%d", config.GitlabURL, pathWithNamespace, jobID)
}

func (g *gitlabRetreiver) GetUserURL(username string) string {
	config := g.p.getConfiguration()
	return fmt.Sprintf("%s/%s", config.GitlabURL, username)
}

func (g *gitlabRetreiver) GetUsernameByID(id int) string {
	return g.p.getGitlabIDToUsernameMapping(fmt.Sprintf("%d", id))
}

func (g *gitlabRetreiver) ParseGitlabUsernamesFromText(text string) []string {
	return parseGitlabUsernamesFromText(text)
}

func (g *gitlabRetreiver) GetSubscribedChannelsForProject(
	ctx context.Context,
	namespace string,
	project string,
	isPublicVisibility bool,
	isConfidential bool,
) []*subscription.Subscription {
	return g.p.GetSubscribedChannelsForProject(ctx, namespace, project, isPublicVisibility, isConfidential)
}

// webhookVisibilityLevels holds the numeric visibility levels GitLab sends,
// which go-gitlab does not decode for most event types.
type webhookVisibilityLevels struct {
	Project    visibilityLevel `json:"project"`
	Repository visibilityLevel `json:"repository"`
}

type visibilityLevel struct {
	VisibilityLevel *int `json:"visibility_level"`
}

func (v visibilityLevel) isPrivate() bool {
	return v.VisibilityLevel != nil && *v.VisibilityLevel == webhook.PrivateVisibilityLevel
}

func (p *Plugin) handleWebhook(w http.ResponseWriter, r *http.Request) {
	config := p.getConfiguration()

	signature := r.Header.Get("X-Gitlab-Token")
	webhookAuthed := subtle.ConstantTimeCompare([]byte(config.WebhookSecret), []byte(signature)) == 1
	// A token that is not the Webhook Secret cannot deliver a GitLab hook event.
	// Reject that before reading the body. A notify post is still limited to notifyMaxBodyBytes.
	if !webhookAuthed && r.Header.Get("X-Gitlab-Event") != "" {
		http.Error(w, "Not authorized", http.StatusUnauthorized)
		return
	}
	bodyLimit := int64(maxWebhookRequestBodySize)
	if !webhookAuthed {
		bodyLimit = notifyMaxBodyBytes
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, bodyLimit))
	if err != nil {
		http.Error(w, "Bad request body", requestBodyErrorStatus(err))
		return
	}

	if !webhookAuthed {
		// A notify token is not the hook secret. It can post a CI report for its own path, and nothing else.
		if scope, ok := p.notifyTokenScope(signature, body); ok && r.Header.Get("X-Gitlab-Event") == "" && looksLikeCINotify(body) {
			p.handleCINotify(w, body, scope)
			return
		}
		http.Error(w, "Not authorized", http.StatusUnauthorized)
		return
	}

	if r.Header.Get("X-Gitlab-Event") == "" && looksLikeCINotify(body) {
		p.handleCINotify(w, body, "")
		return
	}

	eventType := gitlabLib.WebhookEventType(r)
	event, err := gitlabLib.ParseWebhook(eventType, body)
	if err != nil {
		p.client.Log.Debug("Can't parse webhook", "err", err.Error(), "header", r.Header.Get("X-Gitlab-Event"), "body_size", len(body))
		http.Error(w, "Unable to handle request", http.StatusBadRequest)
		return
	}

	var levels webhookVisibilityLevels
	if err = json.Unmarshal(body, &levels); err != nil {
		p.client.Log.Debug("Can't parse webhook visibility level", "err", err.Error(), "header", r.Header.Get("X-Gitlab-Event"))
		http.Error(w, "Unable to handle request", http.StatusBadRequest)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), webhookTimeout)
	defer cancel()

	var repoPrivate bool
	var pathWithNamespace string
	var handlers []*webhook.HandleWebhook
	var errHandler error
	var warnings []string
	fromUser := ""

	switch event := event.(type) {
	case *gitlabLib.MergeEvent:
		repoPrivate = event.Project.Visibility == gitlabLib.PrivateVisibility || levels.Project.isPrivate()
		pathWithNamespace = event.Project.PathWithNamespace
		fromUser = event.User.Username
		handlers, warnings, errHandler = p.WebhookHandler.HandleMergeRequest(ctx, event)
	case *gitlabLib.IssueEvent:
		repoPrivate = event.Project.Visibility == gitlabLib.PrivateVisibility || levels.Project.isPrivate()
		pathWithNamespace = event.Project.PathWithNamespace
		fromUser = event.User.Username
		handlers, warnings, errHandler = p.WebhookHandler.HandleIssue(ctx, event, eventType)
	case *gitlabLib.IssueCommentEvent:
		repoPrivate = event.Project.Visibility == gitlabLib.PrivateVisibility || levels.Project.isPrivate()
		pathWithNamespace = event.Project.PathWithNamespace
		fromUser = event.User.Username
		handlers, warnings, errHandler = p.WebhookHandler.HandleIssueComment(ctx, event)
	case *gitlabLib.MergeCommentEvent:
		repoPrivate = event.Project.Visibility == gitlabLib.PrivateVisibility || levels.Project.isPrivate()
		pathWithNamespace = event.Project.PathWithNamespace
		fromUser = event.User.Username
		handlers, warnings, errHandler = p.WebhookHandler.HandleMergeRequestComment(ctx, event)
	case *gitlabLib.PushEvent:
		repoPrivate = event.Project.Visibility == gitlabLib.PrivateVisibility || levels.Project.isPrivate()
		pathWithNamespace = event.Project.PathWithNamespace
		fromUser = event.UserName
		handlers, errHandler = p.WebhookHandler.HandlePush(ctx, event)
	case *gitlabLib.PipelineEvent:
		repoPrivate = event.Project.Visibility == gitlabLib.PrivateVisibility || levels.Project.isPrivate()
		pathWithNamespace = event.Project.PathWithNamespace
		fromUser = event.User.Username
		if !p.configuration.EnableChildPipelineNotifications && event.ObjectAttributes.Source == eventSourceParentPipeline {
			return
		}

		handlers, errHandler = p.WebhookHandler.HandlePipeline(ctx, event)
	case *gitlabLib.JobEvent:
		repoPrivate = (event.Repository != nil && event.Repository.Visibility == gitlabLib.PrivateVisibility) ||
			levels.Project.isPrivate() || levels.Repository.isPrivate()
		pathWithNamespace = event.ProjectName
		fromUser = event.User.Name
		handlers, errHandler = p.WebhookHandler.HandleJobs(ctx, event)
	case *gitlabLib.TagEvent:
		repoPrivate = event.Project.Visibility == gitlabLib.PrivateVisibility || levels.Project.isPrivate()
		pathWithNamespace = event.Project.PathWithNamespace
		fromUser = event.UserName
		handlers, errHandler = p.WebhookHandler.HandleTag(ctx, event)
	case *gitlabLib.ReleaseEvent:
		repoPrivate = event.Project.VisibilityLevel == webhook.PrivateVisibilityLevel
		pathWithNamespace = event.Project.PathWithNamespace
		handlers, errHandler = p.WebhookHandler.HandleRelease(ctx, event)
	case *gitlabLib.DeploymentEvent:
		repoPrivate = event.Project.VisibilityLevel == webhook.PrivateVisibilityLevel
		pathWithNamespace = event.Project.PathWithNamespace
		fromUser = event.User.Username
		handlers, errHandler = p.WebhookHandler.HandleDeployment(ctx, event)
	default:
		p.client.Log.Debug("Event type not implemented", "type", string(gitlabLib.WebhookEventType(r)))
		return
	}

	if repoPrivate && !config.EnablePrivateRepo {
		return
	}

	if err = p.isNamespaceAllowed(pathWithNamespace); err != nil {
		p.client.Log.Info("Webhook event skipped: project is not in the allowed GitLab group", "path_with_namespace", pathWithNamespace, "reason", err.Error())
		return
	}

	if errHandler != nil {
		p.client.Log.Debug("Error when handling webhook event", "err", errHandler)
		return
	}

	p.emitWebhookEvent(event, repoPrivate, levels.Project.VisibilityLevel)

	if warnings != nil {
		p.logWarnings(warnings)
	}

	mattermostIDByGitlabUsername := make(map[string]string)
	p.sendRefreshIfNotAlreadySent(mattermostIDByGitlabUsername, fromUser)
	dmRecipients := make(map[string]struct{})
	projectsByRecipient := make(map[string]*gitlabLib.Project)
	externalByRecipient := make(map[string]bool)
	for _, res := range handlers {
		p.client.Log.Info("new msg", "message", res.Message, "from", res.From)
		for _, to := range res.ToUsers {
			userTo := p.sendRefreshIfNotAlreadySent(mattermostIDByGitlabUsername, to)
			if len(userTo) > 0 && len(res.Message) > 0 {
				if _, alreadyDMed := dmRecipients[userTo]; alreadyDMed {
					continue
				}
				info, err := p.getGitlabUserInfoByMattermostID(userTo)
				if err != nil {
					p.client.Log.Warn("can't get user info to know if user wants to receive notifications", "err", err.Message)
					continue
				}
				if !info.Settings.Notifications {
					continue
				}
				if res.RequiredAccess != nil && !p.canReadContent(ctx, userTo, res.RequiredAccess, projectsByRecipient, externalByRecipient) {
					p.client.Log.Debug("Skipping mention notification: recipient cannot read the content on GitLab", "user_id", userTo)
					continue
				}
				if p.sendDMNotification(userTo, res.Message) {
					dmRecipients[userTo] = struct{}{}
				}
			}
		}
		for _, to := range res.ToChannels {
			if len(res.Message) > 0 {
				p.sendChannelNotification(to, res.Message)
			}
		}
		p.sendRefreshIfNotAlreadySent(mattermostIDByGitlabUsername, res.From)
	}
}

// writeDedupToken length-prefixes s so distinct token sequences can't hash to
// the same key (e.g. "a_b"+"c" versus "a"+"b_c").
func writeDedupToken(h hash.Hash, s string) {
	var length [8]byte
	binary.BigEndian.PutUint64(length[:], uint64(len(s)))
	// hash.Hash.Write never returns an error.
	_, _ = h.Write(length[:])
	_, _ = h.Write([]byte(s))
}

func notificationDedupKey(recipientID, message string) string {
	h := sha256.New()
	for _, token := range []string{recipientID, message} {
		writeDedupToken(h, token)
	}
	return fmt.Sprintf(notificationDedupKeyFmt, hex.EncodeToString(h.Sum(nil)))
}

func channelPostDedupKey(channelID, message string) string {
	h := sha256.New()
	for _, token := range []string{channelID, message} {
		writeDedupToken(h, token)
	}
	return fmt.Sprintf(channelPostDedupKeyFmt, hex.EncodeToString(h.Sum(nil)))
}

// claimDedupKey atomically claims dedupKey: SetAtomic(nil) only writes when the
// key is absent, so concurrent deliveries can't both win. It returns the token
// identifying this claim, which releaseDedupKey needs to prove ownership. A KV
// error fails open, returning deliver with an empty token since nothing was
// written.
func (p *Plugin) claimDedupKey(caller, dedupKey string) (deliver bool, claimToken string) {
	token := model.NewId()
	claimed, err := p.client.KV.Set(dedupKey, []byte(token),
		pluginapi.SetExpiry(webhookDedupTTL),
		pluginapi.SetAtomic(nil),
	)
	switch {
	case err != nil:
		p.client.Log.Warn(caller+": failed to claim dedup key, delivering anyway", "dedup_key", dedupKey, "err", err.Error())
		return true, ""
	case !claimed:
		p.client.Log.Debug(caller+": another delivery already claimed this notification, skipping", "dedup_key", dedupKey)
		return false, ""
	}
	return true, token
}

// releaseDedupKey lets a redelivery retry instead of waiting out the TTL. It
// deletes only a claim still matching claimToken: a delivery slow enough for its
// claim to expire must not evict the claim of whichever delivery succeeded it.
func (p *Plugin) releaseDedupKey(caller, dedupKey, claimToken string) {
	released, appErr := p.API.KVCompareAndDelete(dedupKey, []byte(claimToken))
	if appErr != nil {
		p.client.Log.Warn(caller+": failed to release dedup key; redeliveries of this event will be skipped until the claim expires",
			"dedup_key", dedupKey, "err", appErr.Error())
		return
	}
	if !released {
		p.client.Log.Debug(caller+": dedup claim already expired and was reacquired, leaving it in place", "dedup_key", dedupKey)
	}
}

// sendDMNotification reports whether a DM was posted or may have been posted.
// It returns false when the DM was skipped or provably never posted, so the
// caller can still send the recipient a different message.
func (p *Plugin) sendDMNotification(userID, message string) bool {
	dedupKey := notificationDedupKey(userID, message)
	deliver, claimToken := p.claimDedupKey("sendDMNotification", dedupKey)
	if !deliver {
		return false
	}

	if err := p.CreateBotDMPost(userID, message, "custom_git_review_request"); err != nil {
		p.client.Log.Warn("can't send dm post", "err", err.Error())
		// CreatePost may have persisted the DM despite erroring, so only the
		// pre-post lookup failure is safe to release.
		if errors.Is(err, errDMChannelUnavailable) {
			if claimToken != "" {
				p.releaseDedupKey("sendDMNotification", dedupKey, claimToken)
			}
			return false
		}
	}
	return true
}

// sendChannelNotification keys the claim on channel and message rather than on
// the subscription, so overlapping subscriptions collapse into one post.
func (p *Plugin) sendChannelNotification(channelID, message string) {
	dedupKey := channelPostDedupKey(channelID, message)
	if deliver, _ := p.claimDedupKey("sendChannelNotification", dedupKey); !deliver {
		return
	}

	post := &model.Post{
		UserId:    p.BotUserID,
		Message:   message,
		ChannelId: channelID,
	}
	// The claim is deliberately kept on failure: CreatePost may have persisted
	// the post, and releasing would let a redelivery duplicate it.
	if err := p.client.Post.CreatePost(post); err != nil {
		p.client.Log.Warn("can't create post for webhook event", "err", err.Error())
	}
}

// sendRefreshIfNotAlreadySent refreshes the user once per webhook and returns
// their Mattermost user ID on every call, so a refreshed user still gets DMs.
func (p *Plugin) sendRefreshIfNotAlreadySent(mattermostIDByGitlabUsername map[string]string, gitlabUsername string) string {
	if len(gitlabUsername) == 0 {
		return ""
	}
	if userMattermostID, ok := mattermostIDByGitlabUsername[gitlabUsername]; ok {
		return userMattermostID
	}
	userMattermostID := p.getGitlabToUserIDMapping(gitlabUsername)
	mattermostIDByGitlabUsername[gitlabUsername] = userMattermostID
	if len(userMattermostID) > 0 {
		p.sendRefreshEvent(userMattermostID)
	}
	return userMattermostID
}

func (p *Plugin) permissionToProject(ctx context.Context, userID, namespace, project string) bool {
	result := p.fetchProjectAsUser(ctx, userID, namespace, project)
	if result == nil {
		return false
	}

	return effectiveAccess(result.Permissions) > gitlabLib.GuestPermissions
}

// permissionToSubscribe reports whether the user may create a subscription for
// a project. Public projects only require membership when the subscription
// covers confidential content, mirroring the delivery-time check in
// GetSubscribedChannelsForProject so a subscription cannot be rejected here and
// then be considered deliverable later.
func (p *Plugin) permissionToSubscribe(ctx context.Context, userID, namespace, project string, wantsConfidential bool) bool {
	result := p.fetchProjectAsUser(ctx, userID, namespace, project)
	if result == nil {
		return false
	}

	if result.Visibility == gitlabLib.PublicVisibility && !wantsConfidential {
		return true
	}

	return effectiveAccess(result.Permissions) > gitlabLib.GuestPermissions
}

const templateEditPermissionMessage = "You need Reporter or higher on this GitLab project or group to edit its message templates."

// permissionToEditTemplate reports whether the user may change wording the GitLab bot posts.
// Reporter or higher is required. Public visibility does not count, and a group path is checked
// the same way, including access inherited from a parent group. A lookup error denies the edit.
func (p *Plugin) permissionToEditTemplate(ctx context.Context, userID, namespace, project string) bool {
	if userID == "" {
		return false
	}
	if project != "" {
		return p.permissionToEditProjectTemplate(ctx, userID, namespace, project)
	}
	return p.permissionToEditGroupTemplate(ctx, userID, namespace)
}

func (p *Plugin) permissionToEditProjectTemplate(ctx context.Context, userID, namespace, project string) bool {
	result := p.fetchProjectAsUser(ctx, userID, namespace, project)
	if result == nil {
		return false
	}
	// Subscribe still accepts anything above Guest. Planner is 15, so that
	// comparison would let a Planner rewrite the bot's wording.
	return effectiveAccess(result.Permissions) >= gitlabLib.ReporterPermissions
}

func (p *Plugin) permissionToEditGroupTemplate(ctx context.Context, userID, group string) bool {
	group = strings.Trim(strings.TrimSpace(group), "/")
	if userID == "" || group == "" {
		return false
	}
	if err := p.isNamespaceAllowed(group); err != nil {
		return false
	}
	info, apiErr := p.getGitlabUserInfoByMattermostID(userID)
	if apiErr != nil {
		return false
	}
	var level gitlabLib.AccessLevelValue
	err := p.useGitlabClient(info, func(info *gitlab.UserInfo, token *oauth2.Token) error {
		got, accessErr := p.getGitlabClient().GroupAccessLevel(ctx, info, token, group)
		if accessErr != nil {
			return accessErr
		}
		level = got
		return nil
	})
	if err != nil {
		p.client.Log.Warn("Can't confirm group access for a message template", "err", err.Error(), "group", group)
		return false
	}
	// Planner is 15. Anything short of Reporter stays on the subscription path.
	return level >= gitlabLib.ReporterPermissions
}

// canReadContent reports whether a message quoting project content may be
// delivered to the user. Non-confidential content of a public or internal
// project whose matching feature is open to everyone may be delivered to anyone
// who can load the project with their own token; everything else requires
// Reporter access. External users are the exception on internal projects: GitLab
// only lets them read issues there without a role above Guest, so code and merge
// request content requires Reporter access for them too. Lookups are cached in
// projectsByRecipient, including failed ones as nil, and in externalByRecipient,
// so each recipient costs at most one GitLab call per project and one per user
// per webhook.
func (p *Plugin) canReadContent(ctx context.Context, userID string, access *webhook.ContentAccess, projectsByRecipient map[string]*gitlabLib.Project, externalByRecipient map[string]bool) bool {
	if access.Project == "" {
		return false
	}

	key := userID + "/" + access.Namespace + "/" + access.Project
	project, ok := projectsByRecipient[key]
	if !ok {
		project = p.fetchProjectAsUser(ctx, userID, access.Namespace, access.Project)
		projectsByRecipient[key] = project
	}
	if project == nil {
		return false
	}

	if !access.Confidential && isFeatureOpenToAll(project, access.Feature) {
		switch project.Visibility {
		case gitlabLib.PublicVisibility:
			return true
		case gitlabLib.InternalVisibility:
			if access.Feature == webhook.ContentFeatureIssues || !p.isExternalUser(ctx, userID, externalByRecipient) {
				return true
			}
		}
	}

	return effectiveAccess(project.Permissions) > gitlabLib.GuestPermissions
}

// isExternalUser reports whether the user's GitLab account is flagged as
// external. A failed lookup counts as external so the caller falls back to the
// stricter membership check.
func (p *Plugin) isExternalUser(ctx context.Context, userID string, externalByRecipient map[string]bool) bool {
	if external, ok := externalByRecipient[userID]; ok {
		return external
	}

	external := true
	info, apiErr := p.getGitlabUserInfoByMattermostID(userID)
	if apiErr == nil {
		err := p.useGitlabClient(info, func(info *gitlab.UserInfo, token *oauth2.Token) error {
			user, err := p.getGitlabClient().GetUserDetails(ctx, info, token)
			if err != nil {
				return err
			}
			external = user.External
			return nil
		})
		if err != nil {
			p.client.Log.Warn("Can't get GitLab user details in webhook", "err", err.Error(), "user_id", userID)
		}
	}

	externalByRecipient[userID] = external
	return external
}

func isFeatureOpenToAll(project *gitlabLib.Project, feature webhook.ContentFeature) bool {
	var level gitlabLib.AccessControlValue
	switch feature {
	case webhook.ContentFeatureIssues:
		level = project.IssuesAccessLevel
	case webhook.ContentFeatureMergeRequests:
		level = project.MergeRequestsAccessLevel
	case webhook.ContentFeatureRepository:
		level = project.RepositoryAccessLevel
	default:
		return false
	}
	return level == gitlabLib.EnabledAccessControl || level == gitlabLib.PublicAccessControl
}

// fetchProjectAsUser loads a project using the given Mattermost user's GitLab
// token. It returns nil when the namespace is blocked, the user is unknown, or
// GitLab denies access.
func (p *Plugin) fetchProjectAsUser(ctx context.Context, userID, namespace, project string) *gitlabLib.Project {
	if userID == "" {
		return nil
	}

	if err := p.isNamespaceAllowed(namespace); err != nil {
		return nil
	}

	info, apiErr := p.getGitlabUserInfoByMattermostID(userID)
	if apiErr != nil {
		return nil
	}

	var result *gitlabLib.Project
	err := p.useGitlabClient(info, func(info *gitlab.UserInfo, token *oauth2.Token) error {
		resp, err := p.getGitlabClient().GetProject(ctx, info, token, namespace, project)
		if err != nil {
			return err
		}
		result = resp
		return nil
	})
	if err != nil {
		p.client.Log.Warn("Can't get project in webhook", "err", err.Error(), "project", namespace+"/"+project)
		return nil
	}

	return result
}

// effectiveAccess returns the highest access level the user holds on a project,
// counting both direct project membership and access inherited from its group.
// Absent permissions mean no access, so callers deny rather than fall through.
func effectiveAccess(perms *gitlabLib.Permissions) gitlabLib.AccessLevelValue {
	if perms == nil {
		return gitlabLib.NoPermissions
	}

	level := gitlabLib.NoPermissions
	if perms.ProjectAccess != nil && perms.ProjectAccess.AccessLevel > level {
		level = perms.ProjectAccess.AccessLevel
	}
	if perms.GroupAccess != nil && perms.GroupAccess.AccessLevel > level {
		level = perms.GroupAccess.AccessLevel
	}

	return level
}

// allEventsWebhookOptions is the hook the setup wizard creates: every event the plugin handles,
// sent to this plugin with the webhook secret.
func allEventsWebhookOptions(pluginURL, secret string) *gitlab.AddWebhookOptions {
	return &gitlab.AddWebhookOptions{
		URL:                      fmt.Sprintf("%s/webhook", pluginURL),
		ConfidentialNoteEvents:   true,
		PushEvents:               true,
		IssuesEvents:             true,
		ConfidentialIssuesEvents: true,
		MergeRequestsEvents:      true,
		TagPushEvents:            true,
		NoteEvents:               true,
		JobEvents:                true,
		PipelineEvents:           true,
		WikiPageEvents:           true,
		DeploymentEvents:         true,
		ReleaseEvents:            true,
		EnableSSLVerification:    true,
		Token:                    secret,
	}
}

// listHooks returns the hooks of a project, or of a group when project is empty.
func (p *Plugin) listHooks(ctx context.Context, info *gitlab.UserInfo, group, project string) ([]*gitlab.WebhookInfo, error) {
	var webhookInfo []*gitlab.WebhookInfo
	err := p.useGitlabClient(info, func(info *gitlab.UserInfo, token *oauth2.Token) error {
		var resp []*gitlab.WebhookInfo
		var err error
		if project != "" {
			resp, err = p.getGitlabClient().GetProjectHooks(ctx, info, token, group, project)
		} else {
			resp, err = p.getGitlabClient().GetGroupHooks(ctx, info, token, group)
		}
		if err != nil {
			return err
		}
		webhookInfo = resp
		return nil
	})
	return webhookInfo, err
}

func (p *Plugin) createHook(ctx context.Context, gitlabClient gitlab.Gitlab, info *gitlab.UserInfo, group, project string, hookOptions *gitlab.AddWebhookOptions) (*gitlab.WebhookInfo, error) {
	if err := p.isNamespaceAllowed(namespaceFromGroupAndProject(group, project)); err != nil {
		return nil, err
	}

	// If project scope
	if project != "" {
		var gitProject *gitlabLib.Project
		getProjectErr := p.useGitlabClient(info, func(info *gitlab.UserInfo, token *oauth2.Token) error {
			resp, err := gitlabClient.GetProject(ctx, info, token, group, project)
			if err != nil {
				return err
			}
			gitProject = resp
			return nil
		})
		if getProjectErr != nil {
			return nil, getProjectErr
		}
		var newWebhook *gitlab.WebhookInfo
		getGroupErr := p.useGitlabClient(info, func(info *gitlab.UserInfo, token *oauth2.Token) error {
			resp, err := gitlabClient.NewProjectHook(ctx, info, token, gitProject.ID, hookOptions)
			if err != nil {
				return err
			}
			newWebhook = resp
			return nil
		})
		if getGroupErr != nil {
			return nil, getGroupErr
		}
		return newWebhook, nil
	}

	// If webhook is group scoped
	var newWebhook *gitlab.WebhookInfo
	err := p.useGitlabClient(info, func(info *gitlab.UserInfo, token *oauth2.Token) error {
		resp, err := gitlabClient.NewGroupHook(ctx, info, token, group, hookOptions)
		if err != nil {
			return err
		}
		newWebhook = resp
		return nil
	})
	if err != nil {
		return nil, err
	}

	return newWebhook, nil
}
