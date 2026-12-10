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
	"github.com/mattermost/mattermost/server/public/pluginapi/cluster"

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

// notifyScopeRecord keeps the credential for one group or project. The lookup
// key is already a hash of the token. The record stores that same hash, not the
// raw token, so a copy of PluginKeyValueStore is not a usable credential.
// Token is only read from rows written before the hash. A match rewrites the row.
type notifyScopeRecord struct {
	Token     string `json:"token,omitempty"`
	TokenHash string `json:"token_hash,omitempty"`
	Scope     string `json:"scope"`
}

func (rec notifyScopeRecord) matchesToken(token string) bool {
	if token == "" {
		return false
	}
	if rec.TokenHash != "" {
		return rec.TokenHash == hashNotifyKey(token)
	}
	return rec.Token != "" && rec.Token == token
}

// tokenHash is the notify_tok_ key suffix for this row. Legacy rows stored the
// raw token, and that lookup key was already hashNotifyKey(token).
func (rec notifyScopeRecord) tokenHash() string {
	if rec.TokenHash != "" {
		return rec.TokenHash
	}
	if rec.Token == "" {
		return ""
	}
	return hashNotifyKey(rec.Token)
}

// webhookEventAutocompleteItems is the event list. After * or *noSSL is
// already finished, an empty next word would match every event, so the list closes.
func webhookEventAutocompleteItems(userInput string) []model.AutocompleteListItem {
	if webhookEventListSuppressed(userInput) {
		return []model.AutocompleteListItem{}
	}
	return []model.AutocompleteListItem{
		{Item: "*", HelpText: "Every event, and GitLab checks the Mattermost certificate. Same as leaving the events off the command."},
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
	for field := range strings.FieldsSeq(userInput) {
		if field == "*" || strings.EqualFold(field, "*noSSL") {
			return true
		}
	}
	return false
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
// and the previous token keeps working. oldTokenHash is the notify_tok_ suffix
// to delete on commit, including for a row that still holds the raw token.
func (p *Plugin) stageNotifyToken(scope string) (token, oldTokenHash string, err error) {
	scope = strings.Trim(strings.TrimSpace(scope), "/")
	var rec notifyScopeRecord
	if readErr := p.client.KV.Get(notifyScopePrefix+hashNotifyKey(scope), &rec); readErr != nil {
		p.client.Log.Warn("notify credential read failed", "err", readErr.Error())
		rec = notifyScopeRecord{}
	}
	if rec.Scope == scope {
		oldTokenHash = rec.tokenHash()
	}
	token, err = generateNotifyToken()
	if err != nil {
		return "", "", err
	}
	if _, err = p.client.KV.Set(notifyTokenPrefix+hashNotifyKey(token), scope); err != nil {
		return "", "", errors.Wrap(err, "failed to store notify credential")
	}
	return token, oldTokenHash, nil
}

// commitNotifyToken makes the staged token the one that authorizes this scope,
// then removes the previous lookup. oldTokenHash is the notify_tok_ suffix of
// the previous token, not the raw token. A lookup that the record does not name
// cannot authorize, including when this delete fails.
func (p *Plugin) commitNotifyToken(scope, token, oldTokenHash string) error {
	scope = strings.Trim(strings.TrimSpace(scope), "/")
	rec := notifyScopeRecord{TokenHash: hashNotifyKey(token), Scope: scope}
	if _, err := p.client.KV.Set(notifyScopePrefix+hashNotifyKey(scope), rec); err != nil {
		return errors.Wrap(err, "failed to store notify credential")
	}
	if oldTokenHash != "" && oldTokenHash != rec.TokenHash {
		if err := p.client.KV.Delete(notifyTokenPrefix + oldTokenHash); err != nil {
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
	tokenHash := rec.tokenHash()
	if tokenHash == "" || rec.Scope != scope {
		return nil
	}
	if err := p.client.KV.Delete(notifyTokenPrefix + tokenHash); err != nil {
		return err
	}
	return p.client.KV.Delete(key)
}

// notifyTokenScope returns the path a notify token is allowed to post for.
// The project in the body may be that path or a child of it. Delivery uses the
// token path, not the child, so one group's token cannot post into a sibling project.
// The same token must not authorize a GitLab hook event. Callers check the event header first.
func (p *Plugin) notifyTokenScope(token string, body []byte) (string, bool) {
	if token == "" || p.client == nil {
		return "", false
	}
	var scope string
	if err := p.client.KV.Get(notifyTokenPrefix+hashNotifyKey(token), &scope); err != nil || strings.TrimSpace(scope) == "" {
		return "", false
	}
	scope = strings.Trim(strings.TrimSpace(scope), "/")
	var rec notifyScopeRecord
	if err := p.client.KV.Get(notifyScopePrefix+hashNotifyKey(scope), &rec); err != nil || rec.Scope != scope || !rec.matchesToken(token) {
		return "", false
	}
	if rec.TokenHash == "" {
		// A database copy of the old row was the credential itself. Leave only the hash.
		rewritten := notifyScopeRecord{TokenHash: hashNotifyKey(token), Scope: scope}
		if _, err := p.client.KV.Set(notifyScopePrefix+hashNotifyKey(scope), rewritten); err != nil {
			p.client.Log.Warn("failed to hash stored notify token", "err", err.Error())
		}
	}
	req, err := parseNotifyRequest(body)
	if err != nil {
		return "", false
	}
	project := strings.Trim(strings.TrimSpace(req.Project), "/")
	if !projectInNotifyScope(project, scope) {
		return "", false
	}
	return scope, true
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
			if path == scope {
				return true
			}
		}
	}
	return false
}

// revokeUnusedNotifyCredentials deletes a scope token once no notify subscription
// still covers that scope. The check is read again immediately before the delete
// so a subscription saved after this unsubscribe is not left without a token.
// A token stays while a notify subscription exists for that exact path.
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
	// One publish at a time per path. Two overlapping commands would otherwise
	// write GitLab and the scope record in opposite orders, and the job would
	// keep a token the record no longer names.
	mutex, err := cluster.NewMutex(p.API, "notify-publish-"+hashNotifyKey(scope))
	if err != nil {
		return "", err
	}
	// The slash command's context ends at 30 seconds. Lock waits on a background
	// context, so a stuck publish would keep running after the user already saw
	// the command fail. The mutex is held only when this returns nil.
	if err = mutex.LockWithContext(ctx); err != nil {
		return "", errors.Wrap(err, "timed out waiting to publish notify variables")
	}
	defer mutex.Unlock()

	token, oldTokenHash, err := p.stageNotifyToken(scope)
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
	if err = p.commitNotifyToken(scope, token, oldTokenHash); err != nil {
		return "", err
	}
	return notifyVariableMessage(scope, project == "", protected), nil
}

func notifyVariableMessage(scope string, groupScope, protected bool) string {
	visibility := "protected branches and tags"
	if !protected {
		visibility = "every branch"
	}
	where := "Channels subscribed to `" + scope + "` with `notify`"
	if groupScope {
		where = "Channels subscribed to this group (`" + scope + "`) with `notify`, not child-only subscriptions. Child projects and subgroups inherit the variables unless inheritance is turned off."
	}
	return "Notify CI variables set for `" + scope + "` (" + visibility + ").\n\n" +
		"- **Variables written:** `" + mattermostURLVariable + "`, `" + notifyTokenVariable + "`\n" +
		"- **Delivery scope:** " + where + "\n" +
		"- **Next step:** Run `/gitlab subscriptions add " + scope + " notify` in each channel that should receive posts\n" +
		"- **Notes:** No GitLab webhook was created. Running `/gitlab notify add` again rotates the token. Run `/gitlab notify help` for CI examples."
}
