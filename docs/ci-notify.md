# CI notify posts

`notify` is a channel subscription. A pipeline job writes the message and POSTs it to the plugin webhook. The plugin fills one saved template and posts it in Mattermost.

The feature stays off until a system admin turns on **Enable Notify Posts** in the GitLab plugin settings. Direct messages and group messages cannot subscribe to it.

GitLab's own job hook is a different feature, `jobs`. That hook posts one fixed status card. A notify request posts one message: the title named in the JSON.

The post is written as the GitLab bot. Mattermost rejects that post unless the bot is in the channel, so `subscriptions add` adds the bot to the team and the channel. A notify-only subscription still does not need a GitLab project hook.

In the channel:

```text
/gitlab subscriptions help
/gitlab subscriptions examples notify
/gitlab webhook help
```

`subscriptions help` is the feature list. `examples notify` is the setup and the templates. `notify help` explains how to publish the CI variables. `notify add` publishes them. `webhook help` is the GitLab hook side. `add` still replaces the feature list. `jobs,notify,merges` and `*` both contain `notify`, so both open the editor. The merge request feature is `merges`. `merge_request` is rejected.

## One-time setup

1. Connect your GitLab account with `/gitlab connect`.
2. A Maintainer or Owner publishes the job's variables with `/gitlab notify add`. `MATTERMOST_URL` is the full plugin webhook URL. `MATTERMOST_NOTIFY_TOKEN` is a notify token for that path, not the Webhook Secret. The command does not create a GitLab hook. With no extra word, both variables are limited to protected branches and tags. `all-branches` publishes them for every branch. A GitLab hook, when you want event cards, is a separate `/gitlab webhook add`. Running `notify add` again replaces the token.

```text
/gitlab notify add owner/repo
/gitlab notify add top-level-group all-branches
/gitlab webhook add owner/repo PipelineEvents
```

3. In the channel that should receive the report, subscribe the project and open the editor:

```text
/gitlab subscriptions add owner/repo notify
```

`owner/repo` is the GitLab project path, the same string as `CI_PROJECT_PATH`. `group/proj` fails with `Resource with such path is not found` unless that project exists on the GitLab instance this plugin is connected to.

4. The notify popup opens when the person running the command has Reporter or higher on that GitLab project or group. **Default** stays first and its text stays `{{text}}` until you check **Change the default notify message**. Click **Add message** for each report you want. Save. Below Reporter, the subscription is still saved and the editor does not open. Channel membership is not enough. A public project does not waive the role. Guest and Planner are not enough. Access inherited from a parent group counts.
5. Reopen the editor later with the same role:

```text
/gitlab subscriptions message owner/repo notify
```

6. Confirm the titles:

```text
/gitlab subscriptions list
```

A saved coverage report looks like this:

```text
* `owner/repo` - notify
  notify: on
  notify messages:
  * Default
  * Coverage Report
```

`subscriptions add` replaces the feature list. To keep job cards and notify posts, subscribe with both:

```text
/gitlab subscriptions add owner/repo jobs,notify
```

That command opens the notify popup. Job cards stay the standard status card. The GitLab bot joins the channel because the posts are from the bot. GitLab still needs a project hook (`/gitlab webhook add owner/repo`) for the job cards. The notify curl does not go through that hook delivery. The job calls the webhook URL itself.

`subscriptions add` replaces the whole feature list. `add owner/repo jobs` drops `notify` and deletes the saved notify messages. Include every feature you want to keep.

## Webhook request

The URL is:

```text
https://<mattermost-host>/plugins/com.github.manland.mattermost-plugin-gitlab/webhook
```

Set two CI/CD variables:

| Variable | Masked | Value |
|---|---|---|
| `MATTERMOST_URL` | no | The webhook URL above. Masked variables cannot contain `/`. |
| `MATTERMOST_NOTIFY_TOKEN` | yes | The notify token published by `notify add`. It is not the Webhook Secret. |

The job sends:

```bash
curl --fail --silent --show-error \
  -X POST \
  -H "X-Gitlab-Token: ${MATTERMOST_NOTIFY_TOKEN}" \
  -H "Content-Type: application/json" \
  -d "${MM_POST_DATA}" \
  "${MATTERMOST_URL}"
```

Do not set `X-Gitlab-Event`. That header means the body is a GitLab hook payload. Do not send `Authorization: Bearer`. A bearer token is ignored. A missing token, the wrong token, or the notify token together with `X-Gitlab-Event` returns `401` with the body `Not authorized`.

`project` in the JSON must be the subscribed path. The plugin posts to every channel that has `notify` on for that project.

## How a title is chosen

`message` is the popup title. The match is exact, including capitals.

| `message` | Result |
|---|---|
| `Coverage Report` | Only the Coverage Report template. Default is not posted. |
| `Test Report` | Only the Test Report template. |
| `Default` | The Default template, which prints `values.text`. |
| omitted | No template. `text` and `attachments` are posted as sent. |
| unknown title | `400` and `no notify message named "..."`. Nothing is posted. |

