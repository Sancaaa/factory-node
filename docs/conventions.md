# Conventions for the app repositories

factory-node does not know your workflows. It starts one by name and finds the run it started again. For that to work, each repository that has buttons follows a few conventions. They are small, and each one has a reason. This file is the whole list; FN4 added the release workflow (below), and FN5 added the security scans (the last section before the troubleshooting table).

## Why there are conventions

1. **GitHub does not say which run a dispatch started.** `POST /repos/{owner}/{repo}/actions/workflows/{file}/dispatches` answers `204 No Content` and nothing else. So factory-node makes a random `request_id` for every press, sends it as a workflow input, and then looks through the workflow's runs for the one whose title holds it. The title of a run is its `run-name:`, which GitHub returns as `display_title`. **Without `request_id` in `run-name:`, the tool cannot find the run** and the press ends as *run not found*. (The run still happened; look for it on GitHub.)
2. **The workflow must accept the input.** GitHub answers `422` to a dispatch with an input the workflow does not declare. `request_id` is sent every time, so every workflow behind a button declares it (as optional, so a person can still start it by hand on GitHub).
3. **Two deploys must not overlap.** The tool does not queue or lock anything (it refuses only a double click of the same button). A `concurrency:` group on the workflow is what keeps two deploys to the same environment from running together.
4. **A deployed image must say what it is.** headnode's Deployments (D-83) shows which commit runs on a machine, read from the image's labels `org.opencontainers.image.revision` and `org.opencontainers.image.version`. The build step sets them.

The tool checks only two words when a button is saved: it reads the workflow file through the Contents API and warns if the text lacks `workflow_dispatch` or `request_id`. It does not parse YAML, and a warning does not stop the button from being saved.

## A complete example: `.github/workflows/deploy.yml`

```yaml
name: Deploy

on:
  workflow_dispatch:
    inputs:
      environment:
        description: Where to deploy
        type: choice
        options:
          - staging
          - production
        required: true
      # Checked against the same pattern as release.yml, in the first step below.
      version:
        description: Version to deploy, such as v1.0.4
        type: string
        required: true
      # Added by factory-node on every press. Optional, so the workflow can still
      # be started by hand from the GitHub page, leaving it empty.
      request_id:
        description: Set by factory-node so it can find this run. Leave empty.
        type: string
        required: false
        default: ""

# The title of the run (display_title in GitHub's API). It carries the request_id,
# which is how factory-node finds the run it started, and the environment and
# version, which is how it knows where each version runs. Keep this exact format:
# see "Deploy runs: run-name:" below.
run-name: deploy ${{ inputs.environment }} ${{ inputs.version }} ${{ inputs.request_id }}

# One deploy at a time per environment. cancel-in-progress: false lets a running
# deploy finish; a newer one waits for it (GitHub keeps only one waiting).
concurrency:
  group: deploy-${{ inputs.environment }}
  cancel-in-progress: false

permissions:
  contents: read
  packages: write # push the image to GHCR with the workflow's own token

jobs:
  deploy:
    runs-on: ubuntu-latest
    env:
      # Through the environment, as in release.yml: a script that holds
      # ${{ inputs.version }} directly would run whatever a hand-typed input contains.
      VERSION: ${{ inputs.version }}
    steps:
      - uses: actions/checkout@v4

      - name: Refuse a version that is not a version
        run: |
          if ! printf '%s' "$VERSION" | grep -Eq '^v?[0-9]+\.[0-9]+\.[0-9]+$'; then
            echo "::error::'$VERSION' is not a version such as v1.0.4"
            exit 1
          fi

      - uses: docker/setup-buildx-action@v3

      - uses: docker/login-action@v3
        with:
          registry: ghcr.io
          username: ${{ github.actor }}
          password: ${{ secrets.GITHUB_TOKEN }}

      # The labels headnode's Deployments reads (D-83). The action sets
      # org.opencontainers.image.revision to the commit by itself; both are
      # written out here so nothing depends on its defaults.
      - id: meta
        uses: docker/metadata-action@v5
        with:
          images: ghcr.io/${{ github.repository }}
          tags: |
            type=raw,value=${{ inputs.environment }}
            type=sha,format=long
          labels: |
            org.opencontainers.image.revision=${{ github.sha }}
            org.opencontainers.image.version=${{ inputs.version }}

      - uses: docker/build-push-action@v6
        with:
          context: .
          push: true
          tags: ${{ steps.meta.outputs.tags }}
          labels: ${{ steps.meta.outputs.labels }}

      # Placeholder: replace it with your real deploy (ssh to the machine and pull
      # the image, call the machine's agent, a Compose or Kubernetes apply...).
      # Inputs reach the script through env:, never as ${{ }} inside run:, so a
      # value cannot become part of the command (OD-29's rule for every workflow).
      - name: Deploy
        env:
          IMAGE: ghcr.io/${{ github.repository }}
          ENVIRONMENT: ${{ inputs.environment }}
        run: echo "Deploying $IMAGE:$ENVIRONMENT ($VERSION) to $ENVIRONMENT"
```

