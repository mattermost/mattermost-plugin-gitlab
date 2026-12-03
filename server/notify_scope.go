// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/pkg/errors"
	"golang.org/x/oauth2"

	"github.com/mattermost/mattermost/server/public/model"

	"github.com/mattermost/mattermost-plugin-gitlab/server/gitlab"
)

const (
	notifyScopePrefix = "notify_scope_"
	notifyTokenPrefix = "notify_tok_"

	mattermostURLVariable = "MATTERMOST_URL"
	notifyTokenVariable   = "MATTERMOST_NOTIFY_TOKEN"

	// Shown on the all-branches autocomplete row. notify itself publishes protected variables.
	allBranchesNotifyHelp = "Jobs on every branch can see the token, including feature branches. Leave this out so only a protected branch or tag can post the report."
)

// notifyScopeRecord keeps the token for one group or project. The token is also
// stored by its hash so a request can be checked without scanning every scope.
type notifyScopeRecord struct {
	Token string `json:"token"`
	Scope string `json:"scope"`
}

type webhookAddArgs struct {
	triggers  string
	url       string
	hookToken string
	notify    bool
	protected bool
}

// parseWebhookAddArgs pulls notify out of the webhook add tail. notify alone
// publishes CI variables for protected branches and tags. notify all-branches
// publishes them for every branch. protected is still accepted and means the
// same as notify alone. Everything left keeps the old order: triggers, url, token.
func parseWebhookAddArgs(args []string) (webhookAddArgs, string) {
	var out webhookAddArgs
	rest := make([]string, 0, len(args))
	skipNext := false
	for i, word := range args {
		if skipNext {
			skipNext = false
			continue
		}
		if !strings.EqualFold(word, "notify") {
			rest = append(rest, word)
			continue
		}
		out.notify = true
		out.protected = true
		next := args[i+1:]
		if len(next) == 0 {
			continue
		}
		switch strings.ToLower(next[0]) {
		case "all-branches":
			out.protected = false
			skipNext = true
		case "protected":
			skipNext = true
		}
	}
	if len(rest) > 3 {
		return webhookAddArgs{}, unknownActionMessage
	}
	if len(rest) > 0 {
		out.triggers = rest[0]
	}
	if len(rest) > 1 {
		out.url = rest[1]
	}
	if len(rest) > 2 {
		out.hookToken = rest[2]
	}
	return out, ""
}

// webhookAddNotifyItems is the suggestion list right after the project path.
// * and *noSSL are included only while that token is being typed, so a finished
// * can be consumed and protected can be offered next. They are not shown on an empty token.
func webhookAddNotifyItems(userInput string) []model.AutocompleteListItem {
	items := []model.AutocompleteListItem{{
		Item:     "notify",
		HelpText: "The job sends its own report. This publishes MATTERMOST_URL and a notify token for protected branches and tags. It does not create a hook unless you also name an event.",
	}}
	if strings.HasPrefix(trailingWebhookToken(userInput), "*") {
		items = append(items,
			model.AutocompleteListItem{Item: "*"},
			model.AutocompleteListItem{Item: "*noSSL"},
		)
	}
	return items
}

// webhookAddAllBranchesItems offers all-branches only after notify.
// After * the next word is the hook URL, so the suggestion stays hidden there.
func webhookAddAllBranchesItems(userInput string) []model.AutocompleteListItem {
	if !webhookAddHasNotify(userInput) {
		return []model.AutocompleteListItem{}
	}
	return []model.AutocompleteListItem{{
		Item:     "all-branches",
		HelpText: allBranchesNotifyHelp,
	}}
}

