// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import "strings"

func subscriptionHelpFocus(parameters []string) string {
	if len(parameters) == 0 {
		return ""
	}
	return strings.ToLower(parameters[0])
}

func subscriptionHelpText() string {
	return strings.TrimSpace(`
###### Subscription features

A subscription tells this channel which GitLab activity to post for one project or group.

` + "`" + `/gitlab subscriptions add owner/repo` + "`" + ` with no feature list uses ` + "`merges,issues,tag`" + `.

` + "`" + `/gitlab subscriptions add owner/repo *` + "`" + ` subscribes to every feature below, including notify, and opens the notify editor.

` + "`add`" + ` replaces the feature list. A later add that leaves ` + "`notify`" + ` out deletes the saved notify messages. Name every feature you want to keep.

Any list that contains the token ` + "`notify`" + ` opens the notify editor. ` + "`jobs,notify,merges`" + ` does. ` + "`merge_request`" + ` is not a feature name. The name is ` + "`merges`" + `.

###### What each feature posts

* ` + "`merges`" + `: new, reopened, and closed merge requests in the channel. Needs the project or group hook.
* ` + "`issues`" + `: new and closed issues in the channel. Needs the hook.
* ` + "`confidential_issues`" + `: confidential issues, and comments or internal notes on them. You need permission to see those in GitLab. Pair it with ` + "`issues`" + ` or ` + "`issue_comments`" + `.
* ` + "`issue_comments`" + `: new comments on issues.
* ` + "`merge_request_comments`" + `: new comments on merge requests.
* ` + "`issue_assigns`" + `: issue assignment and unassignment in the channel.
* ` + "`merge_request_assigns`" + `: merge request assignment and unassignment in the channel. ` + "`merges`" + ` already includes those posts.
* ` + "`pushes`" + `: pushes to the repository.
* ` + "`tag`" + `: tag creation.
* ` + "`jobs`" + `: one fixed status card for a CI job: running, pending, success, or failed. The wording is not editable.
* ` + "`pipeline`" + `: pipeline status in the channel. ` + "`/gitlab subscriptions message owner/repo pipeline`" + ` edits that card. Direct messages about your own pipelines are unchanged.
* ` + "`deployments`" + `: deployment status. The message command edits that card.
* ` + "`releases`" + `: release events. The message command edits that card. Release events have no user field.
* ` + "`pull_reviews`" + `: accepted as a feature name. This plugin does not post a channel card from it. Review requests and approvals are direct messages to the people on the merge request, and those messages do not check this feature.
* ` + "`notify`" + `: a CI job writes the post and sends it to the plugin webhook. This is not a GitLab hook event. ` + "`/gitlab notify add owner/repo`" + ` publishes the URL and the notify token that job uses. The post is written as the GitLab bot, and the bot joins the channel so Mattermost will accept that post.
* ` + "`label:\"bug\"`" + `: only for ` + "`merges`" + ` or ` + "`issues`" + `. The label must already exist on the project or group. Example: ` + "`merges,issues,label:\"bug\"`" + `.

` + "`/gitlab subscriptions message`" + ` saves the wording for ` + "`pipeline`" + `, ` + "`deployments`" + `, ` + "`releases`" + `, and ` + "`notify`" + `. You need Reporter or higher on that GitLab project or group. Membership in the Mattermost channel is not enough. A public project does not waive the role. Guest and Planner are not enough. Access inherited from a parent group counts.

Features other than a notify-only list need a GitLab hook. The GitLab bot joins the channel for those features and for notify, because both kinds of post use the bot. Create the hook with ` + "`/gitlab webhook add owner/repo`" + `.

###### Notify

Notify posts stay off until a system admin turns on Enable Notify Posts in the GitLab plugin settings. Run ` + "`/gitlab subscriptions examples notify`" + ` for the setup, the JSON fields, and templates you can paste into the editor.
`)
}

