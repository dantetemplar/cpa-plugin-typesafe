#!/usr/bin/env python3
"""Optional TypeSafe SDK compatibility shim for the cpa-typesafe plugin.

Bridges TypeSafe SDK requests to CLIProxyAPI:
- POST /v1/systemone -> CPA /v1/decisions with the cpa-typesafe plugin fields
- GET  /v1/models with X-TypeSafe-SDK -> TypeSafe-format {"models": [...]}

If the request uses TYPESAFE_API_KEY as its bearer token, requests are proxied
directly to TypeSafe instead of going through CPA.
"""

import hmac
import json
import os

from aiohttp import ClientSession, ClientTimeout, TCPConnector, web

CPA_UPSTREAM = (os.environ.get("CPA_UPSTREAM", "").strip() or "http://127.0.0.1:8318").rstrip("/")
TYPESAFE_BASE = (os.environ.get("TYPESAFE_BASE_URL", "").strip() or "https://api.typesafe.ai").rstrip("/")
TYPESAFE_API_KEY = os.environ.get("TYPESAFE_API_KEY", "").strip()
BIND_ADDR = os.environ.get("BIND_ADDR", "").strip() or "127.0.0.1"
PORT = int(os.environ.get("PORT", "8317") or "8317")

TYPESAFE_MODELS = [
    {
        "name": "jev-latest",
        "description": "The latest iteration of TypeSafe's System One Model: Jev",
        "release_date": "2026-10-22",
    },
    {
        "name": "jev-preview",
        "description": "Preview the next version of Jev before it gets promoted to jev-latest",
        "release_date": "2026-10-14",
    },
]

HOP_BY_HOP = {
    "connection", "keep-alive", "proxy-authenticate", "proxy-authorization",
    "te", "trailers", "transfer-encoding", "upgrade", "content-length", "host",
}


def request_token(request) -> str:
    authorization = request.headers.get("Authorization", "").strip()
    if authorization.lower().startswith("bearer "):
        return authorization[7:].strip()
    return request.headers.get("X-Api-Key", "").strip()


def wrap_payload(payload) -> dict:
    if not isinstance(payload, dict):
        raise ValueError("request body must be a JSON object")
    wrapped = dict(payload)
    questions = payload.get("questions")
    wrapped["typesafe_questions"] = questions
    if isinstance(questions, dict) and questions:
        wrapped["questions"] = [{} for _ in questions.values()]
    else:
        wrapped["questions"] = [{}]
    if "input" not in wrapped and "state" in wrapped:
        wrapped["input"] = payload.get("state")
    return wrapped


def error_response(status: int, message: str) -> web.Response:
    return web.Response(
        status=status,
        text=json.dumps({"error": {"message": message, "type": "invalid_request_error"}}),
        content_type="application/json",
    )


async def handle(request: web.Request) -> web.StreamResponse:
    session: ClientSession = request.app["session"]
    path = request.path.rstrip("/")
    token = request_token(request)
    sdk_models = path == "/v1/models" and request.headers.get("X-TypeSafe-SDK") is not None
    direct = bool(TYPESAFE_API_KEY) and bool(token) and hmac.compare_digest(token, TYPESAFE_API_KEY) and (
        path == "/v1/systemone" or sdk_models
    )

    headers = {
        key: value for key, value in request.headers.items()
        if key.lower() not in HOP_BY_HOP and key.lower() != "accept-encoding"
    }
    headers["Accept-Encoding"] = "gzip, deflate"
    body = await request.read()
    upstream_base = CPA_UPSTREAM
    upstream_path = request.path_qs
    force_sdk_catalog = False

    if direct:
        upstream_base = TYPESAFE_BASE
        headers = {key: value for key, value in headers.items() if key.lower() != "content-encoding"}
    elif path == "/v1/systemone":
        if request.method != "POST":
            return error_response(405, "method not allowed")
        try:
            payload = json.loads(body.decode("utf-8"))
            wrapped = wrap_payload(payload)
        except (ValueError, UnicodeDecodeError) as exc:
            return error_response(400, str(exc) or "invalid TypeSafe request body")
        body = json.dumps(wrapped, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
        headers = {key: value for key, value in headers.items() if key.lower() not in ("content-encoding", "content-type")}
        headers["Content-Type"] = "application/json"
        query = f"?{request.query_string}" if request.query_string else ""
        upstream_path = "/v1/decisions" + query
    elif sdk_models:
        force_sdk_catalog = True

    headers["Content-Length"] = str(len(body))
    data = body if request.method not in ("GET", "HEAD") else None
    url = upstream_base + upstream_path

    async with session.request(request.method, url, headers=headers, data=data, allow_redirects=False) as resp:
        out_headers = {
            key: value for key, value in resp.headers.items()
            if key.lower() not in HOP_BY_HOP and key.lower() != "content-encoding"
        }
        content_type = (resp.headers.get("Content-Type") or "").lower()
        if "application/json" in content_type and "text/event-stream" not in content_type:
            raw = await resp.read()
            if force_sdk_catalog and resp.status == 200:
                raw = json.dumps({"models": TYPESAFE_MODELS}, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
            out_headers.pop("Content-Length", None)
            out_headers["Content-Type"] = "application/json"
            return web.Response(body=raw, status=resp.status, headers=out_headers)

        response = web.StreamResponse(status=resp.status, headers=out_headers)
        await response.prepare(request)
        async for chunk in resp.content.iter_chunked(65536):
            await response.write(chunk)
        await response.write_eof()
        return response


async def on_startup(app: web.Application) -> None:
    app["session"] = ClientSession(
        auto_decompress=True,
        timeout=ClientTimeout(total=None, sock_connect=10, sock_read=None),
        connector=TCPConnector(limit=0, force_close=True),
    )


async def on_cleanup(app: web.Application) -> None:
    await app["session"].close()


def main() -> None:
    app = web.Application(client_max_size=64 * 1024 * 1024)
    app.on_startup.append(on_startup)
    app.on_cleanup.append(on_cleanup)
    app.router.add_route("*", "/{path:.*}", handle)
    web.run_app(app, host=BIND_ADDR, port=PORT, print=lambda *_: None)


if __name__ == "__main__":
    main()
