# Autonomous Job Search and Application Agent: End-to-End Build Plan

Version 1.0 | 13 December 2026

## 0. Decisions to accept before building

| # | Decision | Reason |
|---|---|---|
| D1 | **No auto-submit on LinkedIn, Indeed or Naukri.** Discover through their email alerts; you apply by hand with prepared answers. | LinkedIn bars bots. Indeed bars automating Indeed Apply outside its official tooling. Naukri bars automated crawling and access outside the interfaces it provides. A banned profile costs more than the time saved. |
| D2 | **Autonomous apply targets employer ATS pages**, starting with Greenhouse, Lever and Ashby. | They offer public job-listing APIs and simpler forms. |
| D3 | **Deterministic code does the clicking. The LLM only interprets.** | Easier to test, verify and secure than a free-running browser agent. |
| D4 | **"Success" needs evidence**, never just a click on Submit. | Your main reliability requirement. |
| D5 | **Local-first, single user.** Headed browser on your own machine. | Keeps PII local and lets you solve CAPTCHAs yourself. |
| D6 | **No stealth plugins, proxy rotation or CAPTCHA solvers.** | These bypass access controls, which your spec forbids. |

Expect some applications to stop at a CAPTCHA, an unknown question or a legal declaration. Design the manual queue as a core feature, not an error path.

The absence of an explicit ban on an employer site is not permission. Check each site's terms and keep a per-domain policy.

---

## 1. Requirements

### 1.1 Functional

| ID | Requirement | Priority |
|---|---|---|
| F1 | Import resume (PDF/DOCX), extract a structured profile, allow overrides | Must |
| F2 | All preferences and restrictions in config, not code | Must |
| F3 | Discover jobs from ATS APIs, career pages and email alerts | Must |
| F4 | Score each job 0-100 with reasons | Must |
| F5 | Deduplicate across sources; never apply twice | Must |
| F6 | Fill multi-step forms, upload resume, handle dynamic fields | Must |
| F7 | Answer questions only from verified facts; escalate unknowns | Must |
| F8 | Create and reuse per-employer accounts | Should |
| F9 | Read OTPs and verification links from Gmail | Should |
| F10 | Discovery, Assisted and Autonomous modes | Must |
| F11 | Track every job, application, answer, error and evidence | Must |
| F12 | Dashboard, links to postings, CSV/Excel export | Must |
| F13 | Scheduled runs, resume after interruption, safe retries | Must |

### 1.2 Non-functional

| Area | Target |
|---|---|
| Accuracy | Zero fabricated facts. Every filled value traces to a profile fact or an approved answer. |
| Safety | Zero duplicate submissions. Zero submissions outside configured rules. |
| Truthful status | Zero false "Successfully Applied" records. |
| Recoverability | A killed worker resumes without resubmitting. |
| Security | Secrets encrypted at rest; OTPs and passwords never logged. |
| Extensibility | A new ATS is one adapter plus its test fixtures. |
| Cost | Daily LLM spend cap, enforced in code. |

### 1.3 Success metrics
- Share of attempted applications that reach verified submission, per ATS
- Share needing manual help, by reason
- Field correction rate during Assisted mode
- Interview rate per 100 applications, by match-score band. This is the metric that matters; volume is not.

### 1.4 Out of scope for v1
Multi-user SaaS, mobile app, auto-messaging recruiters, completing assessments or video interviews.

---

## 2. Platform strategy

| Platform | Discovery | Apply | Phase |
|---|---|---|---|
| Greenhouse | Public Job Board API | Browser, autonomous | 2 |
| Lever | Public Postings API | Browser, autonomous | 3 |
| Ashby | Public Job Posting API | Browser, autonomous | 3 |
| Workday | Career-site pages per employer | Browser, assisted first | 4 |
| Oracle Recruiting Cloud | Career-site pages | Browser, assisted first | 5 |
| Microsoft Careers | Career site, alerts | Assisted | 5 |
| Custom portals | Page fetch plus LLM extraction | Generic adapter, assisted only | 5 |
| LinkedIn, Indeed, Naukri | Job alert emails via Gmail | **Manual**, with answer pack | 1 |
| Wellfound | Alert emails | Manual until terms are reviewed | 1 |

