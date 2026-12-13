# First-Time User Manual: Step-by-Step Setup, Settings & Manual Workflow

Welcome to **Jobber**! This guide walks a brand-new user from an empty config to discovering, scoring, and applying to jobs safely—starting in **Manual / Discovery Mode** (recommended for your first week) and graduating to **Assisted Headed-Browser Mode** when you are ready.

---

## 1. Understand the 3 Modes Before Starting

| Mode (`automation.mode`) | What Jobber Does | Who Fills & Submits the Form? | When to Use |
|---|---|---|---|
| **`discovery`** *(Default Day 1)* | Polls ATS boards + parses LinkedIn/Indeed/Naukri job alerts, deduplicates, scores every job `0–100`, and builds a **Manual Answer Pack** from your verified facts. | **You** open the link, paste from the Answer Pack, submit by hand, and tick "Resolved / Applied" in the Manual Queue. | **Start here on Day 1** (and permanently for LinkedIn, Indeed, Naukri & Wellfound per Decision D1). |
| **`assisted`** | Everything above, plus opens a **headed Chromium window** on employer ATS sites (Greenhouse, Lever, Ashby), fills fields, reads back every DOM value, and pauses at `awaiting_approval`. | **Jobber fills**, **You review & click Approve** (and you solve any CAPTCHA/unknown question in the open browser). | Once your `config/profile.yaml` has zero `null` gaps and you tested on the Local Mock ATS. |
| **`autonomous`** | Auto-submits on employer ATS boards **only** when match score >= `80` and that ATS adapter has completed **20 consecutive Assisted applications with 0 field corrections**. | Jobber (gated by Policy Engine `SubmitToken`, daily caps, and strong evidence verification). | Only after 20 clean Assisted applications on an ATS. |

> **Safety Lock (`dry_run: true`)**: By default, `dry_run` is `true` in `.env` and `config/rules.yaml`. While `dry_run` is `true`, Jobber can discover jobs, prepare Manual Answer Packs, and even test-fill forms in Assisted mode, **but the Policy Engine refuses to issue a `SubmitToken`**, making accidental submission impossible.

---

## 2. Prerequisites

- **Required right now (for Manual / Discovery Mode & Web Dashboard):**
  - **Go 1.21+** (`go version`)
- **Optional (only when you turn on Assisted Browser Form-Fill or Production Postgres/Temporal):**
  - **Python 3.11+** with `pip install -r worker/requirements.txt` and `playwright install chromium`
  - **Docker Desktop** (`docker compose up -d` for PostgreSQL 16 + `pgvector` and Temporal)
  - **Ollama** (local free LLM at `http://127.0.0.1:11434`) or an API key (`OPENAI_API_KEY` / `GEMINI_API_KEY`) for narrative drafting

---

## 3. Step-by-Step First-Time Setup (10 Minutes)

### Step 1 — Initialize Your Local Config & Secrets

Open PowerShell in `d:\cloude\jobber` and run:

```powershell
cd d:\cloude\jobber\go
go run ./cmd/cli init
```

This creates three gitignored files:
1. `d:\cloude\jobber\.env` — pre-populated with a fresh random **`JOBBER_AUTH_TOKEN`** (your Web Dashboard password), a cryptographic Policy Engine HMAC secret, and a 32-byte AES-256-GCM Vault key. **Copy the printed `JOBBER_AUTH_TOKEN`!**
2. `d:\cloude\jobber\config\profile.yaml` — your personal candidate facts & project stories.
3. `d:\cloude\jobber\config\rules.yaml` — your job search filters, blocklists, automation caps, domain policies, and company watchlist.

 It also creates `./resumes/`, `./data/`, and `./artifacts/` (all excluded from git).

---

### Step 2 — Configure `config/profile.yaml` (Eliminate `null` Gaps)

Open `d:\cloude\jobber\config\profile.yaml` in your editor.

> **Golden Rule:** In Jobber, **`null` means "ASK ME, NEVER GUESS."** If `skills[Go].years` or `notice_period_days` is left as `null`, Jobber will never invent a number—it will place the question in your **Manual Queue**.

Fill in every field accurately:

```yaml
candidate:
  name: "Vikas Panchal"
  email: "your.real.email@gmail.com"
  phone: "+91-9876543210"
  location: "Bengaluru, India"
  linkedin_url: "https://www.linkedin.com/in/your-handle"
  github_url: "https://github.com/your-handle"
  portfolio_url: null                  # Leave null if you don't have one
  total_experience_years: 5
  current_title: "Backend Software Development Engineer"
  current_company: "Your Current Employer"
  highest_degree: "B.Tech in Computer Science"

  skills:
    - {name: Go,         years: 4}     # Replace every null with verified years!
    - {name: Java,       years: 3}
    - {name: Kafka,      years: 3}
    - {name: PostgreSQL, years: 5}
    - {name: Kubernetes, years: 3}

  compensation:
    current_ctc: 2800000               # Annual INR (or leave null to always be asked)
    expected_ctc: 3800000
    currency: INR

  notice_period_days: 30

  work_authorization:
    IN:
      authorized: true
      needs_sponsorship: false

  default_resume:
    label: "Backend_SDE_Primary"
    file_path: "./resumes/resume.pdf"
```

Also add **8–10 real `project_stories`** (`problem`, `role`, `decision`, `result`, `technologies`, and set `verified: true`). Narrative answers ("Tell us about a challenging system you built") are drafted **strictly** from these verified stories—Jobber's second-pass grounding checker automatically blocks any metric, employer, or technology not written here.

Now verify your profile with the built-in config doctor:

```powershell
cd d:\cloude\jobber\go
go run ./cmd/cli doctor
```

It will report `[OK] Zero null fields remaining` or list any remaining `null` fields.

---

### Step 3 — Place & Import Your Resume

Copy your PDF or DOCX resume into `d:\cloude\jobber\resumes\resume.pdf`, then register its SHA-256 fingerprint:

```powershell
cd d:\cloude\jobber\go
go run ./cmd/cli import-resume --file ..\resumes\resume.pdf --label Backend_SDE_Primary
```

---

### Step 4 — Review `config/rules.yaml` (Filters, Watchlist & Manual Rules)

Open `d:\cloude\jobber\config\rules.yaml` and review the four sections:

1. **`preferences`**:
   - `titles`: Target roles (e.g., `Backend Engineer`, `Senior Software Engineer`, `SDE`).
   - `locations`: Allowed cities / remote tags (`Bengaluru`, `Remote - India`). Any job outside these locations is rejected in Stage 1 with a clear explanation.
   - `work_modes`: `[remote, hybrid]` (rejects explicit `onsite` roles if omitted).
   - `experience_range`: `[3, 8]`.
   - `company_blocklist`: Add your current employer and any companies you want skipped!
   - `keyword_blocklist`: `["unpaid", "commission only"]`.
2. **`automation`**:
   - Keep `mode: discovery` and `dry_run: true` for your first sessions!
   - `shortlist_min_score: 65` — jobs scoring 65+ out of 100 are automatically shortlisted.
   - `daily_submit_cap: 15` and `per_company_cap_30d: 2` — prevents over-applying.
   - `daily_llm_budget_usd: 2.00` — hard daily spend limit enforced in code.
   - `always_ask`: Categories (`salary`, `work_authorization`, `sponsorship`, `demographic`, `criminal_history`, `legal_declaration`, `free_text_new`) that **always** pause for your explicit choice unless pre-approved for that exact scope.
3. **`domain_policies`**:
   - `linkedin.com`, `indeed.com`, `naukri.com`, and `wellfound.com` are permanently locked to `manual` (Decision D1) so your accounts are never put at risk.
   - Employer ATS domains (`boards.greenhouse.io`, `jobs.lever.co`, `jobs.ashbyhq.com`) are allow-listed. Any unknown domain defaults to `manual` until you add it.
4. **`watchlist`**:
   - Add target companies whose public Greenhouse, Lever, or Ashby boards you want polled every 6 hours:
     ```yaml
     watchlist:
       - name: "Stripe"
         ats_type: "greenhouse"      # greenhouse | lever | ashby | mock
         board_token: "stripe"       # From https://boards.greenhouse.io/<board_token>
         policy: "assisted"
         enabled: true
     ```

---

## 4. All `.env` Settings Reference

