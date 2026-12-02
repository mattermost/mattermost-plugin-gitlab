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
	notifyTokenVariable   = "GITLAB_WEBHOOK_SECRET"

	// Shown on the protected autocomplete row. notify itself has no description.
	protectedNotifyHelp = "Feature-branch jobs cannot see the token, so they cannot post a notify report or copy it. Use this when only a protected branch or tag should send the report."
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
// publishes CI variables for every branch. notify protected limits them to
// protected branches and tags. Everything left keeps the old order: triggers, url, token.
func parseWebhookAddArgs(args []string) (webhookAddArgs, string) {
	var out webhookAddArgs
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if strings.EqualFold(args[i], "notify") {
			out.notify = true
			if i+1 < len(args) {
				switch strings.ToLower(args[i+1]) {
				case "protected":
					out.protected = true
					i++
				case "default":
					// Accepted so an older command still works. The word is not required.
					i++
				}
			}
			continue
		}
		rest = append(rest, args[i])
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
		HelpText: "The job sends its own report. A GitLab hook cannot carry that report, so this publishes MATTERMOST_URL and a notify token for every branch. It is not a GitLab event.",
	}}
	if strings.HasPrefix(trailingWebhookToken(userInput), "*") {
		items = append(items,
			model.AutocompleteListItem{Item: "*"},
			model.AutocompleteListItem{Item: "*noSSL"},
		)
	}
	return items
}

// webhookAddProtectedItems offers protected only after notify or an all-events trigger is already in the command.
func webhookAddProtectedItems(userInput string) []model.AutocompleteListItem {
	if !webhookAddHasNotifyOrAllEvents(userInput) {
		return []model.AutocompleteListItem{}
	}
	return []model.AutocompleteListItem{{
		Item:     "protected",
		HelpText: protectedNotifyHelp,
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
	return webhookAddHasNotifyOrAllEvents(userInput)
}

func webhookAddHasNotifyOrAllEvents(userInput string) bool {
	for _, field := range strings.Fields(userInput) {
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

func (p *Plugin) autocompleteWebhookAddProtected(w http.ResponseWriter, r *http.Request) {
	writeAutocompleteItems(w, webhookAddProtectedItems(r.URL.Query().Get("user_input")))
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

func (p *Plugin) ensureNotifyCredential(scope string) (string, error) {
	scope = strings.Trim(strings.TrimSpace(scope), "/")
	key := notifyScopePrefix + hashNotifyKey(scope)
	var rec notifyScopeRecord
	if err := p.client.KV.Get(key, &rec); err != nil {
		p.client.Log.Warn("notify credential read failed", "err", err.Error())
		rec = notifyScopeRecord{}
	}
	if rec.Token == "" || rec.Scope != scope {
		token, err := generateNotifyToken()
		if err != nil {
			return "", err
		}
		rec = notifyScopeRecord{Token: token, Scope: scope}
	}
	if _, err := p.client.KV.Set(key, rec); err != nil {
		return "", errors.Wrap(err, "failed to store notify credential")
	}
	if _, err := p.client.KV.Set(notifyTokenPrefix+hashNotifyKey(rec.Token), scope); err != nil {
		return "", errors.Wrap(err, "failed to store notify credential")
	}
	return rec.Token, nil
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

func (p *Plugin) publishNotifyCIVariables(ctx context.Context, info *gitlab.UserInfo, group, project, webhookURL string, protected bool) (string, error) {
	scope := namespaceFromGroupAndProject(group, project)
	token, err := p.ensureNotifyCredential(scope)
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
		if errors.Is(err, gitlab.ErrForbidden) {
			return "", errors.New("Maintainer or Owner is required to set CI/CD variables")
		}
		return "", err
	}
	return notifyVariableMessage(scope, project == "", protected), nil
}

func notifyVariableMessage(scope string, groupScope, protected bool) string {
	visibility := "every branch"
	if protected {
		visibility = "protected branches and tags"
	}
	where := "This project only. Run the command on the group to cover every project under it."
	if groupScope {
		where = "Projects and subgroups inherit these unless inheritance is turned off."
	}
	return "Notify CI variables MATTERMOST_URL and GITLAB_WEBHOOK_SECRET are set on " + scope +
		" for " + visibility + ". " + where +
		" GITLAB_WEBHOOK_SECRET is a notify token for this path, not the Webhook Secret." +
		" The channel still needs a subscription that includes notify." +
		" Skip the job when GITLAB_WEBHOOK_SECRET is empty."
}
