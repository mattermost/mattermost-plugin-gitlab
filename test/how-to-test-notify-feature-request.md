# How to test the notify feature

Remove this file after the test team finishes. It is a temporary test plan, not product documentation. `docs/ci-notify.md` and the `/gitlab` help commands stay.

Notify is a CI job posting its own message to a Mattermost channel. It is a different path from a GitLab pipeline, job, merge request, or issue card.

Turn on **Enable Notify Posts** in the GitLab plugin settings before any of the steps below. It is off by default. A direct message or a group message cannot subscribe to notify. The command refuses that subscription, and a job still cannot post into one that already exists.

Use a Mattermost user who has connected GitLab with `/gitlab connect`. Subscribing does not require a team admin or a system admin. Creating the hook and the CI variables requires GitLab Maintainer or Owner on that project or group. Saving a notify, pipeline, deployment, or release template requires GitLab Reporter or higher on that project or group. Channel membership is not enough. A public project does not waive the role. Guest and Planner are not enough. Access inherited from a parent group counts. If the person who runs `subscriptions add` is below Reporter, the subscription is still saved and the editor does not open.

The plugin webhook URL is:

```text
https://<mattermost-host>/plugins/com.github.manland.mattermost-plugin-gitlab/webhook
```

In-product help:

```text
/gitlab subscriptions help
/gitlab subscriptions examples notify
/gitlab webhook help
```

`docs/ci-notify.md` is the longer write-up. The example title in the product is `Coverage Report`. A title the job sends has to match a saved title exactly, including capitals.

## Two requests, two tokens

| Request | Header | Token | What gets posted |
|---|---|---|---|
| Notify | no `X-Gitlab-Event` | `MATTERMOST_NOTIFY_TOKEN` from the project or group, or the System Console Webhook Secret on a local curl | One saved notify template, or the raw `text` when `message` is omitted |
| Pipeline, job, issue, merge request | `X-Gitlab-Event` set to the GitLab event name | System Console Webhook Secret only | The stock card for that event |

The notify token rejects a body that includes `X-Gitlab-Event`. The response is `401` and `Not authorized`. Do not send `Authorization: Bearer`. The plugin ignores it.

## Setup

1. Connect: `/gitlab connect`.
2. Publish the variables with the notify command. This does not create a GitLab hook.

```text
/gitlab notify add owner/repo
```

The reply says no GitLab hook was created, then names `MATTERMOST_URL` and `MATTERMOST_NOTIFY_TOKEN`. `MATTERMOST_URL` is the full plugin webhook URL. The job posts to that value and does not append the plugin path again. `MATTERMOST_NOTIFY_TOKEN` is a notify token for `owner/repo`. A group path writes group variables, and child projects inherit them unless inheritance is turned off. A group token posts to channels subscribed to the group. It does not post into a channel subscribed only to a child project. A project path writes project variables only, and those override the group variables.

`notify add` with no extra word marks both variables protected. Jobs on unprotected branches cannot see them. `notify add owner/repo all-branches` publishes them for every branch. A hook, when the test wants event cards, is `/gitlab webhook add owner/repo` with the event names.

3. In the channel that should receive the post:

```text
/gitlab subscriptions add owner/repo notify
```

`owner/repo` is the GitLab path, the same string as `CI_PROJECT_PATH`. The command opens the notify editor when that user has Reporter or higher. Save a row titled `Coverage Report`:

```text
### Coverage {{coverage}}
**Package**: {{package}}
```

Leave **Default** as `{{text}}` unless the test is specifically about changing it. The GitLab bot joins the channel. Posts are from that bot.

`subscriptions add` replaces the feature list. A later add that leaves `notify` out deletes the saved titles. To keep pipeline cards and notify, one command has to contain both:

```text
/gitlab subscriptions add owner/repo notify,pipeline
```

## Local notify curl

Run this from a machine that can open the Mattermost URL. Read the variables from GitLab. Do not print the token.