A channel can store 10 notify messages. Each title is one line, at most 80 characters, and unique. Titles and bodies cannot contain `@channel`, `@here`, or `@all`.

Placeholders are `{{key}}` with a lowercase name: letters, digits, and underscores. Any name is allowed. Keys the job does not send are replaced with an empty string. The template has no conditionals.

`attachment_text` inside `values` becomes the attachment under the heading. Leave it out of the template text. `icon_emoji` is a top-level field, `:name:` or empty, and is not a placeholder.

## Templates worth saving

Leave **Default** as:

```text
{{text}}
```

Add one row per report.

### Coverage Report

Save this row. Title `Coverage Report`. Message:

```text
### Coverage {{coverage}}
**Package**: {{package}}
```

The per-file lines are not placeholders. They are the file the job attaches.

With coverage `84.2%`, package `server`, and this `coverage.txt`:

```text
server/notify.go:87.4%
server/command.go:81.0%
total: 84.2%
```

the job sends this body. `message` is the title. The file is `values.attachment_text`, not part of the heading.

```json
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
```

The channel post, from the GitLab bot, is the heading plus that attachment:

```text
### Coverage 84.2%
**Package**: server
server/notify.go:87.4%
server/command.go:81.0%
total: 84.2%
```

The pipeline writes the file in one job and posts it in the next. Do not put `-k` on this curl.

A Maintainer publishes the variables with `/gitlab notify add`. With no extra word, they are limited to protected branches and tags and no hook is created. `all-branches` publishes them for every branch. `/gitlab webhook add group/proj PipelineEvents` creates the pipeline hook and does not publish the variables. Run `notify add` on a group and child projects inherit the variables. A group token posts to channels subscribed to the group. A channel subscribed to one child project needs `notify add` on that project. `MATTERMOST_URL` is the full plugin webhook URL. `MATTERMOST_NOTIFY_TOKEN` is a notify token for that path, not the Webhook Secret. Running `notify add` again replaces the token.

```text
/gitlab notify add group/proj
/gitlab webhook add group/proj PipelineEvents
/gitlab notify add top-level-group all-branches
```

Skip the job when the token is empty. An unprotected branch does not see a protected token.

```yaml
notify-coverage:
  rules:
    - if: $MATTERMOST_NOTIFY_TOKEN
```

```yaml
cover:
  image: golang:1.22
  script:
    - go test ./... -coverprofile=coverage.out
    - go tool cover -func=coverage.out > coverage.txt
  artifacts:
    when: always
    paths:
      - coverage.txt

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
      MM_POST_DATA="$(jq -n \
        --rawfile attachment_text coverage.txt \
        --arg project "${CI_PROJECT_PATH}" \
        --arg coverage "${COVERAGE}" \
        --arg package "server" \
        '{
          project: $project,
          message: "Coverage Report",
          icon_emoji: ":bar_chart:",
          values: {
            coverage: $coverage,
            package: $package,
            attachment_text: $attachment_text
          }
        }')"
      curl --fail --silent --show-error \
        -X POST \
        -H "X-Gitlab-Token: ${MATTERMOST_NOTIFY_TOKEN}" \
        -H "Content-Type: application/json" \
        -d "${MM_POST_DATA}" \
        "${MATTERMOST_URL}"
```

`needs` downloads `coverage.txt` before `notify-coverage` runs. `awk` takes the last field of the `total:` line, which `go tool cover -func` prints as a percent. `CI_PROJECT_PATH` is set by GitLab and must match the subscribed path.

### Test Report

A test job writes a summary file and publishes it as an artifact. The notify job reads that file.

```text
### Tests {{passed}} passed, {{failed}} failed
**Ref**: {{ref}}
**Job**: {{job_name}}
```

```yaml
unit-test:
  script:
    - go test ./... | tee test-summary.txt
  artifacts:
    when: always
    paths:
      - test-summary.txt

notify-tests:
  needs:
    - job: unit-test
      artifacts: true
  image: alpine:3.20
  before_script:
    - apk add --no-cache curl jq
  script:
    - |
      MM_POST_DATA="$(jq -n \
        --rawfile attachment_text test-summary.txt \
        --arg project "${CI_PROJECT_PATH}" \
        --arg ref "${CI_COMMIT_REF_NAME}" \
        --arg job_name "unit-test" \
        --arg passed "$(awk '/^passed:/ {print $2}' test-summary.txt)" \
        --arg failed "$(awk '/^failed:/ {print $2}' test-summary.txt)" \
        '{
          project: $project,
          message: "Test Report",
          icon_emoji: ":x:",
          values: {
            passed: $passed,
            failed: $failed,
            ref: $ref,
            job_name: $job_name,
            attachment_text: $attachment_text
          }
        }')"
      curl --fail --silent --show-error \
        -X POST \
        -H "X-Gitlab-Token: ${MATTERMOST_NOTIFY_TOKEN}" \
        -H "Content-Type: application/json" \
        -d "${MM_POST_DATA}" \
        "${MATTERMOST_URL}"
```

`needs` downloads `test-summary.txt` from `unit-test` before this script runs. `when: always` keeps the artifact after a failed test run, which is when the channel post is useful.