func subscriptionExamplesText(notifyOnly bool) string {
	notify := strings.TrimSpace(`
###### Notify setup

Notify is a CI job posting its own message. It is not the jobs status card.

1. Connect with ` + "`/gitlab connect`" + `.
2. A Maintainer or Owner runs ` + "`/gitlab notify add`" + `. That publishes ` + "`MATTERMOST_URL`" + ` (the full plugin webhook URL) and ` + "`MATTERMOST_NOTIFY_TOKEN`" + ` (a notify token for that path). It does not create a hook. Both variables are limited to protected branches and tags. The token is not the Webhook Secret. A request that includes ` + "`X-Gitlab-Event`" + ` is rejected when it carries this token. ` + "`all-branches`" + ` publishes both variables for every branch. Running ` + "`notify add`" + ` again replaces the token.

` + "```" + `
/gitlab notify add owner/repo
/gitlab notify add top-level-group all-branches
` + "```" + `

Event cards are a separate command. ` + "`/gitlab webhook add owner/repo PipelineEvents`" + ` creates one pipeline hook and does not publish these variables. Each ` + "`webhook add`" + ` creates another hook. It does not change a hook that is already there.

3. In the channel, subscribe and open the editor:

` + "```" + `
/gitlab subscriptions add owner/repo notify
` + "```" + `

` + "`owner/repo`" + ` is the GitLab project path, the same string as ` + "`CI_PROJECT_PATH`" + `.

These lists also open the editor, because each one contains notify:

` + "```" + `
/gitlab subscriptions add owner/repo jobs,notify
/gitlab subscriptions add owner/repo jobs,notify,merges
/gitlab subscriptions add owner/repo *
` + "```" + `

` + "`jobs`" + ` adds the fixed status card and requires a GitLab hook. ` + "`*`" + ` is every subscription feature. ` + "`merges`" + ` is the merge request name. ` + "`merge_request`" + ` is rejected and the editor does not open.

4. In the editor, leave **Default** as ` + "`{{text}}`" + ` unless you check **Change the default notify message**. Click **Add message** for each report. The title is what the job sends as ` + "`message`" + `. The match is exact, including capitals.
5. Reopen later with ` + "`/gitlab subscriptions message owner/repo notify`" + `. Saving the editor requires Reporter or higher on that project or group. A public project does not waive the role. If the person who runs ` + "`subscriptions add`" + ` is below Reporter, the subscription is still saved and the editor does not open.
6. ` + "`/gitlab subscriptions list`" + ` shows the titles.

The job POSTs to:

` + "```" + `
https://<mattermost-host>/plugins/com.github.manland.mattermost-plugin-gitlab/webhook
` + "```" + `

Header ` + "`X-Gitlab-Token`" + ` is the CI variable ` + "`MATTERMOST_NOTIFY_TOKEN`" + `. A curl from a laptop can send the System Console Webhook Secret instead. That secret still authorizes hook events. The CI token does not. Do not set ` + "`X-Gitlab-Event`" + `. Do not send ` + "`Authorization: Bearer`" + `.

JSON fields:

* ` + "`project`" + ` (required): subscribed path, usually ` + "`CI_PROJECT_PATH`" + `
* ` + "`message`" + `: one saved title. Omit it to post ` + "`text`" + ` and ` + "`attachments`" + ` as sent, with no template
* ` + "`text`" + `: body for Default, and for a raw post
* ` + "`values`" + `: one entry per ` + "`{{key}}`" + ` in the template. ` + "`attachment_text`" + ` becomes the attachment
* ` + "`icon_emoji`" + `: ` + "`:name:`" + ` or empty. Not a placeholder
* ` + "`attachments`" + `: used when ` + "`message`" + ` is omitted

Placeholders are ` + "`{{lowercase_name}}`" + `. Any name is allowed. A missing key is blank. No ` + "`@channel`" + `, ` + "`@here`" + `, or ` + "`@all`" + `.

Templates to paste into a new row:

Title ` + "`Coverage Report`" + `

` + "```" + `
### Coverage {{coverage}}
**Package**: {{package}}
` + "```" + `

The per-file lines are the attached file. With coverage ` + "`84.2%`" + ` and package ` + "`server`" + `, the body on the wire is:

` + "```" + `
{"project":"owner/repo","message":"Coverage Report","icon_emoji":":bar_chart:","values":{"coverage":"84.2%","package":"server","attachment_text":"server/notify.go:87.4%\nserver/command.go:81.0%\ntotal: 84.2%\n"}}
` + "```" + `

The channel shows:

` + "```" + `
### Coverage 84.2%
**Package**: server
server/notify.go:87.4%
server/command.go:81.0%
total: 84.2%
` + "```" + `

Pipeline. ` + "`cover`" + ` writes ` + "`coverage.txt`" + `. ` + "`notify-coverage`" + ` reads that artifact and POSTs it. Set ` + "`MATTERMOST_URL`" + ` and ` + "`MATTERMOST_NOTIFY_TOKEN`" + ` as CI/CD variables. Leave ` + "`-k`" + ` out of the job.

` + "```" + `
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
      curl --fail --silent --show-error -X POST -H "X-Gitlab-Token: ${MATTERMOST_NOTIFY_TOKEN}" -H "Content-Type: application/json" -d "${MM_POST_DATA}" "${MATTERMOST_URL}"
` + "```" + `

Title ` + "`Test Report`" + `

` + "```" + `
### Tests {{passed}} passed, {{failed}} failed
**Ref**: {{ref}}
**Job**: {{job_name}}
` + "```" + `

The job sends ` + "`passed`" + `, ` + "`failed`" + `, ` + "`ref`" + `, ` + "`job_name`" + `, and ` + "`attachment_text`" + `.

` + "`message`" + ` of ` + "`Coverage Report`" + ` posts only that row. Default is not posted unless ` + "`message`" + ` is ` + "`Default`" + `.

More setups, including a pipeline job that reads an artifact, are in ` + "`docs/ci-notify.md`" + ` in the plugin repo.
`)
	if notifyOnly {
		return notify
	}
	return notify + "\n\n" + strings.TrimSpace(`
###### Other setups

Job status cards and CI posts together. The bot joins the channel because of `+"`jobs`"+`, and GitLab needs a hook for those cards. The notify curl is a separate call to the same plugin URL.

`+"```"+`
/gitlab subscriptions add owner/repo jobs,notify
/gitlab webhook add owner/repo
`+"```"+`

Merge requests, issues, and tags. This is also the default when you omit the feature list.

`+"```"+`
/gitlab subscriptions add owner/repo merges,issues,tag
`+"```"+`

Pipeline wording for this channel:

`+"```"+`
/gitlab subscriptions add owner/repo pipeline
/gitlab subscriptions message owner/repo pipeline
`+"```"+`

A hook that only fires the events those features need:

`+"```"+`
/gitlab webhook add owner/repo MergeRequestsEvents,IssuesEvents,TagPushEvents,JobEvents,PipelineEvents
`+"```"+`

`+"`/gitlab webhook help`"+` lists every hook option. `+"`/gitlab subscriptions help`"+` lists every subscription feature.
`)
}

