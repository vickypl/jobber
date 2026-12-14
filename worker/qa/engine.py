"""Question Engine with strict fact grounding and scope enforcement (Section 8).

Pipeline:
question -> classify -> look up approved answer (matching meaning AND scope)
         -> map to verified fact -> (narrative) draft from retrieved facts
         -> second-pass grounding check (rejects ungrounded numbers, employers, tech)
         -> policy check -> fill | escalate to manual queue
"""

from __future__ import annotations

import hashlib
import re
from dataclasses import dataclass, field

from worker.llm.gateway import LLMGateway
from worker.llm.prompts import NARRATIVE_DRAFT_SYSTEM_PROMPT
from worker.llm.schemas import GroundedAnswerDraft

_NUMBER_RE = re.compile(r"\b\d+(?:\.\d+)?\b")
_KNOWN_TECH_TERMS = {
    "go", "golang", "java", "python", "rust", "c++", "typescript", "javascript",
    "kafka", "rabbitmq", "postgresql", "postgres", "mysql", "mongodb", "redis",
    "cassandra", "dynamodb", "kubernetes", "docker", "terraform", "aws", "gcp",
    "azure", "temporal", "spark", "flink", "graphql", "grpc",
}


class UngroundedClaimError(ValueError):
    """Raised when a drafted or candidate answer introduces numbers, employers, or tech absent from cited facts."""


@dataclass
class QAOutcome:
    question: str
    q_class: str
    scope: str
    can_fill: bool
    value: str | None = None
    origin: str = "fact"
    fact_keys: list[str] = field(default_factory=list)
    escalate_reason: str | None = None


def normalize_question(q: str) -> str:
    return " ".join(q.lower().strip().strip("*?:.").split())


def legal_text_scope(exact_text: str) -> str:
    digest = hashlib.sha256(exact_text.strip().encode("utf-8")).hexdigest()
    return f"hash:{digest}"


def classify_question(question: str, company_name: str = "") -> tuple[str, str, str]:
    """Returns (question_class, policy_category, required_scope)."""
    ql = question.lower().strip()
    comp_slug = re.sub(r"[^a-z0-9]+", "-", company_name.lower()).strip("-") or "unknown"

    if any(k in ql for k in ("i certify", "i hereby", "privacy policy", "terms", "consent", "acknowledge", "background check")):
        return "legal", "legal_declaration", legal_text_scope(question)

    if any(k in ql for k in ("criminal", "felony", "convicted")):
        return "sensitive", "criminal_history", "global"
    if any(k in ql for k in ("gender", "race", "ethnicity", "veteran", "disability", "pronoun")):
        return "sensitive", "demographic", "global"
    if any(k in ql for k in ("sponsorship", "visa")):
        return "sensitive", "sponsorship", "global"
    if any(k in ql for k in ("authorized to work", "legally authorized", "work authorization")):
        return "sensitive", "work_authorization", "global"
    if any(k in ql for k in ("salary", "ctc", "compensation", "pay expectation")):
        return "sensitive", "salary", "global"

    # Section 8: 'A "Why this company?" answer is never reused across companies.'
    if "why " in ql and ("company" in ql or "join" in ql or (company_name and company_name.lower() in ql)):
        return "narrative", "free_text_new", f"company:{comp_slug}"

    if any(k in ql for k in ("challenging project", "tell us about", "proud of", "cover letter")):
        return "narrative", "free_text_new", "global"

    is_overall_exp = ql in ("total experience", "years of experience") or "total experience" in ql or "total years of experience" in ql
    if not is_overall_exp and "years" in ql and any(
        t in ql for t in ("experience with", "experience in", "years of ", "years with ", "years in ")
    ):
        return "derived", "derived_skill_years", "global"

    direct_keys = (
        "first name", "last name", "full name", "name", "email", "phone", "mobile",
        "location", "city", "linkedin", "github", "portfolio", "website",
        "notice period", "total experience", "years of experience", "current title",
        "current company", "current employer", "degree",
    )
    if any(k in ql for k in direct_keys):
        return "direct_fact", "direct_fact", "global"

    return "unknown", "unknown", "global"


