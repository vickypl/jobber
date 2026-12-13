"""Headed Playwright Browser Context Manager (Section 0 D5/D6, Section 3.1, Section 13 & Section 14).

Security & Compliance Guarantees:
1. Headed Chromium on the user's machine (`headless=False` by default).
2. ZERO stealth plugins, ZERO proxy rotation, ZERO CAPTCHA solvers (Decision D6).
3. One isolated browser context per employer domain so cookies never cross sites (Section 13).
4. Outbound POST/PUT/PATCH network interceptor blocks sending candidate data to any domain
   outside the application's allow-list (Section 3.1 & Section 13).
5. When a CAPTCHA or MFA challenge is detected on page, automation immediately stops
   touching the challenge, keeps the headed browser open, and returns `captcha_or_mfa`
   so the user resolves it directly via the Manual Queue (Section 14).
"""

from __future__ import annotations

import os
from pathlib import Path
from urllib.parse import urlparse


CAPTCHA_SELECTORS = (
    "iframe[src*='recaptcha']",
    "iframe[src*='hcaptcha']",
    "iframe[src*='challenges.cloudflare.com']",
    ".cf-turnstile",
    ".g-recaptcha",
    ".h-captcha",
    "[data-sitekey]",
)


def is_domain_allowed(url: str, allowed_domains: set[str]) -> bool:
    host = (urlparse(url).hostname or "").lower()
    if not host:
        return False
    for allowed in allowed_domains:
        al = allowed.lower().strip()
        if al and (host == al or host.endswith("." + al)):
            return True
    return False


async def detect_captcha_or_mfa(page) -> str | None:
    """Detects CAPTCHA or phone/authenticator MFA gates WITHOUT interacting with them (D6)."""
    for sel in CAPTCHA_SELECTORS:
        try:
            if await page.locator(sel).count() > 0:
                return "captcha_detected"
        except Exception:
            continue
    try:
        body_txt = (await page.inner_text("body")).lower()
        if "verify you are human" in body_txt or "authenticator app" in body_txt:
            return "human_verification_or_mfa"
    except Exception:
        pass
    return None


class EmployerBrowserManager:
    """Manages per-employer isolated Playwright contexts with domain allow-list enforcement."""

    def __init__(self, artifacts_dir: str = "./artifacts", headless: bool | None = None) -> None:
        self.artifacts_dir = Path(artifacts_dir)
        self.artifacts_dir.mkdir(parents=True, exist_ok=True)
        if headless is None:
            self.headless = os.getenv("PLAYWRIGHT_HEADLESS", "false").lower() == "true"
        else:
            self.headless = headless
        self._pw = None
        self._browser = None
        self._open_contexts: dict[int, object] = {}

    async def start(self) -> None:
        if self._browser is not None:
            return
        from playwright.async_api import async_playwright

        self._pw = await async_playwright().start()
        # Standard Chromium launch — NO stealth plugins, NO proxy rotation (Decision D6)
        self._browser = await self._pw.chromium.launch(headless=self.headless)

    async def open_application_page(
        self,
        application_id: int,
        allowed_domains: set[str],
        storage_state: dict | None = None,
    ):
        await self.start()
        ctx = await self._browser.new_context(
            storage_state=storage_state,
            accept_downloads=False,
        )

        async def _enforce_domain_allowlist(route, request):
            # Block candidate data mutation requests (POST/PUT/PATCH) to unauthorized external domains
            if request.method.upper() in ("POST", "PUT", "PATCH"):
                if not is_domain_allowed(request.url, allowed_domains):
                    await route.abort("accessdenied")
                    return
            await route.continue_()

        await ctx.route("**/*", _enforce_domain_allowlist)
        page = await ctx.new_page()
        self._open_contexts[application_id] = (ctx, page)
        return ctx, page

    def get_open_page(self, application_id: int):
        pair = self._open_contexts.get(application_id)
        return pair[1] if pair else None

    async def close_application_context(self, application_id: int) -> None:
        pair = self._open_contexts.pop(application_id, None)
        if pair is not None:
            ctx, _ = pair
            await ctx.close()

    async def stop(self) -> None:
        for app_id in list(self._open_contexts.keys()):
            await self.close_application_context(app_id)
        if self._browser is not None:
            await self._browser.close()
            self._browser = None
        if self._pw is not None:
            await self._pw.stop()
            self._pw = None
