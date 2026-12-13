# ADR 001: Trust Boundaries, Submit Authorization, and Evidence Grading

## Status
Accepted

## Context
Job descriptions, career pages, and incoming emails are untrusted external inputs capable of carrying prompt-injection instructions. In addition, network failures around form submission can cause either duplicate applications or false "Applied" records.

## Decisions

1. **Untrusted Input Wrapping & Least Context:**
   - External text sent to the LLM is wrapped inside `<UNTRUSTED_DATA>` delimiters and stripped of instruction authority.
   - Passwords, session cookies, and OTP codes are never sent to the LLM and are scrubbed from logs via `internal/redact`.

2. **Policy Engine as Sole `SubmitToken` Authority:**
   - Only `go/internal/policy.Engine.IssueSubmitToken` can mint an HMAC-SHA256 `SubmitToken` bound to `(application_id, job_group_id, allowed_domain, expires_at)`.
   - It refuses to mint a token if:
     - Global kill switch (`POST /control/pause`) is active,
     - `dry_run` is `true`,
     - `submit_intent_at` is already recorded on the application (preventing any post-crash resubmit),
     - Domain is `manual` (LinkedIn, Indeed, Naukri, Wellfound, or unreviewed domains),
     - Mode is `assisted` without explicit human approval, or `autonomous` before 20 consecutive zero-correction reviews.

3. **Write-Ahead `submit_intent_at` & Disabled Submit Retries:**
   - Before clicking Submit once, the orchestrator persists `submit_intent_at` to storage.
   - Automatic retries are disabled (`maximum_attempts = 1`) on the submit activity. If the browser or worker crashes after `submit_intent_at`, startup recovery moves the record to `unconfirmed` without ever resubmitting.

4. **Strong Evidence Requirement:**
   - `applied` is set only when strong evidence exists (`portal_listing`, `confirmation_email`, or `confirmation_page` + `submit_http_2xx` together). Otherwise status becomes `unconfirmed` and watches email for 48 hours before escalating to `manual_tasks`.
