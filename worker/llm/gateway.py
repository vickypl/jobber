"""Provider-agnostic LLM Gateway with hard daily USD spend cap enforced in code (Section 1.2 & Section 4)."""

from __future__ import annotations

import datetime as dt
import json
import os
from dataclasses import dataclass, field
from typing import Type, TypeVar

import httpx
from pydantic import BaseModel

from worker.llm.prompts import wrap_untrusted_data

T = TypeVar("T", bound=BaseModel)


class BudgetExceededError(RuntimeError):
    """Raised when daily_llm_budget_usd is reached (Section 14: pause answering; discovery continues)."""


@dataclass
class DailySpendTracker:
    daily_cap_usd: float = 2.00
    spend_by_date: dict[str, float] = field(default_factory=dict)

    def today_key(self) -> str:
        return dt.datetime.now(dt.timezone.utc).strftime("%Y-%m-%d")

    def today_spent(self) -> float:
        return self.spend_by_date.get(self.today_key(), 0.0)

    def check_allowed(self) -> None:
        spent = self.today_spent()
        if spent >= self.daily_cap_usd:
            raise BudgetExceededError(
                f"Daily LLM budget reached (${spent:.4f} / ${self.daily_cap_usd:.2f}). Answering paused."
            )

    def record(self, cost_usd: float) -> None:
        key = self.today_key()
        self.spend_by_date[key] = self.spend_by_date.get(key, 0.0) + max(0.0, cost_usd)


