"""Greenhouse ATS Adapter (Phase 2 MVP — Section 2 & Section 9.4)."""

from __future__ import annotations

from worker.adapters.base import BasePlaywrightAdapter


class GreenhouseAdapter(BasePlaywrightAdapter):
    ats_name = "greenhouse"
    submit_selector = "#submit_app, button[type='submit']:has-text('Submit Application'), button[type='submit']"
    confirmation_phrases = (
        "thank you for applying",
        "your application has been submitted",
        "confirmation",
    )

    def detect(self, url: str, html: str) -> float:
        ul = url.lower()
        hl = html.lower()
        if "boards.greenhouse.io" in ul or "job-boards.greenhouse.io" in ul:
            return 0.99
        if "greenhouse" in hl and ("#application_form" in hl or "submit_app" in hl):
            return 0.90
        return 0.0