Things to know about this file:

- A workflow can be started by dispatch only if the file exists on the repository's **default branch** (GitHub lists it there), even when the button's ref is another branch. A new workflow file is not dispatchable until it is merged.
- The `environment` input is a `choice`: the button's fixed value must be one of its options, or GitHub answers `422` and the press ends as *failed* with that sentence in History.
- The `run-name:` must contain `${{ inputs.request_id }}`. A deploy's also says the environment and the version, in the exact format of the next section.
- A workflow with a different shape (a test workflow with no `environment`) follows the same three points: `workflow_dispatch`, a `request_id` input, `run-name:` with it.

## Deploy runs: `run-name:`

factory-node shows where each version runs (the "Where it runs" section of the App page, and one line on the card). It has no other source for that than the title of the deploy runs, so the deploy workflow sets it in exactly this format:

```yaml
run-name: deploy ${{ inputs.environment }} ${{ inputs.version }} ${{ inputs.request_id }}
```

What the tool reads from the title, word by word:

1. The first word is `deploy` (in any case): the run is a deploy run.
2. The second word is the environment, such as `staging` or `production`: lower-case letters, digits and dashes, starting with a letter or a digit, up to 32 characters.
3. The third word is the version, such as `v1.0.4` or `1.0.4`: three numbers with dots, and an optional `v`.
4. Whatever follows (the `request_id`) is not read, so a deploy that was not started by a button still counts when its title has the first three words.

For each environment, the tool takes the newest run that **succeeded**. A failed or running deploy does not replace it. Only the last 100 runs of the repository are looked at, so an environment whose last successful deploy is older than that does not show.

Anything else that starts with `deploy` shows as **unknown environment**: the tool never guesses. This includes the old format `Deploy staging <request_id>` (its third word is not a version), an environment written with capitals, and a title with no version. The App page says how many such runs there are, and the commit trail names the step "deploy (unknown environment)".

## The buttons to make in factory-node

On the app's page (**Apps** → the app), as an admin, **Add button**:

| | Deploy staging | Deploy production |
|---|---|---|
| Label | `Deploy staging` | `Deploy production` |
| Workflow file | `deploy.yml` | `deploy.yml` |
| Ref | `main` | `main` |
| Who may press it | operators and admins | admins only |
| Strong confirm | off | **on**: the app's name must be typed |
| Input | `environment`, fixed value `staging` | `environment`, fixed value `production` |
| Input | `version`, asked when pressed, pattern `v?[0-9]+\.[0-9]+\.[0-9]+` | the same |

A button may also ask for a value when it is pressed (a release version, say): make the input *asked when pressed* and give it a pattern such as `v?[0-9]+\.[0-9]+\.[0-9]+`. The whole value must match it, and the server checks that again; an operator never types a ref or an input the admin did not allow.

After saving, the tool shows the warnings of the check above, if any. Then press it: the confirm dialog shows the exact call (`POST /repos/owner/repo/actions/workflows/deploy.yml/dispatches` and its JSON body, with `request_id` made by the server), the card shows the run as it is queued, running and finished, and History links the press to the run.

## A release workflow for an Android app: `.github/workflows/release.yml`

The **Release** button is not a special kind of button: it is an ordinary button on a workflow that takes a `version` input. The workflow does all the work on GitHub: it builds, signs with the keystore from the repository's Secrets, and attaches the APK to a new GitHub Release. factory-node then lists that release, and a viewer downloads the file from there.

It follows the same three points as every workflow behind a button (`workflow_dispatch`, a `request_id` input, `run-name:` with it), plus `contents: write` so that `gh release create` may make the release.

