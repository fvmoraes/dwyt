#!/usr/bin/env python3
"""Integration repro for the Headroom buffered-CCR stream:false bug.

Bug (DWYT / OpenCode + OpenAI ChatGPT OAuth, 2026-12-20):
    A streaming POST /v1/responses whose tools carry `headroom_retrieve` makes
    Headroom's OpenAI handler force `stream:false` on the upstream request
    ("buffered CCR") so it can resolve retrievals server-side. The OpenAI
    Responses API authenticated via ChatGPT OAuth (Codex plan) REQUIRES
    `stream:true` and answers `400 "Stream must be set to true"`. GPT-6.x with
    ChatGPT login therefore never worked through the proxy.

This script reproduces the bug and verifies the fix WITHOUT touching the real
OpenAI API or the live DWYT proxy on 8787:

  * A mock upstream rejects any /v1/responses body with `stream:false`
    (exactly like OpenAI) and accepts `stream:true`.
  * A throwaway `headroom proxy` is started on an ephemeral port, pointed at the
    mock via OPENAI_TARGET_API_URL.
  * A streaming /v1/responses request is sent with a JWT bearer that classifies
    as OAuth but carries NO `chatgpt_account_id` claim (so `is_chatgpt_auth`
    is False, mirroring what OpenCode V2 forwarded) and `headroom_retrieve` in
    tools.

Scenarios:
  A) no opt-out            -> mock must receive stream:false (bug reproduced)
  B) --no-ccr-response-handling -> mock must receive stream:true (fix verified)

Run:  python3 scripts/headroom_ccr_stream_repro.py
Exit: 0 when both scenarios behave as expected, 1 otherwise.

Only the Python standard library is used. The Headroom launcher is located from
~/.dwyt/bin/headroom (override with HEADROOM_BIN).
"""
from __future__ import annotations

import base64
import json
import os
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

RETRIEVE_TOOL = {
    "type": "function",
    "name": "headroom_retrieve",
    "description": "Retrieve compressed context by hash.",
    "parameters": {"type": "object", "properties": {"hash": {"type": "string"}}},
}


def free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def oauth_jwt_without_account_claim() -> str:
    """A 3-segment JWT -> classify_auth_mode=oauth, but resolve_codex_routing
    finds no chatgpt_account_id -> is_chatgpt_auth=False (the OpenCode V2 case)."""
    def b64(obj: dict) -> str:
        return base64.urlsafe_b64encode(json.dumps(obj).encode()).rstrip(b"=").decode()

    header = {"alg": "RS256", "typ": "JWT"}
    payload = {
        "iss": "https://auth.openai.com",
        "sub": "repro-user",
        "aud": "https://api.openai.com",
        "exp": int(time.time()) + 3600,
        "iat": int(time.time()),
        # NOTE: deliberately NO "https://api.openai.com/auth" claim.
    }
    return f"{b64(header)}.{b64(payload)}.repro-signature"


class MockUpstream(BaseHTTPRequestHandler):
    received: list[dict] = []
    lock = threading.Lock()

    def log_message(self, *args):  # silence
        pass

    def do_POST(self):
        length = int(self.headers.get("Content-Length", 0))
        raw = self.rfile.read(length) if length else b""
        try:
            body = json.loads(raw)
        except Exception:
            body = {}
        with self.lock:
            MockUpstream.received.append({"path": self.path, "stream": body.get("stream")})
        # Mimic the OpenAI Responses API under ChatGPT OAuth: non-streaming is
        # rejected outright.
        if body.get("stream") is False:
            payload = json.dumps(
                {"error": {"message": "Stream must be set to true", "type": "invalid_request_error"}}
            ).encode()
            self.send_response(400)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)
            return
        # stream:true -> a minimal Responses SSE stream.
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        events = [
            ("response.created", {"type": "response.created", "response": {"id": "resp_repro", "status": "in_progress"}}),
            ("response.completed", {"type": "response.completed", "response": {"id": "resp_repro", "status": "completed", "output": []}}),
        ]
        for name, data in events:
            self.wfile.write(f"event: {name}\ndata: {json.dumps(data)}\n\n".encode())
        try:
            self.wfile.flush()
        except Exception:
            pass


def wait_health(port: int, proc: subprocess.Popen, timeout: float = 45.0) -> bool:
    deadline = time.time() + timeout
    url = f"http://127.0.0.1:{port}/health"
    while time.time() < deadline:
        if proc.poll() is not None:
            return False
        try:
            with urllib.request.urlopen(url, timeout=2) as resp:
                if resp.status == 200:
                    return True
        except Exception:
            time.sleep(0.3)
    return False


