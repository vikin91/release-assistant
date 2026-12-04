# ACS release assistant

Release Assistant is a local browser app that shows what’s ready and what
needs attention as you prepare an ACS patch release. It reads GitHub, Quay,
and Konflux, monitors one release at a time, and starts in read-only mode.

## What you can do

1. **Track release PRs.** See which component and ACS backports are waiting on checks or merges.
2. **Verify component releases and pins.** Check tags against their release branches and compare the selected versions with the ACS branch. With writes enabled, review and create a pinning PR while component images are building.
3. **Check the release candidate.** See commits that landed after the latest RC and verify its checks and images. Review Konflux vulnerability findings and copy a CVE summary.
4. **Triage failed checks in one queue.** Review eligible Konflux, GitHub Actions, and Prow retries and see what blocks them. Copy manual retry commands or enable posting for Konflux retry comments.

The screenshots show a sample release.

![ACS release candidate dashboard showing missing images and their build status](screenshots/release-candidate.png)

<details>
<summary>See the Retest Queue and vulnerability review</summary>

![Retest Queue showing an eligible Konflux retry and why Send is disabled in read-only mode](screenshots/retest-queue.png)

![Vulnerability review showing a finding that meets the hold criteria and a copyable CVE summary](screenshots/vulnerability-review.png)

</details>

## Quick start