```yaml
name: Release

on:
  workflow_dispatch:
    inputs:
      version:
        description: Version to release, such as v1.0.1
        type: string
        required: true
      # Added by factory-node on every press (see the top of this file).
      request_id:
        description: Set by factory-node so it can find this run. Leave empty.
        type: string
        required: false
        default: ""

run-name: Release ${{ inputs.version }} ${{ inputs.request_id }}

# One release at a time. A running one is never cancelled halfway: it would
# leave a tag without its file.
concurrency:
  group: release
  cancel-in-progress: false

permissions:
  contents: write # gh release create makes the tag and the release

jobs:
  release:
    runs-on: ubuntu-latest
    env:
      # The version goes in through the environment, not pasted into the
      # scripts below: a script that holds ${{ inputs.version }} directly would
      # run whatever a hand-typed input contains.
      VERSION: ${{ inputs.version }}
    steps:
      - uses: actions/checkout@v4

      - name: Refuse a version that is not a version, or whose tag exists
        run: |
          if ! printf '%s' "$VERSION" | grep -Eq '^v?[0-9]+\.[0-9]+\.[0-9]+$'; then
            echo "::error::'$VERSION' is not a version such as v1.0.1"
            exit 1
          fi
          if git ls-remote --exit-code --tags origin "refs/tags/$VERSION" >/dev/null; then
            echo "::error::The tag $VERSION already exists. Pick a new version."
            exit 1
          fi

      - uses: actions/setup-java@v4
        with:
          distribution: temurin
          java-version: "17"
          cache: gradle

      # The keystore is kept in GitHub Secrets as base64 text. It is written to
      # a temporary file, only for this run, and removed at the end.
      - name: Decode the keystore
        env:
          KEYSTORE_BASE64: ${{ secrets.ANDROID_KEYSTORE_BASE64 }}
        run: |
          echo "$KEYSTORE_BASE64" | base64 --decode > "$RUNNER_TEMP/release.keystore"
          echo "KEYSTORE_PATH=$RUNNER_TEMP/release.keystore" >> "$GITHUB_ENV"

      - name: Build the signed APK
        env:
          KEYSTORE_PASSWORD: ${{ secrets.ANDROID_KEYSTORE_PASSWORD }}
          KEY_ALIAS: ${{ secrets.ANDROID_KEY_ALIAS }}
          KEY_PASSWORD: ${{ secrets.ANDROID_KEY_PASSWORD }}
        run: ./gradlew assembleRelease

      - name: Create the release with the APK
        env:
          GH_TOKEN: ${{ github.token }}
        run: |
          APK="app-$VERSION.apk"
          cp app/build/outputs/apk/release/app-release.apk "$APK"
          gh release create "$VERSION" "$APK" --title "$VERSION" --generate-notes --target "$GITHUB_SHA"

      - name: Remove the keystore
        if: always()
        run: rm -f "$RUNNER_TEMP/release.keystore"
```

The matching signing setup in `app/build.gradle.kts` reads the keystore from the environment, so no secret is ever written in the repository:

```kotlin
android {
    signingConfigs {
        create("release") {
            // Only set in the release workflow. On your own machine they are
            // missing, a debug build still works, and assembleRelease fails
            // with a clear "storeFile" message instead of signing with nothing.
            System.getenv("KEYSTORE_PATH")?.let { storeFile = file(it) }
            storePassword = System.getenv("KEYSTORE_PASSWORD")
            keyAlias = System.getenv("KEY_ALIAS")
            keyPassword = System.getenv("KEY_PASSWORD")
        }
    }
    buildTypes {
        release {
            signingConfig = signingConfigs.getByName("release")
        }
    }
}
```

Things to know:

- **The keystore and its passwords live only in the repository's GitHub Secrets** (OD-25): `ANDROID_KEYSTORE_BASE64`, `ANDROID_KEYSTORE_PASSWORD`, `ANDROID_KEY_ALIAS`, `ANDROID_KEY_PASSWORD`. factory-node never sees them, and its token cannot read them. Make the first one with `base64 -w0 release.keystore` (on Windows PowerShell: `[Convert]::ToBase64String([IO.File]::ReadAllBytes("release.keystore"))`) and paste the text into *Settings → Secrets and variables → Actions*. Keep the keystore file itself, and a copy of it, somewhere safe: an APK signed with another key cannot update an installed app.
- GitHub itself gives each file of a release a SHA-256 digest, and factory-node shows it next to the download.
- The workflow file must be on the repository's default branch to be dispatched, as for the deploy example.
- `--generate-notes` writes the release notes from the merged pull requests and commits since the last release. What factory-node shows as the notes is the first 2000 characters of them.

