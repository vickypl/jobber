"""Python counterpart for the Local Mock ATS server (`python testdata/mock-ats/server.py`)."""

from __future__ import annotations

import json
from http.server import BaseHTTPRequestHandler, HTTPServer

JOBS = [
    {
        "id": "mock-101",
        "title": "Senior Backend Software Engineer (Go & Kafka)",
        "description": "Build distributed systems and fintech pipelines with Go, Java, Kafka, PostgreSQL, and Kubernetes.",
        "location": "Bengaluru, India",
        "work_mode": "hybrid",
        "exp_min": 4.0,
        "exp_max": 8.0,
        "posting_url": "http://127.0.0.1:8095/jobs/mock-101",
        "apply_url": "http://127.0.0.1:8095/jobs/mock-101/apply",
    }
]


class MockATSHandler(BaseHTTPRequestHandler):
    def do_GET(self) -> None:
        if self.path == "/api/boards/mockcorp/jobs":
            body = json.dumps({"jobs": JOBS}).encode("utf-8")
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(body)
            return
        html = b"""<!DOCTYPE html><html><body>
        <form id="application_form" method="POST" action="/jobs/mock-101/submit">
          <label for="full_name">Full Name *</label><input id="full_name" name="full_name" required />
          <label for="email">Email *</label><input id="email" name="email" type="email" required />
          <label for="phone">Phone *</label><input id="phone" name="phone" type="tel" required />
          <button id="submit_app" type="submit">Submit Application</button>
        </form></body></html>"""
        self.send_response(200)
        self.send_header("Content-Type", "text/html; charset=utf-8")
        self.end_headers()
        self.wfile.write(html)

    def do_POST(self) -> None:
        resp = b"<html><body><h1>Thank you for applying!</h1><p>Your application has been submitted.</p></body></html>"
        self.send_response(200)
        self.send_header("Content-Type", "text/html; charset=utf-8")
        self.end_headers()
        self.wfile.write(resp)


if __name__ == "__main__":
    print("Mock ATS listening on http://127.0.0.1:8095")
    HTTPServer(("127.0.0.1", 8095), MockATSHandler).serve_forever()