// webhookEventAutocompleteItems is the event list. After notify, *, or *noSSL is
// already finished, an empty next word would match every event, so the list closes.
// protected stays available from its own suggestion.
func webhookEventAutocompleteItems(userInput string) []model.AutocompleteListItem {
	if webhookEventListSuppressed(userInput) {
		return []model.AutocompleteListItem{}
	}
	return []model.AutocompleteListItem{
		{Item: "*", HelpText: "Every event, and GitLab checks the Mattermost certificate. Without notify, leaving the events off does the same thing. notify alone does not create a hook."},
		{Item: "*noSSL", HelpText: "Every event, and GitLab does not check the certificate. Use this only when GitLab cannot verify it."},
		{Item: "SSLverification", HelpText: "Check the Mattermost certificate when you name the events yourself. PushEvents alone does not turn this on."},
		{Item: "PushEvents", HelpText: "Pushes. The channel subscription feature is pushes."},
		{Item: "TagPushEvents", HelpText: "Tags. The channel subscription feature is tag."},
		{Item: "IssuesEvents", HelpText: "Issues. The channel subscription feature is issues."},
		{Item: "ConfidentialIssuesEvents", HelpText: "Confidential issues. The channel subscription also needs confidential_issues."},
		{Item: "Comments", HelpText: "Issue and merge request comments. The channel features are issue_comments and merge_request_comments."},
		{Item: "ConfidentialComments", HelpText: "Internal notes. The channel subscription also needs confidential_issues."},
		{Item: "MergeRequestsEvents", HelpText: "Merge requests. The channel subscription feature is merges."},
		{Item: "JobEvents", HelpText: "CI job status. The card wording is fixed. This is not a notify report. The channel feature is jobs."},
		{Item: "PipelineEvents", HelpText: "Pipelines. The channel subscription feature is pipeline."},
		{Item: "DeploymentEvents", HelpText: "Deployments. The channel subscription feature is deployments."},
		{Item: "ReleaseEvents", HelpText: "Releases. The channel subscription feature is releases."},
		{Item: "WikiPageEvents", HelpText: "Wiki pages. The hook can listen for them. This plugin does not post them."},
	}
}

func webhookEventListSuppressed(userInput string) bool {
	if !strings.HasSuffix(userInput, " ") && !strings.HasSuffix(userInput, "\t") {
		return false
	}
	return webhookAddHasNotifyOrAllEvents(userInput)
}

func webhookAddHasNotify(userInput string) bool {
	for field := range strings.FieldsSeq(userInput) {
		if strings.EqualFold(field, "notify") {
			return true
		}
	}
	return false
}

func webhookAddHasNotifyOrAllEvents(userInput string) bool {
	for field := range strings.FieldsSeq(userInput) {
		if strings.EqualFold(field, "notify") || field == "*" || strings.EqualFold(field, "*noSSL") {
			return true
		}
	}
	return false
}

func trailingWebhookToken(userInput string) string {
	fields := strings.Fields(userInput)
	if len(fields) == 0 {
		return ""
	}
	return fields[len(fields)-1]
}

func (p *Plugin) autocompleteWebhookAddNotify(w http.ResponseWriter, r *http.Request) {
	writeAutocompleteItems(w, webhookAddNotifyItems(r.URL.Query().Get("user_input")))
}

func (p *Plugin) autocompleteWebhookAddAllBranches(w http.ResponseWriter, r *http.Request) {
	writeAutocompleteItems(w, webhookAddAllBranchesItems(r.URL.Query().Get("user_input")))
}

func (p *Plugin) autocompleteWebhookAddEvents(w http.ResponseWriter, r *http.Request) {
	writeAutocompleteItems(w, webhookEventAutocompleteItems(r.URL.Query().Get("user_input")))
}

func writeAutocompleteItems(w http.ResponseWriter, items []model.AutocompleteListItem) {
	if items == nil {
		items = []model.AutocompleteListItem{}
	}
	_ = json.NewEncoder(w).Encode(items)
}

func generateNotifyToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	// Hex avoids characters GitLab rejects on a masked CI variable.
	return hex.EncodeToString(buf), nil
}

