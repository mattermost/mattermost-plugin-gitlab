// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pkg/errors"
	gitlabLib "github.com/xanzy/go-gitlab"
	"golang.org/x/oauth2"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/mattermost/mattermost/server/public/pluginapi"

	"github.com/mattermost/mattermost-plugin-gitlab/server/gitlab"
	"github.com/mattermost/mattermost-plugin-gitlab/server/subscription"
)

const (
	notifyRatePrefix     = "notify_rl_"
	notifyRateLimit      = 40
	notifyRateWindow     = time.Minute
	notifyMaxRunes       = 16000
	notifyMaxBodyBytes   = 256 << 10
	notifyMaxAttachments = 10
	notifyMaxFields      = 20
)

var (
	specialMentionPattern  = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_])@(?:channel|here|all)(?:$|[^A-Za-z0-9_])`)
	iconEmojiPattern       = regexp.MustCompile(`^:[a-zA-Z0-9_+-]+:$`)
	attachmentColorPattern = regexp.MustCompile(`^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)
)

type notifyRequest struct {
	// Project is the GitLab path this report belongs to. The webhook posts to
	// every channel subscribed to that project with the notify feature.
	Project     string             `json:"project"`
	Text        string             `json:"text"`
	IconEmoji   string             `json:"icon_emoji"`
	Attachments []notifyAttachment `json:"attachments"`
	// Message is the popup title. Values fill {{key}} in that saved template.
	// Omit both to post text and attachments as sent.
	Message string            `json:"message"`
	Values  map[string]string `json:"values"`
}

type notifyAttachment struct {
	Text    string        `json:"text"`
	Color   string        `json:"color"`
	Pretext string        `json:"pretext"`
	Title   string        `json:"title"`
	Fields  []notifyField `json:"fields"`
}

type notifyField struct {
	Title string `json:"title"`
	Value string `json:"value"`
	Short bool   `json:"short"`
}

func notifyRateKey(projectKey string) string {
	return notifyRatePrefix + projectKey
}

func hashNotifyKey(project string) string {
	sum := sha256.Sum256([]byte(project))
	return hex.EncodeToString(sum[:])
}

// looksLikeCINotify is a CI report posted at the webhook URL. GitLab's own
// payloads put an object in project and always send X-Gitlab-Event.
func looksLikeCINotify(body []byte) bool {
	var probe struct {
		Project json.RawMessage `json:"project"`
	}
	if err := json.Unmarshal(body, &probe); err != nil || len(probe.Project) == 0 {
		return false
	}
	return probe.Project[0] == '"'
}

func (p *Plugin) resolveNotifyPath(ctx context.Context, info *gitlab.UserInfo, fullPath string, enablePrivateRepo bool) (string, string, error) {
	var namespace, project string
	err := p.useGitlabClient(info, func(info *gitlab.UserInfo, token *oauth2.Token) error {
		group, proj, resolveErr := p.getGitlabClient().ResolveNamespaceAndProject(ctx, info, token, fullPath, enablePrivateRepo)
		if resolveErr != nil {
			return resolveErr
		}
		namespace = group
		project = proj
		return nil
	})
	if err != nil {
		if errors.Is(err, gitlab.ErrNotFound) {
			return "", "", errors.New("Resource with such path is not found.")
		}
		if errors.Is(err, gitlab.ErrPrivateResource) {
			return "", "", errors.New("Requested resource is private.")
		}
		return "", "", err
	}
	return namespace, project, nil
}

func (p *Plugin) findChannelSubscription(channelID, repository string) (*subscription.Subscription, error) {
	subs, err := p.GetSubscriptions()
	if err != nil {
		return nil, err
	}
	for _, sub := range subs.Repositories[repository] {
		if sub.ChannelID == channelID {
			return sub, nil
		}
	}
	return nil, nil
}

