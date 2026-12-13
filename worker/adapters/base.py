"""ATSAdapter Protocol, SubmitToken verification, and form-fingerprint locator cache (Section 9.4)."""

from __future__ import annotations

import datetime as dt
import hashlib
import hmac
import os
from dataclasses import dataclass, field
from typing import Any, Literal, Protocol
from urllib.parse import urlparse


Value = str | bool | list[str] | None


@dataclass
class FormField:
    field_id: str
    label: str
    input_type: str  # text | email | tel | textarea | select | checkbox | radio | file
    selector: str
    required: bool = False
    options: list[str] = field(default_factory=list)


@dataclass
class FieldError:
    field_label: str
    message: str


@dataclass
class AuthResult:
    authenticated: bool
    needs_email_verification: bool = False
    needs_manual_mfa: bool = False
    detail: str = ""


@dataclass
class StepResult:
    advanced: bool
    is_final_review: bool = False
    validation_errors: list[FieldError] = field(default_factory=list)


@dataclass
class SubmitToken:
    """Issued EXCLUSIVELY by the Go Policy Engine (Section 3.1 & Section 9.4)."""

    application_id: int
    job_group_id: int
    allowed_domain: str
    issued_at_unix: int
    expires_at_unix: int
    signature: str

    def verify(self, current_url: str, signing_secret: str | None = None) -> None:
        secret = signing_secret or os.getenv(
            "JOBBER_POLICY_SIGNING_SECRET", "local-policy-hmac-secret-change-me"
        )
        now_ts = int(dt.datetime.now(dt.timezone.utc).timestamp())
        if now_ts > self.expires_at_unix:
            raise PermissionError("SubmitToken has expired")

        host = (urlparse(current_url).hostname or "").lower()
        allowed = self.allowed_domain.lower()
        if host != allowed and not host.endswith("." + allowed):
            raise PermissionError(
                f"SubmitToken domain mismatch: token allows '{allowed}', page is '{host}'"
            )

        payload = (
            f"{self.application_id}|{self.job_group_id}|{self.allowed_domain}|"
            f"{self.issued_at_unix}|{self.expires_at_unix}"
        )
        expected = hmac.new(
            secret.encode("utf-8"), payload.encode("utf-8"), hashlib.sha256
        ).hexdigest()
        if not hmac.compare_digest(expected, self.signature):
            raise PermissionError("Invalid SubmitToken signature — submit rejected")


@dataclass
class EvidenceItem:
    kind: Literal[
        "portal_listing",
        "confirmation_email",
        "confirmation_page",
        "submit_http_2xx",
        "page_and_network",
    ]
    strength: Literal["weak", "strong"]
    artifact_path: str = ""


class ATSAdapter(Protocol):
    """Exact Section 9.4 Adapter Contract."""

    ats_name: str

    def detect(self, url: str, html: str) -> float: ...
    async def authenticate(self, page: Any, account: dict | None) -> AuthResult: ...
    async def extract_fields(self, page: Any) -> list[FormField]: ...
    async def fill(self, page: Any, form_field: FormField, value: Value) -> None: ...
    async def read_back(self, page: Any, form_field: FormField) -> Value: ...
    async def validation_errors(self, page: Any) -> list[FieldError]: ...
    async def advance(self, page: Any) -> StepResult: ...
    async def submit(self, page: Any, token: SubmitToken) -> None: ...
    async def verify(self, page: Any) -> list[EvidenceItem]: ...


class LocatorFingerprintCache:
    """Caches successful field->selector mappings by form fingerprint; invalidates automatically when form changes."""

    def __init__(self) -> None:
        self._store: dict[str, dict[str, str]] = {}

    @staticmethod
    def fingerprint(fields: list[FormField]) -> str:
        sig = "|".join(f"{f.label}:{f.input_type}:{f.required}" for f in fields)
        return hashlib.sha256(sig.encode("utf-8")).hexdigest()[:16]

    def get(self, fp: str, label: str) -> str | None:
        return self._store.get(fp, {}).get(label)

    def put(self, fp: str, label: str, selector: str) -> None:
        self._store.setdefault(fp, {})[label] = selector


