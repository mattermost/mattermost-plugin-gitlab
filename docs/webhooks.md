# GitLab webhooks

A GitLab webhook sends events from a project or group to Mattermost. The plugin creates the hook in GitLab for you. A channel then needs a matching subscription before anything appears there. Hook and subscription work as a pair.

| Piece | Where it lives | What it decides |
|---|---|---|
| Webhook | GitLab project or group settings | Which events GitLab sends to the plugin. |
| Subscription | Mattermost channel | Which of those events the channel shows. |

Webhooks do not publish CI notify variables. Use `/gitlab notify add` for that. See the [CI notify guide](ci-notify.md).

## Requirements

- Maintainer or Owner on the project. Group hooks need Owner.
- The project or group is visible to you in GitLab.

## Create a hook

```text
/gitlab webhook add owner/repo
```

With no options, the hook listens for every event below and verifies the Mattermost certificate. The URL defaults to your plugin webhook URL, and the token defaults to the **Webhook Secret** from the System Console.

To choose events, list them after the path (include `SSLverification` so GitLab verifies the Mattermost certificate):

```text
/gitlab webhook add owner/repo MergeRequestsEvents,PipelineEvents,PushEvents,SSLverification
```

Each `webhook add` creates another hook. It does not change a hook that already exists, so check first:

```text
/gitlab webhook list owner/repo
```

![Output of the webhook add command](images/gitlab-plugin/webhook-add-response.png)

## Options

| Option | Delivers | Subscription feature to enable |
|---|---|---|
| `*` (or no option) | Every event below, with SSL verification on | Any |
| `*noSSL` | Every event, with SSL verification off | Any |
| `SSLverification` | Turns certificate checks on when you list events yourself | n/a |
| `PushEvents` | Pushes | `pushes` |
| `TagPushEvents` | Tag creation | `tag` |
| `IssuesEvents` | Issues | `issues` |
| `ConfidentialIssuesEvents` | Confidential issues | `confidential_issues` |
| `Comments` | Issue and merge request comments | `issue_comments`, `merge_request_comments` |
| `ConfidentialComments` | Internal notes | `confidential_issues`, as well as the comment feature |
| `MergeRequestsEvents` | Merge requests, including assignments | `merges` |
| `JobEvents` | CI job status | `jobs` |
| `PipelineEvents` | Pipelines | `pipeline` |
| `DeploymentEvents` | Deployments | `deployments` |
| `ReleaseEvents` | Releases | `releases` |
| `WikiPageEvents` | Wiki pages | The plugin does not post wiki events. |

Use `*noSSL` only when GitLab cannot verify your Mattermost certificate, for example with a private certificate authority. With verification off, GitLab sends events without checking the certificate, so anything that answers the URL receives them.

## Custom URL and token

Pass a URL and a token as the last two arguments only when the default is wrong, for example behind a different hostname:

```text
/gitlab webhook add owner/repo * https://mattermost.example.com/plugins/com.github.manland.mattermost-plugin-gitlab/webhook <token>
```

The token must match what the plugin expects. Leave the default unless you have a reason to change it.

## Group webhooks

GitLab group hooks need Owner on the group. Use the group path in the command:

```text
/gitlab webhook add my-group PipelineEvents,IssuesEvents,SSLverification
```

A group hook covers projects in that group. A channel subscribed to `my-group` already receives events for projects directly in that group. You can still add a project subscription in the same channel when a project needs different features (for example, `issues` on the group and `pipeline` on one project) or for nested subgroups. Overlapping subscriptions deduplicate identical messages per channel, though different saved templates can still produce separate posts.

## Check and remove hooks

List the hooks on a path:

```text
/gitlab webhook list owner/repo
```

Remove a hook in GitLab under **Settings > Webhooks** for the project or group. The plugin does not delete hooks.

## Troubleshooting

| Symptom | Likely cause | Fix |
|---|---|---|
| The hook exists but no card appears | The channel has no subscription for that event's feature. | Check `/gitlab subscriptions list` first, then run `/gitlab subscriptions add owner/repo <existing-features>,<feature>` so you keep existing features (omitting `notify` clears saved messages and can revoke the last notify credential). |
| GitLab's recent deliveries for the hook show a failed SSL check | GitLab does not trust your Mattermost certificate. | Install a certificate GitLab trusts. Use `*noSSL` only as a last resort. |
| GitLab's recent deliveries show "URL is blocked: Requests to the local network are not allowed" | GitLab blocks outbound requests to private addresses. | Allow local network requests for webhooks in **Admin Area > Settings > Network > Outbound requests**. |
| Duplicate posts | More than one hook sends the same event. | Run `/gitlab webhook list owner/repo` and delete the extra hooks in GitLab. |
| The command fails with a role error | Your role on the project or group is too low. | Ask a Maintainer, or an Owner for a group, to create the hook. |

## Next steps

- [Subscribe the channel](subscriptions.md) to the features you want.
- [Set up CI notify posts](ci-notify.md) if a CI job should post its own message.
