# CI notify posts

A notify post is a message a GitLab CI job sends to a Mattermost channel. The job POSTs a small JSON body to the plugin. The plugin fills a saved template and posts it as the GitLab bot.

Notify is different from GitLab hooks. A hook sends GitLab's own event cards, such as a pipeline card. A notify post sends the message your job writes, under a title you saved in the channel. No GitLab hook is created for notify.

Notify is off by default. A system admin turns on **Enable Notify Posts** in the System Console first. Direct messages and group messages cannot subscribe to notify.

## How the pieces fit

| Piece | Set up with | Stored in |
|---|---|---|
| Notify variables | `/gitlab notify add` | GitLab CI/CD variables on the project or group |
| Channel subscription | `/gitlab subscriptions add owner/repo notify` | The channel |
| Saved messages | The notify message editor | The channel subscription |
| The job | `.gitlab-ci.yml` | Your repository |

## One-time setup

### 1. Connect your GitLab account

Run `/gitlab connect` in Mattermost. See [Connect your GitLab account](connect-gitlab.md).

### 2. Publish the CI variables

A Maintainer or Owner on the project runs:

```text
/gitlab notify add owner/repo
```

The command writes two CI/CD variables on that project:

- `MATTERMOST_URL`: the full plugin webhook URL.
- `MATTERMOST_NOTIFY_TOKEN`: a token for that project path. It is not the Webhook Secret.

The variables are limited to protected branches and tags by default. Add `all-branches` to publish them for every branch:

```text
/gitlab notify add owner/repo all-branches
```

Publishing does not create a GitLab hook. Running `notify add` again replaces the token, and the old token stops working.

![Reply after publishing notify variables](images/gitlab-plugin/notify-add-confirmation.png)

Publish on a group to share one token across its projects. Projects and subgroups inherit the group variables unless inheritance is off. A project's own variables override the group's. Posts from a group token go to channels subscribed to the group, not to a channel subscribed only to one child project. Run `notify add` on the child project when its own channel should receive the post.

### 3. Subscribe the channel and open the editor

In the channel that should receive the posts, check `/gitlab subscriptions list` first and include every existing feature you want to keep (`subscriptions add` replaces the whole feature list):

```text
/gitlab subscriptions add owner/repo notify
```

For a project token, use the GitLab project path (`CI_PROJECT_PATH`). If a child project inherits a group token, subscribe the channel to the **group** path instead — subscribing only to the child project's `CI_PROJECT_PATH` will not receive posts from a group token (the plugin returns `404` if no channel is subscribed to the group). A path that does not exist on your GitLab instance fails with `Resource with such path is not found.`

The message editor opens when you have Reporter or higher on the project or group. Users with less access still subscribe, but the editor stays closed. A public project does not change that rule.

![The notify message editor with the help panel collapsed](images/gitlab-plugin/notify-message-editor.png)

### 4. Add a saved message

In the editor, select **+ Add message** and fill in:

- **Title:** the name a job uses to choose this message. Titles match exactly, including capitals. Use something like `Coverage Report`.
- **Message:** the Mattermost markdown to post. Use `{{name}}` placeholders where the job will supply values.

![A saved message with a title and placeholders](images/gitlab-plugin/notify-message-editor-custom-title.png)

Select **Save**. Reopen the editor later with:

```text
/gitlab subscriptions message owner/repo notify
```

Confirm the saved titles with:

```text
/gitlab subscriptions list
```

## Message rules

| Rule | Detail |
|---|---|
| Placeholders | `{{lowercase_name}}`. Letters, digits, and underscores. Any name works. |
| Missing values | A placeholder the job does not send is replaced with an empty string. |
| Attachment | `values.attachment_text` renders as an attachment under the heading, unless the request also includes explicit `attachments` (in which case `values.attachment_text` is ignored). |
| Title match | Exact, including capitals. |
| Default | `Default` posts `values.text`. The Default template is `{{text}}`. |
| Limits | 10 messages per channel. Titles are unique, at most 80 characters. |
| Blocked words | `@channel`, `@here`, and `@all` cannot appear in a title or message. |

