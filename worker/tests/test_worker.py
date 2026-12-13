"""Unit & grounding eval tests for the Python browser & QA worker (`pytest worker/tests`)."""

from __future__ import annotations

import datetime as dt
import hashlib
import hmac
import json
from pathlib import Path

import pytest

from worker.adapters import get_adapter
from worker.adapters.base import SubmitToken
from worker.browser.context_manager import is_domain_allowed
from worker.llm.gateway import BudgetExceededError, DailySpendTracker
from worker.qa.engine import QuestionEngine, UngroundedClaimError, verify_grounding


def test_grounding_rejects_fabricated_numbers_and_tech() -> None:
    cited = {"story.1": "Migrated pipeline to Go and Kafka, cutting p99 latency from 400ms to 90ms."}
    # Grounded claim passes
    verify_grounding("Built pipeline in Go and Kafka, lowering latency from 400ms to 90ms.", cited)

    # Fabricated metric fails
    with pytest.raises(UngroundedClaimError):
        verify_grounding("Cut latency by 75% across 12 services using Go.", cited)

    # Fabricated technology fails
    with pytest.raises(UngroundedClaimError):
        verify_grounding("Built pipeline using Rust and Cassandra.", cited)


@pytest.mark.asyncio
async def test_question_engine_null_escalation_and_company_scope() -> None:
    approved = {
        ("why do you want to join our company", "company:stripe"): (
            "I want to work on payment reliability.",
            ["current_title"],
        )
    }
    engine = QuestionEngine(
        verified_facts={"full_name": "Vikas Panchal", "current_title": "Backend Engineer"},
        approved_answers=approved,
    )

    # Null skill years -> escalate
    go_res = await engine.answer("How many years of experience with Go?", company_name="Stripe")
    assert not go_res.can_fill

    # Scoped company answer matches Stripe, blocked on Cloudflare
    stripe_res = await engine.answer("Why do you want to join our company?", company_name="Stripe")
    assert stripe_res.can_fill
    cf_res = await engine.answer("Why do you want to join our company?", company_name="Cloudflare")
    assert not cf_res.can_fill


def test_submit_token_hmac_and_domain_verification() -> None:
    secret = "unit-test-policy-secret"
    now = int(dt.datetime.now(dt.timezone.utc).timestamp())
    exp = now + 120
    payload = f"10|5|boards.greenhouse.io|{now}|{exp}"
    sig = hmac.new(secret.encode(), payload.encode(), hashlib.sha256).hexdigest()

    tok = SubmitToken(
        application_id=10,
        job_group_id=5,
        allowed_domain="boards.greenhouse.io",
        issued_at_unix=now,
        expires_at_unix=exp,
        signature=sig,
    )
    tok.verify("https://boards.greenhouse.io/stripe/jobs/123", signing_secret=secret)

    with pytest.raises(PermissionError):
        tok.verify("https://malicious.example.com/submit", signing_secret=secret)


def test_daily_llm_budget_cap_enforced() -> None:
    tracker = DailySpendTracker(daily_cap_usd=2.00)
    tracker.record(1.25)
    tracker.check_allowed()
    tracker.record(0.80)
    with pytest.raises(BudgetExceededError):
        tracker.check_allowed()


def test_adapter_fixture_detection_and_domain_allowlist() -> None:
    repo_root = Path(__file__).resolve().parents[2]
    gh_html = (repo_root / "testdata" / "fixtures" / "greenhouse_apply.html").read_text(encoding="utf-8")
    adapter = get_adapter(url="https://boards.greenhouse.io/acme/jobs/1", html=gh_html)
    assert adapter.ats_name == "greenhouse"

    assert is_domain_allowed("https://boards.greenhouse.io/applications", {"greenhouse.io"})
    assert not is_domain_allowed("https://tracker.adnetwork.example/collect", {"greenhouse.io"})

    evals = json.loads((repo_root / "testdata" / "evals" / "grounding_evals.json").read_text(encoding="utf-8"))
    assert len(evals["cases"]) >= 4