Read-only access to GitHub and Quay is sufficient to start the assistant
and monitor a release. To let the assistant post retry comments, enable
writes and use a GitHub credential with permission to comment on the
target PR or commit. [Retry comments](#retry-comments)

For Konflux, log in to the build cluster. You can do this before or after
starting the assistant. GitHub and Quay can run without a Konflux login.

```sh
oc login https://api.stone-prd-rh01.pg1f.p1.openshiftapps.com --token='YOUR_OPENSHIFT_TOKEN'

# or

oc login --web https://api.stone-prd-rh01.pg1f.p1.openshiftapps.com:6443/
```

From the repository root, replace the credential placeholders and start
the assistant.

```sh
GH_TOKEN='YOUR_GITHUB_TOKEN' QUAY_USERNAME='YOUR_QUAY_USERNAME' QUAY_PASSWORD='YOUR_QUAY_PASSWORD' \
  go run -buildvcs=true ./cmd/release-assistant --version 5.0.1 --branch release-5.0
```

Open the [local assistant](http://127.0.0.1:8080). [Setup details](#setup-details)

## Setup details

Have the GitHub CLI (`gh`) and OpenShift CLI (`oc`) available in the
terminal you’ll use to start the assistant. Restart it after changing GitHub
or Quay credentials.

1. **Set up Go.** Install Go 1.26.0 or later. Go downloads the
   `github.com/vikin91/konflux-retest` version pinned in [go.mod](go.mod).

2. **Authenticate to GitHub.** If you use the GitHub CLI for credentials,
   check whether you’re signed in and log in if needed.

   ```sh
   gh auth status --hostname github.com || gh auth login --hostname github.com
   ```

   If you supply a token through the environment, export it as `GH_TOKEN`
   or `GITHUB_TOKEN`. The assistant checks `GH_TOKEN` first, then
   `GITHUB_TOKEN`, then the saved `gh` login. A fine-grained token needs
   access to the monitored repositories and read access to contents, pull
   requests, checks, and commit statuses. **Actions: read** adds workflow
   run and trigger information to RC validation. Reading required checks
   from branch protection also needs **Administration: read**.

3. **Set Quay credentials for private images.** Load a read-only username
   and password or robot token into `QUAY_USERNAME` and `QUAY_PASSWORD`,
   then export both.

   ```sh
   export QUAY_USERNAME QUAY_PASSWORD
   ```

   If both are unset or empty, the assistant uses
   `QUAY_RHACS_ENG_RO_USERNAME` and `QUAY_RHACS_ENG_RO_PASSWORD`.
   Public Quay images can be checked anonymously.

4. **Log in to Konflux.** In the OpenShift console for the cluster that runs
   your builds, choose **Copy login command** and run the provided `oc login`
   command. Check the active server.

   ```sh
   oc whoami --show-server
   ```

   Your account needs read access to the relevant namespace’s PipelineRuns
   or their Tekton Results records. The assistant reads the active `oc` login
   at startup. If Konflux shows **Sign-in required**, run `oc login` in a
   separate terminal using the same kubeconfig. The next health check picks
   up and verifies the new login automatically. Build status updates on its
   regular polling schedule.

   The assistant allows lookups for GitHub App ID `296509` in `rh-acs-tenant`
   on `api.stone-prd-rh01.pg1f.p1.openshiftapps.com` by default. To replace
   the default, pass `--allow-konflux-lookup APP_ID,API_HOST,NAMESPACE` once
   for each approved lookup.

   Use the hostname from the API URL printed by `oc`. The namespace is the
   segment after `/ns/` in the Konflux build URL.

   Get the App ID from GitHub. Replace `CHECK_RUN_ID` with the numeric ID of
   a Konflux check run and use the repository that owns the check.

   ```sh
   gh api 'repos/stackrox/fact/check-runs/CHECK_RUN_ID' \
     --jq '.app | {id, slug, owner: .owner.login}'
   ```

   Verify the app slug and owner before using the returned numeric ID in
   the flag. A `lookup denied by caller policy` message in **Activity and
   errors** names the repository and check-run ID.

## Release configuration

You can also run `go run -buildvcs=true ./cmd/release-assistant` and fill in
**Configure release** in the browser. Enter the ACS patch version and target branch,
then each component’s repository and major.minor release stream. The form
derives the component branch as `release-<stream>`. Use a CLI branch flag
for an override. Saving valid configuration starts discovery.

### Component defaults

The CLI uses the following defaults when you pass `--version`. The default repositories are `stackrox/fact`, `stackrox/collector`, and, where applicable, `stackrox/scanner`. Component flags override these defaults. If you enter or change the version in the browser, enter the component streams yourself.

| ACS stream | Fact | Collector | Scanner V2 |
| --- | --- | --- | --- |
| 4.10 | 0.2 | 3.24 | 2.39 |
| 4.11 | 0.3 | 3.25 | 2.40 |
| 5.0 | 0.4 | 3.26 | Omitted |
| 5.1 and later 5.x | Starts at 0.5 and increases by one per ACS minor | Starts at 3.27 and increases by one per ACS minor | Omitted |

Use a final patch version in ACS 4.10 or later 4.x, or ACS 5.x. For a later 4.x stream outside the table, supply component streams explicitly. Scanner V2 is required for ACS 4.x.

This example supplies all component streams explicitly for ACS 4.11.1. The CLI derives the component branches from those streams.

```sh
go run -buildvcs=true ./cmd/release-assistant \
  --version 4.11.1 --branch release-4.11 \
  --fact-stream 0.3 --collector-stream 3.25 --scanner-stream 2.40
```

Run `go run ./cmd/release-assistant --help` for repository and branch overrides and monitoring and retry settings. Use a different `--port` and a separate `--state-file` if you run independent instances. Each process manages its own permissions and retry limits.

## Konflux verification

The assistant uses PipelineRun annotations to verify the repository, commit, check-run ID, and PR number or full tag ref. This matters when a branch build and a tag build share a commit. On `stone-prd-rh01`, it checks KubeArchive for the PipelineRun when the live API returns `404`. The header pill shows observed pipeline admission. If reads fail, **Log** shows which endpoint failed or paused and when the assistant can check again. For recent pipeline creation failures, follow the GitHub check link in **Konflux diagnostics**.

## Work through a release

You can switch tabs at any time. Monitoring continues in the background, including after you close the browser or reach readiness.

1. **Component PRs.** Review open PRs targeting the configured component branches. Mark PRs as **Included** to monitor their CI checks and retest eligible jobs. Review and merge them in GitHub. You can start before any component tags exist. If an included PR closes without merging, it stays visible for a decision.
2. **Component releases.** Use each component's release guide to cut a tag, or select an existing tag. The assistant checks that the tag is a final version in the configured stream and belongs to the component release branch. The current ACS release branch pins fill untouched choices after tag verification. Explicit choices and clears take precedence.
3. **ACS PRs.** Review backports and version-file changes through the same PR list. **ACS pinning details** compares the selected tags with `FACT_VERSION` and `COLLECTOR_VERSION` at the verified ACS branch head. For ACS 4.x, it also compares `SCANNER_VERSION`. Pinning is **Complete** when every required pin matches.
4. **Create pinning PR.** Select **Find existing pinning PR** to look for open PRs that change the release branch’s version files. Review each match in GitHub or copy its manual update command once the selected tags are verified. Run it in a shell with `cdrox` configured to open a clean StackRox checkout. The command checks the reviewed commit before editing the version files. To open a new PR, review the proposed version-file changes or copy the manual creation command. With `--enable-writes`, click **Create pinning PR** when all tags and current pins are verified and at least one version differs. You can create the PR while images are building. CI may need a rerun once they are available.
5. **ACS RCs.** See the highest-numbered StackRox RC tag on the release branch, commits added after it, and links to their merged PRs. If no RC tag exists, open the linked release workflow. The assistant checks builds and images as soon as GitHub verifies the candidate tag and its commit. **RC validation** shows failed, canceled, and running checks, including GitHub Actions and Conforma. Open GitHub for the full check list or to rerun Actions.

PR choices apply immediately, and an empty selection is valid. **Excluded** keeps a PR visible and stops detailed monitoring and retries. **Ignore & hide** also removes it from the normal list. **Allow automatic retry comments** grants automatic posting permission for the current PR head.

The assistant opens on Home. Select **Add release** there to create a placeholder and open its **Settings**. Saving a valid configuration from unbound Settings creates a new release. Select **Activate release** on Home or in the release header to start monitoring it. Each ACS major.minor stream can have one tracked release. To start the next patch in that stream, change the patch version in Settings. The tab and branch settings carry forward, and the new patch has its own choices.

Home keeps the active release polling. Top tabs and Home items open a release without changing which one is active. Inactive releases keep their last observations and polling schedule in memory. Home shows which release is active. To remove a profile and its saved choices, open **Remove** on Home and confirm.

The assistant saves profiles, the active selection, PR choices, and explicit component tag selections in `./state.json`. The adjacent `state.observations.json` saves the latest dashboard results by profile, including one verified result from **Find existing pinning PR**. After restart, the normal ACS PR refresh restores that result when the PR is still open on the same release branch and at the same head. On restart only the last active release starts polling. Browse another profile to see its saved results and verification times. Saved results provide display history. Bringing a profile up to date and checking retry eligibility still require live reads. Older profiles and choice-only files still supply saved choices. The assistant ignores obsolete pinning PR fields. Use `--state-file /path/to/name.json` to save choices in `name.json` and results in `name.observations.json`.

Release preparation requires that the included PRs have merged into their configured branches, the chosen component tags cover the included component changes, the component CI and Konflux images are available, and the actual ACS branch pins match. Readiness is advisory. Candidate images are outputs of the RC build.

The image views distinguish **Available**, **Not found**, and **Unable to check**. A successful build check and a published image are separate observations. Registry errors or missing output references leave availability unknown. See [Image naming patterns](internal/images/patterns.md).

## Retry comments

Review and copy proposed comments in Read-only mode. Start with `--enable-writes` to let Release Assistant post retry comments using your configured GitHub credentials. Startup with writes enabled defaults to Interactive mode.

1. In Interactive mode, select **Send** to approve one comment or **Send all** to approve every eligible comment visible in the Retest Queue, including when you filter the list. The assistant sends the approved comments concurrently and verifies each one before posting.
2. For automatic posting, clear **Confirm each retry comment** under **GitHub writes** in **Settings** and select **Save write settings**. Then select **Allow automatic retry comments** on each PR or tag you want the assistant to retry. Use **Require the label for PR comments** to require the label in either mode.

The retry library decides which Konflux jobs are eligible. PR retries use `/konflux-retest <job>`. Tag retries use `/retest <job> tag:<tag>` on the resolved commit. GitHub required-check settings inform the status display. Marking a Conforma advisory as reviewed only records your review for the session.

Posted comments end with the Release Assistant version or short Git SHA.
Without either, the footer says `dev version`. When you launch with `go run`,
use `-buildvcs=true` to embed the version information.

A PR head or target branch change revokes its automatic posting grant. The `no-release-assistant` label blocks posting and clears the automatic grant. Tag grants bind the repository, tag name, and commit. Clearing or switching a tag selection revokes the old grant. A request already in progress may complete.

Before sending, the assistant rechecks the target, current permission, eligible run, and exact comment. The default cooldown is one minute for the same target, commit, and exact comment text. After ten distinct consecutive unsuccessful eligible runs for a job, the cooldown for repeating its comment increases to one hour. Repeated polls do not increase the failure count. An uncertain delivery also starts the cooldown for that comment.

On the **ACS PRs** tab, **Checks of Included PRs** groups Konflux retry comments, GitHub Actions rerun commands, and failed Prow checks by PR. For Prow, the panel identifies which checks to rerun and links to the PR and failed builds. On the other workflow tabs, **Manual CI retries** shows GitHub Actions job links and copyable `gh api` commands for monitored targets. These options are available in read-only mode.

### Retest Queue

Eligible ACS RC retries stay in the Retest Queue when branch pins are unverified
or differ from the selected versions. In both Interactive and automatic mode,
the assistant rechecks the required version files at the current ACS release
branch head before posting an RC retry.

The queue groups retries for included PRs and selected tags in this order.

1. ACS tags. The queue shows the current release candidate.
2. ACS PRs against the release branch.
3. Component tags. Each selected tag stays in the queue while it has pending retries.
4. Component PRs against their release branches.

Within each category, groups sort by repository name, then by PR number in
ascending order. New items go to the end of their group. **Skip** moves the
item to the end of its own group and keeps its numeric queue ID. Search by ID,
PR, repository, tag, job, or command to narrow the list without changing the
order. Use **Copy** for manual Actions and Prow retries.

The **Queue log** records the time, queue ID, target, and outcome of each
decision. When GitHub confirms a comment, its item leaves the queue. Queue IDs
and decisions are available for the current assistant process.

## Standalone CI retry CLI

Use the standalone [CI Retest](https://github.com/vikin91/ci-retest) project to check GitHub Actions jobs and OpenShift CI presubmits independently of the dashboard. This checkout also provides a `ci-retest` command that runs the same CLI version as the dashboard uses. Use the standalone `konflux-retest` command for Konflux builds. Both commands accept the same target lists and GitHub credentials.

The CLI and dashboard use the PR base branch’s classic protection and active rulesets to identify merge-required checks. For Actions, they follow direct and transitive `needs` at the PR workflow revision, including local reusable workflows. The report offers a failed job after its prerequisites pass. If a prerequisite fails, the report offers that job when it is ready. Independent jobs can appear together.

The [CI retry dependency rules](https://github.com/vikin91/ci-retest/blob/main/retry_dependency_rules.go) record the audited trees for StackRox, Collector, FACT, and Scanner. Edit `retryDependencies` when a required job consumes another workflow’s output. The image wait checks the jobs that publish its images. GitHub’s current branch rules identify required checks. For workflow revisions with a matching fingerprint in `retryWorkflowTrees`, the planner uses the recorded edges. For other revisions, it reads the edges from the workflow YAML. The report shows an error when it cannot read those rules or files. Dependencies inside external reusable workflows are outside prerequisite discovery.

Pass `--optional` to include configured standalone jobs outside the merge dependency trees. Tags have no PR merge requirements, so their manual Actions retries require `--optional`.

The CLI and dashboard share hardcoded [retry ownership and optional-job lists](https://github.com/vikin91/ci-retest/blob/main/ci_retest_config.go). To classify an unknown check, patch that file and add a regression case. Verify the repository, the reporting provider, and the caller workflow path and job name from the Actions run. For Prow, verify the context in the repository’s OpenShift CI presubmit configuration. Use a whole-workflow rule only when every job has the same retry owner.

The CI check skips deny-listed jobs, including collector and FACT’s `Test Konflux builds` workflows. An allow-listed failure gets a command only after the usual target, revision, and job checks pass. Unlisted failures in the merge scope appear as **Unknown check — patch ci-retest to classify it**.

```sh
go run ./cmd/ci-retest --repo stackrox --prs 24136 24135
go run ./cmd/ci-retest --optional --repo stackrox --tags 4.11.8-rc.0,5.0.0-rc.0
```

Open an offered Actions job link and select the job rerun control on GitHub. For Prow, post the printed comment on the linked PR. It contains one configured `/test <job>` line per verified failed presubmit. Prow evaluates the PR when it processes the comment. The CLI performs only reads. Each target gets a separate report, including warnings when the run, tag trigger or current attempt cannot be verified. Run `go run ./cmd/ci-retest --help` for authentication and input details.

## Monitoring and logs

The server listens on loopback. At the bottom of **Settings**, use **Refresh intervals** to set the time in minutes between reads for each type of release data. Select **Save refresh intervals** to apply your changes. Each component uses its own tag selection to choose the active schedule. The first read starts as soon as its target is available. During the first five minutes, failed reads can retry early. After a successful read, the assistant waits for the configured interval. Changing an interval updates the running schedule. Browser refresh runs separately and preserves open panels and unsaved form input.

| Data | Before component tag selection | After component tag selection | ACS |
|---|---:|---:|---:|
| PRs | 5 min | 15 min | 5 min |
| PR checks | 5 min | 30 min | 5 min |
| Tag verification | 10 min for saved or pinned tags | 10 min for the selected tag | 10 min for ACS tags |
| Tag checks | — | 10 min | 5 min |

On **Component releases**, choose a saved tag to verify it on the release branch and select it in one step. Use **Fetch tag names** to look for new versions in one component’s stream and **Load tag details and check branch** to check the fetched choices together. **Maximum tag choices** bounds the number of alternatives checked. Verification can use substantial GitHub API quota. Saved names and verification results are available after restart.

The **ACS** section also controls Konflux build reads for all tracked targets (5 minutes) and Quay release image reads (10 minutes). These intervals apply to the current session. At startup, `-discover` can override the initial PR and tag discovery intervals. `-poll` can override the initial check, build, and image intervals. Failed reads can leave the last results visible while current evidence remains unverified.

The **Component images** table shows CI, Konflux, and public Quay images. Component image polls read the current manifest digest. Image age comes from the current image configuration, and the details show when a different digest was first detected for the same tag. Public image checks are informational.

In **Settings** under **Concurrent GitHub reads**, **First 5 minutes** accepts 1–5 and defaults to 3. The five-minute window starts when the first configured release begins monitoring. **After 5 minutes** accepts 1–3 and defaults to 1 for the rest of the session. Select **Save read limits** to update how the assistant admits queued reads. The hourly read budget and GitHub rate-limit backoff apply throughout.

**Log** shows the latest 1,000 events and refreshes every two seconds. The terminal prints timestamped activity to stdout, including discovery, check status changes, retry decisions, and Konflux read pauses and recovery. Redirect stdout if you need to retain the log.

Pass `-v` to show Debug messages in the terminal and the dashboard **Log** tab. Debug messages are hidden by default. With this flag, each outbound API request produces one line with the originating release (or `[app]`), the system, HTTP method, and resource path. The assistant omits query strings. For Quay storage redirects, it logs the original resource with a `(redirect)` suffix. For `ci-retest`, pass `-v` before the target list to send these lines to stderr.

```sh
grep -F 'Calling API:' assistant.log
grep -F 'Debug: [5.0.1] Calling API: GitHub GET /repos/stackrox/stackrox/pulls/23956' assistant.log
```

Tag verification reuses metadata keyed by exact commit SHAs in memory. It revalidates branch and tag refs with conditional requests when GitHub provides validators.

Choices, grants, approvals, counters, and recent activity live in memory. Reloading the browser preserves the session. Restarting clears it, restores **Confirm each retry comment**, and rediscovers release work already completed in external systems.

## Develop and validate

Run the checks from the repository root. The default test suite uses fixtures for external services and fake writers for comments. Use golangci-lint v2 built for Go 1.26 or later.

```sh
go test ./...
go test -race ./...
go vet ./...
go build ./cmd/release-assistant
golangci-lint run ./...
node --test internal/web/app_js_test.js
```

The Go binary embeds the compiled Tailwind stylesheet. After editing the UI
styles or adding Tailwind classes to a template, regenerate it from the
repository root. Node.js and npm are needed only for this build step.

```sh
npm --prefix internal/web ci
npm --prefix internal/web run build:css
```

For a manual browser check, start the local fixture server.

```sh
ACS_BROWSER_FIXTURE=1 go test ./internal/integration -run '^TestBrowserFixture$' -count=1 -v
```

Set `ACS_BROWSER_PROFILES=1` to exercise the release manager with an empty temporary state file. To test restarts, also set `ACS_BROWSER_STATE_FILE` to a disposable state file and reuse that path for the next run. Set `ACS_BROWSER_ENABLE_WRITES=1` to exercise pinning PR creation and retry posting with fake writers.

Open [fixture controls](http://127.0.0.1:18088/fixture), then **Open assistant**. Advance through the fixture observations as you exercise the UI. Select **Finish browser validation** in the fixture controls to stop the test. The fixture records comments and pinning PR creations in memory.

Use this command to smoke-test live GitHub and Quay reads with your credentials.

```sh
ACS_LIVE_READ_SMOKE=1 go test ./internal/integration -run '^TestLiveReadAdapters$' -count=1 -v
```

The live test reads the ACS 4.10 release branch by default. Set `ACS_LIVE_SOURCE_SHA` to check the version files at a known immutable ACS 4.10 revision. Registry access failures may appear as partial observations. The test has no comment writer.

See [Application design](design.md) for architecture and invariants and [Image naming patterns](internal/images/patterns.md) for the catalog and upstream sources.