// stageNotifyToken writes the lookup for a new token and leaves the current
// scope record in place. The new token cannot authorize until commitNotifyToken
// points the record at it, so a failed GitLab write can drop the staged lookup
// and the previous token keeps working.
func (p *Plugin) stageNotifyToken(scope string) (token, oldToken string, err error) {
	scope = strings.Trim(strings.TrimSpace(scope), "/")
	var rec notifyScopeRecord
	if readErr := p.client.KV.Get(notifyScopePrefix+hashNotifyKey(scope), &rec); readErr != nil {
		p.client.Log.Warn("notify credential read failed", "err", readErr.Error())
		rec = notifyScopeRecord{}
	}
	if rec.Scope == scope {
		oldToken = rec.Token
	}
	token, err = generateNotifyToken()
	if err != nil {
		return "", "", err
	}
	if _, err = p.client.KV.Set(notifyTokenPrefix+hashNotifyKey(token), scope); err != nil {
		return "", "", errors.Wrap(err, "failed to store notify credential")
	}
	return token, oldToken, nil
}

// commitNotifyToken makes the staged token the one that authorizes this scope,
// then removes the previous lookup. A lookup that the record does not name cannot
// authorize, including when this delete fails.
func (p *Plugin) commitNotifyToken(scope, token, oldToken string) error {
	scope = strings.Trim(strings.TrimSpace(scope), "/")
	rec := notifyScopeRecord{Token: token, Scope: scope}
	if _, err := p.client.KV.Set(notifyScopePrefix+hashNotifyKey(scope), rec); err != nil {
		return errors.Wrap(err, "failed to store notify credential")
	}
	if oldToken != "" && oldToken != token {
		if err := p.client.KV.Delete(notifyTokenPrefix + hashNotifyKey(oldToken)); err != nil {
			p.client.Log.Warn("failed to delete previous notify token", "err", err.Error())
		}
	}
	return nil
}

func (p *Plugin) discardStagedNotifyToken(token string) {
	if token == "" {
		return
	}
	if err := p.client.KV.Delete(notifyTokenPrefix + hashNotifyKey(token)); err != nil {
		p.client.Log.Warn("failed to discard staged notify token", "err", err.Error())
	}
}

// deleteNotifyCredential removes a scope token and the lookup entry for that token.
func (p *Plugin) deleteNotifyCredential(scope string) error {
	scope = strings.Trim(strings.TrimSpace(scope), "/")
	if scope == "" {
		return nil
	}
	key := notifyScopePrefix + hashNotifyKey(scope)
	var rec notifyScopeRecord
	if err := p.client.KV.Get(key, &rec); err != nil {
		return err
	}
	if rec.Token == "" || rec.Scope != scope {
		return nil
	}
	if err := p.client.KV.Delete(notifyTokenPrefix + hashNotifyKey(rec.Token)); err != nil {
		return err
	}
	return p.client.KV.Delete(key)
}

// notifyTokenAllows accepts a group or project notify token for a CI report.
// The same token must not authorize a GitLab hook event. Callers check the event header first.
func (p *Plugin) notifyTokenAllows(token string, body []byte) bool {
	if token == "" || p.client == nil {
		return false
	}
	var scope string
	if err := p.client.KV.Get(notifyTokenPrefix+hashNotifyKey(token), &scope); err != nil || strings.TrimSpace(scope) == "" {
		return false
	}
	var rec notifyScopeRecord
	if err := p.client.KV.Get(notifyScopePrefix+hashNotifyKey(scope), &rec); err != nil || rec.Scope != scope || rec.Token != token {
		return false
	}
	req, err := parseNotifyRequest(body)
	if err != nil {
		return false
	}
	project := strings.Trim(strings.TrimSpace(req.Project), "/")
	return projectInNotifyScope(project, scope)
}

func projectInNotifyScope(project, scope string) bool {
	project = strings.Trim(strings.TrimSpace(project), "/")
	scope = strings.Trim(strings.TrimSpace(scope), "/")
	if project == "" || scope == "" {
		return false
	}
	return project == scope || strings.HasPrefix(project, scope+"/")
}