## The job

### Variables

The job reads two CI/CD variables:

| Variable | Masked | Value |
|---|---|---|
| `MATTERMOST_URL` | No | The plugin webhook URL. Masked variables cannot contain `/`, so this one is unmasked. |
| `MATTERMOST_NOTIFY_TOKEN` | Yes | The token that `notify add` published. |

The webhook URL has this form:

```text
https://<mattermost-host>/plugins/com.github.manland.mattermost-plugin-gitlab/webhook
```

### Request

The job sends JSON with `curl`:

```bash
curl --fail --silent --show-error \
  -X POST \
  -H "X-Gitlab-Token: ${MATTERMOST_NOTIFY_TOKEN}" \
  -H "Content-Type: application/json" \
  -d "${MM_POST_DATA}" \
  "${MATTERMOST_URL}"
```

Follow these rules for the request:

- Send the token in `X-Gitlab-Token`.
- Do not send `X-Gitlab-Event`. That header marks a GitLab hook payload, and the plugin rejects a notify token that arrives with it.
- Do not send `Authorization: Bearer`. The plugin ignores bearer tokens.
- Keep the body under 256 KB.
- Post no more than 40 bodies per minute per project token, or 40 bodies per minute shared across all child projects using the same group token.

### Body

The body is a JSON object. `project` is required: for a project token it matches the subscribed project path; for a group token it can be the child project path (`CI_PROJECT_PATH`) while the plugin routes the post to channels subscribed to the token's group.

```json
{
  "project": "owner/repo",
  "message": "Test Report",
  "icon_emoji": ":white_check_mark:",
  "values": {
    "passed": "42",
    "failed": "0",
    "ref": "main",
    "job_name": "unit-test",
    "attachment_text": "All checks passed."
  }
}
```

| Field | Meaning |
|---|---|
| `project` | The GitLab path, `CI_PROJECT_PATH`. |
| `message` | The title of a saved message. Leave it out to post the raw `text` and `attachments`. |
| `text` | The body for `Default`, or the post text when `message` is omitted. |
| `values` | One entry for each `{{key}}` in the saved message. |
| `icon_emoji` | An emoji name like `:bar_chart:`. It is a top-level field, not a placeholder. |
| `attachments` | Attachments posted as sent when `message` is omitted. |

## Example pipeline

This pipeline runs tests, saves a report file, and posts a Test Report from a second job.

```yaml
unit-test:
  image: golang:1.22
  script:
    - go test ./... -json > test-output.json
  after_script:
    # Put failures first, cap size, then neutralize mentions at word boundaries so truncation cannot expose a mention and expansion stays under 16,000 characters.
    - |
      { grep '"Action":"fail"' test-output.json || true; grep '"Action":"pass"' test-output.json | tail -n 50 || true; } \
        | head -c 9000 \
        | perl -pe 's/(?<!\w)@(all|channel|here)(?!\w)/[at]$1/gi' > test-summary.txt
  artifacts:
    when: always
    paths: [test-output.json, test-summary.txt]

notify-tests:
  rules:
    - if: '$MATTERMOST_NOTIFY_TOKEN && $MATTERMOST_URL'
      when: always
  needs:
    - job: unit-test
      artifacts: true
  image: alpine:3.20
  before_script:
    - apk add --no-cache curl jq perl
  script:
    # These counts include package-level lines. Use your test runner's summary for exact numbers.
    - PASSED="$(grep -c '"Action":"pass"' test-output.json || true)"
    - FAILED="$(grep -c '"Action":"fail"' test-output.json || true)"
    # Branch and job names reach the post unfiltered, so neutralize mentions in them too.
    - REF="$(printf '%s' "$CI_COMMIT_REF_NAME" | perl -pe 's/(?<!\w)@(all|channel|here)(?!\w)/[at]$1/gi')"
    - JOB="$(printf '%s' "$CI_JOB_NAME" | perl -pe 's/(?<!\w)@(all|channel|here)(?!\w)/[at]$1/gi')"
    - |
      MM_POST_DATA="$(jq -n \
        --rawfile attachment_text test-summary.txt \
        --arg project "$CI_PROJECT_PATH" \
        --arg passed "$PASSED" \
        --arg failed "$FAILED" \
        --arg ref "$REF" \
        --arg job_name "$JOB" \
        '{project:$project, message:"Test Report", values:{passed:$passed, failed:$failed, ref:$ref, job_name:$job_name, attachment_text:$attachment_text}}')"
      curl --fail --silent --show-error -X POST \
        -H "X-Gitlab-Token: $MATTERMOST_NOTIFY_TOKEN" \
        -H "Content-Type: application/json" \
        -d "$MM_POST_DATA" \
        "$MATTERMOST_URL"
```