### Making the Release button

On the app's page, as an admin, **Add button**, then press **Release preset** at the top of the form. It fills in:

| | Release |
|---|---|
| Label | `Release` |
| Who may press it | admins only |
| Input | `version`, **asked when pressed**, label `Version`, pattern `v?[0-9]+\.[0-9]+\.[0-9]+` |

You still pick the **workflow file** (`release.yml`) and the **ref** (`main`). The preset is only a shortcut for filling the form: the button it saves is an ordinary one, and you can change anything in it. Pressing it asks for a version such as `v1.0.1`; the server checks it against the pattern again, the confirm dialog shows the call it makes, and when the run is done the app's card shows the new release with its APK to download.

### Downloading a release file

Any logged-in person (a viewer is enough) can click a file on the card or in the app's **Releases** section. The tool checks the file belongs to that app's repository, asks GitHub for it with its token, and sends the browser on to the short-lived address GitHub answers with, so the file comes straight from GitHub and the token never leaves the server. The address bar of the browser then shows a GitHub host, and **History** has a line *Download release file* with who, which app and which file (never the address, which works for a few minutes like a password).

## Security scans and their summary (FN5)

factory-node does not scan anything and does not read scanner reports. Each repository runs its own scans in GitHub Actions, and each scan job ends by uploading one tiny file, `summary.json`, with the counts. The **Security** page reads those files. The counting, and the ignoring of known findings, are done in CI, so the tool only reads numbers.

How the tool finds a summary, for each app and each of the four tools:

1. `GET /repos/{owner}/{repo}/actions/artifacts?name=security-summary-<tool>&per_page=1`: the newest artifact with exactly that name. None, or an expired one, shows as "—" (*no summary yet*).
2. It asks for the zip (`.../artifacts/{id}/zip`), which GitHub answers with a redirect to its storage, and downloads it **without the token** (the storage address is signed; only `api.github.com` ever gets the token). A zip over **1 MB** is not downloaded, and one that turns out bigger than that is cut off.
3. It opens the zip with `archive/zip`, reads `summary.json` (at most **64 KB**: a zip that unpacks to more is refused), and parses it strictly: every field required, none unknown, nothing after the object.
4. A summary that fails any check is **refused**, and the cell says why in plain words (`summary.json: unknown field "x"`, `summary is larger than 1 MB`). The reading is remembered in memory by artifact id, since an artifact never changes: a refused artifact is downloaded once, not on every view, and the refusal is logged once. A newer artifact replaces the entry.
5. A scan older than **8 days** is marked *stale*: the nightly scan did not run.

Reading takes the `Actions: Read` permission the token already has (OD-28). Nothing is written to GitHub.

### The summary format

```json
{
  "schema": 1,
  "tool": "trivy-image",
  "target": "ghcr.io/owner/shop:v1.4.0",
  "commit": "3f9c2ab…",
  "scanned_at": "2026-12-05T02:00:00Z",
  "counts": { "critical": 0, "high": 2, "medium": 5, "low": 9 },
  "ignored": 3,
  "ignored_expiring_7d": 1
}
```

| Field | Type | Meaning |
|---|---|---|
| `schema` | number | Always `1`. Another number is refused: the format changed and this tool does not know it. |
| `tool` | string | `gitleaks`, `trivy-fs`, `trivy-image` or `android-lint`. It must also be the tool in the artifact's name (`security-summary-<tool>`), or the summary is refused. |
| `target` | string | What was scanned, as text for a person: the repository, or the image with its tag. May be empty. |
| `commit` | string | The commit the scan workflow ran on. May be empty. |
| `scanned_at` | string | When the scan ran, RFC 3339 and UTC (`date -u +%FT%TZ`). The age and the *stale* mark come from it. |
| `counts.critical`, `.high`, `.medium`, `.low` | number ≥ 0 | Findings **not ignored**, by severity (the mapping is below). |
| `ignored` | number ≥ 0 | Findings matched by a **live** line of the ignore file. |
| `ignored_expiring_7d` | number ≥ 0 | Live ignore lines that match a finding and expire within 7 days: a reminder that an exception is about to end. |

All fields are required, and an unknown field refuses the file (that is how a typo in a scan job shows up). The page also shows the branch of the run that made the artifact; GitHub says it, it is not in the file.

### The ignore file: `security-ignore.txt`

A file in the repository root, one ignore for each line:

```
# <tool> <id> <YYYY-MM-DD expiry> <reason…>
trivy-fs   CVE-2024-12345  2027-01-31  fixed in 2.3, which we update to in January
gitleaks   3a9f1c:src/Test.kt:generic-api-key:12  2026-12-31  a dummy key in a test
```

- `<tool>` is one of the four tools. `<id>` is what that scanner calls a finding (the table below). The reason is the rest of the line.
- **An ignore has a reason and an expiry date, always.** A line without them **fails the job**, so the rule cannot be skipped. Lines starting with `#` and blank lines are comments.
- A line is **live** through its expiry date. After it, the line no longer ignores: the finding counts again, so an exception cannot be forgotten.
- `ignored` counts the findings matched by a live line (one CVE in three packages is three). `ignored_expiring_7d` counts live lines that match a finding and expire within 7 days (one line is one, however many findings it matches).

### What counts as which severity

| Tool | Finding id | Severity mapping |
|---|---|---|
| `trivy-fs`, `trivy-image` | `VulnerabilityID` (such as `CVE-2024-12345`) | CRITICAL → critical, HIGH → high, MEDIUM → medium, LOW and UNKNOWN → low |
| `gitleaks` | the finding's `Fingerprint` | every finding is critical: a leaked secret is not a matter of degree |
| `android-lint` | the issue's `id` (such as `HardcodedDebugMode`) | Fatal → critical, Error → high, Warning → medium, Information → low |

`trivy fs` runs with `--scanners vuln` because gitleaks already covers secrets.

### The shared script: `.github/scripts/security-summary.sh`

All four jobs end the same way (apply the ignore file, count by severity, write `summary.json`), so that part is one script that each job calls, instead of the same 40 lines four times. Each job first turns its scanner's report into a plain list of findings, `findings.json`: `[{"id": "…", "severity": "critical|high|medium|low"}, …]`.

```bash
#!/usr/bin/env bash
# Writes summary.json (see "The summary format" in docs/conventions.md) from:
#   TOOL            gitleaks | trivy-fs | trivy-image | android-lint
#   TARGET          what was scanned, as text
#   findings.json   [{"id": "...", "severity": "critical|high|medium|low"}, ...]
#   security-ignore.txt   (optional) one ignore for each line
set -euo pipefail

ignore_file=security-ignore.txt
today=$(date -u +%F)
soon=$(date -u -d '+7 days' +%F)
: > live.tsv    # this tool's live ignore lines, as "<id> <tab> <expiry>"

if [ -f "$ignore_file" ]; then
  n=0
  while IFS= read -r line || [ -n "$line" ]; do
    n=$((n + 1))
    read -r line_tool id expiry reason <<< "$line"
    case "$line_tool" in '' | '#'*) continue ;; esac   # a blank line or a comment

    # Every line is checked, whatever its tool, so a bad one fails all four jobs:
    # an ignore without a reason or an expiry must not slip through.
    if [ -z "$reason" ] || ! [[ "$expiry" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}$ ]] || ! date -u -d "$expiry" +%F > /dev/null 2>&1; then
      echo "::error file=$ignore_file,line=$n::expected '<tool> <id> <YYYY-MM-DD expiry> <reason>'"
      exit 1
    fi

    # Live through its expiry day. ISO dates sort as text, so < compares dates.
    if [ "$line_tool" = "$TOOL" ] && ! [[ "$expiry" < "$today" ]]; then
      printf '%s\t%s\n' "$id" "$expiry" >> live.tsv
    fi
  done < "$ignore_file"
fi

jq -n \
  --arg tool "$TOOL" --arg target "$TARGET" --arg commit "$GITHUB_SHA" \
  --arg now "$(date -u +%FT%TZ)" --arg soon "$soon" \
  --slurpfile findings findings.json --rawfile live live.tsv '
  def count($severity): map(select(.severity == $severity)) | length;

  # id -> expiry, for the ignores that are live
  ($live | split("\n") | map(select(. != "") | split("\t") | {key: .[0], value: .[1]}) | from_entries) as $ignore
  | $findings[0] as $all
  | ($all | map(select(.id | in($ignore)))) as $ignored
  | ($all | map(select(.id | in($ignore) | not))) as $kept
  | {
      schema: 1, tool: $tool, target: $target, commit: $commit, scanned_at: $now,
      counts: {
        critical: ($kept | count("critical")), high: ($kept | count("high")),
        medium: ($kept | count("medium")), low: ($kept | count("low"))
      },
      ignored: ($ignored | length),
      # Lines, not findings: one line that matches ten findings counts once.
      ignored_expiring_7d: ([$ignored | map(.id) | unique | .[] | $ignore[.] | select(. <= $soon)] | length)
    }' > summary.json

cat summary.json
```