```bash
PROJECT="owner/repo"
ENCODED="owner%2Frepo"

MATTERMOST_URL="$(glab api "projects/${ENCODED}/variables/MATTERMOST_URL" | jq -r .value)"
MATTERMOST_NOTIFY_TOKEN="$(glab api "projects/${ENCODED}/variables/MATTERMOST_NOTIFY_TOKEN" | jq -r .value)"

printf '%s\n' 'server/notify.go:87.4%' 'server/command.go:81.0%' 'total: 84.2%' > coverage.txt

jq -n \
  --rawfile attachment_text coverage.txt \
  --arg project "${PROJECT}" \
  --arg coverage "84.2%" \
  --arg package "server" \
  '{project:$project, message:"Coverage Report", values:{coverage:$coverage, package:$package, attachment_text:$attachment_text}}' \
  > /tmp/notify-coverage.json

curl -sS -D - -o /tmp/notify-body.txt -X POST \
  -H "X-Gitlab-Token: ${MATTERMOST_NOTIFY_TOKEN}" \
  -H "Content-Type: application/json" \
  --data-binary @/tmp/notify-coverage.json \
  "${MATTERMOST_URL}"
echo
echo "body: $(cat /tmp/notify-body.txt)"
```

A self-signed Mattermost certificate needs `-k` on this laptop curl. Leave `-k` out of the GitLab job. The job needs a certificate the runner trusts.

Expected:

- HTTP `200` and body `{"ok":true}`.
- The channel shows the heading `Coverage 84.2%`, the line `Package: server`, and the three lines from `coverage.txt` under that heading.
- The percent sign is in the value `84.2%`. The template does not add one. Sending `84.2` posts `Coverage 84.2`.
- Omitting `attachment_text` posts only the heading and the package line. The file is not part of the template.

Rebuild `MM_POST_DATA` or the JSON file after editing `coverage.txt`. An old JSON file still has the old file text.

## Cases

### Title and body

| Send | Expect |
|---|---|
| `message` is `Coverage Report`, with `coverage` and `package` | Only that saved row. Default is not also posted. |
| `message` is `Default`, `values.text` set | The Default template, which starts as `{{text}}`. |
| `message` omitted, `text` set, `project` still a string | The text is posted as sent. No template is applied. |
| `message` is a title that was not saved | `400`, body `no notify message named "..."`. Nothing new in the channel. |
| `project` missing or empty | `400`, body `project is required`. |
| `project` is a different path than the subscription | `404`, body `no notify subscription for that project`. A token scoped to `group` accepts `group/proj`. A token scoped to `group/proj` rejects `group/other`. |
| Token empty, wrong, or the notify token plus `X-Gitlab-Event` | `401`, body `Not authorized`. |
| 41 notify posts for one project inside the same minute | The 41st is `429`, body `Too many requests`. It is not queued. Hook events do not increment this counter. One HTTP request that fans out to several channels counts as one. |

`@channel`, `@here`, and `@all` are rejected. Placeholders are `{{lowercase_name}}`. A key the body does not send is blank.

### Pipeline card, same project

This is not the notify post. Header `X-Gitlab-Event: Pipeline Hook`. Token is the System Console Webhook Secret. `status` has to be `running`, `success`, or `failed`. `pending` is accepted and the channel stays quiet.

The channel subscription needs `pipeline`. The hook needs `PipelineEvents`. Naming `PipelineEvents` leaves certificate checking off. `*` turns certificate checking on and listens for every event, and it is still one hook.

```text
/gitlab notify add owner/repo
/gitlab webhook add owner/repo PipelineEvents
/gitlab subscriptions add owner/repo notify,pipeline
```

A successful local pipeline curl posts one stock sentence, for example `Pipeline by root success for ...`, plus a `View Pipeline` link. The link uses the `id` in the JSON. It is not the notify template.

`webhook add` does not publish the CI variables. `notify add` does not create the hook. Run both commands when the test needs the stock card and the job report.

## GitLab project that trusts the certificate

Use this when GitLab can open `https://<mattermost-host>` and the runner's trust store accepts that certificate. Do not add `-k` to the job. A local curl, with or without `-k`, does not prove this path.

Two checks are separate:

- The hook check is GitLab calling Mattermost. `*` and `SSLverification` turn that check on. `*noSSL` and a named event alone leave it off.
- The job check is the runner calling Mattermost. The hook's SSL setting does not change the job. The job trusts the certificate only when `curl` succeeds without `-k`.

