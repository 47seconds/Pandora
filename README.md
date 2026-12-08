# Pandora: PR review, test and merge service

Runs on the UAT server. GitHub only sends it events; all review work happens here.

**Scope so far:** PR raised/updated -> AI review (a human decides when it is unsure) -> tests on UAT (smoke, basic, feature)
-> a reviewer approves and Pandora merges. Not built yet: build/push/deploy, production tests and rollback, notifications.

## Layout
    main.go                 entrypoint (wiring + graceful shutdown)
    services/
      config/               env config
      model/                domain types: PR, Run, statuses
      store/                SQLite persistence + migrations/ (versioned .sql schema)
      auth/                 session token (JWT) for the login cookie
      handler/              gin routes + HTTP handlers (webhook, GitHub login, dashboard API)
      service/              pipeline logic (supersede, run lifecycle)
      github/               webhook verification, GitHub REST client, App auth, OAuth, PR sync
      review/               AI reviewer (anthropic, openrouter, mock) + verdict policy
      runner/               test runner: builds a PR with Docker on UAT and runs HTTP checks (smoke, basic, feature)
    static/                 dashboard (plain HTML/CSS/JS, no build); served at /dashboard/
    sources/<repo>/         Pandora's own test definitions per repo: smoke_test/smoke.yaml, basic_test/basic.yaml
                            (eva is set up; forge and citadel are still empty, so their PRs are not tested)
    templates/              files to copy into service repos (pandora-test/feat-test/_template.yaml)

## Flow
1. `POST /webhook/github` receives a `pull_request` event (HMAC-verified).
2. PR is upserted; a **run** is created, keyed by `(PR, head SHA, description hash)`. Duplicates are no-ops.
3. Older runs of that PR are marked `superseded` and their in-flight review is cancelled.
4. Review fetches the PR + diff from GitHub, asks the model, then `ApplyPolicy` can only tighten the verdict
   (critical issue -> block, mismatch/unrelated/truncated diff -> needs_human, empty description -> needs_human).
5. Result is stored, posted as one updating PR comment, and set as commit status `pandora/ai-review`.

Run statuses: `queued -> ai_review -> ai_passed | needs_human | blocked | error`, then `testing -> tests_passed | tests_failed | test_error`,
then `approved` (merged) or `rejected`; or `superseded` when a newer commit replaces it.
Closing a PR supersedes all its runs. Runs interrupted by a restart are resumed on boot.

## Run
    cp .env.example .env   # fill in, then export the vars
    go run .

## Hooking up GitHub (workflow)
Each service repo gets `.github/workflows/ai-review.yaml`; copy it from
`templates/github/workflows/ai-review.yaml`. It does no work itself: it signs the PR event and POSTs it to
`/webhook/github`. Pandora does the review and reports back with a PR comment and the `pandora/ai-review` status.

Per repo set `vars.PANDORA_URL` and `secrets.PANDORA_WEBHOOK_SECRET` (same value as `PANDORA_WEBHOOK_SECRET`
on the server). The UAT URL must be reachable from GitHub's runners.

Cost note: a GitHub-hosted runner bills at least ~1 minute per run. To make it free, run this one job on a
self-hosted runner on the UAT box (`runs-on: self-hosted`), or use a direct repo webhook to the same endpoint
(no workflow at all). The endpoint accepts both.

## Dashboard
Open `/dashboard/` (`/` redirects there) and **Continue with GitHub**. Static files in `static/`
(no build step) calling the JSON API; the page is public, all data needs the session.

| Role | Sees |
|---|---|
| `pending` (every new account) | Settings only, with an "awaiting approval" notice |
| `user` | **My pull requests** (author = your GitHub login), **Review pull requests** (you are a requested reviewer), **Settings** |
| `admin` | all of the above plus **Admin**: overview analytics, all PRs (filter by state/repo/author/reviewer), Users (approve pending, promote user to admin), manual sync |
| `superadmin` | everything an admin can do, plus demote or deactivate admins and delete accounts. Exactly one exists (the owner) |

Settings shows your GitHub username, name, email, avatar and role (read-only, refreshed from GitHub at each
sign-in) and a Light / Dark / System theme switch (remembered in the browser).
Users can only open PRs they authored or review; an admin can open any.