func webhookHelpText() string {
	return strings.TrimSpace(`
###### Webhook options

` + "`/gitlab webhook add owner/repo`" + ` creates a GitLab project or group hook that calls this plugin. Each add creates another hook. It does not change a hook that is already there. You need Maintainer or Owner on that project or group.

With no options, the hook listens for every event below and GitLab verifies the Mattermost certificate.

The URL defaults to this plugin:

` + "```" + `
https://<mattermost-host>/plugins/com.github.manland.mattermost-plugin-gitlab/webhook
` + "```" + `

The token defaults to **Webhook Secret** in the plugin settings. A custom URL requires you to pass a token as the last argument.

A hook delivers GitLab events. It does not publish notify variables and it does not send a notify post. ` + "`/gitlab notify add owner/repo`" + ` publishes the CI variables. ` + "`/gitlab notify help`" + ` describes that command.

###### Options

* ` + "`*`" + `: every event below, SSL verification on. Omitting the options does the same thing.
* ` + "`*noSSL`" + `: every event, SSL verification off. GitLab will not check the Mattermost certificate. Use that only when the certificate is one GitLab cannot verify.
* ` + "`SSLverification`" + `: turn certificate checks on when you are listing events yourself.
* ` + "`PushEvents`" + `: pushes. Subscription feature: ` + "`pushes`" + `.
* ` + "`TagPushEvents`" + `: tags. Subscription feature: ` + "`tag`" + `.
* ` + "`IssuesEvents`" + `: issues. Subscription feature: ` + "`issues`" + `.
* ` + "`ConfidentialIssuesEvents`" + `: confidential issues. Subscription feature: ` + "`confidential_issues`" + `.
* ` + "`Comments`" + `: issue and merge request comments. Subscription features: ` + "`issue_comments`" + `, ` + "`merge_request_comments`" + `.
* ` + "`ConfidentialComments`" + `: internal notes. Those posts also require ` + "`confidential_issues`" + ` on the subscription.
* ` + "`MergeRequestsEvents`" + `: merge requests, including assignment posts. Subscription feature: ` + "`merges`" + `. There is no feature named ` + "`merge_request`" + `.
* ` + "`JobEvents`" + `: CI job status. Subscription feature: ` + "`jobs`" + `. The card wording is fixed. This is not notify.
* ` + "`PipelineEvents`" + `: pipelines. Subscription feature: ` + "`pipeline`" + `.
* ` + "`DeploymentEvents`" + `: deployments. Subscription feature: ` + "`deployments`" + `.
* ` + "`ReleaseEvents`" + `: releases. Subscription feature: ` + "`releases`" + `.
* ` + "`WikiPageEvents`" + `: the hook can subscribe to wiki pages. This plugin does not post them.

The channel still needs a matching subscription. A hook with ` + "`JobEvents`" + ` and no ` + "`jobs`" + ` subscription produces no card.

` + "`/gitlab subscriptions help`" + ` describes the channel side. ` + "`/gitlab notify help`" + ` is the CI variable command. ` + "`/gitlab subscriptions examples notify`" + ` is the CI post setup.
`)
}