// ensureBotInChannel puts the GitLab bot on the channel's team and in the channel.
// CreatePost is rejected unless both memberships exist, including in public channels
// such as town-square when the bot was never invited to the team.
func (p *Plugin) ensureBotInChannel(channelID string) error {
	if p.BotUserID == "" {
		return errors.New("gitlab bot is not available")
	}
	channel, err := p.client.Channel.Get(channelID)
	if err != nil || channel == nil || channel.DeleteAt != 0 {
		return errors.New("channel is not available")
	}
	if channel.TeamId != "" {
		if err = p.ensureBotOnTeam(channel.TeamId); err != nil {
			return err
		}
	}
	switch channel.Type {
	case model.ChannelTypeOpen, model.ChannelTypePrivate:
		if err = p.ensureBotChannelMember(channel.Id); err != nil {
			return err
		}
	case model.ChannelTypeDirect, model.ChannelTypeGroup:
	default:
		return errors.Errorf("unsupported channel type %s", channel.Type)
	}
	if !p.client.User.HasPermissionToChannel(p.BotUserID, channelID, model.PermissionCreatePost) {
		return errors.New("GitLab bot cannot post in the subscribed channel")
	}
	return nil
}

func (p *Plugin) ensureBotOnTeam(teamID string) error {
	if _, err := p.client.Team.GetMember(teamID, p.BotUserID); err == nil {
		return nil
	}
	if _, err := p.client.Team.CreateMember(teamID, p.BotUserID); err != nil {
		if _, check := p.client.Team.GetMember(teamID, p.BotUserID); check == nil {
			return nil
		}
		return errors.Wrap(err, "couldn't add the GitLab bot to the team")
	}
	p.client.Log.Info("added GitLab bot to team", "team_id", teamID, "bot_user_id", p.BotUserID)
	return nil
}

func (p *Plugin) ensureBotChannelMember(channelID string) error {
	if _, err := p.client.Channel.GetMember(channelID, p.BotUserID); err == nil {
		return nil
	}
	if _, err := p.client.Channel.AddMember(channelID, p.BotUserID); err != nil {
		if _, check := p.client.Channel.GetMember(channelID, p.BotUserID); check == nil {
			return nil
		}
		return errors.Wrap(err, "couldn't add the GitLab bot to the channel")
	}
	p.client.Log.Info("added GitLab bot to channel", "channel_id", channelID, "bot_user_id", p.BotUserID)
	return nil
}