### A complete example: `.github/workflows/security.yml`

```yaml
name: Security scan

on:
  push:
    branches: [main]          # your default branch
  workflow_dispatch:          # by hand, also on a test branch
  schedule:
    - cron: "17 2 * * *"      # every night, 02:17 UTC (an odd minute: GitHub is busy on the hour)

# Reading only. packages: read lets the image job pull from ghcr.io.
permissions:
  contents: read
  packages: read

# Findings must not fail a job before its upload: the summary is the point, and
# whether findings block a merge or a deploy is each app's own choice, made
# elsewhere. So the scanners run with --exit-code 0 (or "|| true").
#
# No third-party actions: only GitHub's own checkout and upload-artifact. The
# scanners run from their official images, at a pinned version. Pin them by
# digest too (image@sha256:…) once you have looked up the digest of the version
# you chose: a tag can be moved, a digest cannot. The versions here are examples;
# use the current ones.

jobs:
  gitleaks:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0      # gitleaks reads the whole history

      # --user: the same owner as the checkout, or git refuses to read the folder.
      - name: Scan
        run: |
          docker run --rm --user "$(id -u):$(id -g)" -v "$PWD:/repo" ghcr.io/gitleaks/gitleaks:v8.21.2 \
            detect --source /repo --report-format json --report-path /repo/gitleaks.json --exit-code 0

      - name: Ignore file, counts, summary.json
        env:
          TOOL: gitleaks
          TARGET: ${{ github.repository }}
        run: |
          [ -f gitleaks.json ] || echo '[]' > gitleaks.json     # no leaks: some versions write nothing
          jq '[.[] | {id: .Fingerprint, severity: "critical"}]' gitleaks.json > findings.json
          bash .github/scripts/security-summary.sh

      - uses: actions/upload-artifact@v4
        with:
          name: security-summary-gitleaks
          path: summary.json
          retention-days: 14

  trivy-fs:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4

      # vuln only: secrets are gitleaks's job.
      - name: Scan
        run: |
          docker run --rm -v "$PWD:/repo" aquasec/trivy:0.58.1 \
            fs --scanners vuln --format json --output /repo/trivy.json --exit-code 0 /repo

      - name: Ignore file, counts, summary.json
        env:
          TOOL: trivy-fs
          TARGET: ${{ github.repository }}
        run: |
          # Severity names to ours; anything that is not critical, high or medium (LOW, UNKNOWN) is low.
          jq '[.Results[]?.Vulnerabilities[]? | {id: .VulnerabilityID,
                severity: ({CRITICAL: "critical", HIGH: "high", MEDIUM: "medium"}[.Severity] // "low")}]' \
            trivy.json > findings.json
          bash .github/scripts/security-summary.sh

      - uses: actions/upload-artifact@v4
        with:
          name: security-summary-trivy-fs
          path: summary.json
          retention-days: 14

  trivy-image:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4

      # The image of the latest release: what runs in production, not what main
      # builds now. This assumes the release is also pushed as
      # ghcr.io/<owner>/<repo>:<release tag>. Until the app has a release,
      # this job fails here: leave the job out until then.
      # The tag is typed by a person, so it goes through env:, never into run: as ${{ }}.
      - name: Find the latest release tag
        id: tag
        env:
          GH_TOKEN: ${{ github.token }}
          GH_REPO: ${{ github.repository }}
        run: |
          tag=$(gh release view --json tagName -q .tagName)
          echo "tag=$tag" >> "$GITHUB_OUTPUT"

      - name: Scan the image
        env:
          GH_TOKEN: ${{ github.token }}
          TAG: ${{ steps.tag.outputs.tag }}
        run: |
          IMAGE="ghcr.io/${GITHUB_REPOSITORY,,}:${TAG}"     # image names are lower case
          echo "IMAGE=$IMAGE" >> "$GITHUB_ENV"
          echo "$GH_TOKEN" | docker login ghcr.io -u "$GITHUB_ACTOR" --password-stdin
          # The scanner reads the login from the mounted docker config (read only).
          docker run --rm -v "$HOME/.docker:/root/.docker:ro" -v "$PWD:/work" aquasec/trivy:0.58.1 \
            image --scanners vuln --format json --output /work/trivy.json --exit-code 0 "$IMAGE"

      - name: Ignore file, counts, summary.json
        env:
          TOOL: trivy-image
          TARGET: ${{ env.IMAGE }}
        run: |
          jq '[.Results[]?.Vulnerabilities[]? | {id: .VulnerabilityID,
                severity: ({CRITICAL: "critical", HIGH: "high", MEDIUM: "medium"}[.Severity] // "low")}]' \
            trivy.json > findings.json
          bash .github/scripts/security-summary.sh

      - uses: actions/upload-artifact@v4
        with:
          name: security-summary-trivy-image
          path: summary.json
          retention-days: 14

  android-lint:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4

      # Java 17 is already on the runner, so no setup action is needed. Findings
      # make lint exit with an error; "|| true" keeps that from stopping the job.
      # A real build failure leaves no report, and the next step fails on that.
      - name: Lint
        run: |
          export JAVA_HOME="$JAVA_HOME_17_X64"
          ./gradlew lint || true

      - name: Ignore file, counts, summary.json
        env:
          TOOL: android-lint
          TARGET: ${{ github.repository }}
        run: |
          # The XML report, not SARIF: SARIF calls both Fatal and Error "error",
          # and the two are different severities here. Change the path to your
          # module and variant. tr joins each <issue …> onto one line; grep takes
          # the tags (the text of messages cannot hold ">", XML escapes it); sed keeps id and severity.
          tr '\n' ' ' < app/build/reports/lint-results-debug.xml \
            | grep -o '<issue [^>]*>' \
            | sed -E 's/.* id="([^"]*)".*severity="([^"]*)".*/\1 \2/' \
            | jq -R -s 'split("\n") | map(select(. != "") | split(" ")
                | {id: .[0], severity: ({Fatal: "critical", Error: "high", Warning: "medium"}[.[1]] // "low")})' \
            > findings.json
          bash .github/scripts/security-summary.sh

      - uses: actions/upload-artifact@v4
        with:
          name: security-summary-android-lint
          path: summary.json
          retention-days: 14
```

