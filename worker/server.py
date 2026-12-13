"""Host HTTP Server for the Python Headed Browser & QA Worker (`python -m worker.server`).

Binds strictly to 127.0.0.1:8090 so the Go Orchestrator can invoke Playwright headed browser
fill and single-submit activities on the host (Section 4: "browser worker on the host").
"""

from __future__ import annotations

import asyncio
import json
import os
from http.server import BaseHTTPRequestHandler, HTTPServer

from worker.activities.temporal_activities import BrowserApplicationRunner
from worker.browser.context_manager import EmployerBrowserManager

_LOOP = asyncio.new_event_loop()
_BROWSER_MGR = EmployerBrowserManager(
    artifacts_dir=os.getenv("JOBBER_ARTIFACTS_DIR", "./artifacts"),
    headless=os.getenv("PLAYWRIGHT_HEADLESS", "false").lower() == "true",
)
_RUNNER = BrowserApplicationRunner(_BROWSER_MGR)


class WorkerHTTPHandler(BaseHTTPRequestHandler):
    def do_GET(self) -> None:
        if self.path == "/healthz":
            self._send_json(200, {"ok": True, "headless": _BROWSER_MGR.headless})
            return
        self._send_json(404, {"error": "not found"})

    def do_POST(self) -> None:
        length = int(self.headers.get("Content-Length", "0"))
        raw = self.rfile.read(length) if length > 0 else b"{}"
        try:
            payload = json.loads(raw.decode("utf-8"))
        except Exception as exc:
            self._send_json(400, {"error": f"invalid json: {exc}"})
            return

        try:
            if self.path == "/activities/fill":
                result = _LOOP.run_until_complete(_RUNNER.fill_and_verify_readback(payload))
                self._send_json(200, result)
                return
            if self.path == "/activities/submit":
                result = _LOOP.run_until_complete(_RUNNER.submit_once(payload))
                self._send_json(200, result)
                return
            self._send_json(404, {"error": "unknown endpoint"})
        except PermissionError as exc:
            self._send_json(403, {"error": str(exc)})
        except Exception as exc:
            self._send_json(500, {"error": str(exc)})

    def _send_json(self, code: int, data: dict) -> None:
        body = json.dumps(data).encode("utf-8")
        self.send_response(code)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


def main() -> None:
    asyncio.set_event_loop(_LOOP)
    host = "127.0.0.1"
    port = int(os.getenv("PYTHON_WORKER_PORT", "8090"))
    server = HTTPServer((host, port), WorkerHTTPHandler)
    print(f"Jobber Python Browser Worker listening on http://{host}:{port} (headless={_BROWSER_MGR.headless})")
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        _LOOP.run_until_complete(_BROWSER_MGR.stop())
        server.server_close()


if __name__ == "__main__":
    main()