The official apply APIs of ATS vendors generally need the **employer's** credentials, so candidates use the web form.

**Promotion rule:** an adapter moves from Assisted to Autonomous only after 20 consecutive reviewed applications with no field corrections.

---

## 3. Architecture

```mermaid
flowchart TB
    UI[Web Dashboard] --> API[Go API Service]
    CLI[CLI] --> API
    API --> DB[(PostgreSQL + pgvector)]
    API --> T[Temporal Server]
    T --> GW[Go Worker: discovery, dedup, policy, email]
    T --> PW[Python Worker: browser, matching, QA]
    GW --> SRC[ATS APIs and career pages]
    GW --> GM[Gmail API]
    PW --> BR[Playwright Chromium, headed]
    BR --> ATS[Employer ATS sites]
    PW --> LLM[LLM Gateway]
    GW --> DB
    PW --> DB
    PW --> FS[(Encrypted artifact store)]
```

### 3.1 Trust boundaries
- Job descriptions, web pages and emails are **untrusted input**. They can carry prompt injection.
- The LLM never receives passwords, tokens or OTPs.
- The LLM returns structured data validated against a schema. It cannot trigger submission.
- The **Policy Engine** (plain code) is the only component that can authorise a submit.
- The browser may only send candidate data to the domains allowed for that application.

---

## 4. Technology stack

| Layer | Choice | Why | Alternative rejected |
|---|---|---|---|
| Control plane | Go (chi or Gin, sqlc, pgx) | Your core stack; strong for services and concurrency | All-Python: simpler, a fair choice if speed matters most |
| Browser and AI worker | Python 3.12, Playwright, Pydantic | Best browser-agent and LLM library support | Selenium: weaker waiting, tracing and context isolation |
| Orchestration | Temporal (Go and Python SDKs) | Durable workflows, retries, schedules, signals for human approval | Cron plus queue: you would rebuild all of this |
| AI loop | Plain structured-output calls | Temporal already holds state | LangGraph: add only if the form-reasoning loop grows complex |
| Fallback navigation | browser-use, sandboxed | Unknown layouts in Assisted mode | Using it as the main engine: costly and hard to verify |
| Database | PostgreSQL 16+ with pgvector | Relational integrity plus embeddings | Separate vector DB: unnecessary at this scale |
| Dashboard | Next.js, or Go templates with HTMX | HTMX is faster to ship for one user | |
| LLM | Provider-agnostic interface: small model for extraction, stronger model for written answers | Swap on cost or quality; local Ollama optional | Hard-coding one provider |
| Resume parsing | pdfplumber, python-docx, then LLM to JSON | You review the result once | |
| Observability | OpenTelemetry, structured logs, Playwright traces | Debug failed forms after the fact | |
| Packaging | Docker Compose; browser worker on the host | Headed browser is easier outside a container | Kubernetes, Kafka, Redis: not needed for one user |

---

## 5. Components

| Component | Responsibility | Key output |
|---|---|---|
| Profile Service | Resume ingest, fact store, overrides, versioning | `candidate_facts` |
| Source Connectors | Fetch listings, normalise, rate-limit | `job_postings` |
| Deduplicator | Group the same role across sources | `job_groups` |
| Matcher | Hard filters, then scoring | `match_results` |
| Policy Engine | Mode, restrictions, daily caps, approvals | allow / ask / deny |
| Application Orchestrator | Temporal workflow per application | state transitions |
| ATS Adapters | Platform-specific navigation and verification | evidence |
| Question Engine | Classify, retrieve, draft, ground-check | answers or escalation |
| Credential Vault | Encrypted accounts and sessions | secrets on demand |
| Mail Service | OTP, links, confirmations, alerts, status updates | events |
| Notifier | Manual queue alerts (desktop, Telegram or email) | tasks |
| Dashboard | Review, approve, track, export | UI |

---

## 6. Candidate profile and rules

