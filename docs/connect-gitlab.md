# Connect your GitLab account

Connecting links your Mattermost user to your GitLab user. The plugin uses that link to read projects you can see, show your to-do list, and reply to commands as you. Each person connects their own account. Nobody can connect for someone else.

Your administrator must have set up the plugin first. If `/gitlab connect` says the plugin is not configured, ask a system admin to follow the [admin guide](admin-guide.md).

## Connect

1. In any channel, run:

   ```text
   /gitlab connect
   ```

2. The plugin replies with a link that only you can see. Select it.
3. Sign in to GitLab if you are not already, then select **Authorize**.
4. GitLab sends you back to Mattermost. The plugin confirms the connection.

![Ephemeral reply with the link to connect a GitLab account](images/gitlab-plugin/user-connect-link.png)

`/gitlab connect` always connects to the server's default GitLab instance. If your server has more than one instance, a system admin must switch the default with `/gitlab instance set-default <instance name>`.

> **Warning:** Switching the default instance changes the shared GitLab client for every user on the server, while existing users keep their stored tokens from the previous instance—subsequent requests can send an old instance's token to the new host. Admins should coordinate the switch, and connected users must run `/gitlab disconnect` before running `/gitlab connect` again (otherwise `/gitlab connect` reports that you are already connected).

## Check the connection

Run this command to see which GitLab account the plugin uses for you:

```text
/gitlab me
```

The reply shows your GitLab username and your name on that account. If it shows a different account than you expect, run `/gitlab disconnect` and connect again while signed in to the right GitLab account.

![Output of the me command for a connected account](images/gitlab-plugin/user-me-connected.png)

## Your to-do list

```text
/gitlab todo
```

The reply lists your GitLab to-dos, issues assigned to you, merge requests assigned to you, and merge requests waiting for your review.

![Output of the todo command](images/gitlab-plugin/user-todo-command.png)

The GitLab buttons in the sidebar show the same counts, so you can see what needs you without running a command.

## Notifications and reminders

Two personal settings control what the GitLab bot sends you:

| Setting | Values | What it controls |
|---|---|---|
| `notifications` | `on` or `off` | Direct messages from the GitLab bot when someone mentions you, requests your review, comments on your issue or merge request, or assigns you work. |
| `reminders` | `on` or `off` | A summary of your open GitLab work the first time you sign in each day. |

Change either one with:

```text
/gitlab settings notifications off
/gitlab settings reminders on
```

## Disconnect

```text
/gitlab disconnect
```

After you disconnect, `/gitlab todo`, `/gitlab me`, and the sidebar counts stop working for your account until you connect again.

## Troubleshooting

| Symptom | Likely cause | Fix |
|---|---|---|
| The `/gitlab connect` link returns an error from GitLab | The OAuth application in GitLab is missing or has the wrong Redirect URI. | Ask an admin to check the [OAuth setup](admin-guide.md#2-register-an-oauth-application-in-gitlab). |
| `/gitlab todo` shows the wrong work | The plugin is using a different GitLab account than you expect. | Run `/gitlab me`, then run `/gitlab disconnect` and connect again with the right account. |

## Next steps

- [Subscribe a channel to GitLab activity](subscriptions.md).
- [Create GitLab webhooks](webhooks.md) if you maintain the project and want events delivered.