The look follows the DialFlow dashboard (DialerDashboard): same colour tokens, sidebar layout and type. Its fonts (Inter,
Bricolage Grotesque, IBM Plex Mono; latin subset) are bundled in `static/fonts/` because the CSP only allows same-origin files.

To use a real frontend later, put its build output in `static/` (needs `index.html`, relative asset paths) or point
`PANDORA_STATIC_DIR` elsewhere. A strict CSP is set (no inline scripts/styles; avatars allowed from GitHub).

## AI provider
`PANDORA_REVIEW_PROVIDER`: `anthropic` (needs `ANTHROPIC_API_KEY`, `sk-ant-...`), `openrouter`
(needs `OPENROUTER_API_KEY`, `sk-or-...`; model ids look like `anthropic/claude-sonnet-5.5`), or `mock`
(approves everything; wiring tests only). An OpenRouter key placed under `ANTHROPIC_API_KEY` is rejected at startup with a hint.

## GitHub App (how Pandora talks to GitHub)
Pandora authenticates as a GitHub App, not with a personal token. For every repo it looks up the app's
installation and mints a short-lived (1h) token limited to that single repo, cached and refreshed automatically.
Nothing long-lived is used for API calls, and access is exactly the repos where the app is installed.

Create it once (GitHub org -> Settings -> Developer settings -> GitHub Apps -> New):
- **Webhook:** uncheck "Active" (events arrive via the workflow below). Or enable it with URL
  `https://<pandora>/webhook/github` + the same secret as `PANDORA_WEBHOOK_SECRET` and subscribe to
  "Pull request", and then the workflow is optional.
- **Repository permissions:** Pull requests: Read & write; **Contents: Read & write** (needed to merge approved PRs; clone and tests only need Read); Commit statuses: Read & write; Metadata: Read.
- **Sign in with GitHub:** callback URL `https://<pandora>/auth/github/callback`; generate a **client secret**
  (set `PANDORA_GITHUB_CLIENT_ID` / `PANDORA_GITHUB_CLIENT_SECRET`); under Account permissions set
  **Email addresses: Read** (optional, lets Pandora show a private primary email). Keep "Expire user authorization
  tokens" on: Pandora uses the user token once at sign-in and discards it.
  (Later phases will need more, e.g. Contents: Read to run tests, Checks. Changing permissions makes
  GitHub ask the org to re-approve.)
- Generate a **private key** (.pem) and note the **App ID**. Install the app on the repos to review.
- Set `PANDORA_GITHUB_APP_ID` and `PANDORA_GITHUB_APP_PRIVATE_KEY` (or `_FILE`). The key as a single line:
  `awk 'NF {printf "%s\\n", $0}' key.pem`

If the app isn't installed on a repo, events for it fail with "github app is not installed on this repo".
`PANDORA_GITHUB_TOKEN` still works as a dev fallback when no App is set (a warning is logged).

## Database and schema
SQLite file (`PANDORA_DB_PATH`, `/data/pandora.db` in Docker, on the `pandora_data` volume). Back it up by copying
the file (use `sqlite3 pandora.db ".backup out.db"` while running).
The schema lives in `services/store/migrations/NNNN_name.sql`, embedded in the binary and applied on startup.
To change it, **add a new file** (e.g. `0002_add_stage_results.sql`); never edit one that has shipped.
Tables: `prs`, `runs`, `events`, `users`, `schema_migrations`.

## Login and roles
GitHub is the only way in (no passwords). `GET /auth/github/login` -> GitHub -> `/auth/github/callback`, which
signs a session JWT into an **HttpOnly, SameSite=Lax, Secure** cookie (`PANDORA_JWT_TTL_HOURS`, default 24).
- Anyone with a GitHub account can sign in, but a new account is `pending` until an admin approves it.
- **Super-admin** = the primary owner, exactly one (enforced by the database). It is the account whose GitHub
  username is `PANDORA_BOOTSTRAP_ADMIN_GITHUB`; if that is unset, it is the **first person ever to sign in**
  (so set the variable on any instance reachable by others). Setting it later moves ownership: the previous
  super-admin becomes a plain admin. It cannot be assigned, changed, deactivated or deleted through the app.