class BasePlaywrightAdapter:
    """Shared deterministic fill, read-back, and verified single-submit logic (Decision D3 & D4)."""

    ats_name: str = "base"
    submit_selector: str = "button[type='submit'], input[type='submit']"
    next_selector: str = "button[data-action='next'], button:has-text('Next'), button:has-text('Continue')"
    confirmation_phrases: tuple[str, ...] = (
        "thank you for applying",
        "application has been submitted",
        "we have received your application",
        "application confirmation",
    )

    def __init__(self) -> None:
        self.cache = LocatorFingerprintCache()
        self._last_submit_http_2xx: bool = False

    async def authenticate(self, page: Any, account: dict | None) -> AuthResult:
        return AuthResult(authenticated=True, detail="No account login required")

    async def extract_fields(self, page: Any) -> list[FormField]:
        raw = await page.evaluate(
            """() => {
                const results = [];
                const els = document.querySelectorAll('input, textarea, select');
                els.forEach((el, idx) => {
                    const type = (el.getAttribute('type') || el.tagName.toLowerCase()).toLowerCase();
                    if (['hidden', 'submit', 'button'].includes(type)) return;
                    const id = el.id || el.name || `field_${idx}`;
                    let label = '';
                    if (el.id) {
                        const lbl = document.querySelector(`label[for="${CSS.escape(el.id)}"]`);
                        if (lbl) label = lbl.innerText.trim();
                    }
                    if (!label && el.closest('label')) {
                        label = el.closest('label').innerText.trim();
                    }
                    if (!label) {
                        label = el.getAttribute('aria-label') || el.getAttribute('placeholder') || id;
                    }
                    const selector = el.id ? `#${CSS.escape(el.id)}` : (el.name ? `${el.tagName.toLowerCase()}[name="${CSS.escape(el.name)}"]` : '');
                    if (!selector) return;
                    const options = el.tagName.toLowerCase() === 'select'
                        ? Array.from(el.options).map(o => o.text.trim()).filter(Boolean)
                        : [];
                    results.push({
                        field_id: id,
                        label: label.replace(/\\s+/g, ' ').trim(),
                        input_type: el.tagName.toLowerCase() === 'select' ? 'select' : (el.tagName.toLowerCase() === 'textarea' ? 'textarea' : type),
                        selector: selector,
                        required: el.required || el.getAttribute('aria-required') === 'true' || label.includes('*'),
                        options: options
                    });
                });
                return results;
            }"""
        )
        return [FormField(**item) for item in raw]

    async def fill(self, page: Any, form_field: FormField, value: Value) -> None:
        loc = page.locator(form_field.selector).first
        if form_field.input_type == "file":
            if value:
                await loc.set_input_files(str(value))
            return
        if form_field.input_type == "checkbox":
            should_check = str(value).lower() in ("true", "yes", "1", "checked")
            if should_check:
                await loc.check()
            else:
                await loc.uncheck()
            return
        if form_field.input_type == "select":
            await loc.select_option(label=str(value))
            return
        await loc.fill(str(value or ""))

    async def read_back(self, page: Any, form_field: FormField) -> Value:
        """Section 9.2 #5 & #7: Every filled value MUST be read back from the DOM and verified."""
        loc = page.locator(form_field.selector).first
        if form_field.input_type == "checkbox":
            return await loc.is_checked()
        if form_field.input_type == "file":
            val = await loc.input_value()
            return os.path.basename(val.replace("\\", "/")) if val else ""
        if form_field.input_type == "select":
            return await loc.evaluate("el => el.options[el.selectedIndex]?.text?.trim() || el.value")
        return await loc.input_value()

    async def validation_errors(self, page: Any) -> list[FieldError]:
        errs = await page.evaluate(
            """() => {
                const out = [];
                document.querySelectorAll('[aria-invalid="true"], .field-error, .error-message, [data-error]').forEach(el => {
                    const txt = (el.innerText || el.getAttribute('data-error') || '').trim();
                    if (txt) out.push({field_label: el.id || 'form', message: txt});
                });
                return out;
            }"""
        )
        return [FieldError(**e) for e in errs]

    async def advance(self, page: Any) -> StepResult:
        next_btn = page.locator(self.next_selector).first
        if await next_btn.count() == 0 or not await next_btn.is_visible():
            return StepResult(advanced=False, is_final_review=True)
        await next_btn.click()
        await page.wait_for_load_state("domcontentloaded")
        v_errs = await self.validation_errors(page)
        return StepResult(
            advanced=len(v_errs) == 0,
            is_final_review=False,
            validation_errors=v_errs,
        )

    async def submit(self, page: Any, token: SubmitToken) -> None:
        """Clicks Submit ONCE only after cryptographically verifying the Policy Engine's SubmitToken."""
        token.verify(page.url)
        self._last_submit_http_2xx = False

        def _on_response(resp):
            if resp.request.method.upper() == "POST" and 200 <= resp.status < 300:
                self._last_submit_http_2xx = True

        page.on("response", _on_response)
        try:
            btn = page.locator(self.submit_selector).first
            await btn.click()
            await page.wait_for_load_state("networkidle", timeout=15000)
        finally:
            try:
                page.remove_listener("response", _on_response)
            except Exception:
                pass

    async def verify(self, page: Any) -> list[EvidenceItem]:
        """Section 9.3 Evidence Grading:
        Confirmation page + HTTP 2xx submit response together = Strong; either alone = Weak.
        """
        body_lower = (await page.inner_text("body")).lower()
        has_conf_text = any(p in body_lower for p in self.confirmation_phrases)

        evidence: list[EvidenceItem] = []
        if has_conf_text:
            evidence.append(EvidenceItem(kind="confirmation_page", strength="weak"))
        if self._last_submit_http_2xx:
            evidence.append(EvidenceItem(kind="submit_http_2xx", strength="weak"))
        if has_conf_text and self._last_submit_http_2xx:
            evidence.append(EvidenceItem(kind="page_and_network", strength="strong"))
        return evidence
