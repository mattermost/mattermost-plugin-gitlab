// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package subscription

import (
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/pkg/errors"
)

const (
	templateMaxRunes   = 2000
	jobMessageTitleMax = 80
	maxJobMessages     = 10
)

// Features that can carry a {{key}} template. The other features keep their hardcoded posts.
const (
	TemplatePipeline    = "pipeline"
	TemplateDeployments = "deployments"
	TemplateReleases    = "releases"

	// DefaultJobMessageTitle is the reserved title of the first message.
	DefaultJobMessageTitle = "Default"
	TemplateNotify         = "notify"
)

var (
	placeholderPattern = regexp.MustCompile(`\{\{\s*([a-z0-9_]*)\s*\}\}`)
	templateMention    = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_])@(?:channel|here|all)(?:$|[^A-Za-z0-9_])`)

	// Keys are payload fields the handler already uses, plus icon and the URLs the plugin builds.
	// Pipeline variables and the builds list are omitted on purpose.
	templateKeys = map[string]map[string]bool{
		TemplatePipeline: {
			"status": true, "source": true, "ref": true, "sha": true, "commit_message": true,
			"user": true, "project": true, "project_url": true, "pipeline_url": true, "icon": true,
		},
		TemplateDeployments: {
			"status": true, "environment": true, "environment_external_url": true, "ref": true,
			"short_sha": true, "commit_title": true, "user": true, "project": true,
			"project_url": true, "deployable_url": true, "icon": true,
		},
		TemplateReleases: {
			"name": true, "tag": true, "action": true, "url": true,
			"project": true, "project_url": true, "icon": true,
		},
	}
)

// NotifyMessagesForEdit is the notify popup. Default is always first.
func (s *Subscription) NotifyMessagesForEdit() []JobMessage {
	if s == nil || len(s.NotifyMessages) == 0 {
		return WithDefaultJobMessage(nil, "", DefaultTemplate(TemplateNotify))
	}
	return WithDefaultJobMessage(s.NotifyMessages, "", DefaultTemplate(TemplateNotify))
}

// WithDefaultJobMessage puts the Default card first. A legacy single template becomes that card.
func WithDefaultJobMessage(messages []JobMessage, legacy, standard string) []JobMessage {
	chosen := JobMessage{Title: DefaultJobMessageTitle, Template: standard}
	found := false
	rest := make([]JobMessage, 0, len(messages))
	for _, message := range messages {
		if strings.TrimSpace(message.Title) == DefaultJobMessageTitle && !found {
			chosen = message
			chosen.Title = DefaultJobMessageTitle
			found = true
			continue
		}
		rest = append(rest, message)
	}
	if !found && strings.TrimSpace(legacy) != "" {
		chosen.Template = legacy
	}
	return append([]JobMessage{chosen}, rest...)
}

func (s *Subscription) Template(feature string) string {
	if s == nil || s.FeatureTemplates == nil {
		return ""
	}
	return s.FeatureTemplates[feature]
}

func (s *Subscription) HasFeature(feature string) bool {
	if s == nil {
		return false
	}
	for part := range strings.SplitSeq(s.Features, ",") {
		if strings.TrimSpace(part) == feature {
			return true
		}
	}
	return false
}

// TemplatesForFeatures keeps templates whose feature is still in the subscription.
func TemplatesForFeatures(existing map[string]string, features string) map[string]string {
	if len(existing) == 0 {
		return nil
	}
	probe := &Subscription{Features: features}
	kept := map[string]string{}
	for feature, tmpl := range existing {
		if tmpl != "" && probe.HasFeature(feature) {
			kept[feature] = tmpl
		}
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}

func ValidateTemplate(feature, template string) error {
	keys, ok := templateKeys[feature]
	if !ok {
		return errors.New("templates are available for pipeline, deployments, and releases")
	}
	if strings.TrimSpace(template) == "" {
		return errors.New("template is empty")
	}
	if utf8.RuneCountInString(template) > templateMaxRunes {
		return errors.Errorf("template exceeds %d characters", templateMaxRunes)
	}
	if templateMention.MatchString(template) {
		return errors.New("template must not contain @channel, @here, or @all")
	}
	if strings.Count(template, "{{") != strings.Count(template, "}}") {
		return errors.New("template has an unclosed placeholder")
	}
	found := placeholderPattern.FindAllStringSubmatch(template, -1)
	if len(found) != strings.Count(template, "{{") {
		return errors.New("template has an invalid placeholder")
	}
	var unknown []string
	seen := map[string]bool{}
	for _, match := range found {
		key := match[1]
		if key == "" || !keys[key] {
			if !seen[key] {
				unknown = append(unknown, key)
				seen[key] = true
			}
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return errors.Errorf("unknown keys %s. Allowed keys: %s", strings.Join(unknown, ", "), allowedKeyList(feature))
	}
	return nil
}

func Render(template string, values map[string]string) string {
	return placeholderPattern.ReplaceAllStringFunc(template, func(match string) string {
		parts := placeholderPattern.FindStringSubmatch(match)
		if len(parts) < 2 {
			return ""
		}
		return values[parts[1]]
	})
}

// DefaultTemplate is the standard card written with {{key}} so the dialog is not blank.
func DefaultTemplate(feature string) string {
	switch feature {
	case TemplatePipeline:
		return "[{{project}}]({{project_url}}) Pipeline {{status}} from {{source}} by {{user}} for {{commit_message}} [View Pipeline]({{pipeline_url}})"
	case TemplateDeployments:
		return "### Deployment Stage: **{{status}}**\n{{icon}} **Status**: {{status}}\n**Repository**: [{{project}}]({{project_url}})\n**Triggered By**: {{user}}\n**Visit deployment [here]({{deployable_url}})**"
	case TemplateReleases:
		return "### Release: **{{action}}**\n{{icon}} **Status**: {{action}}\n**Repository**: [{{project}}]({{project_url}})\n**Release**: [{{name}}]({{url}})"
	case TemplateNotify:
		return "{{text}}"
	default:
		return ""
	}
}

// TemplateHelp lists the keys a feature accepts. It is shown under the dialog field.
func TemplateHelp(feature string) string {
	switch feature {
	case TemplatePipeline:
		return "Keys: " + allowedKeyList(feature) + ". user is plain text, never a Mattermost mention. Pipeline direct messages are unchanged."
	case TemplateDeployments:
		return "Keys: " + allowedKeyList(feature) + ". user is plain text, never a Mattermost mention."
	case TemplateReleases:
		return "Keys: " + allowedKeyList(feature) + ". Release events have no user field."
	case TemplateNotify:
		return notifyPopupHelp()
	default:
		return ""
	}
}

// notifyPopupHelp is the guide shown at the top of the notify editor.
func notifyPopupHelp() string {
	return strings.TrimSpace(`