func notifyHelpText() string {
	return strings.TrimSpace(`
###### Notify variables

` + "`/gitlab notify add owner/repo`" + ` publishes ` + "`MATTERMOST_URL`" + ` and ` + "`MATTERMOST_NOTIFY_TOKEN`" + ` on that GitLab project or group. It does not create a GitLab hook. You need Maintainer or Owner on that project or group. A system admin turns the feature on with Enable Notify Posts. It is off until then. Direct messages and group messages cannot subscribe to notify.

Both variables are limited to protected branches and tags. ` + "`all-branches`" + ` publishes them for every branch, including feature branches.

` + "```" + `
/gitlab notify add owner/repo
/gitlab notify add top-level-group all-branches
` + "```" + `

A group path is inherited by projects and subgroups unless inheritance is turned off. Posts that use the group token go to channels subscribed to the group. They do not go to a channel subscribed only to a child project. Run ` + "`notify add`" + ` on that project when its own channel should receive the report. A project path writes that project only, and those variables override the group ones. Running the command again replaces the token. The previous token stops working.

` + "`MATTERMOST_NOTIFY_TOKEN`" + ` is a notify token for that path. It is not the Webhook Secret. A request that includes ` + "`X-Gitlab-Event`" + ` is rejected when it carries this token. The job posts to ` + "`MATTERMOST_URL`" + ` with ` + "`X-Gitlab-Token`" + ` set to the notify token and with no ` + "`X-Gitlab-Event`" + ` header.

The channel still needs a subscription that includes ` + "`notify`" + `. Saving the notify messages requires Reporter or higher on that project or group. A channel member who is a Guest or a Planner, or who can see a public project without Reporter, cannot change what the bot posts. Skip the job when ` + "`MATTERMOST_NOTIFY_TOKEN`" + ` is empty.

GitLab event cards are a separate command. ` + "`/gitlab webhook add owner/repo PipelineEvents`" + ` creates the hook and does not publish these variables.
`)
}
