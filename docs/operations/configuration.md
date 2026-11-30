# Configuration

Both `usie-api` and `usie-worker` read environment variables. Invalid
values stop the process at startup with a message naming the variable.

| Variable | Default | Purpose |
|---|---|---|
| `USIE_DATABASE_URL` | — (required) | PostgreSQL connection URL. Migrations run automatically. |
| `USIE_DATA_DIR` | `.data` | Blob store (`blobs/`) and worker scratch space (`work/`). Must be shared by the API and workers. |
| `USIE_ENGINE_BIN` | `usie-engine` | Path to the analysis engine. Required by workers; optional for the API. |
| `USIE_HTTP_ADDR` | `:8080` | API listen address. |
| `USIE_WEB_DIR` | — | Directory of the built web app to serve. |
| `USIE_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error`. Logs are JSON on stdout. |
| `USIE_SIGNUP_MODE` | `first-user` | `first-user`, `open` or `closed`. |
| `USIE_COOKIE_SECURE` | `true` | Set `false` only for plain-HTTP local use. |
| `USIE_SESSION_TTL` | `12h` | Session lifetime. |
| `USIE_ALLOWED_LOCAL_ROOTS` | — | `:`-separated directories local repositories may live under. Empty disables local import. |
| `USIE_GIT_ALLOW_PRIVATE_HOSTS` | `false` | Allow cloning from private/loopback addresses. |
| `USIE_GIT_TIMEOUT` | `10m` | Clone timeout. |
| `USIE_MAX_UPLOAD_BYTES` | 200 MiB | Upload size limit. |
| `USIE_MAX_REPO_FILES` | 200000 | Files per repository version. |
| `USIE_MAX_REPO_BYTES` | 2 GiB | Bytes per repository version. |
| `USIE_MAX_FILE_BYTES` | 2 MiB | Larger files are listed but not stored or parsed. |
| `USIE_WORKER_CONCURRENCY` | `1` | Jobs per worker process. |
| `USIE_JOB_LEASE` | `2m` | Job lease; heartbeats run at a third of it. |
| `USIE_PARSE_TIMEOUT` | `10s` | Per-file parse budget. |
| `USIE_ENGINE_TIMEOUT` | `30m` | Budget for one engine run. |
| `USIE_RATE_LIMIT_PER_MINUTE` | `600` | Requests per client IP. |
| `USIE_AUTH_RATE_LIMIT_PER_MINUTE` | `10` | Login/registration attempts per client IP. |
| `USIE_WORKER_METRICS_ADDR` | — | If set, the worker serves `/metrics` and `/healthz` here. |
| `OPENAI_API_KEY` | — | Enables AI answers through OpenAI (API process only). Store it as a secret. |
| `ANTHROPIC_API_KEY` | — | Alternative: AI answers through Claude, used when no OpenAI key is set. |
| `USIE_AI_PROVIDER` | `openai` if `OPENAI_API_KEY` is set, else `anthropic` if `ANTHROPIC_API_KEY` is set, else `none` | `openai`, `anthropic` or `none`. |
| `USIE_AI_MODEL` | `gpt-6-luna` (OpenAI) / `claude-opus-5-5` (Anthropic) | Model identifier sent to the provider. It must support structured outputs. |
| `USIE_AI_EFFORT` | `medium` | Reasoning effort: `low`, `medium`, `high`, `xhigh` or `max` (OpenAI also accepts `none` and `minimal` where the model does). `off` sends none, for models without reasoning. Higher costs more and takes longer. |
| `USIE_AI_DAILY_TOKEN_BUDGET` | `2000000` | Tokens per organization per UTC day (input, output and cache reads). |
| `USIE_AI_USER_REQUESTS_PER_HOUR` | `30` | Questions per user per hour. |
| `USIE_AI_MAX_CONCURRENT` | `4` | Answers (and, separately, change proposals) generated at the same time by one API process. |
| `USIE_AI_CHANGES_PER_HOUR` | `10` | AI change proposals per user per hour. Proposals share the daily token budget with answers. |
| `USIE_SECRET_KEY` | — | 32 random bytes in base64 (`openssl rand -base64 32`). Encrypts stored repository access tokens (AES-256-GCM, bound to the repository) and signs GitHub setup links. Needed for private repositories and the GitHub App. Keep it: tokens stored with one key cannot be decrypted with another. API and workers need the same value. |
| `USIE_GITHUB_APP_ID`, `USIE_GITHUB_APP_SLUG` | — | The GitHub App's numeric id and URL name. All `USIE_GITHUB_*` values are set together or not at all; with them the API and workers use the app. |
| `USIE_GITHUB_APP_PRIVATE_KEY` | — | The app's private key: PEM text, PEM with literal `\n`, or the PEM in base64. |
| `USIE_GITHUB_WEBHOOK_SECRET` | — | The app's webhook secret; every webhook must be signed with it. |
| `USIE_GITHUB_CLIENT_ID`, `USIE_GITHUB_CLIENT_SECRET` | — | The app's OAuth credentials, used to confirm that the person installing the app can access the installation. |
| `USIE_GITHUB_API_URL`, `USIE_GITHUB_WEB_URL` | `https://api.github.com`, `https://github.com` | For GitHub Enterprise Server. |
| `USIE_STRIPE_SECRET_KEY` | — | Stripe secret key (`sk_live_…`, or `sk_test_…` for test mode). Billing is on only when this, `USIE_STRIPE_WEBHOOK_SECRET`, at least one price and `USIE_PUBLIC_URL` are set; a partial configuration stops the API from starting. Without billing no plan limits apply. API process only. |
| `USIE_STRIPE_WEBHOOK_SECRET` | — | Signing secret (`whsec_…`) of the Stripe webhook endpoint `https://<api>/api/v1/billing/webhook`. |
| `USIE_STRIPE_PRICE_TEAM`, `USIE_STRIPE_PRICE_BUSINESS` | — | Stripe price ids (`price_…`) of recurring prices for the Team and Business plans. A plan without a price is shown but cannot be subscribed to. |
| `USIE_STRIPE_API_URL` | `https://api.stripe.com` | For tests. |
| `USIE_PUBLIC_URL` | — | Public `https://` address of the web app, used in emailed links and in the links of pull request checks and comments (for example `https://usie.example.com`). Required for email and billing (Checkout returns there). |
| `USIE_SMTP_ADDR` | — | SMTP submission server as `host:port` (for example `smtp.example.com:587`). Email is on only when this, `USIE_SMTP_FROM` and `USIE_PUBLIC_URL` are set. |
| `USIE_SMTP_FROM` | — | Sender address, for example `USIE <usie@example.com>`. |
| `USIE_SMTP_USERNAME` / `USIE_SMTP_PASSWORD` | — | Submission credentials. Store the password as a secret. They are only sent after STARTTLS; a server that does not offer it is refused. Without email, invitation and reset links are shown to administrators to share. |
| `USIE_VULN_SOURCE` | `osv` | Workers: `osv` checks exact dependency versions against the OSV vulnerability database; `off` disables the check. Package names, ecosystems and versions are sent to the service; no source code is. Results are cached for 12 hours. |
| `USIE_OSV_URL` | `https://api.osv.dev` | Workers: OSV API base URL, for a mirror or proxy. |
| `USIE_SANDBOX` | `none` | Workers: `bubblewrap` enables verification runs (needs `bwrap` and `prlimit`, and unprivileged user namespaces). `none` disables them. |
| `USIE_SANDBOX_NETWORK` | `false` | Workers: let sandboxed builds reach the network. Off means no dependency downloads and no way for tested code to send data out. |
| `USIE_SANDBOX_TIMEOUT` | `10m` | Workers: wall-clock limit of one sandboxed command. |
| `USIE_SANDBOX_MEMORY_BYTES` | `8589934592` | Workers: address-space limit of one sandboxed command (runtimes such as Go and the JVM reserve large virtual ranges). |
| `USIE_SANDBOX_READONLY_PATHS` | — | Workers: colon-separated absolute paths of toolchains outside `/usr` (e.g. `/opt/go`) to mount read-only; their `bin` directories are added to `PATH`. |
