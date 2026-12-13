"""Application fill & single-submit activities (Temporal + HTTP worker bridge).

Section 14 Critical Requirement:
- Fill activities are idempotent and safe to retry.
- `submit_application_once` MUST have automatic retries DISABLED (maximum_attempts=1)
  so a crash after `submit_intent` NEVER resubmits!
"""

from __future__ import annotations

import os
from dataclasses import asdict
from pathlib import Path
from typing import Any

from worker.adapters import get_adapter
from worker.adapters.base import SubmitToken
from worker.browser.context_manager import EmployerBrowserManager, detect_captcha_or_mfa
from worker.qa.engine import QuestionEngine


class BrowserApplicationRunner:
    def __init__(self, browser_mgr: EmployerBrowserManager) -> None:
        self.browser_mgr = browser_mgr

    async def fill_and_verify_readback(self, req: dict[str, Any]) -> dict[str, Any]:
        app_id = int(req["application_id"])
        ats_type = req.get("ats_type", "")
        apply_url = req["apply_url"]
        allowed_domain = req["allowed_domain"]
        company_name = req.get("company_name", "")
        resume_path = req.get("resume_path", "")
        facts: dict[str, str] = req.get("facts", {})

        _, page = await self.browser_mgr.open_application_page(
            application_id=app_id,
            allowed_domains={allowed_domain, "127.0.0.1", "localhost"} if allowed_domain in ("127.0.0.1", "localhost") else {allowed_domain},
        )
        await page.goto(apply_url, wait_until="domcontentloaded")

        # 1. Immediate CAPTCHA / MFA check — keep browser open, notify user, NEVER try to bypass (D6 & Section 14)
        gate = await detect_captcha_or_mfa(page)
        if gate:
            return {
                "status": "needs_manual",
                "manual_reason": gate,
                "manual_prompt": (
                    f"CAPTCHA or human verification detected on {apply_url}. "
                    "The headed browser has been left open for you — complete it directly and resolve this task."
                ),
                "filled_fields": [],
            }

        html = await page.content()
        adapter = get_adapter(ats_type=ats_type, url=apply_url, html=html)
        qa_engine = QuestionEngine(verified_facts=facts)
        filled_records: list[dict[str, Any]] = []

        # Multi-step form loop (max 6 steps, max 3 validation retries per step — Section 9.2 #5)
        for step_idx in range(6):
            gate = await detect_captcha_or_mfa(page)
            if gate:
                return {
                    "status": "needs_manual",
                    "manual_reason": gate,
                    "manual_prompt": "Complete CAPTCHA/MFA in the open headed browser window, then resolve task.",
                    "filled_fields": filled_records,
                }

            fields = await adapter.extract_fields(page)
            for f in fields:
                if f.input_type == "file":
                    if resume_path and Path(resume_path).is_file():
                        await adapter.fill(page, f, resume_path)
                        rb = await adapter.read_back(page, f)
                        ok = os.path.basename(resume_path) == str(rb)
                        filled_records.append({
                            "label": f.label,
                            "value": os.path.basename(resume_path),
                            "origin": "fact",
                            "fact_ids": [],
                            "read_back_ok": ok,
                        })
                    elif f.required:
                        return {
                            "status": "needs_manual",
                            "manual_reason": "missing_resume_file",
                            "manual_prompt": f"Resume file not found at '{resume_path}'. Place your PDF/DOCX there or upload manually.",
                            "filled_fields": filled_records,
                        }
                    continue

                outcome = await qa_engine.answer(f.label, company_name=company_name)
                if not outcome.can_fill:
                    if f.required:
                        return {
                            "status": "needs_manual",
                            "manual_reason": f"escalated_{outcome.q_class}",
                            "manual_prompt": f"Question '{f.label}': {outcome.escalate_reason}",
                            "filled_fields": filled_records,
                            "checkpoint": {"step": step_idx, "stopped_at_field": f.label},
                        }
                    continue

                await adapter.fill(page, f, outcome.value)
                rb_val = await adapter.read_back(page, f)
                rb_ok = str(rb_val).strip() == str(outcome.value).strip()
                filled_records.append({
                    "label": f.label,
                    "value": str(outcome.value),
                    "origin": outcome.origin,
                    "fact_ids": [],
                    "read_back_ok": rb_ok,
                })
                if not rb_ok:
                    return {
                        "status": "needs_manual",
                        "manual_reason": "read_back_mismatch",
                        "manual_prompt": f"Read-back mismatch on '{f.label}': expected '{outcome.value}', read '{rb_val}'.",
                        "filled_fields": filled_records,
                    }

            # Validation & multi-step advance (max 3 attempts per Section 9.2 #5)
            step_res = await adapter.advance(page)
            if step_res.validation_errors:
                msgs = "; ".join(f"{e.field_label}: {e.message}" for e in step_res.validation_errors)
                return {
                    "status": "needs_manual",
                    "manual_reason": "validation_error",
                    "manual_prompt": f"Form validation error on step {step_idx + 1}: {msgs}",
                    "filled_fields": filled_records,
                }
            if step_res.is_final_review or not step_res.advanced:
                break

        return {
            "status": "filled_ready",
            "filled_fields": filled_records,
            "checkpoint": {"ready_for_submit": True},
        }

    async def submit_once(self, req: dict[str, Any]) -> dict[str, Any]:
        """Single-attempt submit activity. NEVER retried automatically (Section 14)."""
        app_id = int(req["application_id"])
        ats_type = req.get("ats_type", "")
        apply_url = req["apply_url"]
        tok_raw = req["submit_token"]

        import datetime as dt

        def _to_unix(val: Any) -> int:
            if isinstance(val, (int, float)):
                return int(val)
            return int(dt.datetime.fromisoformat(str(val).replace("Z", "+00:00")).timestamp())

        token = SubmitToken(
            application_id=int(tok_raw["application_id"]),
            job_group_id=int(tok_raw["job_group_id"]),
            allowed_domain=str(tok_raw["allowed_domain"]),
            issued_at_unix=_to_unix(tok_raw["issued_at"]),
            expires_at_unix=_to_unix(tok_raw["expires_at"]),
            signature=str(tok_raw["signature"]),
        )

        page = self.browser_mgr.get_open_page(app_id)
        if page is None:
            return {"error": f"No active prepared browser page for application #{app_id}"}

        adapter = get_adapter(ats_type=ats_type, url=apply_url, html=await page.content())
        await adapter.submit(page, token)
        evs = await adapter.verify(page)

        artifact_path = str(self.browser_mgr.artifacts_dir / f"app_{app_id}_post_submit.png")
        try:
            await page.screenshot(path=artifact_path, full_page=True)
        except Exception:
            artifact_path = ""

        kinds = {e.kind for e in evs}
        await self.browser_mgr.close_application_context(app_id)
        return {
            "confirmation_page": "confirmation_page" in kinds,
            "submit_http_2xx": "submit_http_2xx" in kinds,
            "portal_listed": "portal_listing" in kinds,
            "evidence": [asdict(e) for e in evs],
            "screenshot_artifact": artifact_path,
        }


# Optional Temporal SDK registration helper with RetryPolicy(maximum_attempts=1) documented for submit!
TEMPORAL_SUBMIT_RETRY_POLICY = {
    "maximum_attempts": 1,  # Section 14: "the submit activity must have automatic retries disabled"
}