### Image Digest

A build job writes the image name and digest to a file. The notify job sends the short fields in the heading and the whole manifest as the attachment.

```text
### Image {{image}}
**Digest**: {{digest}}
**Pipeline**: {{pipeline_url}}
```

```bash
MM_POST_DATA="$(jq -n \
  --rawfile manifest image-digest.txt \
  --arg project "${CI_PROJECT_PATH}" \
  --arg image "${IMAGE_NAME}" \
  --arg digest "${IMAGE_DIGEST}" \
  --arg pipeline_url "${CI_PIPELINE_URL}" \
  '{
    project: $project,
    message: "Image Digest",
    icon_emoji: ":package:",
    values: {
      image: $image,
      digest: $digest,
      pipeline_url: $pipeline_url,
      attachment_text: $manifest
    }
  }')"
```

`CI_PIPELINE_URL` is set by GitLab. `IMAGE_NAME` and `IMAGE_DIGEST` are whatever the build job exported or wrote into `image-digest.txt`. Parsing a line out of the artifact with `awk` works the same way as the test summary.

## A post that uses no template

Omit `message` when the job should decide the wording and the attachment color. No popup row is read, including Default. `color` may be `good`, `warning`, `danger`, or a hex color.

```bash
MM_POST_DATA="$(jq -n \
  --rawfile log test-summary.txt \
  --arg project "${CI_PROJECT_PATH}" \
  '{
    project: $project,
    text: "### unit-test failed on main",
    icon_emoji: ":red_circle:",
    attachments: [{
      color: "danger",
      title: "test-summary.txt",
      text: $log,
      fields: [
        {title: "Passed", value: "42", short: true},
        {title: "Failed", value: "1", short: true}
      ]
    }]
  }')"
```

Use a saved template when many jobs should share one heading. Use a raw body when one job owns the whole post.

## What the HTTP status means

| Status | Body | Cause |
|---|---|---|
| 200 | `{"ok":true}` | Posted as the GitLab bot. |
| 401 | `Not authorized` | `X-Gitlab-Token` matches neither the Webhook Secret nor a notify token for that project. An empty variable does this. A notify token with `X-Gitlab-Event` set does this too. |
| 400 | `project is required` | `project` was empty. Build `MM_POST_DATA` after exporting `CI_PROJECT_PATH`. |
| 400 | `no notify message named "..."` | That title is not saved on the subscription. Check `/gitlab subscriptions list`. |
| 400 | `invalid notify body` | The body was empty or not the JSON object above. `jq` failing to open the artifact leaves `MM_POST_DATA` empty. |
| 400 | `Unable to handle request` | The server build only accepts GitLab hook payloads. The notify body needs the plugin build that accepts `project` as a string and no `X-Gitlab-Event` header. |
| 404 | `no notify subscription for that project` | No channel is subscribed to that path with `notify`. |
| 429 | `Too many requests` | That project already posted 40 notify bodies in the current minute. GitLab hook events are not part of this count. The next minute starts clean. |

`--fail` hides the response body and prints `curl: (56)`. Drop `--fail` once while you are testing so the sentence above is visible.

## Trying the coverage report from a laptop

`jq --rawfile` opens a path relative to the current directory. Create the file first, export the variables, then build `MM_POST_DATA`, then curl. The shell does not rebuild `MM_POST_DATA` when you export a variable later.

`owner/repo` is the subscribed path (`CI_PROJECT_PATH`). A self-signed Mattermost certificate needs `curl -k` here. Leave `-k` out of the GitLab job.

```bash
export CI_PROJECT_PATH='owner/repo'
export COVERAGE='84.2%'
export PACKAGE='server'
export MATTERMOST_URL='https://<mattermost-host>/plugins/com.github.manland.mattermost-plugin-gitlab/webhook'
export MATTERMOST_NOTIFY_TOKEN='<notify token from the project CI variable, or the Webhook Secret for a local curl>'

printf '%s\n' 'server/notify.go:87.4%' 'server/command.go:81.0%' 'total: 84.2%' > coverage.txt

MM_POST_DATA="$(jq -n \
  --rawfile attachment_text coverage.txt \
  --arg project "${CI_PROJECT_PATH}" \
  --arg coverage "${COVERAGE}" \
  --arg package "${PACKAGE}" \
  '{
    project: $project,
    message: "Coverage Report",
    icon_emoji: ":bar_chart:",
    values: {
      coverage: $coverage,
      package: $package,
      attachment_text: $attachment_text
    }
  }')"

printf '%s\n' "${MM_POST_DATA}"

curl -k -sS \
  -X POST \
  -H "X-Gitlab-Token: ${MATTERMOST_NOTIFY_TOKEN}" \
  -H "Content-Type: application/json" \
  -d "${MM_POST_DATA}" \
  "${MATTERMOST_URL}"
```

`printf` of `MM_POST_DATA` is the body on the wire. A `200` body of `{"ok":true}` means the channel has the heading and the coverage file. The title `Coverage Report` has to be saved on the subscription first.