- Who can do what to an account:

  | Action | admin | super-admin |
  |---|---|---|
  | Approve `pending` -> `user` | yes | yes |
  | Promote `user` -> `admin` | yes | yes |
  | Demote an admin, or send anyone back to `pending` | **no** | yes |
  | Deactivate / reactivate an account | **no** | yes |
  | Delete an account | **no** | yes |

  Nobody can change their own account. The API computes these permissions per account (`perms` in
  `GET /api/v1/admin/users`) and the dashboard shows only the buttons that are allowed.
- **Deleting** an account removes the login and ends its session at once. Their PRs stay. If the person signs in with
  GitHub again they start over as `pending`; to keep someone out, **deactivate** them instead.
- Accounts are keyed by GitHub's numeric id; a renamed GitHub username follows the same account.
- The user is re-read from the DB on every request: deactivation and role changes apply immediately.
- Writes need the `X-Pandora-CSRF: 1` header (the dashboard sends it) on top of SameSite cookies.
- Admins cannot change their own role/active state (no lock-out).

## Human review (when the AI says "needs human")
A run lands in `needs_human` when the AI sees a mismatch, unrelated changes, a truncated diff, the PR has no
description, or **the PR changes a Dockerfile, a compose file or Kubernetes/Helm files** (detected from the diff by Pandora itself,
so the AI cannot wave it through; the PR comment and dashboard list the files). The PR page then shows a **Human review needed** card to whoever may decide:
- **Who:** **only a reviewer assigned to that PR** can approve or reject. Having the admin role does not count, and
  nobody reviews their own PR. Everyone else with access sees "waiting for human review".
- **Reviewers are managed by admins and the super-admin**, so one unavailable reviewer never blocks a PR: on the PR page an
  admin can add or remove reviewers (any GitHub username; the box suggests approved Pandora users). An admin who wants to decide
  adds themselves, and that is recorded in the audit log (`reviewer_added` / `reviewer_removed`, with who did it). Only open PRs can be
  changed, and the author cannot be added.
  Reviewers come from two places: people requested on GitHub, and people an admin assigns here. An admin assignment is also
  requested on GitHub so the person gets a notification, but that is best effort (GitHub only accepts collaborators): if it fails,
  the assignment still stands and the admin sees a warning.
- **Removals stick.** GitHub quietly drops a reviewer from its list once they submit a GitHub review; Pandora does not treat that
  as a removal, so they can still decide here. Only an explicit removal (by an admin here, or "review request removed" on GitHub)
  removes someone, and a later webhook or sync does not bring them back. A fresh request does. A GitHub removal never unassigns
  someone an admin assigned here.
- **Approve:** the run becomes `ai_passed` (it continues to the next stage once that exists). An optional note is kept.
- **Reject:** needs a reason (the box is pre-filled with "PR description and code changes do not match."). The run
  becomes `rejected`, Pandora **closes the PR on GitHub** and posts the reason as a PR comment. A later "closed"
  webhook does not overwrite the rejection. If GitHub refuses the close (permissions, outage) the rejection is rolled
  back and the reviewer can retry.
- **Stale protection:** the request names the run the reviewer was looking at, and the database only accepts it if that
  run is still the PR's latest, was made for the PR's current head commit, and the PR is open. A push or description edit
  in the meantime gives the reviewer a "changed, refresh" message instead of approving code they never saw.
- Every decision is stored (who, when, which commit, reason) and shown in the PR's review history.

## Tests
When a run reaches **AI passed** (the AI passed it, or a human approved it after "needs human"), Pandora starts its tests
automatically. The pipeline for the latest commit is shown on the PR page and in a PR comment:

    AI review  ->  Tests: smoke -> basic -> feature  ->  final decision (a reviewer approves and Pandora merges)

- **How:** the exact commit is downloaded from GitHub, built with the host's Docker, started once as a container on the UAT network
  (`PANDORA_TEST_NETWORK`, default `vocal`, so a service can call the others by name), and HTTP checks run against it.
  The container and image are always removed afterwards. One test run at a time; a new commit cancels a running one.
- **smoke:** the build succeeds, the container starts, answers its health path, and stays up. **basic:** Pandora's own checks.
  **feature:** the checks the PR itself ships. A failing stage stops the later ones.
- **Which repo uses which files:** the repo name, lower-cased, is the folder under `sources/` (`Vocallabsai/eva` -> `sources/eva/`).
  A repo without `sources/<name>/smoke_test/smoke.yaml` is not tested (its PRs go straight to the reviewer, never failed for it).

