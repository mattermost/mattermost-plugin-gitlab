# Admin guide

This guide covers installing and configuring the GitLab plugin on a self-hosted Mattermost server. It assumes you can sign in as a system admin and that you have a GitLab instance you can reach from the Mattermost server.

What you need:

- Mattermost 12.0.0 or later
- A GitLab instance, self-managed or gitlab.com
- Permission to register an OAuth application in GitLab
- Outbound reachability from Mattermost to GitLab (HTTPS)

## 1. Install the plugin

1. Download the plugin bundle (`com.github.manland.mattermost-plugin-gitlab-<version>.tar.gz`) from the [GitHub releases page](https://github.com/mattermost/mattermost-plugin-gitlab/releases).
2. Open **System Console > Plugins > Plugin Management**.
3. Upload the bundle and select **Enable**.

Mattermost shows the GitLab plugin in the Plugins list. Its settings page is **System Console > Plugins > GitLab**.

![System Console plugin settings for the GitLab plugin](images/gitlab-plugin/admin-system-console-plugin-settings.png)

## 2. Register an OAuth application in GitLab

Each user connects with their own GitLab account through OAuth. The GitLab side needs one OAuth application that points at your Mattermost server.

> **Warning (migrating from a legacy setup to a different GitLab host):** On a legacy installation with an empty instance store, submitting the first instance in `/gitlab setup oauth` immediately sets it as the default before asking. If the new host differs from the previous GitLab URL, have existing users run `/gitlab disconnect` first (so retained tokens are not sent to the new host), and remove old-host project/group webhooks or rotate the **Webhook Secret** and reconfigure hooks on the new host (subscriptions match by project path only, so old-host hooks sharing the secret can still deliver into subscribed channels).

The easiest path is the setup wizard. A system admin runs this in any channel or in the GitLab bot direct message:

```text
/gitlab setup oauth
```

The wizard walks through these steps:

1. Open `<your-gitlab-url>/-/profile/applications`.
2. Create an application with these values:
   - **Name:** `Mattermost GitLab Plugin - <your company name>`
   - **Redirect URI:** `<your-mattermost-url>/plugins/com.github.manland.mattermost-plugin-gitlab/oauth/complete`
   - **Scopes:** `api` and `read_user`
   - Clear **Expire access tokens**
3. Save the application and copy the **Application ID** and **Secret**.
4. Enter the instance name, Application ID, and Secret in the wizard dialog.

The Redirect URI must be your Mattermost **Site URL** plus `/plugins/com.github.manland.mattermost-plugin-gitlab/oauth/complete`, matching the scheme and host exactly. A mismatch makes GitLab reject the connect request, so users never reach the Mattermost confirmation page.

![Setup wizard step for the GitLab OAuth application](images/gitlab-plugin/admin-setup-oauth-wizard.png)

## 3. Plugin settings

Open **System Console > Plugins > GitLab**. These settings apply to the whole server.

The `/gitlab setup` wizard saves the GitLab URL and OAuth credentials in the plugin's instance store, not in the System Console fields below. When a default instance exists in the instance store, the plugin uses its stored OAuth credentials instead of the legacy System Console fields, so editing the System Console OAuth fields after wizard setup does not update the active credentials. However, the plugin still uses the System Console **GitLab URL** for some links (such as pipeline notifications), so keep it matching your active GitLab URL.

| Setting | Default | What it does |
|---|---|---|
| GitLab URL | `https://gitlab.com` | Base URL of your GitLab instance (for example `https://gitlab.example.com`). Used as the legacy default when no instance is in the store, and still used for some notification links (such as pipeline notifications) even when a default instance exists. |
| GitLab OAuth Client ID | empty | Legacy Application ID when no default instance is configured in the instance store. |
| GitLab OAuth Client Secret | empty | Legacy Secret when no default instance is configured in the instance store. |
| Webhook Secret | generated | The token GitLab sends with every hook delivery. `/gitlab webhook add` uses it by default. |
| At Rest Encryption Key | generated | Encrypts the stored GitLab access tokens. |
| GitLab Group | empty | Locks the plugin to one GitLab group. Leave empty to allow any group or project the user can see. |
| Enable Private Repositories | off | Allows subscriptions and deliveries for private projects. Off refuses them. |
| Enable Notify Posts | off | Turns on CI notify posts. See the [CI notify guide](ci-notify.md). |
| Enable Child Pipelines Notification | on | Posts updates for child pipelines when a pipeline subscription exists in a channel. |
| Enable Code Previews | Enable for public projects | Controls whether permalinks to GitLab files expand into a preview. Options: public projects only, public and private projects, or disabled. The second option can post confidential code into public channels. Only `gitlab.com` permalinks expand; self-managed GitLab URLs do not. |

Treat the Webhook Secret and the Encryption Key as credentials. Changing the Encryption Key starts token re-encryption and keeps the previous key as a fallback, so users whose tokens migrate do not need to reconnect. Users only need to reconnect if migration fails for their token.

## 4. Choose the instance and check the connection

`/gitlab instance list` shows every GitLab instance installed on the server (names and URLs). Change the default with `/gitlab instance set-default`.

> **Warning:** Switching the default instance changes the shared GitLab client for every user on the server, while existing users keep their stored tokens from the previous instance—subsequent requests can send an old instance's token to the new host. Before switching, coordinate with your team to have connected users run `/gitlab disconnect`, and remove each old-host project and group webhook (or rotate the **Webhook Secret** and reconfigure hooks on the new host). Disconnecting users alone does not delete webhooks or channel subscriptions, and subscriptions match by project path only.

```text
/gitlab instance list
/gitlab instance set-default <instance name>
```

![Output of the instance list command](images/gitlab-plugin/admin-instance-list.png)

Test the setup with your own account. Run `/gitlab connect` and complete the GitLab sign-in in the popup. Then run `/gitlab me`. The reply shows the GitLab account you connected.

## 5. Optional: lock the plugin to one group

Set **GitLab Group** to the group path, for example `my-company`. Users then subscribe only to projects and subgroups inside that group. Use this when the plugin should serve one organization on a shared GitLab instance.

## 6. Optional: turn on CI notify posts

CI notify posts let a GitLab job send a saved message to a channel. This feature is off by default because it lets a CI job write to channels.

1. Set **Enable Notify Posts** to on and save.
2. Follow the [CI notify guide](ci-notify.md) for the job setup.

Direct messages and group messages cannot subscribe to notify, whatever this setting says.

## 7. Permissions to know

| Action | Who can do it |
|---|---|
| Run `/gitlab setup` and `/gitlab instance` | System admins |
| Connect a GitLab account | Any Mattermost user |
| Subscribe a channel with `/gitlab subscriptions add` | Any user who can see the project (non-public projects—private or internal—and `confidential_issues` require a role above Guest) |
| Create a GitLab webhook with `/gitlab webhook add` | Maintainer or Owner on the project (Owner on a group) |
| Publish CI variables with `/gitlab notify add` | Maintainer or Owner on the project or group |
| Edit notify, pipeline, deployment, or release message templates | Reporter or higher on the project or group. Public visibility does not change this. |

A user who lacks the Reporter role can still subscribe. The message editor opens only for users with that role.

## Troubleshooting

| Symptom | Likely cause | Fix |
|---|---|---|
| `Resource with such path is not found.` | The path is misspelled, or the user cannot see the project in GitLab. | Check the path with `/gitlab subscriptions add owner/repo` as a user who can open it in GitLab. |
| Connect fails with a redirect error in GitLab | The Redirect URI does not match `<your-mattermost-url>/plugins/com.github.manland.mattermost-plugin-gitlab/oauth/complete`. | Edit the OAuth application in GitLab so the Redirect URI matches the full callback URL exactly. |
| `Maintainer or Owner is required` | The user lacks the role on the project or group. | Ask a Maintainer or Owner to run the command. |
| GitLab hook deliveries fail with "URL is blocked: Requests to the local network are not allowed" | GitLab blocks outbound requests to private addresses by default. | In GitLab, go to **Admin Area > Settings > Network > Outbound requests** and allow requests to the local network from webhooks and integrations. |
| `Notify posts are turned off` | Enable Notify Posts is off. | Turn on the setting in the System Console. |
| A private project is refused | Enable Private Repositories is off. | Turn on the setting, or subscribe to a public project. |

## Next steps

- [Connect a GitLab account](connect-gitlab.md) to share the user steps with your team.
- [Subscribe channels to GitLab](subscriptions.md) to start posting project activity.
- [Create GitLab webhooks](webhooks.md) when you want events pushed from GitLab.