The job POSTs JSON to the plugin webhook URL. A Maintainer publishes MATTERMOST_URL and MATTERMOST_NOTIFY_TOKEN with /gitlab notify add owner/repo. Saving this form requires Reporter or higher on that project or group. A public project does not waive the role. X-Gitlab-Token is that notify token. It is not the plugin Webhook Secret. The Webhook Secret is only for GitLab hook delivery. A notify token is rejected when X-Gitlab-Event is set, so leave that header unset. A bearer token is ignored.

message must match a title on this form exactly, including capitals. Default is posted only when message is Default.

Fields the job can send:
• project (required): GitLab path, the same string as CI_PROJECT_PATH
• message: the title of one row below
• text: body used by Default ({{text}}), and by a raw post when message is omitted
• values: one entry per {{key}} in the message. attachment_text becomes the attachment under the heading
• icon_emoji: :name: on the request, not a {{key}}
• attachments: posted as sent when message is omitted

Placeholders are {{lowercase_name}}. Letters, digits, and underscores. Any name is allowed. A key the job does not send is blank. Titles and bodies cannot contain @channel, @here, or @all.

Paste one of these into a new row.

Title: Coverage Report
Message:
### Coverage {{coverage}}
**Package**: {{package}}

The per-file lines are a file, not placeholders. With coverage 84.2% and package server, the job POSTs:

{
  "project": "owner/repo",
  "message": "Coverage Report",
  "icon_emoji": ":bar_chart:",
  "values": {
    "coverage": "84.2%",
    "package": "server",
    "attachment_text": "server/notify.go:87.4%\nserver/command.go:81.0%\ntotal: 84.2%\n"
  }
}