def send_responses_request(proxy_port: int) -> tuple[int, str]:
    body = json.dumps(
        {
            "model": "gpt-6.2-sol",
            "stream": True,
            "input": [{"role": "user", "content": "hello"}],
            "tools": [RETRIEVE_TOOL],
        }
    ).encode()
    req = urllib.request.Request(
        f"http://127.0.0.1:{proxy_port}/v1/responses",
        data=body,
        method="POST",
        headers={
            "Content-Type": "application/json",
            "Accept": "text/event-stream",
            "Authorization": "Bearer " + oauth_jwt_without_account_claim(),
            "User-Agent": "opencode/2.6.1",
        },
    )
    try:
        with urllib.request.urlopen(req, timeout=30) as resp:
            return resp.status, resp.read(4096).decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        return e.code, e.read(4096).decode("utf-8", "replace")
    except Exception as e:  # noqa: BLE001
        return -1, str(e)


def run_scenario(headroom_bin: str, with_flag: bool) -> dict:
    mock_port = free_port()
    proxy_port = free_port()
    MockUpstream.received = []
    mock = ThreadingHTTPServer(("127.0.0.1", mock_port), MockUpstream)
    threading.Thread(target=mock.serve_forever, daemon=True).start()

    env = dict(os.environ)
    # Isolate the FLAG's effect: never rely on the inherited env opt-out.
    env.pop("HEADROOM_NO_CCR_RESPONSE_HANDLING", None)
    env["OPENAI_TARGET_API_URL"] = f"http://127.0.0.1:{mock_port}/v1"
    env["HEADROOM_PORT"] = str(proxy_port)

    args = [headroom_bin, "proxy", "--port", str(proxy_port)]
    if with_flag:
        args.append("--no-ccr-response-handling")

    log = tempfile.NamedTemporaryFile(prefix="headroom-repro-", suffix=".log", delete=False, mode="w+")
    proc = subprocess.Popen(args, env=env, stdout=log, stderr=subprocess.STDOUT)
    try:
        if not wait_health(proxy_port, proc):
            log.flush()
            log.seek(0)
            raise RuntimeError(f"proxy failed to become healthy:\n{log.read()}")
        status, text = send_responses_request(proxy_port)
        # Give the proxy a moment to finish forwarding/recording.
        time.sleep(0.5)
        with MockUpstream.lock:
            streams = [r["stream"] for r in MockUpstream.received]
        return {"with_flag": with_flag, "client_status": status, "upstream_streams": streams, "log": log.name}
    finally:
        proc.terminate()
        try:
            proc.wait(timeout=10)
        except subprocess.TimeoutExpired:
            proc.kill()
        mock.shutdown()
        log.close()


def main() -> int:
    headroom_bin = os.environ.get("HEADROOM_BIN") or shutil.which("headroom")
    if not headroom_bin:
        candidate = os.path.expanduser("~/.dwyt/bin/headroom")
        if os.path.exists(candidate):
            headroom_bin = candidate
    if not headroom_bin or not os.path.exists(headroom_bin):
        print("ERROR: headroom launcher not found (set HEADROOM_BIN)", file=sys.stderr)
        return 1
    print(f"Using headroom: {headroom_bin}")

    print("\n[Scenario A] NO opt-out (expect bug: upstream receives stream:false)")
    a = run_scenario(headroom_bin, with_flag=False)
    print(f"  client_status={a['client_status']} upstream_streams={a['upstream_streams']}")

    print("\n[Scenario B] --no-ccr-response-handling (expect fix: upstream receives stream:true)")
    b = run_scenario(headroom_bin, with_flag=True)
    print(f"  client_status={b['client_status']} upstream_streams={b['upstream_streams']}")

    bug_reproduced = False in a["upstream_streams"]
    fix_verified = bool(b["upstream_streams"]) and all(s is not False for s in b["upstream_streams"])

    print("\n=== RESULT ===")
    print(f"  Bug reproduced without opt-out (stream:false reached upstream): {bug_reproduced}")
    print(f"  Fix verified with flag (no stream:false reached upstream):      {fix_verified}")
    ok = bug_reproduced and fix_verified
    print("  PASS" if ok else "  FAIL")
    if not ok:
        print(f"  scenario A log: {a['log']}\n  scenario B log: {b['log']}", file=sys.stderr)
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main())