Things to know about these files:

- **`schedule:` runs only on the default branch**, and only from the workflow file as it is there: a new `security.yml` does nothing at night until it is merged. GitHub also switches scheduled workflows off in a public repository after 60 days without activity. A `push` or `workflow_dispatch` run on another branch makes a summary too, and the Security page shows that branch under the counts (it shows the newest summary, whichever branch made it), which is how a known-vulnerable package on a test branch can be tried.
- **The tag of `trivy-image` is the latest *release*,** found with `gh release view`, so the nightly scan keeps looking at what was released, even when nothing was pushed for weeks. Its `GH_TOKEN` is the workflow's own `github.token`; the tag, which a person typed, reaches the shell only through `env:`, as `release.yml` does with the version.
- **Cost:** about 2 to 3 minutes of Actions time per app per night, which is the one recurring cost of this tool (roadmap, "What it costs on GitHub"): about 450 minutes a month for 5 apps on a private repository. The summaries are a few hundred bytes each, and `retention-days: 14` stops old ones from being kept. Public repositories do not use their minutes.
- Each artifact is **one file**, `summary.json`, at the top of the zip. The upload step's `path:` is the file itself, so that is how it comes out.
- `jq` is on GitHub's Ubuntu runners. If a scanner's report changes shape, the `jq` line that turns it into `findings.json` is the only thing to change.

## Calling `pipelines` (FN9)

An app calls the shared workflows of the public `Sancaaa/pipelines` repository (OD-29) from its own workflow files. The **Compliance** page finds those calls with a plain text match on each workflow file of the app (the files on its default branch, read with *Contents: Read*), with no YAML parser. The line it looks for is exactly this:

```yaml
    uses: Sancaaa/pipelines/.github/workflows/security.yml@3f9c2ab0123456789abcdef0123456789abcdef0 # v1.2.0
```

- **The pin is the 40-character commit sha**, in lower case. A tag or a branch (`@v1.2.0`, `@main`) is shown as *not pinned*, because a tag can be moved to another commit after you reviewed it, and a sha cannot. This is the rule `pipelines` follows for the actions it uses (OD-29).
- **The comment is only for people.** The page shows it, in brackets, next to the sha, but never believes it: whether a call is *current* or *behind* is decided by comparing the sha with the commit of the newest `pipelines` release (`GET /repos/Sancaaa/pipelines/releases/latest`, then the commit of that tag). A comment that says `# v1.2.0` over an older sha is shown as *behind*.
- The line may start with `- ` (`- uses: …`) and the value may be in single or double quotes. The owner and repository are compared without regard to case; the file must be a plain name ending in `.yml` or `.yaml`. A line that is a comment (`# uses: …`) is never read.
- An app that has no call to `security.yml` is **flagged**: "does not call the standard security.yml".
- Dependabot (`package-ecosystem: github-actions`) opens the pull request that bumps the sha, and rewrites the comment with it.

