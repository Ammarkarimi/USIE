# 0014 — GitHub App for private repositories, push analysis and pull request checks

Status: accepted

## Context

USIE could only clone public HTTPS repositories and only analyzed when
someone clicked. Paying teams keep their code private and work in pull
requests; a tool that does not show up there is not used.

## Decision

- **A GitHub App**, not personal tokens, for GitHub. Installations give
  per-repository read access chosen by the customer, short-lived
  installation tokens (one hour, minted from an RS256 JWT signed with the
  app key), webhooks for every installation, and the Checks API.
- **Linking an installation is verified.** GitHub's setup redirect carries
  an `installation_id` that anyone can edit. USIE requires "Request user
  authorization (OAuth) during installation", exchanges the code from the
  same redirect for a user token, and links the installation only if that
  GitHub user can access it. The `state` parameter is an HMAC-signed,
  30-minute token bound to the organization and person who started it. An
  installation belongs to exactly one organization.
- **Webhooks** are verified with the webhook secret over the raw body in
  constant time and processed once per delivery id (a delivery whose
  processing failed is processed again when GitHub redelivers it). `push` to a linked
  repository's tracked branch starts an analysis of that commit;
  `pull_request` (opened, synchronize, reopened, ready for review) starts an
  analysis of the head commit and a check run in progress; installation
  deletion and suspension update the link.
- **Pull requests compare with the base branch.** The version records the
  latest analysis of the base branch as its baseline; new findings are
  those absent there. When the analysis ends, successfully or not, the
  queue adds a `report_pull_request` job in the same transaction. It
  completes the check run (success or failure by the quality gate; neutral
  when the analysis failed), adds up to 50 annotations on new findings, and
  creates or edits one comment per pull request with the gate, new
  findings, the change impact and the tests that reach the change.
- **Other git hosts** use an access token per repository, stored with
  AES-256-GCM under `USIE_SECRET_KEY` and bound to the repository id. Tokens
  reach git through `GIT_CONFIG_*` environment variables as an
  `http.<origin>.extraHeader`, so they are sent only to that origin and do
  not appear in process listings or error messages.
- **Schedules** (daily, weekly) are claimed by workers with
  `FOR UPDATE SKIP LOCKED`, so each due analysis starts once however many
  workers run.

## Consequences

- An operator must create the GitHub App and set six `USIE_GITHUB_*`
  values plus `USIE_SECRET_KEY` (documented in the deployment guide).
- GitHub Enterprise Server works through `USIE_GITHUB_API_URL` and
  `USIE_GITHUB_WEB_URL`. GitLab and Bitbucket have token access but no
  webhook or merge request integration yet.
- Pull requests from forks are analyzed when GitHub sends the event to the
  base repository's installation; the head commit is fetched from the base
  repository.
- If the base branch has never been analyzed, a pull request report says
  so and new-code conditions are not evaluated; analysis on push keeps a
  baseline available.
- Losing `USIE_SECRET_KEY` makes stored tokens unreadable; repositories then
  need their token entered again.
