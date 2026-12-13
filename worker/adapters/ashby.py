"""Ashby ATS Adapter (Phase 3 — Section 2 & Section 9.4)."""

from __future__ import annotations

from worker.adapters.base import BasePlaywrightAdapter


class AshbyAdapter(BasePlaywrightAdapter):
    ats_name = "ashby"
    submit_selector = "button[type='submit']:has-text('Submit'), button[type='submit']"
    confirmation_phrases = (
        "application submitted",
        "thanks for applying",
        "thank you for applying",
    )

    def detect(self, url: str, html: str) -> float:
        ul = url.lower()
        hl = html.lower()
        if "jobs.ashbyhq.com" in ul:
            return 0.99
        if "ashbyhq" in hl or "_ashby" in hl:
            return 0.90
        return 0.0