```yaml
candidate:
  name: "Vikas Panchal"
  location: "Bengaluru, India"
  total_experience_years: 5        # verify exact figure
  current_title: "Backend Software Development Engineer"
  skills:
    - {name: Go,         years: null}   # fill in; agent must not guess
    - {name: Java,       years: null}
    - {name: Kafka,      years: null}
    - {name: PostgreSQL, years: null}
    - {name: Kubernetes, years: null}
  compensation: {current_ctc: null, expected_ctc: null, currency: INR}
  notice_period_days: null
  work_authorization:
    IN: {authorized: null, needs_sponsorship: null}

preferences:
  titles: ["Backend Engineer", "Software Engineer II", "Senior Software Engineer", "SDE"]
  locations: ["Bengaluru", "Remote - India"]
  work_modes: [remote, hybrid]
  experience_range: [3, 8]
  company_blocklist: []
  keyword_blocklist: ["unpaid", "commission only"]

automation:
  mode: assisted                  # discovery | assisted | autonomous
  autonomous_min_score: 80
  shortlist_min_score: 65
  daily_submit_cap: 15
  per_company_cap_30d: 2
  daily_llm_budget_usd: 2.00
  always_ask: [salary, work_authorization, sponsorship, demographic,
               criminal_history, legal_declaration, free_text_new]
```

A `null` value means **ask**, never infer.

---

## 7. Discovery and matching

### 7.1 Discovery
1. Keep a watchlist of company boards (`ats_type`, `board_token`). Grow it from alert emails and links you add.
2. Poll every 6 hours with per-host rate limits and conditional requests.
3. Normalise to one `JobPosting` shape and hash the description to detect edits.
4. Mark postings closed when they disappear.

### 7.2 Deduplication
1. Exact: `(ats_type, board_token, external_id)`
2. Exact: canonical apply URL with tracking parameters removed
3. Fuzzy: same normalised company and location, similar title, description similarity above a threshold
4. Uncertain matches go to you. A unique constraint on `(candidate_id, job_group_id)` blocks a second application.

### 7.3 Scoring
**Stage 1, hard filters:** location, work mode, experience range, blocklists, already applied. A failure is rejected with the reason.

**Stage 2, weighted score:**

| Signal | Weight |
|---|---|
| Required skills covered | 35 |
| Experience and seniority fit | 20 |
| Title and role similarity | 15 |
| Semantic similarity (embeddings) | 10 |
| Domain and company preference | 10 |
| Compensation fit (neutral if unknown) | 10 |

The LLM extracts requirements and writes the explanation. Code computes the number, so scores are reproducible. Calibrate weights against 100 jobs you label yourself.

---

## 8. Question answering

```
question -> classify -> look up approved answer -> map to fact
         -> (free text) draft from retrieved facts -> grounding check
         -> policy check -> fill | ask you
```

| Class | Example | Handling |
|---|---|---|
| Direct fact | Notice period | Fill from fact store |
| Derived | Years of Go | Compute only from recorded data |
| Narrative | Challenging project | Draft from your project notes; approve first time |
| Sensitive | Salary, sponsorship, gender, disability | Your stored explicit choice, else ask |
| Legal | "I certify...", terms consent | Ask; store approval against a hash of the exact text |
| Unknown | Anything else | Ask |

Rules:
- Every answer records the fact IDs it used. No fact, no answer.
- A second check rejects claims (numbers, employers, technologies) absent from those facts.
- Reuse requires the same meaning **and** the same scope. A "Why this company?" answer is never reused across companies.

---

## 9. Application workflow

### 9.1 States

```mermaid
stateDiagram-v2
    [*] --> Discovered
    Discovered --> Shortlisted
    Shortlisted --> Ready
    Ready --> InProgress
    InProgress --> NeedsManual
    NeedsManual --> InProgress
    InProgress --> AwaitingApproval
    AwaitingApproval --> InProgress
    InProgress --> Submitting
    Submitting --> Applied
    Submitting --> Unconfirmed
    Unconfirmed --> Applied
    Unconfirmed --> NeedsManual
    InProgress --> Failed
    Applied --> Interview
    Applied --> Rejected
```