The saved message this job uses:

```text
Title: Test Report
Message:
### Tests {{passed}} passed, {{failed}} failed
**Ref**: {{ref}}
**Job**: {{job_name}}
```

![A Test Report post in a channel](images/gitlab-plugin/notify-channel-post.png)

## Default post with no saved message

Omit `message` when the job chooses the wording. No saved message is read, and the plugin posts `text` and `attachments` as sent. Use this for a one-off post. Use a saved message when many jobs should share one heading.

## HTTP responses

| Status | Body | Cause |
|---|---|---|
| 200 | `{"ok":true}` | Posted as the GitLab bot. |
| 400 | `project is required` | `project` is empty. Export `CI_PROJECT_PATH` before building the body. |
| 400 | `invalid notify body` | The body is empty or not a JSON object. A failing `jq` leaves `MM_POST_DATA` empty. |
| 400 | `no notify message named "..."` | The title is not saved on the subscription. Check `/gitlab subscriptions list`. |
| 401 | `Not authorized` | The token is missing or wrong, the variable is empty, or a notify token arrived with `X-Gitlab-Event`. |
| 403 | `Notify posts are turned off` | Enable Notify Posts is off in the System Console. |
| 403 | `Not authorized` | The project is outside the group the plugin is locked to. |
| 404 | `no notify subscription for that project` | No channel is subscribed to that path with `notify`. |
| 404 | `Not authorized` | The project is private and private repositories are off, or no subscriber can still see it. |
| 413 | `Bad request body` | The body is over 256 KB. |
| 429 | `Too many requests` | The project token (or group token shared across child projects) already sent 40 bodies in the current minute. |

`--fail` hides the response body and prints only `curl: (22)`. Remove `--fail` once while you test, so the response text prints.

## Troubleshooting

| Symptom | Likely cause | Fix |
|---|---|---|
| The job gets `401` with an empty variable | `notify add` never ran on this project, or the variable is scoped to a different branch. | Run `notify add` for the branch, or add `all-branches`. |
| The job posts nothing and gets `404` | Either `no notify subscription for that project` (no channel subscribes to `notify` for that path or group) or `Not authorized` (the project is private and **Enable Private Repositories** is off, or the subscription creator lacks access above Guest). | Check the response body first (remove `--fail` once while testing). For `Not authorized`, verify **Enable Private Repositories** is on and that the subscription creator has a role above Guest on the project—or on the subscribed group when using a group token (a Guest can see a private project or group, but the notify handler still rejects the subscription). For `no notify subscription for that project`, check `/gitlab subscriptions list` and run `/gitlab subscriptions add owner/repo <existing-features>,notify` (or the group path for a group token) so existing features are kept. |
| The post uses the wrong wording | The `message` title does not match the saved title. | Compare the title with `/gitlab subscriptions list`. Titles match exactly. |
| `400 no notify message named` after a rename | The subscription still has the old title. | Open the editor with `/gitlab subscriptions message owner/repo notify` and save the new title. |

## Next steps

- [Subscribe a channel to GitLab](subscriptions.md) to add the feature set this channel also needs.
- [Admin guide](admin-guide.md) covers turning Enable Notify Posts on and the Reporter role rule.
