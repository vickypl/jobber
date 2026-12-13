"""Oracle Recruiting Cloud Adapter (Phase 5, Assisted-first)."""

from __future__ import annotations

from worker.adapters.base import BasePlaywrightAdapter


class OracleRecruitingAdapter(BasePlaywrightAdapter):
    ats_name = "oracle"
    next_selector = "button:has-text('Next'), button:has-text('Continue')"
    submit_selector = "button:has-text('Submit')"

    def detect(self, url: str, html: str) -> float:
        ul = url.lower()
        if "oraclecloud.com" in ul and ("candidateexperience" in ul or "hcmui" in ul):
            return 0.98
        if "ora-candidate-experience" in html.lower():
            return 0.85
        return 0.0
