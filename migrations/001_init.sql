-- =============================================================================
-- Jobber Schema Migration 001: Core Tables + pgvector + Operational Ledger
-- Implements Section 11 of Requirement.md verbatim plus budget & promotion tables.
-- =============================================================================

CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE IF NOT EXISTS candidates (
  id          BIGSERIAL PRIMARY KEY,
  full_name   TEXT NOT NULL,
  config      JSONB NOT NULL,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS candidate_facts (
  id           BIGSERIAL PRIMARY KEY,
  candidate_id BIGINT NOT NULL REFERENCES candidates(id) ON DELETE CASCADE,
  key          TEXT NOT NULL,
  value        JSONB NOT NULL,
  source       TEXT NOT NULL CHECK (source IN ('resume','user')),
  verified     BOOLEAN NOT NULL DEFAULT false,
  embedding    vector,
  updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (candidate_id, key)
);

CREATE TABLE IF NOT EXISTS resumes (
  id           BIGSERIAL PRIMARY KEY,
  candidate_id BIGINT NOT NULL REFERENCES candidates(id) ON DELETE CASCADE,
  label        TEXT NOT NULL,
  file_path    TEXT NOT NULL,
  sha256       TEXT NOT NULL,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (candidate_id, sha256)
);

CREATE TABLE IF NOT EXISTS companies (
  id          BIGSERIAL PRIMARY KEY,
  name        TEXT NOT NULL,
  norm_name   TEXT NOT NULL UNIQUE,
  ats_type    TEXT,
  board_token TEXT,
  policy      TEXT NOT NULL DEFAULT 'assisted'
              CHECK (policy IN ('manual','assisted','autonomous','blocked'))
);

CREATE TABLE IF NOT EXISTS job_groups (
  id         BIGSERIAL PRIMARY KEY,
  company_id BIGINT NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
  norm_title TEXT NOT NULL,
  location   TEXT
);

CREATE TABLE IF NOT EXISTS job_postings (
  id            BIGSERIAL PRIMARY KEY,
  job_group_id  BIGINT NOT NULL REFERENCES job_groups(id) ON DELETE CASCADE,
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

CREATE TABLE IF NOT EXISTS match_results (
  id             BIGSERIAL PRIMARY KEY,
  candidate_id   BIGINT NOT NULL REFERENCES candidates(id) ON DELETE CASCADE,
  job_posting_id BIGINT NOT NULL REFERENCES job_postings(id) ON DELETE CASCADE,
  score          SMALLINT NOT NULL CHECK (score BETWEEN 0 AND 100),
  breakdown      JSONB NOT NULL,
  explanation    TEXT NOT NULL,
  scorer_version TEXT NOT NULL,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (candidate_id, job_posting_id, scorer_version)
);

CREATE TABLE IF NOT EXISTS applications (
  id               BIGSERIAL PRIMARY KEY,
  candidate_id     BIGINT NOT NULL REFERENCES candidates(id) ON DELETE CASCADE,
  job_group_id     BIGINT NOT NULL REFERENCES job_groups(id) ON DELETE CASCADE,
  job_posting_id   BIGINT NOT NULL REFERENCES job_postings(id) ON DELETE CASCADE,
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

CREATE TABLE IF NOT EXISTS approved_answers (
  id            BIGSERIAL PRIMARY KEY,
  candidate_id  BIGINT NOT NULL REFERENCES candidates(id) ON DELETE CASCADE,
  question_norm TEXT NOT NULL,
  answer        TEXT NOT NULL,
  scope         TEXT NOT NULL DEFAULT 'global',
  fact_ids      BIGINT[] NOT NULL DEFAULT '{}',
  embedding     vector,
  approved_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (candidate_id, question_norm, scope)
);

CREATE TABLE IF NOT EXISTS application_answers (
  id             BIGSERIAL PRIMARY KEY,
  application_id BIGINT NOT NULL REFERENCES applications(id) ON DELETE CASCADE,
  field_label    TEXT NOT NULL,
  value          TEXT,
  origin         TEXT NOT NULL CHECK (origin IN ('fact','approved','generated','user')),
  fact_ids       BIGINT[] NOT NULL DEFAULT '{}',
  read_back_ok   BOOLEAN NOT NULL DEFAULT false
);

CREATE TABLE IF NOT EXISTS application_events (
  id             BIGSERIAL PRIMARY KEY,
  application_id BIGINT NOT NULL REFERENCES applications(id) ON DELETE CASCADE,
  type           TEXT NOT NULL,
  detail         JSONB,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS evidence (
  id             BIGSERIAL PRIMARY KEY,
  application_id BIGINT NOT NULL REFERENCES applications(id) ON DELETE CASCADE,
  kind           TEXT NOT NULL,
  strength       TEXT NOT NULL CHECK (strength IN ('weak','strong')),
  artifact_path  TEXT,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS manual_tasks (
  id             BIGSERIAL PRIMARY KEY,
  application_id BIGINT NOT NULL REFERENCES applications(id) ON DELETE CASCADE,
  reason         TEXT NOT NULL,
  prompt         TEXT NOT NULL,
  resolution     JSONB,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  resolved_at    TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS site_accounts (
  id            BIGSERIAL PRIMARY KEY,
  candidate_id  BIGINT NOT NULL REFERENCES candidates(id) ON DELETE CASCADE,
  domain        TEXT NOT NULL,
  username      TEXT NOT NULL,
  secret_enc    BYTEA NOT NULL,
  session_enc   BYTEA,
  UNIQUE (candidate_id, domain)
);

-- Operational table for daily LLM spend cap enforcement (Section 1.2 & 6)
CREATE TABLE IF NOT EXISTS llm_usage_ledger (
  id          BIGSERIAL PRIMARY KEY,
  usage_date  DATE NOT NULL DEFAULT CURRENT_DATE,
  provider    TEXT NOT NULL,
  model       TEXT NOT NULL,
  purpose     TEXT NOT NULL,
  tokens_in   INT NOT NULL DEFAULT 0,
  tokens_out  INT NOT NULL DEFAULT 0,
  cost_usd    NUMERIC(10,6) NOT NULL DEFAULT 0,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Operational table for ATS promotion rule (20 consecutive zero-correction assisted apps, Section 2)
CREATE TABLE IF NOT EXISTS adapter_reviews (
  id               BIGSERIAL PRIMARY KEY,
  ats_type         TEXT NOT NULL,
  application_id   BIGINT NOT NULL REFERENCES applications(id) ON DELETE CASCADE,
  had_corrections  BOOLEAN NOT NULL DEFAULT false,
  failed           BOOLEAN NOT NULL DEFAULT false,
  reviewed_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_applications_status ON applications (status);
CREATE INDEX IF NOT EXISTS idx_job_postings_discovered_at ON job_postings (discovered_at);
CREATE INDEX IF NOT EXISTS idx_application_events_app_created ON application_events (application_id, created_at);
CREATE INDEX IF NOT EXISTS idx_llm_usage_date ON llm_usage_ledger (usage_date);
CREATE INDEX IF NOT EXISTS idx_adapter_reviews_ats ON adapter_reviews (ats_type, reviewed_at DESC);