**Pandora holds smoke and basic** (`sources/<repo>/smoke_test/smoke.yaml`, `basic_test/basic.yaml`), so a PR cannot weaken them:

    port: 8747            # required: the port the service listens on
    touch: [.env]         # empty files added to the build context (e.g. a gitignored file the Dockerfile COPYs)
    env: {PORT: "8747"}   # test values only, never real secrets. dockerfile/health/startup_timeout have defaults
    ---  basic.yaml
    - GET /health 200
    - {request: GET /health, json: {status: healthy}, contains: healthy}

**Each repo ships its own feature tests**, one file per feature, in the PR that adds the feature:

    pandora-test/feat-test/_template.yaml     (copy from templates/; never runs)
    pandora-test/feat-test/login-rate-limit.yaml

Pandora runs **only the files a PR adds or changes**, so older merged tests never block a new PR. A PR with none skips the
feature stage (smoke and basic still run). Checks are paths only (`GET /export 200`, never a full URL), so a PR's tests can only
talk to its own container. A failed check is retried once.

**When tests fail:** Pandora comments (which stage, which check, the log) and **closes the PR as "Pandora"** (no `@`, so nobody is
notified). To continue: fix, push, and reopen. **Only a real failure closes a PR.** If something on Pandora's side breaks (Docker
unreachable, GitHub down, a broken definition, a build that keeps failing on a registry/network error) the run is marked
`test_error`, a comment says so, and the PR is left open; reopening or a repeated delivery retries.

**When tests pass:** nothing happens to the PR. A reviewer assigned to it sees **Approve and merge / Reject** on the dashboard
(same rules as the human-review step: only an assigned reviewer, never the author). Approve merges it through the GitHub API with the
approved commit's sha, so it can never merge code nobody tested. If GitHub will not merge it by itself (conflicts, required checks,
branch protection) the dashboard says so and links to the PR: finish it on GitHub. Reject closes it with a reason.
Notifications come later.

**Server setup:** `docker-compose.yml` mounts `/var/run/docker.sock` into the `pandora` service and adds the host's docker group
(`group_add: ["<gid>"]`, see `getent group docker`). That is root-equivalent access to the host: PRs that change a Dockerfile, a
compose file or Kubernetes files therefore always need human approval first (see Human review), and Pandora alone chooses every
`docker run` flag (no published ports, no mounts, no privileged mode, memory/CPU/pids limits, only the env from smoke.yaml).
The GitHub App needs **Contents: Read & write** to merge (Read is enough for everything else).
Test containers can reach every service on the UAT network, so keep checks that call other services read-only, and keep
database/queue/Hasura values in `smoke.yaml` pointing nowhere, so a test instance cannot touch real data.

## PR data and sync
Every `pull_request` webhook refreshes the stored PR (author, state, draft, merged, requested reviewers),
including drafts and closed PRs; only open, non-draft PRs start an AI review.
On startup (and via **Sync now** in Admin) Pandora backfills the last `PANDORA_BACKFILL_DAYS` (default 90)
days of PRs from every repo the GitHub App is installed on. Backfilled PRs are recorded for the dashboard but
are **not** AI-reviewed. Sync needs the GitHub App; it is unavailable with only a personal token.
Team review requests are not tracked yet (individual reviewers only). Reviewers are only ever added by webhooks and sync;
removals are explicit (see Human review).

## API (session cookie required)
- `GET /auth/me`, `POST /auth/logout`: any signed-in account
- `GET /api/v1/me/prs?state=`, `GET /api/v1/me/reviews`, `GET /api/v1/prs/:id` (includes `decisions` and `can_decide`),
  `POST /api/v1/prs/:id/decision` `{run_id, decision: approve|reject, reason}` (assigned reviewers only; at the AI step it lets the PR continue, after tests it merges): `user`, `admin`
- `GET /api/v1/admin/prs?state=&repo=&author=&reviewer=&limit=&offset=`, `GET /api/v1/admin/stats`,
  `GET /api/v1/admin/users`, `PATCH /api/v1/admin/users/:id` `{role, active}` (admin: approve/promote only),
  `DELETE /api/v1/admin/users/:id` (super-admin only),
  `POST /api/v1/admin/prs/:id/reviewers` `{login}`, `DELETE /api/v1/admin/prs/:id/reviewers/:login`,
  `GET|POST /api/v1/admin/sync`: `admin`
