# Codex Gateway

Codex Gateway is a Windows desktop app that lets editors, chat clients, and scripts on your computer use your Codex subscription. It works with clients that accept a custom OpenAI-compatible base URL and API key, including clients without a Codex sign-in option.

Sign in through your browser once. The gateway creates a local API key, checks incoming requests, and forwards them to Codex using your OAuth authorization. The models run in the cloud, so you need an internet connection and a running gateway.

**All local keys share the connected account's subscription limits.** Each key works only with this gateway. You cannot use it directly on the OpenAI Platform. Give each client a separate key to track its usage and revoke access independently.

## Quick start

You need Windows 10 or 11 x64 and the Microsoft Edge WebView2 Runtime. The prebuilt app runs without Go, Node.js, Docker, or the Codex CLI. If you cloned this repository, [build the executable](#build-from-source) first.

1. Open `bin\CodexGateway.exe`. The desktop interface is in Chinese. The instructions below describe the controls in English.
2. On the overview screen, select the blue **Connect Codex** button in the subscription panel. Complete OAuth authorization in your browser. The temporary callback uses `localhost:1455` and expires after 10 minutes. Close the browser tab once authorization succeeds.
3. In the subscription panel, open the model list and choose a model ID. Refreshing the list queries the model catalog and account limits without sending a generation request.
4. In the API connection panel, copy the **Base URL** and the full **API Key** using the copy buttons. The gateway generates and saves a default key on first launch. You can create more keys in the second tab.
5. In your client, select OpenAI Responses or Chat Completions, paste the URL and key, and enter the model ID. If the client appends `/v1` automatically, use `http://127.0.0.1:8788` to avoid duplicating the path.

## Local API

The gateway listens only on `127.0.0.1`. The default base URL is `http://127.0.0.1:8788/v1`. If you change the port in Settings, update the URL in each client.

Send `Authorization: Bearer <local-api-key>` with every request under `/v1`. Keep keys out of URLs.

| Method and path | Purpose |
| --- | --- |
| `GET /health` | Check whether the local server is listening. This does not test account access. |
| `GET /v1/models` | List visible models for the connected account. Results are cached for five minutes. |
| `POST /v1/responses` | Generate a response as JSON or a server-sent event stream. |
| `POST /v1/chat/completions` | Use the Chat Completions format with JSON or streaming output. |

### Try it with Python

This example uses only the Python standard library. It prompts for your key without echoing it, then lists the available models. Press Enter at the model prompt to stop. Entering a model ID sends one generation request and uses subscription quota.

```python
from getpass import getpass
import json
from urllib.request import Request, urlopen

base = "http://127.0.0.1:8788/v1"
headers = {
    "Authorization": "Bearer " + getpass("Local gateway key: "),
    "Content-Type": "application/json",
}

with urlopen(Request(base + "/models", headers=headers), timeout=40) as response:
    print([item["id"] for item in json.load(response)["data"]])

model = input("Model ID (press Enter to stop): ").strip()
if model:
    body = json.dumps({"model": model, "input": "Reply with OK"}).encode()
    request = Request(base + "/responses", data=body, headers=headers)
    with urlopen(request, timeout=180) as response:
        print(json.load(response)["output"])
```

### Model discovery

The desktop app and `GET /v1/models` share the same catalog. Model IDs come from the connected account's online catalog, excluding entries marked as hidden. Listing a model does not verify that a generation request will succeed. A manual refresh bypasses the five-minute cache. If it fails, the desktop app labels any previously fetched results and shows the last successful update time.

The upstream catalog can vary by client version. The gateway sends the same value in the `client_version` query parameter and the `Version` header, with `0.180.0` as its baseline. It checks `models_cache.json` under `CODEX_HOME` or, by default, `%USERPROFILE%\.codex` for a newer stable three-part version. It uses only the version number from that file. The gateway works without the file and never imports the Codex CLI's login credentials.

Run `CodexGateway.exe --no-start` to inspect the account and model catalog without starting the local HTTP listener.

### Compatibility and limits

- The gateway supports text, image input, and function calls. Your client executes tools. The gateway does not run model-generated commands.
- Upstream requests use `store=false`. Send the conversation history with each turn. Server-side continuation with `previous_response_id`, background responses, and multiple Chat choices are unsupported.
- The gateway omits sampling, penalty, and maximum output length parameters when forwarding requests.
- Request bodies are limited to 16 MiB. The gateway accepts up to four concurrent requests. An upstream 401 can trigger one authorization refresh and retry. Once streaming starts, the gateway never replays the request automatically.

## Track usage by key

Open the third tab, **Usage**, and choose today, the last 7 days, the last 30 days, or all time. Date ranges use the computer's local calendar and include today.

The table ranks keys by known token usage. It shows request and failure counts, input and output tokens, cache hit rate, and last use. Expand the list to see inactive keys. Select a key or its details button to see the model breakdown and average duration. You can also open usage directly from key management.

The 7-day and 30-day charts highlight the peak day. Hover over or select a bar to see that day's tokens and requests. If there are no positive token totals, the chart plots request counts. Striped bars indicate partial token data.

| Metric | How to read it |
| --- | --- |
| Requests | Counts validated generation attempts, including failures. Streams and internal authorization retries count once. Health checks, catalog queries, and rejected inputs are excluded. |
| Total tokens | Uses the upstream total when supplied. Otherwise, the gateway adds input and output if both are known. Input already includes cached tokens, and output includes reasoning tokens. |
| Cache hit rate | Divides the sum of cached input tokens by the sum of input tokens for the same requests. Only requests with positive input and a valid cache count contribute to the rate and uncached input count. |
| Token share | A key's share uses all known gateway tokens in the period. A model's share uses the selected key's known tokens. These percentages cannot predict subscription balance or cost. |
| Missing data | A dash means unknown. A zero means a measured zero or no requests. An asterisk marks partial coverage. The gateway keeps usage already received if a request fails or a stream ends early. |

For example, two requests with 900 of 1,000 and 0 of 100 input tokens cached have a combined hit rate of **81.8%** (900 divided by 1,100), with 200 uncached tokens. Requests missing cache data still contribute to total input when their input counts are known.

Subscription limits come from the account's upstream quota snapshot. Local usage statistics cover only requests routed through this gateway.

## Manage the gateway and local data

- **Background operation.** Closing the window keeps the gateway running when the system tray is available. Click the tray icon or reopen the executable to restore the window. To stop the app, choose Exit in Settings. On exit, the gateway waits up to five seconds for pending usage records. Starting automatically at Windows sign-in is optional and off by default.
- **Keys and accounts.** Disabling or deleting a key blocks new requests immediately. After rotating a key, update its client. Disconnecting the account stops the gateway, removes its saved authorization, invalidates the old keys, and creates a new default key. Reconnect and start the gateway to resume. Other apps retain their own sign-ins.
- **Storage.** The SQLite database lives at `%LOCALAPPDATA%\CodexGateway\gateway.db`. Windows DPAPI protects the saved OAuth authorization and recoverable keys for the current Windows user. The gateway authenticates requests using key digests. Keep the database, keys, and browser callback private.
- **Request logs.** The fourth tab filters the latest 100 generation requests by key. The database keeps up to 500 detailed records, including timestamps, endpoints, models, key IDs and names, status, duration, and usage. Logs omit prompts, responses, and key values. Clearing logs removes details for all keys, including those hidden by the filter.
- **History.** Daily totals by key ID and model survive log cleanup and key rotation. A replacement key has its own history. Deleted or rotated keys remain visible in periods when they were used.
- **Older databases.** The first upgrade recovers counts, durations, status, and known token totals from retained logs. Older records lack key IDs, so the app groups them separately by name. Identical names can refer to different keys. Where older daily counts exceed retained details, the app reports the gap. Deleted details and missing historical token breakdowns cannot be reconstructed.

## Troubleshooting

| Symptom | What to check |
| --- | --- |
| Port already in use | Choose another port in Settings and update your clients. Port 1455 is reserved for the temporary OAuth callback. |
| HTTP 401 | Copy the full local key and confirm it is enabled. Send it in the authorization header. |
| HTTP 403 or 429 | Check model access, subscription limits, and concurrent requests. Retry after the limit clears. |
| HTTP 413 | Reduce the request body to 16 MiB or less. |
| HTTP 503 | Open the desktop app and connect your account. |
| Login expired or upstream request rejected | Reauthorize in Settings. The upstream Codex protocol can change. The gateway never falls back to a separately billed Platform API. |

## Build from source

Use Windows x64 and Go 1.26 or later. From the repository root, run the following command in PowerShell.

```powershell
.\build.ps1
```

The script prefers a local Go toolchain in `.tools\go` when present. The first build may need network access to download the dependencies listed in `go.mod`. The script generates Windows resources, runs the Go tests, and builds `bin\CodexGateway.exe`. Wails embeds the HTML, CSS, and JavaScript in the executable. There is no separate frontend build step.

## Attribution and licenses

See the [TokenRouter source map](TOKENROUTER.md) for the upstream revision, source locations, changes, and copyright notices. The repository includes the [LGPLv3](COPYING.LESSER), [GPLv3](COPYING), and [Go dependency notices](THIRD_PARTY.txt). Codex Gateway is an independent project with no official affiliation with TokenFlux or OpenAI.