`AwaitingApproval` and `Unconfirmed` extend your status list. `Unconfirmed` prevents both false success and blind resubmission.

### 9.2 Execution lifecycle
1. Acquire a lock on `(candidate, job_group)`.
2. Re-check the job is open and policy still allows it.
3. Open an isolated browser context with the stored session.
4. Create an account or log in if required; complete email verification.
5. For each step: extract fields, map to facts, fill, **read back**, handle validation errors (maximum 3 attempts), save a checkpoint.
6. Upload the resume and correct anything the site's parser got wrong.
7. Run pre-submit review: all required fields set, read-back matches, no unapproved answers, domain allowed.
8. In Assisted mode, wait for your approval.
9. Write `submit_intent` to the database, then click Submit **once**.
10. Verify, store evidence, update status.

### 9.3 Submission verification

| Evidence | Strength |
|---|---|
| Application listed in the employer's candidate portal | Strong |
| Confirmation email matching company and role | Strong |
| Confirmation page **and** successful submit network response | Strong together |
| Only one of page text or network response | Weak |
| Button clicked | None |

`Applied` requires strong evidence. Otherwise the record is `Unconfirmed`; watch email for 48 hours, then ask you.

### 9.4 Adapter contract

```python
class ATSAdapter(Protocol):
    def detect(self, url: str, html: str) -> float: ...
    async def authenticate(self, page, account) -> AuthResult: ...
    async def extract_fields(self, page) -> list[FormField]: ...
    async def fill(self, page, field: FormField, value: Value) -> None: ...
    async def read_back(self, page, field: FormField) -> Value: ...
    async def validation_errors(self, page) -> list[FieldError]: ...
    async def advance(self, page) -> StepResult: ...
    async def submit(self, page, token: SubmitToken) -> None: ...
    async def verify(self, page) -> list[Evidence]: ...
```

`SubmitToken` is issued only by the Policy Engine.

**Locator priority:** adapter-specific stable attributes, then accessible role and label, then nearby text, then LLM mapping over the accessibility tree. Cache successful mappings by form fingerprint, and drop them when the form changes.

---

## 10. Gmail integration

| Item | Design |
|---|---|
| Auth | OAuth 2.0 Desktop client with PKCE and loopback redirect |
| Scope | `gmail.readonly` only |
| Token storage | OS keyring; never in the database in plain text or in git |
| Publishing status | **Testing** expires refresh tokens after 7 days. For personal use, move to **In production** (unverified). Google may require branding details first. |
| Fetching | Poll every 5-10 s only while a workflow waits; every 15 min otherwise |

**Matching an email to an application**
1. Use a per-employer alias such as `you+jobs-acme@gmail.com` where the site accepts it.
2. Require a received time after the trigger, an expected sender domain and a company match.
3. If two applications could match, ask. Run only one verification per employer at a time.
4. Open verification links only if their domain is on the application's allow list.

Extract OTPs with regex first. Keep them in memory, use once, mask in logs, screenshots and traces. Do not send email bodies containing codes to the LLM. MFA prompts that need your phone or authenticator always go to you.

The same service parses job alerts and flags likely rejections and interview invites for you to confirm.

---

## 11. Database schema