class LLMGateway:
    """Provider-agnostic structured output client supporting Ollama (0 API key), Gemini, OpenAI, and Anthropic."""

    def __init__(
        self,
        provider: str | None = None,
        small_model: str | None = None,
        strong_model: str | None = None,
        daily_budget_usd: float = 2.00,
    ) -> None:
        self.provider = (provider or os.getenv("LLM_PROVIDER", "ollama")).lower()
        self.small_model = small_model or os.getenv("LLM_SMALL_MODEL", "llama3.2:3b")
        self.strong_model = strong_model or os.getenv("LLM_STRONG_MODEL", "llama3.1:8b")
        self.ollama_url = os.getenv("OLLAMA_BASE_URL", "http://127.0.0.1:11434").rstrip("/")
        self.budget = DailySpendTracker(daily_cap_usd=daily_budget_usd)

    async def structured_call(
        self,
        system_prompt: str,
        untrusted_payload: str,
        schema: Type[T],
        *,
        trusted_context: dict | None = None,
        use_strong_model: bool = False,
    ) -> T:
        # 1. Hard budget check BEFORE making any network call (Section 1.2)
        self.budget.check_allowed()

        model = self.strong_model if use_strong_model else self.small_model
        user_content = wrap_untrusted_data(untrusted_payload)
        if trusted_context is not None:
            user_content = (
                f"VERIFIED_FACTS:\n{json.dumps(trusted_context, indent=2)}\n\n{user_content}"
            )

        if self.provider == "ollama":
            raw_json, cost = await self._call_ollama(model, system_prompt, user_content, schema)
        elif self.provider == "gemini":
            raw_json, cost = await self._call_gemini(model, system_prompt, user_content, schema)
        elif self.provider == "openai":
            raw_json, cost = await self._call_openai(model, system_prompt, user_content, schema)
        elif self.provider == "anthropic":
            raw_json, cost = await self._call_anthropic(model, system_prompt, user_content, schema)
        else:
            raise RuntimeError(
                f"Provider '{self.provider}' is running in deterministic/no-LLM mode"
            )

        self.budget.record(cost)
        return schema.model_validate_json(raw_json)

    async def _call_ollama(
        self, model: str, system_prompt: str, user_content: str, schema: Type[T]
    ) -> tuple[str, float]:
        async with httpx.AsyncClient(timeout=45.0) as client:
            resp = await client.post(
                f"{self.ollama_url}/api/chat",
                json={
                    "model": model,
                    "stream": False,
                    "format": schema.model_json_schema(),
                    "messages": [
                        {"role": "system", "content": system_prompt},
                        {"role": "user", "content": user_content},
                    ],
                },
            )
            resp.raise_for_status()
            data = resp.json()
            return data["message"]["content"], 0.0

    async def _call_gemini(
        self, model: str, system_prompt: str, user_content: str, schema: Type[T]
    ) -> tuple[str, float]:
        api_key = os.getenv("GEMINI_API_KEY", "").strip()
        if not api_key:
            raise RuntimeError("GEMINI_API_KEY is missing in .env")
        gem_model = model if "gemini" in model else "gemini-2.5-flash"
        url = f"https://generativelanguage.googleapis.com/v1beta/models/{gem_model}:generateContent"
        async with httpx.AsyncClient(timeout=45.0) as client:
            resp = await client.post(
                url,
                params={"key": api_key},
                json={
                    "systemInstruction": {"parts": [{"text": system_prompt}]},
                    "contents": [{"role": "user", "parts": [{"text": user_content}]}],
                    "generationConfig": {
                        "responseMimeType": "application/json",
                        "responseSchema": schema.model_json_schema(),
                    },
                },
            )
            resp.raise_for_status()
            payload = resp.json()
            usage = payload.get("usageMetadata", {})
            t_in = usage.get("promptTokenCount", 0)
            t_out = usage.get("candidatesTokenCount", 0)
            est_cost = (t_in * 0.15 + t_out * 0.60) / 1_000_000.0
            text = payload["candidates"][0]["content"]["parts"][0]["text"]
            return text, est_cost

    async def _call_openai(
        self, model: str, system_prompt: str, user_content: str, schema: Type[T]
    ) -> tuple[str, float]:
        api_key = os.getenv("OPENAI_API_KEY", "").strip()
        if not api_key:
            raise RuntimeError("OPENAI_API_KEY is missing in .env")
        oai_model = model if ("gpt" in model or "o4" in model) else "gpt-4o-mini"
        async with httpx.AsyncClient(timeout=45.0) as client:
            resp = await client.post(
                "https://api.openai.com/v1/chat/completions",
                headers={"Authorization": f"Bearer {api_key}"},
                json={
                    "model": oai_model,
                    "response_format": {"type": "json_object"},
                    "messages": [
                        {
                            "role": "system",
                            "content": f"{system_prompt}\nJSON Schema:\n{json.dumps(schema.model_json_schema())}",
                        },
                        {"role": "user", "content": user_content},
                    ],
                },
            )
            resp.raise_for_status()
            payload = resp.json()
            usage = payload.get("usage", {})
            tokens_in = usage.get("prompt_tokens", 0)
            tokens_out = usage.get("completion_tokens", 0)
            est_cost = (tokens_in * 0.50 + tokens_out * 1.50) / 1_000_000.0
            return payload["choices"][0]["message"]["content"], est_cost

    async def _call_anthropic(
        self, model: str, system_prompt: str, user_content: str, schema: Type[T]
    ) -> tuple[str, float]:
        api_key = os.getenv("ANTHROPIC_API_KEY", "").strip()
        if not api_key:
            raise RuntimeError("ANTHROPIC_API_KEY is missing in .env")
        ant_model = model if "claude" in model else "claude-3-5-haiku-latest"
        async with httpx.AsyncClient(timeout=45.0) as client:
            resp = await client.post(
                "https://api.anthropic.com/v1/messages",
                headers={
                    "x-api-key": api_key,
                    "anthropic-version": "2023-06-01",
                },
                json={
                    "model": ant_model,
                    "max_tokens": 1024,
                    "system": f"{system_prompt}\nReturn ONLY raw JSON matching:\n{json.dumps(schema.model_json_schema())}",
                    "messages": [{"role": "user", "content": user_content}],
                },
            )
            resp.raise_for_status()
            payload = resp.json()
            usage = payload.get("usage", {})
            est_cost = (usage.get("input_tokens", 0) * 0.80 + usage.get("output_tokens", 0) * 4.0) / 1_000_000.0
            return payload["content"][0]["text"], est_cost