// handleCINotify posts one CI report. tokenScope is empty when the Webhook Secret
// authorized the request, and the post goes to the project named in the body.
// A notify token carries its own path. The post goes to subscriptions for that
// path, so a group token cannot write into a child project's channel.
func (p *Plugin) handleCINotify(w http.ResponseWriter, body []byte, tokenScope string) {
	if !p.getConfiguration().EnableNotify {
		http.Error(w, "Notify posts are turned off", http.StatusForbidden)
		return
	}
	if len(body) > notifyMaxBodyBytes {
		http.Error(w, "Bad request body", http.StatusRequestEntityTooLarge)
		return
	}
	req, err := parseNotifyRequest(body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	project := strings.Trim(strings.TrimSpace(req.Project), "/")
	if project == "" || strings.Contains(project, " ") {
		http.Error(w, "project is required", http.StatusBadRequest)
		return
	}
	deliverTo := project
	if tokenScope != "" {
		if !projectInNotifyScope(project, tokenScope) {
			http.Error(w, "Not authorized", http.StatusUnauthorized)
			return
		}
		deliverTo = tokenScope
	}
	if err = p.isNamespaceAllowed(deliverTo); err != nil {
		p.auditNotifyPost(deliverTo, "", 0, err)
		http.Error(w, "Not authorized", http.StatusForbidden)
		return
	}
	subs, err := p.notifySubscriptions(deliverTo)
	if err != nil {
		p.auditNotifyPost(deliverTo, "", 0, err)
		http.Error(w, "Couldn't create the post", http.StatusInternalServerError)
		return
	}
	if len(subs) == 0 {
		http.Error(w, "no notify subscription for that project", http.StatusNotFound)
		return
	}
	if !p.allowNotify(hashNotifyKey(deliverTo)) {
		p.auditNotifyPost(deliverTo, "", 0, errors.New("rate limit"))
		http.Error(w, "Too many requests", http.StatusTooManyRequests)
		return
	}
	// Hook events carry visibility and re-check the subscriber. A notify body does
	// not, so confirm it here or the CI output keeps posting after private repos
	// are turned off or the subscriber loses GitLab access.
	ctx, cancel := context.WithTimeout(context.Background(), webhookTimeout)
	defer cancel()
	subs, blocked := p.authorizeNotifyDelivery(ctx, subs)
	if blocked || len(subs) == 0 {
		p.auditNotifyPost(deliverTo, "", 0, errors.New("notify delivery is not allowed"))
		http.Error(w, "Not authorized", http.StatusNotFound)
		return
	}

	posted := 0
	var lastErr error
	for _, sub := range subs {
		// The card is from the GitLab bot, same as hook posts. CreatePost rejects
		// that user until the bot is on the team and in the channel.
		if joinErr := p.ensureBotInChannel(sub.ChannelID); joinErr != nil {
			lastErr = joinErr
			p.auditNotifyPost(deliverTo, sub.ChannelID, 0, joinErr)
			continue
		}
		one := copyNotifyRequest(req)
		if err = applyNotifyTemplate(sub, one); err != nil {
			lastErr = err
			p.auditNotifyPost(deliverTo, sub.ChannelID, 0, err)
			continue
		}
		post, textLength, postErr := notifyPost(p.BotUserID, sub.ChannelID, one)
		if postErr != nil {
			lastErr = postErr
			p.auditNotifyPost(deliverTo, sub.ChannelID, textLength, postErr)
			continue
		}
		if err = p.client.Post.CreatePost(post); err != nil {
			lastErr = err
			p.client.Log.Warn("can't create notify post", "channel_id", sub.ChannelID, "err", err.Error())
			p.auditNotifyPost(deliverTo, sub.ChannelID, textLength, err)
			continue
		}
		p.auditNotifyPost(deliverTo, sub.ChannelID, textLength, nil)
		posted++
	}
	if posted == 0 {
		status := http.StatusBadRequest
		message := "Couldn't create the post"
		if lastErr != nil {
			message = lastErr.Error()
			if strings.Contains(lastErr.Error(), "exceeds") {
				status = http.StatusRequestEntityTooLarge
			}
			if strings.Contains(lastErr.Error(), "cannot post") || strings.Contains(lastErr.Error(), "not available") {
				status = http.StatusForbidden
				message = "Not authorized"
			}
		}
		http.Error(w, message, status)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"ok":true}`))
}

func (p *Plugin) notifySubscriptions(project string) ([]*subscription.Subscription, error) {
	subs, err := p.GetSubscriptions()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var matched []*subscription.Subscription
	for _, key := range []string{project, project + "/"} {
		for _, sub := range subs.Repositories[key] {
			if sub == nil || seen[sub.ChannelID] || !sub.HasFeature(subscription.TemplateNotify) {
				continue
			}
			seen[sub.ChannelID] = true
			matched = append(matched, sub)
		}
	}
	return matched, nil
}

// notifyPathIsGroup reports a group or user namespace. Project subscriptions are
// namespace/project with no trailing slash. Group subscriptions keep the slash
// fullPathFromNamespaceAndProject adds when the project is empty, and a path
// with no slash cannot be a project.
func notifyPathIsGroup(repository string) bool {
	repository = strings.TrimSpace(repository)
	if strings.HasSuffix(repository, "/") {
		return true
	}
	return !strings.Contains(strings.Trim(repository, "/"), "/")
}

type notifyVisibility struct {
	known   bool
	private bool
	public  bool
	allowed bool
}

// authorizeNotifyDelivery applies the hook rules to CI posts. A private target
// is refused entirely when Enable Private Repositories is off. Otherwise a
// target that is not public is delivered only to subscriptions whose creator
// still has access above Guest. Unknown visibility refuses the request.
// The bool is true when nothing may be posted, including when every creator
// was filtered out.
func (p *Plugin) authorizeNotifyDelivery(ctx context.Context, subs []*subscription.Subscription) ([]*subscription.Subscription, bool) {
	if len(subs) == 0 {
		return nil, true
	}
	seen := make([]notifyVisibility, len(subs))
	sawKnown := false
	sawPrivate := false
	sawPublic := false
	for i, sub := range subs {
		path := ""
		if sub != nil {
			path = sub.Repository
		}
		seen[i] = p.notifyCreatorVisibility(ctx, sub, path)
		if !seen[i].known {
			continue
		}
		sawKnown = true
		sawPrivate = sawPrivate || seen[i].private
		sawPublic = sawPublic || seen[i].public
	}
	if !sawKnown || (sawPrivate && !p.getConfiguration().EnablePrivateRepo) {
		return nil, true
	}
	// Public matches hook delivery: the creator's role is not checked again.
	// One private answer wins, so a mixed result stays on the access check.
	if sawPublic && !sawPrivate {
		return subs, false
	}
	kept := make([]*subscription.Subscription, 0, len(subs))
	for i, sub := range subs {
		if seen[i].known && seen[i].allowed {
			kept = append(kept, sub)
		}
	}
	if len(kept) == 0 {
		return nil, true
	}
	return kept, false
}

func (p *Plugin) notifyCreatorVisibility(ctx context.Context, sub *subscription.Subscription, repository string) notifyVisibility {
	if sub == nil || sub.CreatorID == "" {
		return notifyVisibility{}
	}
	repository = strings.TrimSpace(repository)
	if repository == "" {
		return notifyVisibility{}
	}
	if notifyPathIsGroup(repository) {
		return p.notifyGroupVisibility(ctx, sub.CreatorID, strings.Trim(repository, "/"))
	}
	namespace, project := splitProjectPathParts(strings.Trim(repository, "/"))
	if namespace == "" || project == "" {
		return p.notifyGroupVisibility(ctx, sub.CreatorID, strings.Trim(repository, "/"))
	}
	result := p.fetchProjectAsUser(ctx, sub.CreatorID, namespace, project)
	if result == nil {
		return notifyVisibility{}
	}
	return notifyVisibility{
		known:   true,
		private: result.Visibility == gitlabLib.PrivateVisibility,
		public:  result.Visibility == gitlabLib.PublicVisibility,
		allowed: effectiveAccess(result.Permissions) > gitlabLib.GuestPermissions,
	}
}

// splitProjectPathParts splits the last segment off the path as the repo name,
// with everything before it as the owner/namespace. Returns ("", path) when no
// slash is present.
func splitProjectPathParts(projectPath string) (owner, repo string) {
	for i := len(projectPath) - 1; i >= 0; i-- {
		if projectPath[i] == '/' {
			return projectPath[:i], projectPath[i+1:]
		}
	}
	return "", projectPath
}

func (p *Plugin) notifyGroupVisibility(ctx context.Context, userID, group string) notifyVisibility {
	group = strings.Trim(strings.TrimSpace(group), "/")
	if userID == "" || group == "" {
		return notifyVisibility{}
	}
	if err := p.isNamespaceAllowed(group); err != nil {
		return notifyVisibility{}
	}
	info, apiErr := p.getGitlabUserInfoByMattermostID(userID)
	if apiErr != nil {
		return notifyVisibility{}
	}
	var found *gitlabLib.Group
	var level gitlabLib.AccessLevelValue
	public := false
	err := p.useGitlabClient(info, func(info *gitlab.UserInfo, token *oauth2.Token) error {
		got, getErr := p.getGitlabClient().GetGroup(ctx, info, token, group, "")
		if getErr != nil {
			return getErr
		}
		found = got
		// A public group is visible without a role, same as a public project.
		if got.Visibility == gitlabLib.PublicVisibility {
			public = true
			return nil
		}
		gotLevel, accessErr := p.getGitlabClient().GroupAccessLevel(ctx, info, token, group)
		if accessErr != nil {
			// Visibility is already known. Losing the membership check drops this
			// creator instead of treating the whole group as unreadable.
			if errors.Is(accessErr, gitlab.ErrNotFound) || errors.Is(accessErr, gitlab.ErrForbidden) {
				level = gitlabLib.NoPermissions
				return nil
			}
			return accessErr
		}
		level = gotLevel
		return nil
	})
	if err != nil || found == nil {
		if err != nil {
			p.client.Log.Warn("Can't confirm group visibility for a notify post", "err", err.Error(), "group", group)
		}
		return notifyVisibility{}
	}
	return notifyVisibility{
		known:   true,
		private: found.Visibility == gitlabLib.PrivateVisibility,
		public:  public,
		allowed: public || level > gitlabLib.GuestPermissions,
	}
}

func copyNotifyRequest(req *notifyRequest) *notifyRequest {
	next := *req
	if len(req.Attachments) > 0 {
		next.Attachments = append([]notifyAttachment(nil), req.Attachments...)
	}
	if len(req.Values) > 0 {
		next.Values = maps.Clone(req.Values)
	}
	return &next
}

// notifyTemplateValues supplies {{text}} from the top-level text field when the
// job did not also send values.text. An explicit values.text wins.
func notifyTemplateValues(req *notifyRequest) map[string]string {
	if req == nil {
		return nil
	}
	if strings.TrimSpace(req.Text) == "" {
		return req.Values
	}
	if req.Values != nil {
		if _, exists := req.Values["text"]; exists {
			return req.Values
		}
	}
	values := maps.Clone(req.Values)
	if values == nil {
		values = map[string]string{}
	}
	values["text"] = req.Text
	return values
}

func applyNotifyTemplate(sub *subscription.Subscription, req *notifyRequest) error {
	title := strings.TrimSpace(req.Message)
	if title == "" {
		return nil
	}
	tmpl := ""
	if sub != nil {
		for _, message := range sub.NotifyMessages {
			if message.Title == title {
				tmpl = message.Template
				break
			}
		}
	}
	if tmpl == "" && title == subscription.DefaultJobMessageTitle {
		tmpl = subscription.DefaultTemplate(subscription.TemplateNotify)
	}
	if tmpl == "" {
		return errors.Errorf("no notify message named %q", title)
	}
	rendered := strings.TrimSpace(subscription.Render(tmpl, notifyTemplateValues(req)))
	if rendered != "" {
		req.Text = rendered
	}
	if len(req.Attachments) == 0 {
		attachment := ""
		if req.Values != nil {
			attachment = strings.TrimSpace(req.Values["attachment_text"])
		}
		if attachment != "" {
			req.Attachments = []notifyAttachment{{Text: attachment}}
		}
	}
	return nil
}

func parseNotifyRequest(body []byte) (*notifyRequest, error) {
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	decoder.DisallowUnknownFields()
	var req notifyRequest
	if err := decoder.Decode(&req); err != nil {
		return nil, errors.New("invalid notify body")
	}
	if decoder.More() {
		return nil, errors.New("invalid notify body")
	}
	return &req, nil
}

func notifyPost(botUserID, channelID string, req *notifyRequest) (*model.Post, int, error) {
	if req == nil {
		return nil, 0, errors.New("invalid notify body")
	}
	if strings.TrimSpace(req.Text) == "" && len(req.Attachments) == 0 {
		return nil, 0, errors.New("text or attachments is required")
	}
	if len(req.Attachments) > notifyMaxAttachments {
		return nil, 0, errors.New("too many attachments")
	}
	if req.IconEmoji != "" && !iconEmojiPattern.MatchString(req.IconEmoji) {
		return nil, 0, errors.New("icon_emoji must be a single :name: emoji")
	}

	parts := []string{req.Text}
	attachments := make([]*model.MessageAttachment, 0, len(req.Attachments))
	for _, attachment := range req.Attachments {
		if len(attachment.Fields) > notifyMaxFields {
			return nil, 0, errors.New("too many attachment fields")
		}
		if !validAttachmentColor(attachment.Color) {
			return nil, 0, errors.New("invalid attachment color")
		}
		parts = append(parts, attachment.Text, attachment.Pretext, attachment.Title)
		fields := make([]*model.MessageAttachmentField, 0, len(attachment.Fields))
		for _, field := range attachment.Fields {
			parts = append(parts, field.Title, field.Value)
			fields = append(fields, &model.MessageAttachmentField{
				Title: field.Title,
				Value: field.Value,
				Short: model.SlackCompatibleBool(field.Short),
			})
		}
		attachments = append(attachments, &model.MessageAttachment{
			Text:    attachment.Text,
			Color:   attachment.Color,
			Pretext: attachment.Pretext,
			Title:   attachment.Title,
			Fields:  fields,
		})
	}

	textLength := 0
	for _, part := range parts {
		if specialMentionPattern.MatchString(part) {
			return nil, 0, errors.New("message must not contain @channel, @here, or @all")
		}
		textLength += utf8.RuneCountInString(part)
	}
	if textLength > notifyMaxRunes {
		return nil, textLength, errors.Errorf("message exceeds %d characters", notifyMaxRunes)
	}

	post := &model.Post{
		UserId:    botUserID,
		ChannelId: channelID,
		Message:   req.Text,
	}
	if req.IconEmoji != "" {
		post.AddProp(model.PostPropsFromWebhook, "true")
		post.AddProp(model.PostPropsOverrideIconEmoji, req.IconEmoji)
	}
	if len(attachments) > 0 {
		post.AddProp(model.PostPropsAttachments, attachments)
	}
	return post, textLength, nil
}

func validAttachmentColor(color string) bool {
	switch color {
	case "", "good", "warning", "danger":
		return true
	default:
		return attachmentColorPattern.MatchString(color)
	}
}

// notifyRateState is one project's notify counter. Start is the beginning of the
// current minute. A bare integer left by the old counter does not unmarshal into
// this struct, so the next post starts a new window instead of staying blocked.
type notifyRateState struct {
	Count int   `json:"count"`
	Start int64 `json:"start"`
}

// allowNotify is a per-project counter in KV. A store error allows the post so a
// blip does not stop a pipeline that already passed the webhook secret check.
func (p *Plugin) allowNotify(hash string) bool {
	key := notifyRateKey(hash)
	now := time.Now().UnixMilli()
	var state notifyRateState
	if err := p.client.KV.Get(key, &state); err != nil {
		p.client.Log.Warn("notify rate limit read failed", "err", err.Error())
		state = notifyRateState{}
	}
	if state.Start == 0 || now-state.Start >= notifyRateWindow.Milliseconds() {
		state = notifyRateState{Count: 0, Start: now}
	}
	if state.Count >= notifyRateLimit {
		return false
	}
	state.Count++
	// Expire with the window that already started. Setting no expiry on later
	// writes cleared the minute and left the project blocked at the cap.
	remain := max(notifyRateWindow-time.Duration(now-state.Start)*time.Millisecond, time.Second)
	if _, err := p.client.KV.Set(key, state, pluginapi.SetExpiry(remain)); err != nil {
		p.client.Log.Warn("notify rate limit write failed", "err", err.Error())
	}
	return true
}

func (p *Plugin) auditNotifyPost(repository, channelID string, textLength int, err error) {
	status := model.AuditStatusSuccess
	if err != nil {
		status = model.AuditStatusFail
	}
	auditRec := plugin.MakeAuditRecord("notifyPost", status)
	model.AddEventParameterAuditableToAuditRec(auditRec, "notify_post", NotifyPostAuditParams{
		Repository: strings.Trim(repository, "/"),
		ChannelID:  channelID,
		TextLength: textLength,
	})
	if err != nil {
		auditRec.AddErrorDesc(err.Error())
	} else {
		auditRec.Success()
	}
	p.API.LogAuditRec(auditRec)
}