func notifyScopeCandidates(fullPath string) []string {
	path := strings.Trim(strings.TrimSpace(fullPath), "/")
	if path == "" {
		return nil
	}
	parts := strings.Split(path, "/")
	scopes := make([]string, 0, len(parts))
	for i := range parts {
		scopes = append(scopes, strings.Join(parts[:i+1], "/"))
	}
	return scopes
}

func notifyScopeStillUsed(subs *Subscriptions, scope string) bool {
	if subs == nil {
		return false
	}
	for repo, list := range subs.Repositories {
		repoPath := strings.Trim(repo, "/")
		for _, sub := range list {
			if sub == nil || !sub.Notify() {
				continue
			}
			path := strings.Trim(sub.Repository, "/")
			if path == "" {
				path = repoPath
			}
			if path == scope || projectInNotifyScope(path, scope) {
				return true
			}
		}
	}
	return false
}

// revokeUnusedNotifyCredentials deletes a scope token once no notify subscription
// still covers that scope. The check is read again immediately before the delete
// so a subscription saved after this unsubscribe is not left without a token.
// A group token stays while any child project is subscribed.
func (p *Plugin) revokeUnusedNotifyCredentials(fullPath string) {
	for _, scope := range notifyScopeCandidates(fullPath) {
		subs, err := p.GetSubscriptions()
		if err != nil || notifyScopeStillUsed(subs, scope) {
			continue
		}
		if err = p.deleteNotifyCredential(scope); err != nil {
			p.client.Log.Warn("failed to revoke notify credential", "scope", scope, "err", err.Error())
		}
	}
}

func (p *Plugin) publishNotifyCIVariables(ctx context.Context, info *gitlab.UserInfo, group, project, webhookURL string, protected bool) (string, error) {
	scope := namespaceFromGroupAndProject(group, project)
	token, oldToken, err := p.stageNotifyToken(scope)
	if err != nil {
		return "", err
	}
	variables := []gitlab.CIVariable{
		{
			Key:         mattermostURLVariable,
			Value:       webhookURL,
			Description: "Mattermost plugin webhook URL for notify posts.",
			Protected:   protected,
		},
		{
			Key:         notifyTokenVariable,
			Value:       token,
			Description: "Notify token for this GitLab path. It cannot authorize hook events.",
			Masked:      true,
			Protected:   protected,
		},
	}
	err = p.useGitlabClient(info, func(info *gitlab.UserInfo, oauthToken *oauth2.Token) error {
		client := p.getGitlabClient()
		for _, variable := range variables {
			var writeErr error
			if project == "" {
				writeErr = client.UpsertGroupCIVariable(ctx, info, oauthToken, group, variable)
			} else {
				writeErr = client.UpsertProjectCIVariable(ctx, info, oauthToken, scope, variable)
			}
			if writeErr != nil {
				return writeErr
			}
		}
		return nil
	})
	if err != nil {
		p.discardStagedNotifyToken(token)
		if errors.Is(err, gitlab.ErrForbidden) {
			return "", errors.New("Maintainer or Owner is required to set CI/CD variables")
		}
		return "", err
	}
	if err = p.commitNotifyToken(scope, token, oldToken); err != nil {
		return "", err
	}
	return notifyVariableMessage(scope, project == "", protected), nil
}

func notifyVariableMessage(scope string, groupScope, protected bool) string {
	visibility := "protected branches and tags"
	if !protected {
		visibility = "every branch"
	}
	where := "This project only. Run the command on the group to cover every project under it."
	if groupScope {
		where = "Projects and subgroups inherit these unless inheritance is turned off."
	}
	return "Notify CI variables " + mattermostURLVariable + " and " + notifyTokenVariable + " are set on " + scope +
		" for " + visibility + ". " + where +
		" " + notifyTokenVariable + " is a notify token for this path, not the Webhook Secret." +
		" The channel still needs a subscription that includes notify." +
		" Running webhook add notify again replaces the token." +
		" Skip the job when " + notifyTokenVariable + " is empty."
}
