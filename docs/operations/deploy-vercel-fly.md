# Deploying on Vercel and Fly.io

The web application is static and is served by Vercel. The backend (API,
analysis worker, PostgreSQL) needs long-running processes, git, the Rust
engine and a persistent disk, which Vercel Functions do not provide, so it
runs on Fly.io. Vercel proxies `/api/*` to Fly, so the browser talks to one
origin and session cookies stay first-party.

```
browser ──▶ Vercel (apps/web/dist) ──/api/*──▶ Fly.io machine
                                               ├─ usie-api
                                               ├─ usie-worker ─▶ usie-engine
                                               └─ PostgreSQL (Unix socket only)
                                               volume /data: database, blobs
```

## Backend (Fly.io)

`fly.toml` at the repository root builds the `single-machine` stage of
`infrastructure/docker/Dockerfile` remotely and mounts a volume at `/data`.
The entrypoint (`infrastructure/docker/fly-start.sh`) starts PostgreSQL with
no TCP listener, then runs the API and worker as an unprivileged user. If
either process exits, the machine exits and Fly restarts it.

```sh
fly apps create usie-f52a60d5
fly volumes create usie_data --region iad --size 10
fly deploy --remote-only
```

To use an external PostgreSQL instead (for example a managed one), set the
secret `fly secrets set USIE_DATABASE_URL=postgres://…`; the embedded
database is then not started.

This is a **single-machine** deployment: one volume, no failover. Fly takes
daily volume snapshots; restore them to recover. Scaling out requires an
external database and an object-storage blob backend (ADR 0004).

### First deployment checklist (run on your own computer)

1. Install the Fly CLI: `brew install flyctl` (macOS),
   `curl -L https://fly.io/install.sh | sh` (Linux) or
   `iwr https://fly.io/install.ps1 -useb | iex` (Windows PowerShell).
2. `fly auth login` (or `fly auth signup`), then add a payment card under
   Billing in the Fly dashboard.
3. `git clone --branch ccr-352cfc47-nqw12y https://github.com/ammarkarimi/usie.git && cd usie`
4. `fly apps create usie-f52a60d5` — the name must match `fly.toml` and the
   rewrite in `apps/web/vercel.json`.
5. `fly volumes create usie_data --region iad --size 10` (accept the
   single-volume warning).
6. `fly deploy --remote-only` (the first build compiles the Rust engine and
   takes a while).
7. `fly machine list` must show exactly one machine; otherwise
   `fly scale count 1`.
8. `curl https://usie-f52a60d5.fly.dev/readyz` should return
   `{"status":"ready"}`; use `fly logs` if not.
9. Immediately create the first account at https://usie-eight.vercel.app:
   in `first-user` mode the first registration becomes the owner.
10. Optional — AI answers: `fly secrets set OPENAI_API_KEY=<key>` (Fly
    restarts the machine). Without it, the Ask page says AI is not enabled.
    Answers are generated asynchronously and polled, so Vercel's proxy
    timeout does not limit them.
11. Optional — email for invitations and password resets:
    `fly secrets set USIE_PUBLIC_URL=https://usie-eight.vercel.app USIE_SMTP_ADDR=smtp.example.com:587 USIE_SMTP_FROM="USIE <usie@example.com>" USIE_SMTP_USERNAME=… USIE_SMTP_PASSWORD=…`
    with your mail provider's submission settings. Without it, invite people
    from Settings → Team and share the link shown once.
12. Secret key (needed for private repositories and GitHub):
    `fly secrets set USIE_SECRET_KEY=$(openssl rand -base64 32)`. It
    encrypts stored access tokens; keep a copy, because tokens stored with
    one key cannot be read with another.
13. Optional — GitHub App (private repositories, analysis on push, pull
    request checks). On GitHub: Settings → Developer settings → GitHub Apps →
    New GitHub App:
    - **Homepage URL:** `https://usie-eight.vercel.app`
    - **Callback URL:** `https://usie-eight.vercel.app/integrations/github/setup`,
      and tick **Request user authorization (OAuth) during installation**
      (USIE uses it to confirm who is installing).
    - **Setup URL:** leave empty (the callback is used).
    - **Webhook URL:** `https://usie-f52a60d5.fly.dev/api/v1/integrations/github/webhook`,
      with a random **Webhook secret** (`openssl rand -hex 32`).
    - **Repository permissions:** Contents: read, Metadata: read, Checks:
      read and write, Pull requests: read and write.
    - **Subscribe to events:** Push, Pull request.
    - Generate a **private key** (a `.pem` file) and a **client secret**.

    Then:
    `fly secrets set USIE_PUBLIC_URL=https://usie-eight.vercel.app USIE_GITHUB_APP_ID=<app id> USIE_GITHUB_APP_SLUG=<app slug> USIE_GITHUB_CLIENT_ID=<client id> USIE_GITHUB_CLIENT_SECRET=<client secret> USIE_GITHUB_WEBHOOK_SECRET=<webhook secret> USIE_GITHUB_APP_PRIVATE_KEY="$(base64 < your-app.private-key.pem)"`.
    In USIE, an administrator connects an account in Settings →
    Integrations and adds repositories from Repositories → Add repository.
14. Optional — subscriptions with Stripe (only for selling USIE as a
    service; without it there are no plan limits). In the Stripe dashboard
    (start in test mode):
    - **Products:** create "USIE Team" and "USIE Business", each with a
      recurring price; note the price ids (`price_…`).
    - **Developers → Webhooks → Add endpoint:**
      `https://usie-f52a60d5.fly.dev/api/v1/billing/webhook`, events
      `checkout.session.completed`, `customer.subscription.created`,
      `customer.subscription.updated`, `customer.subscription.deleted`;
      note the signing secret (`whsec_…`).
    - **Settings → Billing → Customer portal:** activate it, and allow
      switching between the two prices and cancelling.

    Then:
    `fly secrets set USIE_PUBLIC_URL=https://usie-eight.vercel.app USIE_STRIPE_SECRET_KEY=<sk_…> USIE_STRIPE_WEBHOOK_SECRET=<whsec_…> USIE_STRIPE_PRICE_TEAM=<price_…> USIE_STRIPE_PRICE_BUSINESS=<price_…>`.
    Owners subscribe in Settings → Billing. Test with Stripe's test card
    `4242 4242 4242 4242` before switching to live keys.

## Frontend (Vercel)

A Vercel project with root directory `apps/web` uses `apps/web/vercel.json`:
it installs the pnpm workspace, builds the app, rewrites `/api/*` to the Fly
app and everything else to `index.html`, and sets the same security headers
as the API.

## Settings specific to this topology

| Setting | Value | Why |
|---|---|---|
| `USIE_TRUSTED_PROXY_HOPS` | `2` | Clients reach the API through Vercel and the Fly proxy. |
| `USIE_MAX_UPLOAD_BYTES` | `4000000` | Uploads pass through Vercel's proxy. |
| `auto_stop_machines` | `off` | The worker runs in the same machine. |

Sign-in is also rate limited per account, independent of client addresses.
