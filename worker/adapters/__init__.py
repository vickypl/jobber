"""Adapter registry resolving the highest-confidence ATSAdapter for a given URL & HTML."""

from __future__ import annotations

from worker.adapters.ashby import AshbyAdapter
from worker.adapters.base import ATSAdapter
from worker.adapters.generic import GenericAdapter
from worker.adapters.greenhouse import GreenhouseAdapter
from worker.adapters.lever import LeverAdapter
from worker.adapters.oracle import OracleRecruitingAdapter
from worker.adapters.workday import WorkdayAdapter


def get_adapter(ats_type: str = "", url: str = "", html: str = "") -> ATSAdapter:
    by_name: dict[str, type] = {
        "greenhouse": GreenhouseAdapter,
        "lever": LeverAdapter,
        "ashby": AshbyAdapter,
        "workday": WorkdayAdapter,
        "oracle": OracleRecruitingAdapter,
        "mock": GenericAdapter,
        "generic": GenericAdapter,
    }
    key = (ats_type or "").lower().strip()
    if key in by_name:
        return by_name[key]()

    candidates: list[ATSAdapter] = [
        GreenhouseAdapter(),
        LeverAdapter(),
        AshbyAdapter(),
        WorkdayAdapter(),
        OracleRecruitingAdapter(),
        GenericAdapter(),
    ]
    best = max(candidates, key=lambda a: a.detect(url, html))
    return best
