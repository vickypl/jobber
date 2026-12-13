"""Pydantic structured-output schemas for the LLM Gateway (Section 3.1 & Section 4).

Trust Boundary Rule:
- The LLM NEVER receives passwords, tokens, or OTPs.
- The LLM returns structured data validated against these schemas only.
- None of these schemas carry authority to trigger submission.
"""

from __future__ import annotations

from typing import Literal, Optional
from pydantic import BaseModel, Field


class ExtractedSkill(BaseModel):
    name: str
    years: Optional[float] = Field(
        default=None,
        description="Only set if explicitly stated in resume text; otherwise MUST be null.",
    )


class ExtractedResumeProfile(BaseModel):
    full_name: Optional[str] = None
    email: Optional[str] = None
    phone: Optional[str] = None
    location: Optional[str] = None
    linkedin_url: Optional[str] = None
    github_url: Optional[str] = None
    current_title: Optional[str] = None
    current_company: Optional[str] = None
    total_experience_years: Optional[float] = None
    highest_degree: Optional[str] = None
    skills: list[ExtractedSkill] = Field(default_factory=list)


class ExtractedJobRequirements(BaseModel):
    required_skills: list[str] = Field(default_factory=list)
    preferred_skills: list[str] = Field(default_factory=list)
    exp_min_years: Optional[float] = None
    exp_max_years: Optional[float] = None
    work_mode: Optional[Literal["remote", "hybrid", "onsite"]] = None
    summary_reason: str = ""


class GroundedAnswerDraft(BaseModel):
    question_class: Literal[
        "direct_fact", "derived", "narrative", "sensitive", "legal", "unknown"
    ]
    draft_answer: Optional[str] = None
    cited_fact_keys: list[str] = Field(default_factory=list)
    needs_user_input: bool = True
    escalation_reason: Optional[str] = None


class AccessibilityFieldMapping(BaseModel):
    field_id: str
    canonical_fact_key: Optional[str] = None
    confidence: float = Field(ge=0.0, le=1.0)
