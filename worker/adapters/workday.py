"""Workday Career Portal Adapter (Phase 4, Assisted-first with per-employer account auth & multi-step advance)."""

from __future__ import annotations

from typing import Any

from worker.adapters.base import AuthResult, BasePlaywrightAdapter


class WorkdayAdapter(BasePlaywrightAdapter):
    ats_name = "workday"
    next_selector = "button[data-automation-id='bottom-navigation-next-button']"
    submit_selector = "button[data-automation-id='bottom-navigation-next-button']:has-text('Submit')"
    confirmation_phrases = (
        "congratulations",
        "application has been submitted",
        "thank you for applying",
        "my applications",
    )

    def detect(self, url: str, html: str) -> float:
        ul = url.lower()
        hl = html.lower()
        if "myworkdayjobs.com" in ul:
            return 0.99
        if "data-automation-id" in hl and "workday" in hl:
            return 0.92
        return 0.0

    async def authenticate(self, page: Any, account: dict | None) -> AuthResult:
        sign_in_box = page.locator("input[data-automation-id='email']")
        if await sign_in_box.count() == 0:
            return AuthResult(authenticated=True, detail="Already signed in or guest flow")
        if not account or not account.get("username") or not account.get("password"):
            return AuthResult(
                authenticated=False,
                detail="Workday requires per-employer account credentials in Credential Vault",
            )
        await sign_in_box.fill(account["username"])
        await page.locator("input[data-automation-id='password']").fill(account["password"])
        await page.locator("div[data-automation-id='click_filter'], button[data-automation-id='signInSubmitButton']").first.click()
        await page.wait_for_load_state("domcontentloaded")
        return AuthResult(authenticated=True, detail="Submitted Workday account login")