The channel shows:

### Coverage 84.2%
**Package**: server
server/notify.go:87.4%
server/command.go:81.0%
total: 84.2%

Pipeline. cover runs the tests and writes coverage.txt. notify-coverage reads that artifact and POSTs it. CI variables: MATTERMOST_URL, MATTERMOST_NOTIFY_TOKEN. No -k in the job.

cover:
  image: golang:1.22
  script:
    - go test ./... -coverprofile=coverage.out
    - go tool cover -func=coverage.out > coverage.txt
  artifacts:
    when: always
    paths: [coverage.txt]
notify-coverage:
  needs:
    - job: cover
      artifacts: true
  image: alpine:3.20
  before_script:
    - apk add --no-cache curl jq
  script:
    - |
      COVERAGE="$(awk '/^total:/ {print $NF}' coverage.txt)"
      MM_POST_DATA="$(jq -n --rawfile attachment_text coverage.txt --arg project "$CI_PROJECT_PATH" --arg coverage "$COVERAGE" --arg package server '{project:$project,message:"Coverage Report",icon_emoji:":bar_chart:",values:{coverage:$coverage,package:$package,attachment_text:$attachment_text}}')"
      curl --fail --silent --show-error -X POST -H "X-Gitlab-Token: $MATTERMOST_NOTIFY_TOKEN" -H "Content-Type: application/json" -d "$MM_POST_DATA" "$MATTERMOST_URL"

Title: Test Report
Message:
### Tests {{passed}} passed, {{failed}} failed
**Ref**: {{ref}}
**Job**: {{job_name}}

unit-test writes test-summary.txt and publishes it (artifacts.when: always). notify-tests needs that job, installs curl and jq, and POSTs message "Test Report" with values passed, failed, ref, job_name, and attachment_text.

Leave Default as {{text}} unless you check the box.

This editor opens whenever the feature list contains notify. That includes jobs,notify,merges and *. The name for merge requests is merges, not merge_request.
`)
}

// ValidateNotifyMessages checks titled CI posts. Any {{key}} name is allowed.
func ValidateNotifyMessages(messages []JobMessage) error {
	if len(messages) == 0 {
		return errors.New("add at least one message")
	}
	if len(messages) > maxJobMessages {
		return errors.Errorf("a channel can have at most %d notify messages", maxJobMessages)
	}
	seen := map[string]bool{}
	for _, message := range messages {
		title := strings.TrimSpace(message.Title)
		if title == "" {
			return errors.New("each notify message needs a title")
		}
		if utf8.RuneCountInString(title) > jobMessageTitleMax {
			return errors.Errorf("title exceeds %d characters", jobMessageTitleMax)
		}
		if strings.ContainsAny(title, "\r\n") || templateMention.MatchString(title) {
			return errors.New("title must be one line and must not contain @channel, @here, or @all")
		}
		if seen[title] {
			return errors.Errorf("duplicate title %q", title)
		}
		seen[title] = true
		if err := validateOpenTemplate(message.Template); err != nil {
			return errors.Errorf("%s: %s", title, err.Error())
		}
	}
	return nil
}

func validateOpenTemplate(template string) error {
	if strings.TrimSpace(template) == "" {
		return errors.New("template is empty")
	}
	if utf8.RuneCountInString(template) > templateMaxRunes {
		return errors.Errorf("template exceeds %d characters", templateMaxRunes)
	}
	if templateMention.MatchString(template) {
		return errors.New("template must not contain @channel, @here, or @all")
	}
	if strings.Count(template, "{{") != strings.Count(template, "}}") {
		return errors.New("template has an unclosed placeholder")
	}
	found := placeholderPattern.FindAllStringSubmatch(template, -1)
	if len(found) != strings.Count(template, "{{") {
		return errors.New("template has an invalid placeholder")
	}
	for _, match := range found {
		if match[1] == "" {
			return errors.New("template has an empty placeholder")
		}
	}
	return nil
}

func TemplateFeature(feature string) bool {
	_, ok := templateKeys[feature]
	return ok
}

func allowedKeyList(feature string) string {
	keys := make([]string, 0, len(templateKeys[feature]))
	for key := range templateKeys[feature] {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return strings.Join(keys, ", ")
}
