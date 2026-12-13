# Architecture Overview

Jobber is a **local-first, single-user** job discovery, matching, and application system built around six non-negotiable engineering decisions (`Requirement.md` Section 0):

1. **D1 — Zero auto-submit on LinkedIn, Indeed, Naukri, or Wellfound:** Discovered via email alerts; prepared as grounded **Manual Answer Packs** for human application.
2. **D2 — Employer ATS focus:** Browser form filling targets employer ATS pages (`Greenhouse`, `Lever`, `Ashby`, plus assisted `Workday`, `Oracle`, and generic portals).
3. **D3 — Deterministic browser execution:** Playwright code extracts, fills, and verifies DOM read-back. The LLM only returns schema-validated structured data and cannot trigger submission.
4. **D4 — Evidence-backed status:** `applied` requires **strong evidence** (candidate portal listing, confirmation email, or confirmation page **and** HTTP 2xx submit response together). Weak evidence yields `unconfirmed`.
5. **D5 — Local-first headed browser:** Binds strictly to `127.0.0.1` with token auth; keeps PII and AES-256-GCM encrypted credentials local.
6. **D6 — Zero anti-bot bypasses:** No stealth plugins, no proxy rotation, no CAPTCHA solvers. CAPTCHAs and MFA prompts pause the headed browser open and notify you via the **Manual Queue**.

## Component Topology

```mermaid
flowchart TB
    UI["Web Dashboard (127.0.0.1:8080)"] --> API["Go API Service (go/cmd/api)"]
    CLI["Jobber CLI (go/cmd/cli)"] --> Store
    API --> Policy["Policy Engine (SubmitToken HMAC Authority)"]
    API --> Orch["Workflow Orchestrator"]
    API --> Store[("PostgreSQL 16 + pgvector OR Local JSON Store")]
    GW["Go Worker (go/cmd/worker)"] --> Disc["ATS Connectors + Alert Parser + 3-Tier Dedup + Scorer"]
    GW --> Mail["Gmail PKCE Coordinator (gmail.readonly)"]
    Disc --> Store
    Orch --> PW["Python Host Worker (127.0.0.1:8090)"]
    PW --> QA["Grounded Question Engine (Fact Citations + Scope Isolation)"]
    PW --> BR["Headed Playwright Chromium (1 Context / Employer + Domain Allow-List)"]
    PW --> LLM["Provider-Agnostic LLM Gateway (Daily USD Cap Enforced)"]
```

## Storage & Orchestration Modes

- **Quickstart Local Mode (`JOBBER_STORE_DRIVER=local`)**: Persists all 16 schema entities atomically to `./data/state.json` with zero Docker dependency—ideal for Day 1 manual/discovery setup.
- **Full Stack Mode (`JOBBER_STORE_DRIVER=postgres`)**: Runs against PostgreSQL 16 + `pgvector` and Temporal (`docker-compose.yml`), while keeping the headed Playwright worker on your host OS.