```sql
CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE candidates (
  id          BIGSERIAL PRIMARY KEY,
  full_name   TEXT NOT NULL,
  config      JSONB NOT NULL,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE candidate_facts (
  id           BIGSERIAL PRIMARY KEY,
  candidate_id BIGINT NOT NULL REFERENCES candidates(id),
  key          TEXT NOT NULL,
  value        JSONB NOT NULL,
  source       TEXT NOT NULL CHECK (source IN ('resume','user')),
  verified     BOOLEAN NOT NULL DEFAULT false,
  embedding    vector,
  updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (candidate_id, key)
);

CREATE TABLE resumes (
  id           BIGSERIAL PRIMARY KEY,
  candidate_id BIGINT NOT NULL REFERENCES candidates(id),
  label        TEXT NOT NULL,
  file_path    TEXT NOT NULL,
  sha256       TEXT NOT NULL,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (candidate_id, sha256)
);

CREATE TABLE companies (
  id          BIGSERIAL PRIMARY KEY,
  name        TEXT NOT NULL,
  norm_name   TEXT NOT NULL UNIQUE,
  ats_type    TEXT,
  board_token TEXT,
  policy      TEXT NOT NULL DEFAULT 'assisted'
              CHECK (policy IN ('manual','assisted','autonomous','blocked'))
);

CREATE TABLE job_groups (
  id         BIGSERIAL PRIMARY KEY,
  company_id BIGINT NOT NULL REFERENCES companies(id),
  norm_title TEXT NOT NULL,
  location   TEXT
);

CREATE TABLE job_postings (
  id            BIGSERIAL PRIMARY KEY,
  job_group_id  BIGINT NOT NULL REFERENCES job_groups(id),
  source        TEXT NOT NULL,
  external_id   TEXT NOT NULL,
  title         TEXT NOT NULL,
  description   TEXT,
  desc_hash     TEXT,
  posting_url   TEXT NOT NULL,
  apply_url     TEXT,
  location      TEXT,
  work_mode     TEXT,
  exp_min       NUMERIC(4,1),
  exp_max       NUMERIC(4,1),
  salary        JSONB,
  embedding     vector,
  discovered_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  closed_at     TIMESTAMPTZ,
  UNIQUE (source, external_id)
);

CREATE TABLE match_results (
  id             BIGSERIAL PRIMARY KEY,
  candidate_id   BIGINT NOT NULL REFERENCES candidates(id),
  job_posting_id BIGINT NOT NULL REFERENCES job_postings(id),
  score          SMALLINT NOT NULL CHECK (score BETWEEN 0 AND 100),
  breakdown      JSONB NOT NULL,
  explanation    TEXT NOT NULL,
  scorer_version TEXT NOT NULL,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (candidate_id, job_posting_id, scorer_version)
);

CREATE TABLE applications (
  id               BIGSERIAL PRIMARY KEY,
  candidate_id     BIGINT NOT NULL REFERENCES candidates(id),
  job_group_id     BIGINT NOT NULL REFERENCES job_groups(id),
  job_posting_id   BIGINT NOT NULL REFERENCES job_postings(id),
  resume_id        BIGINT REFERENCES resumes(id),
  status           TEXT NOT NULL CHECK (status IN (
                     'discovered','shortlisted','ready','in_progress',
                     'awaiting_approval','needs_manual','submitting',
                     'unconfirmed','applied','failed','rejected','interview')),
  ats_type         TEXT,
  workflow_id      TEXT UNIQUE,
  checkpoint       JSONB,
  submit_intent_at TIMESTAMPTZ,
  applied_at       TIMESTAMPTZ,
  created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (candidate_id, job_group_id)
);

CREATE TABLE approved_answers (
  id            BIGSERIAL PRIMARY KEY,
  candidate_id  BIGINT NOT NULL REFERENCES candidates(id),
  question_norm TEXT NOT NULL,
  answer        TEXT NOT NULL,
  scope         TEXT NOT NULL DEFAULT 'global',
  fact_ids      BIGINT[] NOT NULL DEFAULT '{}',
  embedding     vector,
  approved_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (candidate_id, question_norm, scope)
);

CREATE TABLE application_answers (
  id             BIGSERIAL PRIMARY KEY,
  application_id BIGINT NOT NULL REFERENCES applications(id),
  field_label    TEXT NOT NULL,
  value          TEXT,
  origin         TEXT NOT NULL CHECK (origin IN ('fact','approved','generated','user')),
  fact_ids       BIGINT[] NOT NULL DEFAULT '{}',
  read_back_ok   BOOLEAN NOT NULL DEFAULT false
);

CREATE TABLE application_events (
  id             BIGSERIAL PRIMARY KEY,
  application_id BIGINT NOT NULL REFERENCES applications(id),
  type           TEXT NOT NULL,
  detail         JSONB,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE evidence (
  id             BIGSERIAL PRIMARY KEY,
  application_id BIGINT NOT NULL REFERENCES applications(id),
  kind           TEXT NOT NULL,
  strength       TEXT NOT NULL CHECK (strength IN ('weak','strong')),
  artifact_path  TEXT,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE manual_tasks (
  id             BIGSERIAL PRIMARY KEY,
  application_id BIGINT NOT NULL REFERENCES applications(id),
  reason         TEXT NOT NULL,
  prompt         TEXT NOT NULL,
  resolution     JSONB,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  resolved_at    TIMESTAMPTZ
);

CREATE TABLE site_accounts (
  id            BIGSERIAL PRIMARY KEY,
  candidate_id  BIGINT NOT NULL REFERENCES candidates(id),
  domain        TEXT NOT NULL,
  username      TEXT NOT NULL,
  secret_enc    BYTEA NOT NULL,
  session_enc   BYTEA,
  UNIQUE (candidate_id, domain)
);

CREATE INDEX ON applications (status);
CREATE INDEX ON job_postings (discovered_at);
CREATE INDEX ON application_events (application_id, created_at);
```