### The security gate

An admin can mark a button *gated* (in the button's editor). A press of a gated button is refused when the app's security summaries (the **Security** page, FN5) are not safe to ship on. The server reads the summary of each of the four tools when the button is pressed, and refuses (409, with the reasons listed in the confirm dialog) when:

- **no tool has a summary** at all ("no security summary"). A tool without one is no problem by itself: an app that is not an Android app has no `android-lint`;
- a summary was **refused** (it does not follow the format);
- a summary is **stale**, older than 8 days, the same limit as the Security page;
- a summary has **critical findings** (`counts.critical` above 0);
- **GitHub cannot be asked**. The gate fails closed: not being able to check is never read as "all clear".

CI already fails a job on critical findings (`pipelines`' `security.yml`), so the gate's real job is the missing or stale summary: a nightly scan that stopped running.

An **admin** may override by typing a reason (10 to 500 characters, on one line) in the confirm dialog. An operator cannot: the dialog says "An admin can override with a reason." Every refusal is in History (`button.gate.refused`, with the reasons), and so is every override (`button.gate.override`, with who, the reason, and each tool's state, critical count, scan time and artifact id at that moment). A button that is not gated never reads the summaries.

## If something does not work

| Seen | Likely cause |
|---|---|
| *summary.json: … is missing* or *unknown field …* on the Security page | the summary does not follow the format above; look at the artifact on GitHub (*Actions → the run → Artifacts*) and at the script that wrote it |
| *the tool is "…" but the artifact is for "…"* | the `TOOL` of a job and the name of its artifact differ (a copy and paste of a job) |
| *summary is larger than 1 MB* or *summary.json is larger than 64 KB* | the artifact holds more than the summary file: upload `summary.json` alone |
| *the artifact has no summary.json* | the upload `path:` is a folder, or the file has another name |
| "—" in a cell, though the job ran | the artifact name is not exactly `security-summary-<tool>`, it has expired (14 days), or the token lacks *Actions: Read* on the repository |
| *stale* on every cell of an app | the nightly `schedule:` did not run: the workflow file is not on the default branch, or the repository was inactive for 60 days |
| the job fails at the ignore step | a line of `security-ignore.txt` lacks its expiry date or its reason (the error names the line) |
| *GitHub refused to start the workflow* (422) | an input the workflow does not declare (`request_id` too), a value that is not one of a `choice`'s options, a ref that does not exist, or no `workflow_dispatch` |
| *GitHub did not find the workflow* (404) | the file name is wrong, the file is not on the ref, or the repository is not selected in the token |
| *the token needs the permission Actions: Read and write* (403) | the fine-grained token was made with Actions read-only |
| "N deploy runs with an unknown environment" on the App page | the deploy's `run-name:` is not `deploy <environment> <version> <request_id>`: an old title such as `Deploy staging <request_id>`, a capital in the environment, or no version |
| an environment is missing from "Where it runs" | it has no successful deploy among the last 100 runs of the repository, or its deploys show as unknown environment |
| *run not found* | the `run-name:` does not use `inputs.request_id`, GitHub took more than 2 minutes to create the run, or the tool was restarted while it was looking |
| *That file is not a release file of this app* (404) on a download | the file number is not one of this repository's release files |
| *GitHub sent the file itself* or *redirected to an address this tool does not accept* on a download | GitHub answered in a way this tool refuses to pass on (it never streams files); nothing was downloaded |
| *The token cannot reach …* on the Releases section | the token lacks *Contents: Read* on that repository |
| a call shows *not pinned* on the Compliance page | the ref after `@` is a tag or a branch: replace it with the 40-character commit sha of the release, and keep the tag in the comment |
| *behind* on the Compliance page, though the comment names the latest tag | the sha is not the commit of that tag; the page trusts the sha, never the comment |
| a gated button answers *The security gate refused this press* | read the reasons in the dialog: run the scans again (a stale or missing summary), fix the critical findings, or let an admin override with a reason |
