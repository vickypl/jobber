"""Deterministic Python job matcher counterpart (Section 7.3)."""

from __future__ import annotations


def compute_weighted_score(
    *,
    required_skills: list[str],
    candidate_skills: set[str],
    exp_fit: float,       # 0.0 .. 1.0
    title_sim: float,     # 0.0 .. 1.0
    semantic_sim: float,  # 0.0 .. 1.0
    domain_fit: float,    # 0.0 .. 1.0
    comp_fit: float | None = None,  # None -> neutral 0.5 (5/10)
) -> tuple[int, dict[str, int]]:
    """Computes the exact Section 7.3 weighted score (35/20/15/10/10/10 = 100)."""
    if not required_skills:
        skills_pts = 22
    else:
        norm_cand = {s.lower().strip() for s in candidate_skills}
        matched = sum(1 for r in required_skills if r.lower().strip() in norm_cand)
        skills_pts = round(35 * (matched / len(required_skills)))

    exp_pts = round(20 * max(0.0, min(1.0, exp_fit)))
    title_pts = round(15 * max(0.0, min(1.0, title_sim)))
    sem_pts = round(10 * max(0.0, min(1.0, semantic_sim)))
    dom_pts = round(10 * max(0.0, min(1.0, domain_fit)))
    comp_pts = 5 if comp_fit is None else round(10 * max(0.0, min(1.0, comp_fit)))

    breakdown = {
        "skills_score": skills_pts,
        "experience_score": exp_pts,
        "title_score": title_pts,
        "semantic_score": sem_pts,
        "domain_score": dom_pts,
        "compensation_score": comp_pts,
    }
    total = max(0, min(100, sum(breakdown.values())))
    return total, breakdown