---

## 12. API and dashboard

```
GET  /jobs?min_score=&status=&source=
GET  /applications?from=&to=&company=
GET  /applications/{id}            # answers, events, evidence
POST /applications/{id}/approve
POST /applications/{id}/cancel
GET  /tasks                        # manual queue
POST /tasks/{id}/resolve
PUT  /config
GET  /export?format=csv|xlsx
POST /control/pause                # kill switch
```

Screens: Overview (counts and funnel), Jobs, Applications (with posting and apply links), Manual Queue, Profile and Answers, Settings and Logs. Bind to localhost and require a login token. Escape spreadsheet formula characters in exports.

---

## 13. Security and privacy

- Encrypt secrets and sessions with a key held in the OS keyring.
- One browser context per employer, so cookies never cross sites.
- Redact PII and secrets from logs. Treat screenshots and traces as sensitive and delete them after 30 days.
- Send the LLM only the facts a question needs. Check the provider's data retention settings.
- Allow-list domains before any candidate data leaves.
- Strip page instructions from LLM authority: page text is data only.
- Never tick consent, certification or marketing boxes without a stored approval.
- Provide a one-command export and wipe.
- Keep real resumes, `.env` files and tokens out of git, especially if you publish the repo.

---

## 14. Failure handling

| Failure | Response |
|---|---|
| Network error, 5xx | Exponential backoff with jitter, maximum 5 |
| 429 or block page | Pause that domain; do not work around it |
| CAPTCHA or MFA | Keep the browser open, notify you, wait |
| Selector not found | Try next locator strategy, then manual |
| Validation error | Correct from facts, maximum 3, then manual |
| Session expired | Log in again, resume from checkpoint |
| Browser or worker crash | Temporal restarts; rebuild from the site's saved draft or replay steps |
| Crash after `submit_intent` | **Never resubmit.** Verify through portal and email |
| Job closed | Mark failed with reason |
| LLM outage or budget hit | Pause answering; discovery continues |
| Repeated adapter failures | Circuit breaker disables autonomous mode for that ATS |

Temporal restores workflow state, not the browser. Activities must be safe to re-run, and the submit activity must have **automatic retries disabled**.

---

## 15. Testing

| Level | What |
|---|---|
| Unit | Policy, dedup, scoring, state transitions, OTP parsing |
| Adapter | Saved, sanitised HTML fixtures per ATS |
| Mock ATS | A local multi-step site with validation errors, OTP, dynamic fields and failures |
| LLM evals | Labelled jobs and questions; fail the build on any fabricated fact |
| Chaos | Kill the worker at every step, especially around submit |
| Live | **Dry-run mode** that fills but cannot submit |

Never send test applications to real employers.

---

## 16. Repository structure

