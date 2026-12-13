"""Resume parser (PDF via pdfplumber, DOCX via python-docx) -> ExtractedResumeProfile (Section 1.1 F1 & Section 4)."""

from __future__ import annotations

import hashlib
import re
from pathlib import Path

from worker.llm.gateway import LLMGateway
from worker.llm.prompts import RESUME_EXTRACTION_SYSTEM_PROMPT
from worker.llm.schemas import ExtractedResumeProfile, ExtractedSkill

_EMAIL_RE = re.compile(r"[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}")
_PHONE_RE = re.compile(r"(?:\+?\d{1,3}[\s-]?)?(?:\d[\s-]?){9,12}\d")
_LINKEDIN_RE = re.compile(r"https?://(?:www\.)?linkedin\.com/in/[A-Za-z0-9_-]+/?")
_GITHUB_RE = re.compile(r"https?://(?:www\.)?github\.com/[A-Za-z0-9_-]+/?")

_KNOWN_SKILLS = [
    "Go", "Java", "Python", "Kafka", "PostgreSQL", "Kubernetes",
    "Docker", "gRPC", "Redis", "AWS", "GCP", "Microservices", "Temporal",
]


def compute_sha256(file_path: str | Path) -> str:
    h = hashlib.sha256()
    with open(file_path, "rb") as f:
        for chunk in iter(lambda: f.read(65536), b""):
            h.update(chunk)
    return h.hexdigest()


def extract_raw_text(file_path: str | Path) -> str:
    path = Path(file_path)
    suffix = path.suffix.lower()
    if suffix == ".pdf":
        import pdfplumber

        pages: list[str] = []
        with pdfplumber.open(path) as pdf:
            for page in pdf.pages:
                txt = page.extract_text() or ""
                if txt.strip():
                    pages.append(txt)
        return "\n".join(pages)

    if suffix in (".docx", ".doc"):
        import docx

        document = docx.Document(str(path))
        return "\n".join(p.text for p in document.paragraphs if p.text.strip())

    return path.read_text(encoding="utf-8", errors="replace")


def deterministic_parse_text(text: str) -> ExtractedResumeProfile:
    """Zero-fabrication deterministic baseline parser: sets skill.years=None so user verifies once."""
    lines = [ln.strip() for ln in text.splitlines() if ln.strip()]
    full_name = lines[0] if lines else None
    email_m = _EMAIL_RE.search(text)
    phone_m = _PHONE_RE.search(text)
    li_m = _LINKEDIN_RE.search(text)
    gh_m = _GITHUB_RE.search(text)

    lower_text = text.lower()
    skills: list[ExtractedSkill] = []
    for sk in _KNOWN_SKILLS:
        if re.search(rf"\b{re.escape(sk.lower())}\b", lower_text):
            # Never guess years per skill! Leave None until user reviews (Section 6).
            skills.append(ExtractedSkill(name=sk, years=None))

    return ExtractedResumeProfile(
        full_name=full_name,
        email=email_m.group(0) if email_m else None,
        phone=phone_m.group(0).strip() if phone_m else None,
        linkedin_url=li_m.group(0) if li_m else None,
        github_url=gh_m.group(0) if gh_m else None,
        skills=skills,
    )


async def parse_resume_file(
    file_path: str | Path, gateway: LLMGateway | None = None
) -> tuple[str, ExtractedResumeProfile]:
    """Returns (sha256_hex, ExtractedResumeProfile) ready for user review before marking verified."""
    sha = compute_sha256(file_path)
    raw_text = extract_raw_text(file_path)
    if gateway is not None:
        try:
            extracted = await gateway.structured_call(
                RESUME_EXTRACTION_SYSTEM_PROMPT,
                raw_text,
                ExtractedResumeProfile,
                use_strong_model=False,
            )
            return sha, extracted
        except Exception:
            pass
    return sha, deterministic_parse_text(raw_text)