A gitlab.com shared runner trusts public CAs. It does not trust a private CA, and it cannot reach a Mattermost host that is closed to GitLab. For a private CA or a private address, register a project runner on a machine that already trusts the certificate and can open port 443. Tag the jobs with that runner.

### Hook with certificate checking on

Publish the variables, then create one pipeline hook with certificate checking on:

```text
/gitlab notify add owner/repo
/gitlab webhook add owner/repo PipelineEvents,SSLverification
/gitlab subscriptions add owner/repo notify,pipeline
```

`*` is the same certificate check for every event, still one hook, and it still does not publish the variables:

```text
/gitlab webhook add owner/repo *
```

Each `webhook add` creates another hook. Remove older hooks for this test so one pipeline does not post the same card twice. In GitLab, the hook's SSL verification checkbox is on.

Confirm GitLab can complete TLS before running the job. `HOOK_ID` is the id from `/gitlab webhook list owner/repo` or from the project hook list.

```bash
glab api --method POST "projects/owner%2Frepo/hooks/HOOK_ID/test/pipeline_events"
```

GitLab accepts that call when the connection and the certificate check succeed. `execution expired` means GitLab never opened the address. An SSL error means GitLab does not trust the certificate, so this is the wrong project for this section. The sample payload may not match the subscription, so the channel can stay quiet on this call. The pipeline below is the post that has to appear.

### Job

Commit this `.gitlab-ci.yml` on the branch under test. `cover` writes `coverage.txt`. `notify-coverage` reads that artifact and posts it. There is no `-k`.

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
  rules:
    - if: $MATTERMOST_NOTIFY_TOKEN
  before_script:
    - apk add --no-cache curl jq
  script:
    - |
      code="$(curl --silent --show-error -o /tmp/preflight.txt -w "%{http_code}" -X POST -H "Content-Type: application/json" -d '{}' "${MATTERMOST_URL}")"
      test "${code}" = "401"
      COVERAGE="$(awk '/^total:/ {print $NF}' coverage.txt)"
      MM_POST_DATA="$(jq -n --rawfile attachment_text coverage.txt --arg project "$CI_PROJECT_PATH" --arg coverage "$COVERAGE" --arg package server '{project:$project,message:"Coverage Report",icon_emoji:":bar_chart:",values:{coverage:$coverage,package:$package,attachment_text:$attachment_text}}')"
      code="$(curl --silent --show-error -o /tmp/notify-body.txt -w "%{http_code}" -X POST -H "X-Gitlab-Token: ${MATTERMOST_NOTIFY_TOKEN}" -H "Content-Type: application/json" -d "${MM_POST_DATA}" "${MATTERMOST_URL}")"
      echo "notify http:${code}"
      cat /tmp/notify-body.txt
      test "${code}" = "200"
```

The first `curl` has no token. `401` with no certificate error means the runner reached Mattermost and trusted the certificate. `curl: (60)` means the runner does not trust it. A timeout means the runner cannot open the host. Stop there. The second `curl` is the notify post.

Push the branch, or run a pipeline on it. The job log has to show `200` and `{"ok":true}`. The channel then has both of these, from the same pipeline:

- The Coverage Report card from the job: heading `Coverage 84.2%` or whatever `total:` printed, the package line, and the file under the heading. The author is the GitLab bot.
- The stock pipeline card from the hook, once for each pipeline status the plugin posts (`running`, `success`, or `failed`). That card is not the Coverage Report template.

`CI_PROJECT_PATH` has to equal the subscribed path. `message` has to equal the saved title. An empty `MATTERMOST_NOTIFY_TOKEN` skips `notify-coverage` because of the rule, and the pipeline can still be green. That is what an unprotected branch does when the variables were published with `notify add`. `notify add owner/repo all-branches` makes the token visible on every branch.

## Cleanup notes

- Deleting the Mattermost post does not change the subscription or the hook.
- Running `webhook add` again creates another hook. GitLab will deliver an event once per matching hook, so the channel can show duplicate cards.
- `webhook list owner/repo` shows the hooks. Remove extras in GitLab when a test should have one delivery.
- Re-running `notify add` replaces the notify token and does not create a hook. `webhook add` is what creates another hook.
