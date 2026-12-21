# Subscribe a channel to GitLab

A channel subscription decides what a channel sees from a GitLab project or group. Run the subscribe command in the channel that should receive the posts. Each channel keeps its own list.

A subscription only controls the channel side. A GitLab project or group also needs a webhook for most events. See [GitLab webhooks](webhooks.md).

## Add a subscription

```text
/gitlab subscriptions add owner/repo merges,issues,pipeline
/gitlab subscriptions add my-group jobs,merges
```

- `owner/repo` is a project. `owner` alone is a group. For GitLab webhook events, a group subscription covers projects directly in that group (for example `platform/repo`), not nested subgroups (`platform/subgroup/repo`), so subscribe to each subgroup or project you need. For CI notify posts, routing follows the token's scope instead: a project-scoped notify token posts only to subscriptions for that project (not its parent group), while a group-scoped token can post to the group subscription even from a nested project.
- The features are a comma-separated list. With no list, the plugin uses `merges,issues,tag`.
- The GitLab bot joins the channel so it can post.
- The command replaces the whole feature list for that path. To keep a feature, include it again.

![Reply after subscribing a channel to a project](images/gitlab-plugin/subscriptions-add-response.png)

Changing the list drops anything you leave out. For example, `/gitlab subscriptions add owner/repo jobs` removes `merges`, `issues`, and `tag` from that path, and it removes any notify messages saved for it.

## Features

| Feature | Posts |
|---|---|
| `issues` | New and closed issues. |
| `confidential_issues` | New and closed confidential issues. |
| `issue_comments` | New issue comments. |
| `issue_assigns` | Issue assignment and unassignment. |
| `merges` | New and closed merge requests. Use this name, not `merge_request`. |
| `merge_request_comments` | New merge request comments. |
| `merge_request_assigns` | Merge request assignment and unassignment. |
| `pull_reviews` | Accepted, but posts no channel card. Review requests and approvals are sent as direct messages. |
| `pushes` | Pushes. |
| `tag` | Tag creation. |
| `pipeline` | Pipeline runs. Child pipelines follow the Enable Child Pipelines Notification setting. |
| `jobs` | CI job status cards. The card layout is fixed. |
| `deployments` | Deployment status updates. |
| `releases` | Published releases. |
| `label:"<name>"` | Items with that label. Add `merges` or `issues` to the same list. |
| `notify` | A CI job posts its own saved message. See the [CI notify guide](ci-notify.md). |
| `*` | Every feature above except `label:"<name>"` (includes `notify` when **Enable Notify Posts** is on). Replacing a label-filtered subscription with `*` removes its label filters; list the features and `label:"<name>"` explicitly to keep them. |

`*` and any list that contains `notify` open the notify message editor when **Enable Notify Posts** is on and you have Reporter or higher access on the project or group (users with lower access can still save the subscription when they have permission for the requested features, though the editor does not open—for example, a Guest on a public project cannot subscribe with `*` because `*` includes `confidential_issues`). When **Enable Notify Posts** is off, `*` omits `notify` and does not open the editor; if it replaces an existing `notify` subscription, the plugin also clears its saved messages and, if that was the last `notify` subscription for the path, revokes that path's notify token (re-adding `notify` does not restore the token or saved messages—a Maintainer or Owner must run `/gitlab notify add owner/repo` again, repeating `all-branches` if the variables were published for every branch, and recreate any custom saved messages in the editor; see the [CI notify guide](ci-notify.md)). Direct messages and group messages cannot subscribe to `notify`.

Run `/gitlab subscriptions help` for the same list inside Mattermost. Add `notify` to see the CI post setup.

![Output of the subscriptions help command](images/gitlab-plugin/subscriptions-help.png)

## Review and remove subscriptions

List the subscriptions in the current channel:

```text
/gitlab subscriptions list
```

![Output of the subscriptions list command](images/gitlab-plugin/subscriptions-list.png)

Remove a path from the channel:

```text
/gitlab subscriptions delete owner/repo
```

Deleting a `notify` subscription (or replacing it without `notify`) clears its saved messages and, if it was the last `notify` subscription for that path, revokes that path's notify token. Re-adding `notify` restores only the subscription: CI jobs continue to receive `401` until a Maintainer or Owner runs `/gitlab notify add owner/repo` again to publish a new token (repeat `all-branches` if the variables were originally published for every branch, because omitting it makes them protected-only), and jobs targeting a custom message title receive `400` until someone recreates those saved messages in the notify message editor (see the [CI notify guide](ci-notify.md)).

## Edit notify messages

Each `notify` subscription can hold several titled messages. Open the editor with:

```text
/gitlab subscriptions message owner/repo notify
```

The same command also opens the editor for `pipeline`, `deployments`, and `releases`, so you can change the wording of those posts. You need Reporter or higher on the project or group to save changes. Users below Reporter can still subscribe, but the editor does not open for them.

## Examples

Use these as starting points.

```text
# Engineering channel: merge requests and pipeline runs (running, passed, and failed)
/gitlab subscriptions add platform/api merges,pipeline

# Release channel: releases and deployment updates for the whole group
/gitlab subscriptions add platform releases,deployments

# Notify posts from CI jobs, plus job status cards
/gitlab subscriptions add platform/api jobs,notify
```

Run `/gitlab subscriptions examples` for more copy-paste setups. Run `/gitlab subscriptions examples notify` for the CI post setup.

## Troubleshooting

| Symptom | Likely cause | Fix |
|---|---|---|
| `Resource with such path is not found.` | The path is wrong, or the user you subscribe as cannot see the project. | Check the path in GitLab. Private projects need access above Guest. |
| Nothing posts after subscribing | The GitLab project has no matching webhook, or the feature is not in the list. | Check `/gitlab subscriptions list` and `/gitlab webhook list owner/repo`. |
| A feature you added is missing | The last `subscriptions add` replaced the list. | Run `add` again with every feature you want. |
| The notify editor does not open | The user has Guest or Planner access, or the list has no `notify`. | Ask a Reporter or higher to edit the messages, or add `notify` to the list. |
| `notify` is refused in a direct message | Direct and group messages cannot subscribe to `notify`. | Subscribe from a public or private channel. |

## Next steps

- [Create GitLab webhooks](webhooks.md) so events reach the channel.
- [Set up CI notify posts](ci-notify.md) for jobs that post their own messages.
