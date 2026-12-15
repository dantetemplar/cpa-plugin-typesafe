# TypeSafe (Jev) plugin for CLIProxyAPI

A native [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) plugin that adds
[TypeSafe](https://typesafe.ai) **Jev** (System One) models and decisions support.

## Features

- Registers `jev-latest` and `jev-preview` with `supports_decisions: true`
- Native CPA executor for `openai-decisions` requests (`POST /v1/decisions`)
- Per-credential settings stored in standard TypeSafe auth files
- Management page **Plugins → TypeSafe**: create/edit/delete auth files, test
  connections, copy endpoint examples
- Quota management per credential:
  - real **Balance**, **Spent**, and credits from the TypeSafe console when a
    `console_cookie` is configured;
  - local token/request tracking and estimated spend when no cookie is set
- Automatic `Set-Cookie` rotation cache for the console session
- Optional TypeSafe SDK compatibility shim in `examples/typesafe_sdk_shim.py`
  for `POST /v1/systemone` and `GET /v1/models` with `X-TypeSafe-SDK`

Tested with CLIProxyAPI **v8.1.22** (plugin schema version 13).

## Installation

### From the plugin store

Once listed in the official CLIProxyAPI Plugins Store, install **TypeSafe (Jev)**
from the management UI (**Plugins → Store**).

### Manual

1. Download the archive for your platform and architecture plus `checksums.txt`
   from [Releases](../../releases):
   `cpa-typesafe_<version>_<darwin|linux|windows>_<amd64|arm64>.zip`.
2. Verify and extract the library into your CPA plugins directory:
   ```bash
   sha256sum -c checksums.txt
   unzip cpa-typesafe_<version>_linux_amd64.zip -d /root/cliproxyapi/plugins/
   ```
   Each archive contains the platform library at its root:
   `cpa-typesafe.so` on Linux, `cpa-typesafe.dylib` on macOS, and
   `cpa-typesafe.dll` on Windows.
3. Enable plugins in `config.yaml`:
   ```yaml
   plugins:
     enabled: true
     dir: /root/cliproxyapi/plugins
     configs:
       cpa-typesafe:
         enabled: true
         priority: 10
   ```
4. Restart CLIProxyAPI.

The plugin has **no plugin-level API key or base URL settings**. All connection
settings live in per-credential auth files.

## Auth files

Create `/root/.cli-proxy-api/typesafe.json` (or use **Plugins → TypeSafe** to add
multiple credentials):

```json
{
  "type": "typesafe",
  "id": "typesafe",
  "label": "TypeSafe",
  "api_key": "${TYPESAFE_API_KEY}",
  "base_url": "https://api.typesafe.ai",
  "request_timeout": "5m",
  "console_cookie": "session=..."
}
```

Fields:

| Field | Required | Description |
| --- | --- | --- |
| `api_key` | yes | TypeSafe API key. `${ENV}` expansion is supported. |
| `base_url` | no | Defaults to `https://api.typesafe.ai`. |
| `request_timeout` | no | Go duration, default `5m`. |
| `console_cookie` | no | Full `Cookie` header from the logged-in console for real balance/credits. Supports `${ENV}`. |
| `label`, `id`, `disabled` | no | Standard credential fields. |

TypeSafe auth files are regular CPA credential files (`type: "typesafe"`). There
is no separate OAuth login entry: create or edit them on the TypeSafe page or in
**Auth Files**.

### Console cookie (real balance)

The public TypeSafe API has no billing endpoint. Real balance/credits come from
`https://console.typesafe.ai/api/billing/overview`, which requires a browser
session cookie:

1. Sign in at `https://console.typesafe.ai/billing`.
2. Open DevTools → Network → select the `overview` request.
3. Copy the full `Cookie` request header value.
4. Paste it into **Console cookie** on the TypeSafe page, or set `console_cookie`
   in the auth file.

The cookie is sent only to `console.typesafe.ai`. Rotated `Set-Cookie` values are
cached in the plugin state directory (`~/.local/state/cpa-typesafe/`, override
with `TYPESAFE_STATE_DIR`). The console session is not refreshable indefinitely
(organization session policy); when it expires, paste a fresh cookie. Without a
cookie, quota shows locally tracked tokens/requests and estimated spend at
`$0.042 / 1M input tokens`.

## Native CPA endpoint

CPA exposes decisions at:

```http
POST /v1/decisions
Authorization: Bearer <CPA_API_KEY>
Content-Type: application/json

{
  "model": "jev-latest",
  "input": "Hello!",
  "questions": [{}],
  "typesafe_questions": {
    "is_urgent": {"type": "noul", "instructions": "Is this urgent?"}
  }
}
```

`typesafe_questions` is the TypeSafe questions object. The plugin restores it
before forwarding to TypeSafe `/v1/systemone`. Output is standard OpenAI
Decisions JSON with TypeSafe `usage` preserved.

## TypeSafe SDK endpoint (optional shim)

TypeSafe's official SDK expects `POST /v1/systemone` and `GET /v1/models` with
`X-TypeSafe-SDK`. Run the included shim in front of CPA:

```bash
pip install -r examples/requirements.txt
CPA_UPSTREAM=http://127.0.0.1:8318 \
TYPESAFE_API_KEY=ts_... \
PORT=8317 \
python3 examples/typesafe_sdk_shim.py
```

Set the SDK `baseURL` to `http://<host>:8317` and `apiKey` to either:

- a CPA client API key — requests go through CPA and the selected TypeSafe auth
  file (tracked in quota);
- `TYPESAFE_API_KEY` — requests are proxied directly to TypeSafe.

## Quota

Each auth file has its own quota request, local usage stats, and console cookie
cache. Management API:

- `POST /v8/management/plugins/cpa-typesafe/quota`
- `GET /v0/management/plugins/cpa-typesafe/status`
- `POST /v0/management/plugins/cpa-typesafe/test`

State files live outside the CPA auth directory:

- `~/.local/state/cpa-typesafe/typesafe-usage.json`
- `~/.local/state/cpa-typesafe/typesafe-console-cookie.json`

## Build and test

```bash
CGO_ENABLED=1 go test ./...
CGO_ENABLED=1 go build -trimpath -buildmode=c-shared \
  -ldflags="-s -w" -o cpa-typesafe.so .
```

Release assets follow the plugin store conventions and cover every supported
platform:

```text
cpa-typesafe_<version>_darwin_amd64.zip   (contains cpa-typesafe.dylib)
cpa-typesafe_<version>_darwin_arm64.zip   (contains cpa-typesafe.dylib)
cpa-typesafe_<version>_linux_amd64.zip    (contains cpa-typesafe.so)
cpa-typesafe_<version>_linux_arm64.zip    (contains cpa-typesafe.so)
cpa-typesafe_<version>_windows_amd64.zip  (contains cpa-typesafe.dll)
cpa-typesafe_<version>_windows_arm64.zip  (contains cpa-typesafe.dll)
checksums.txt
```

State-file locking uses `flock` on Unix and `LockFileEx` on Windows
(`filelock_unix.go` / `filelock_windows.go`), so all six targets build from the
same source. The release workflow in `.github/workflows/release.yml` builds the
full matrix, packages one archive per target, and publishes `checksums.txt`
covering every archive.

## License

MIT