| Variable | Default | Purpose |
|---|---|---|
| `JOBBER_BIND_ADDR` | `127.0.0.1:8080` | Localhost address for API & Web Dashboard (refuses `0.0.0.0` for security). |
| `JOBBER_AUTH_TOKEN` | *(generated by `init`)* | Password token required by the Web Dashboard and REST API. |
| `JOBBER_STORE_DRIVER` | `local` | `local` uses `./data/state.json` (no Docker needed); `postgres` uses PostgreSQL 16 + `pgvector`. |
| `DATABASE_URL` | `postgres://jobber:...` | Used when `JOBBER_STORE_DRIVER=postgres`. |
| `JOBBER_VAULT_KEY_B64` | *(generated by `init`)* | Base64 32-byte AES-256-GCM key encrypting `site_accounts` secrets & sessions. |
| `JOBBER_POLICY_SIGNING_SECRET` | *(generated by `init`)* | HMAC-SHA256 secret used by Policy Engine to sign single-use `SubmitToken`s. |
| `JOBBER_DRY_RUN` | `true` | Hard safety lock: when `true`, no `SubmitToken` can ever be minted. |
| `PYTHON_WORKER_URL` | `http://127.0.0.1:8090` | Local URL of the Python Headed Playwright Worker (used in `assisted` / `autonomous` modes). |
| `PLAYWRIGHT_HEADLESS` | `false` | Keep `false` so you can watch form fills and solve CAPTCHAs directly in the browser. |
| `LLM_PROVIDER` | `ollama` | `ollama` (free local), `openai`, `gemini`, or `mock`. |
| `GMAIL_ENABLED` | `false` | Enable after setting `GMAIL_CLIENT_ID` for Desktop OAuth PKCE (`gmail.readonly` only). |

---

## 5. How to Start & Use Manual Mode (First-Time Walkthrough)

### Step A — Start the Local Mock ATS (Safe Sandbox Target)

Never test on real employers! Open **Terminal 1** and run the built-in Mock ATS server:

```powershell
cd d:\cloude\jobber\go
go run ./cmd/mockats
```

This starts a realistic employer job board and multi-step application portal on `http://127.0.0.1:8095`.

### Step B — Start the Jobber API & Web Dashboard

Open **Terminal 2** and start the control plane:

```powershell
cd d:\cloude\jobber\go
go run ./cmd/api
```

Open **http://127.0.0.1:8080** in your browser:
1. Paste your **`JOBBER_AUTH_TOKEN`** (from `.env`) into the top-right box and click **Connect**.
2. Review the top banner: if any `null` fields remain in `config/profile.yaml`, the amber checklist banner shows them immediately.

### Step C — Discover & Score Jobs

1. Click **Run Discovery** in the top header (or run `go run ./cmd/cli discover` in a terminal).
2. Jobber polls your enabled watchlist (`Local Mock Corp` on `127.0.0.1:8095`), deduplicates postings, runs Stage 1 hard filters + Stage 2 weighted scoring (`0–100`), and auto-shortlists high-fit roles (`>= 65`).
3. Switch to the **Jobs** tab:
   - Notice `Senior Backend Software Engineer (Go & Kafka)` scores **85+/100** with a transparent breakdown (`Skills 35/35, Experience 20/20...`).
   - Notice `Onsite Frontend Intern (Unpaid)` scores **0/100** with explicit Stage 1 rejection reasons (`blocked keyword 'unpaid'`, `location outside configured locations`, `work mode 'onsite'`).

### Step D — Manual Mode for LinkedIn, Indeed, Naukri & Wellfound Alerts

Because LinkedIn, Indeed, and Naukri ban automated bots (Decision D1), you use Jobber's **Manual Answer Pack** workflow for them:

1. On the **Overview** tab, find **Quick Manual Alert Ingest** (or use `go run ./cmd/cli ingest-alert`).
2. Select `LinkedIn Alert` and paste a job line:
   ```text
   Senior Backend Engineer (Go, Kafka) | Razorpay | Bengaluru | https://www.linkedin.com/jobs/view/987654
   ```
3. Click **Score & Create Manual Answer Pack**.
4. Go to the **Jobs** tab -> click **Prepare / Apply** (or **Run / Prepare**) on that job.
5. A modal opens displaying your **Prepared Manual Answer Pack**—every standard field (`Full Name`, `Email`, `Phone`, `Location`, `Current Title`, `Total Experience`, `Notice Period`, etc.) pre-populated strictly from your verified facts, with any `null` fact clearly marked `[NEEDS YOUR INPUT]`.
6. Click **Open Direct Apply URL**, complete the application by hand on LinkedIn/Indeed/Naukri pasting from your Answer Pack, then go to the **Manual Queue** tab:
   - Enter your confirmation note (e.g., `"Applied on LinkedIn, confirmation email received"`).
   - Tick **`I applied manually & received confirmation`**.
   - Click **Resolve Task**.
7. The application moves to **`applied`** with strong recorded evidence and appears in your funnel metrics and CSV/Excel exports!

### Step E — Prefer the Terminal? Complete CLI Manual Workflow

You can perform the entire manual workflow from PowerShell without even opening the browser dashboard:

