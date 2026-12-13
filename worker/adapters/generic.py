"""Generic Career Portal & Local Mock ATS Adapter (Assisted-only for custom portals; full test support for Mock ATS)."""

from __future__ import annotations

from worker.adapters.base import BasePlaywrightAdapter


class GenericAdapter(BasePlaywrightAdapter):
    ats_name = "generic"

    def detect(self, url: str, html: str) -> float:
        if "127.0.0.1" in url or "localhost" in url:
            return 0.95
        if "<form" in html.lower():
            return 0.35
        return 0.10