def verify_grounding(
    answer_text: str,
    cited_facts: dict[str, str],
    known_unverified_employers: set[str] | None = None,
) -> None:
    """Second-pass grounding check (Section 8):
    Rejects any number, technology, or unverified employer absent from `cited_facts`.
    """
    if not cited_facts:
        raise UngroundedClaimError("No cited facts supplied: 'No fact, no answer.'")

    corpus = " ".join(str(v) for v in cited_facts.values()).lower()

    # 1. Every numeric claim MUST exist in the cited facts
    for num in _NUMBER_RE.findall(answer_text):
        if num not in corpus:
            raise UngroundedClaimError(
                f"Ungrounded number '{num}' in answer does not appear in cited facts"
            )

    # 2. Every mentioned technology term MUST exist in the cited facts
    words = {w.strip(".,;:!?()[]{}\"'").lower() for w in answer_text.split()}
    for tech in words & _KNOWN_TECH_TERMS:
        canon_variants = {tech}
        if tech in ("go", "golang"):
            canon_variants = {"go", "golang"}
        elif tech in ("postgres", "postgresql"):
            canon_variants = {"postgres", "postgresql"}
        if not any(v in corpus for v in canon_variants):
            raise UngroundedClaimError(
                f"Ungrounded technology '{tech}' absent from cited facts"
            )

    # 3. Reject any known employer name not present in cited facts
    if known_unverified_employers:
        ans_lower = answer_text.lower()
        for emp in known_unverified_employers:
            el = emp.lower().strip()
            if el and el in ans_lower and el not in corpus:
                raise UngroundedClaimError(
                    f"Ungrounded employer claim '{emp}' absent from cited facts"
                )