```
job-agent/
├── README.md
├── docker-compose.yml
├── Makefile
├── .env.example
├── config/
│   ├── profile.example.yaml
│   └── rules.example.yaml
├── api/openapi.yaml
├── migrations/
├── go/
│   ├── cmd/{api,worker,cli}/
│   └── internal/
│       ├── profile/
│       ├── discovery/{greenhouse,lever,ashby,alerts}/
│       ├── dedup/
│       ├── policy/
│       ├── workflow/
│       ├── mail/
│       ├── vault/
│       ├── notify/
│       └── store/
├── worker/
│   ├── activities/
│   ├── adapters/{base,greenhouse,lever,ashby,workday,oracle,generic}/
│   ├── browser/
│   ├── llm/{gateway,prompts,schemas}/
│   ├── matching/
│   ├── qa/
│   └── resume/
├── web/
├── testdata/{fixtures,mock-ats,evals}/
└── docs/{architecture,adr,runbooks}/
```

---

## 17. Roadmap

Estimates assume about 10 hours a week. Adjust to your pace.

| Phase | Weeks | Build | Exit criteria |
|---|---|---|---|
| 0 Foundations | 1-2 | Repo, Compose, migrations, config, resume import | Profile reviewed and verified |
| 1 Discovery | 3-5 | Greenhouse connector, alert parsing, dedup, scoring, basic UI, export | Top 20 jobs look right to you; **usable on its own** |
| 2 First apply (MVP) | 6-10 | Mock ATS, Greenhouse adapter, question engine, approval flow, verification | 20 verified assisted applications, no corrections |
| 3 Expand and automate | 11-14 | Lever, Ashby, Gmail OTP, autonomous mode, kill switch | Autonomous on proven adapters, zero duplicates |
| 4 Workday | 15-19 | Accounts, multi-step, checkpoints | Assisted success across 5 employers |
| 5 Breadth | 20-26 | Oracle, Microsoft, generic adapter | Unknown forms fill with review |
| 6 Hardening | 27+ | Evals, analytics, tune scoring from interview data | Stable weekly operation |

**MVP = phases 0-2:** discovery, scoring, assisted Greenhouse applications, verified status, tracking and export.

---

## 18. Risks

| Risk | Impact | Mitigation |
|---|---|---|
| CAPTCHAs limit autonomy | High | Manual queue, batch approvals |
| Form layouts change | High | Accessibility-first locators, fixtures, circuit breaker |
| Wrong or invented answer | High | Fact grounding, approval, read-back |
| Account restriction | High | D1, rate limits, domain policy |
| Too many low-fit applications | Medium | Score threshold and per-company cap |
| LLM cost creep | Medium | Budget cap, caching, small models |
| Scope never ships | High | Phase 1 is useful alone; one ATS first |

---

## 19. First week checklist

1. Create the repo and Docker Compose with Postgres (pgvector) and Temporal.
2. Fill every `null` in the profile.
3. Write 8-10 project stories (problem, your role, decision, result). These feed narrative answers.
4. Pick 30 target companies and record which ATS each uses.
5. Label 50 job descriptions as apply, maybe or skip.
6. Create the Google Cloud project and Desktop OAuth client.

## Sources

- [LinkedIn: Prohibited software and extensions](https://www.linkedin.com/help/linkedin/answer/a1341387)
- [Indeed Terms of Service](https://in.indeed.com/legal?hl=en&redirect=true) and [the Indeed Apply automation clause, as recorded by ConductAtlas](https://conductatlas.com/platform/indeed/indeed-terms-of-service/provision/CA-P-028259/automation-of-indeed-apply-process-prohibited/)
- [Naukri Terms and Conditions](https://www.naukri.com/termsconditions)
- [Gmail OAuth token lifetime notes (GoogleMCP docs)](https://pypi.org/project/googlemcp/) and [Google Cloud OAuth help](https://support.google.com/cloud/answer/15549945)
- [Temporal: human-in-the-loop agent](https://docs.temporal.io/ai-cookbook/human-in-the-loop-python)
- [Greenhouse Job Board API](https://developers.greenhouse.io/job-board.html), [Lever Postings API](https://github.com/lever/postings-api), [Ashby Job Posting API](https://developers.ashbyhq.com/docs/public-job-posting-api)