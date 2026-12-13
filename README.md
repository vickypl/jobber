# Jobber — Local-First Job Search & Application Agent

A local-first, single-user job discovery, deterministic scoring, and evidence-verified application agent implementing [`Requirement.md`](./Requirement.md).

- **Step-by-Step First-Time User Manual:** [`docs/runbooks/FIRST_TIME_USER_MANUAL.md`](./docs/runbooks/FIRST_TIME_USER_MANUAL.md)
- **Architecture Overview:** [`docs/architecture/OVERVIEW.md`](./docs/architecture/OVERVIEW.md)
- **ADR 001 (Trust Boundaries & Evidence):** [`docs/adr/001-trust-boundaries-and-evidence.md`](./docs/adr/001-trust-boundaries-and-evidence.md)
- **OpenAPI 3.1 Spec:** [`api/openapi.yaml`](./api/openapi.yaml)

## Core Guarantees

- **Safe Platform Strategy (D1 & D2):** LinkedIn, Indeed, Naukri, and Wellfound are **permanently manual** (discovered via job alerts and prepared with grounded **Manual Answer Packs**). Browser automation targets employer ATS forms (`Greenhouse`, `Lever`, `Ashby`, plus assisted `Workday`, `Oracle`, and generic portals).
- **Zero Fabricated Facts (F7 & Section 8):** Every filled or drafted value cites verified `candidate_facts` or scoped `approved_answers`. Any `null` profile value escalates to the **Manual Queue**—never guessed. A second-pass grounding check rejects ungrounded numbers, employers, or technologies, and `"Why this company?"` answers are isolated by company scope.
- **Policy-Gated Single Submit (Section 3.1 & 14):** The LLM never receives secrets/OTPs and cannot submit forms. Only the Go **Policy Engine** can mint a short-lived HMAC `SubmitToken` after recording `submit_intent_at`. Crash recovery never resubmits after `submit_intent_at`.
- **Truthful Status (D4 & Section 9.3):** `applied` requires **strong evidence** (portal listing, confirmation email, or confirmation page + HTTP 2xx submit response together). Weak evidence records `unconfirmed`.
- **Zero Anti-Bot Bypasses (D6):** Standard headed Playwright Chromium with 1 isolated context per employer domain and outbound domain allow-listing. CAPTCHAs and MFA prompts keep the browser open and notify you in the Manual Queue.

## 60-Second First-Time Quickstart (Manual / Discovery Mode)

```powershell
# 1. Initialize .env (with random auth token & AES-256 vault key) + config/*.yaml
cd go
go run ./cmd/cli init

# 2. Edit ../config/profile.yaml to replace `null` fields, then audit your config
go run ./cmd/cli doctor

# 3. (Optional Terminal 1) Start the safe Local Mock ATS on http://127.0.0.1:8095
go run ./cmd/mockats

# 4. (Terminal 2) Start the Go API + Web Dashboard on http://127.0.0.1:8080
go run ./cmd/api
```

Open **http://127.0.0.1:8080**, paste your `JOBBER_AUTH_TOKEN` from `.env`, and click **Run Discovery**!

See [`docs/runbooks/FIRST_TIME_USER_MANUAL.md`](./docs/runbooks/FIRST_TIME_USER_MANUAL.md) for the complete walkthrough of every setting, LinkedIn/Indeed/Naukri Manual Answer Packs, Assisted Playwright setup, Gmail OAuth PKCE, and PostgreSQL/Temporal Docker Compose deployment.

## Repository Layout

```text
├── README.md
├── Requirement.md
├── docker-compose.yml          # PostgreSQL 16 (pgvector) + Temporal + Temporal UI
├── Makefile
├── .env.example
├── config/
│   ├── profile.example.yaml    # Candidate profile, skills, work auth, project stories
│   └── rules.example.yaml      # Preferences, caps, LLM budget, domain policies, watchlist
├── api/openapi.yaml            # REST API specification
├── migrations/001_init.sql     # Full PostgreSQL + pgvector schema
├── go/
│   ├── cmd/{api,worker,cli,mockats}/
│   └── internal/{api,config,dedup,discovery,export,mail,matching,notify,policy,profile,qa,redact,store,vault,workflow}/
├── worker/                     # Python 3.11+ Playwright headed browser, resume parser, LLM & QA worker
│   ├── activities/
│   ├── adapters/{base,greenhouse,lever,ashby,workday,oracle,generic}.py
│   ├── browser/
│   ├── llm/{gateway,prompts,schemas}.py
│   ├── matching/
│   ├── qa/
│   ├── resume/
│   └── tests/
├── web/index.html              # Single-user localhost Web Dashboard (6 tabs)
├── testdata/{fixtures,mock-ats,evals}/
└── docs/{architecture,adr,runbooks}/
```
