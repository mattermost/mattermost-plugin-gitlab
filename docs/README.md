# GitLab plugin documentation

Pick the guide that matches your job.

| Guide | Read it if you |
|---|---|
| [Admin guide](admin-guide.md) | Install the plugin, register the GitLab OAuth application, and set server-wide options. |
| [Connect your GitLab account](connect-gitlab.md) | Want to link your own GitLab account and use `/gitlab todo`, `/gitlab me`, and the sidebar. |
| [Subscribe a channel to GitLab](subscriptions.md) | Want a channel to show merge requests, issues, pipelines, releases, or other project activity. |
| [GitLab webhooks](webhooks.md) | Maintain a project or group and need GitLab to send events to Mattermost. |
| [CI notify posts](ci-notify.md) | Want a CI job to post its own saved message to a channel. |

## Screenshots

The screenshots in these guides live in [`images/gitlab-plugin/`](images/gitlab-plugin/). Each file name says what the image shows, so you can reuse one in another document.

## Commands at a glance

```text
/gitlab connect                          Link your GitLab account
/gitlab me                               Show the connected GitLab account
/gitlab todo                             Your GitLab to-dos and assigned work
/gitlab subscriptions add owner/repo     Subscribe this channel to a project or group
/gitlab subscriptions list               Show this channel's subscriptions
/gitlab webhook add owner/repo           Create a GitLab hook for a project or group
/gitlab notify add owner/repo            Publish CI variables for notify posts
/gitlab help                             Show the full command list
```