```powershell
cd d:\cloude\jobber\go

# 1. Discover & score watchlist boards
go run ./cmd/cli discover

# 2. Or ingest a LinkedIn / Indeed / Naukri job alert
go run ./cmd/cli ingest-alert --from jobs@linkedin.com --body "Senior Go Engineer | Acme | Bengaluru | https://www.linkedin.com/jobs/view/555"

# 3. View top scored jobs (note the [Posting #<ID>] printed for each job)
go run ./cmd/cli jobs --min-score 65

# 4. Generate Manual Answer Pack & queue task using the Posting ID from step 3
go run ./cmd/cli apply <posting_id>

# 5. View pending Manual Queue tasks (note the [Task #<ID>] printed for each task)
go run ./cmd/cli tasks

# 6. Mark the task resolved & verified applied after submitting by hand
go run ./cmd/cli resolve <task_id> --answer "Submitted manually; confirmation received" --mark-applied

# 7. Export all tracked applications to Excel (.xlsx) or CSV
go run ./cmd/cli export --format xlsx --out ..\data\applications.xlsx
```

---

## 6. Graduating to Assisted Mode (Headed Browser Pre-Fill)

Once you are comfortable with Manual / Discovery Mode and want Jobber to pre-fill employer ATS forms (Greenhouse, Lever, Ashby, or Local Mock ATS) in a visible browser window:

1. **Install the Python Browser Worker on your host:**
   ```powershell
   cd d:\cloude\jobber
   python -m venv .venv
   .\.venv\Scripts\Activate.ps1
   pip install -r worker/requirements.txt
   playwright install chromium
   python -m worker.server
   ```
2. **Switch Mode to `assisted`:**
   - In the Web Dashboard -> **Settings & Export**, change **Mode** to `assisted` (keep `Dry-Run` ticked for your first test!) and click **Save Settings**.
3. **Test on Local Mock Corp (`127.0.0.1:8095`):**
   - Click **Start / Run** on the Mock Corp application.
   - Watch Chromium open visibly on your desktop, fill every field from verified facts, and read back every DOM value to confirm accuracy.
   - If the page shows a **CAPTCHA**, **MFA prompt**, **legal declaration checkbox**, or **unknown question**, Jobber immediately stops touching the page, leaves the browser window open for you, and creates a **Manual Queue** task.
   - When all fields pass read-back verification, status becomes **`awaiting_approval`**.
4. **Live Assisted Submit (when ready for real Greenhouse/Lever/Ashby boards):**
   - Set `JOBBER_DRY_RUN=false` in `.env` and uncheck `Dry-Run` in **Settings**.
   - After inspecting the filled browser form and recorded answers, click **Approve Submit**.
   - The Policy Engine records `submit_intent_at`, mints a single-use 3-minute HMAC `SubmitToken`, clicks Submit **once**, captures a screenshot + HTTP/page evidence, and sets status to **`applied`** (if strong evidence) or **`unconfirmed`** (watching email for 48h).

---

## 7. Optional Production Upgrades

### A. Switch from Local JSON Store to PostgreSQL 16 + `pgvector` + Temporal
1. Start Docker Desktop and run:
   ```powershell
   cd d:\cloude\jobber
   docker compose up -d
   ```
   *(PostgreSQL auto-applies `migrations/001_init.sql`; Temporal UI is available at `http://127.0.0.1:8233`.)*
2. In `.env`, change:
   ```ini
   JOBBER_STORE_DRIVER=postgres
   JOBBER_ORCHESTRATOR=temporal
   ```
3. Restart `go run ./cmd/api` and `go run ./cmd/worker`.

### B. Connect Gmail (`gmail.readonly` Only) for Alerts, Confirmations & OTPs
1. Create a personal project in Google Cloud Console -> enable **Gmail API**.
2. Create an **OAuth 2.0 Client ID** of type **Desktop app**.
   - *Tip from Section 10:* Google OAuth apps in **Testing** expire refresh tokens every 7 days. Move your personal OAuth consent screen to **In production** (unverified) for uninterrupted personal use.
3. Put `GMAIL_CLIENT_ID=<your-client-id>` and `GMAIL_ENABLED=true` in `.env`, then run:
   ```powershell
   cd d:\cloude\jobber\go
   go run ./cmd/cli gmail-auth
   ```
   Jobber requests **only** `https://www.googleapis.com/auth/gmail.readonly`.

---

## 8. Emergency Controls & Privacy Wipe

- **Pause Everything Instantly (Kill Switch):** Click **Pause (Kill Switch)** in the top-right of the Web Dashboard (or `POST /control/pause`). Immediately halts scheduled runs and blocks all `SubmitToken` issuance.
- **One-Command Backup & Full Wipe:**
  ```powershell
  cd d:\cloude\jobber\go
  go run ./cmd/cli wipe --export-first
  ```
  Saves a timestamped CSV backup of your application history and wipes all database tables and screenshot/trace artifacts.
