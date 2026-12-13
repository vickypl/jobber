"""Lever ATS Adapter (Phase 3 — Section 2 & Section 9.4)."""

from __future__ import annotations

from worker.adapters.base import BasePlaywrightAdapter


class LeverAdapter(BasePlaywrightAdapter):
    ats_name = "lever"
    submit_selector = "#btn-submit, button.postings-btn[type='submit'], button[type='submit']"
    confirmation_phrases = (
        "application submitted",
        "thank you for your application",
        "we've received your application",
    )

    def detect(self, url: str, html: str) -> float:
        ul = url.lower()
        hl = html.lower()
        if "jobs.lever.co" in ul:
            return 0.99
        if "lever-jobs-container" in hl or "application-form" in hl and "lever" in hl:
            return 0.88
        return 0.0