class QuestionEngine:
    def __init__(
        self,
        verified_facts: dict[str, str],
        approved_answers: dict[tuple[str, str], tuple[str, list[str]]] | None = None,
        always_ask: set[str] | None = None,
        gateway: LLMGateway | None = None,
    ) -> None:
        self.facts = {k: v for k, v in verified_facts.items() if v is not None and str(v).strip() not in ("", "null", "None")}
        # Keyed by (question_norm_or_legal_scope, scope) -> (answer, cited_fact_keys)
        self.approved = approved_answers or {}
        self.always_ask = always_ask or {
            "salary", "work_authorization", "sponsorship", "demographic",
            "criminal_history", "legal_declaration", "free_text_new",
        }
        self.gateway = gateway

    async def answer(self, question: str, company_name: str = "") -> QAOutcome:
        q_class, category, scope = classify_question(question, company_name)
        q_norm = normalize_question(question)

        # 1. Exact scoped approved answer check (respects company scope & legal exact text hash!)
        lookup_key = (scope, scope) if q_class == "legal" else (q_norm, scope)
        if lookup_key in self.approved:
            ans_val, fact_keys = self.approved[lookup_key]
            if q_class != "legal" and fact_keys:
                cited = {k: self.facts[k] for k in fact_keys if k in self.facts}
                verify_grounding(ans_val, cited)
            return QAOutcome(
                question=question,
                q_class=q_class,
                scope=scope,
                can_fill=True,
                value=ans_val,
                origin="approved",
                fact_keys=fact_keys,
            )

        # 2. Policy always_ask & legal declarations ALWAYS escalate when not explicitly approved
        if q_class == "legal":
            return QAOutcome(
                question=question,
                q_class=q_class,
                scope=scope,
                can_fill=False,
                escalate_reason=f"Legal consent requires explicit approval for exact text hash ({scope})",
            )

        if category in self.always_ask:
            # Draft narrative for first-time user review if LLM gateway is available, NEVER auto-fill!
            if q_class == "narrative" and self.gateway is not None and self.facts:
                try:
                    draft = await self.gateway.structured_call(
                        NARRATIVE_DRAFT_SYSTEM_PROMPT,
                        question,
                        GroundedAnswerDraft,
                        trusted_context=self.facts,
                        use_strong_model=True,
                    )
                    if draft.draft_answer and draft.cited_fact_keys:
                        cited = {k: self.facts[k] for k in draft.cited_fact_keys if k in self.facts}
                        verify_grounding(draft.draft_answer, cited)
                        return QAOutcome(
                            question=question,
                            q_class=q_class,
                            scope=scope,
                            can_fill=False,
                            value=draft.draft_answer,
                            origin="generated",
                            fact_keys=draft.cited_fact_keys,
                            escalate_reason="Narrative draft grounded in facts — approve first time before filling (Section 8)",
                        )
                except Exception as exc:
                    return QAOutcome(
                        question=question,
                        q_class=q_class,
                        scope=scope,
                        can_fill=False,
                        escalate_reason=f"Narrative requires human answer ({exc})",
                    )
            return QAOutcome(
                question=question,
                q_class=q_class,
                scope=scope,
                can_fill=False,
                escalate_reason=f"Category '{category}' is in always_ask without a stored scoped approval",
            )

        # 3. Direct & Derived facts strictly from verified self.facts
        ql = question.lower().strip()
        key_map = [
            ("first name", "first_name"),
            ("last name", "last_name"),
            ("full name", "full_name"),
            ("email", "email"),
            ("phone", "phone"),
            ("mobile", "phone"),
            ("location", "location"),
            ("city", "location"),
            ("linkedin", "linkedin_url"),
            ("github", "github_url"),
            ("portfolio", "portfolio_url"),
            ("website", "portfolio_url"),
            ("notice period", "notice_period_days"),
            ("total experience", "total_experience_years"),
            ("years of experience", "total_experience_years"),
            ("current title", "current_title"),
            ("current company", "current_company"),
            ("current employer", "current_company"),
            ("degree", "highest_degree"),
        ]
        if q_class == "direct_fact":
            target_key = "full_name" if ql == "name" else None
            for phrase, fk in key_map:
                if phrase in ql:
                    target_key = fk
                    break
            if target_key and target_key in self.facts:
                val = str(self.facts[target_key])
                verify_grounding(val, {target_key: val})
                return QAOutcome(
                    question=question,
                    q_class=q_class,
                    scope=scope,
                    can_fill=True,
                    value=val,
                    origin="fact",
                    fact_keys=[target_key],
                )
            return QAOutcome(
                question=question,
                q_class=q_class,
                scope=scope,
                can_fill=False,
                escalate_reason=f"Fact '{target_key}' is null/missing in profile — never guess",
            )

        if q_class == "derived":
            dynamic_skills: set[str] = set()
            for fk_name in self.facts:
                if fk_name.startswith("skill.years."):
                    dynamic_skills.add(fk_name.removeprefix("skill.years."))
                elif fk_name.startswith("skill.present."):
                    dynamic_skills.add(fk_name.removeprefix("skill.present."))
            for sk in sorted(dynamic_skills, key=len, reverse=True):
                if sk in ql:
                    fk = f"skill.years.{sk}"
                    if fk in self.facts:
                        val = str(self.facts[fk])
                        verify_grounding(val, {fk: val})
                        return QAOutcome(
                            question=question,
                            q_class=q_class,
                            scope=scope,
                            can_fill=True,
                            value=val,
                            origin="fact",
                            fact_keys=[fk],
                        )
                    return QAOutcome(
                        question=question,
                        q_class=q_class,
                        scope=scope,
                        can_fill=False,
                        escalate_reason=f"'{fk}' is null — record exact years in profile.yaml first",
                    )

        return QAOutcome(
            question=question,
            q_class=q_class,
            scope=scope,
            can_fill=False,
            escalate_reason="Unknown question with no verified fact or scoped approved answer",
        )
