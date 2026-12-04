# @tsbox/http

Outgoing HTTP requests to hosts the operator grants. The request is made **on the host** by tsboxd; the box itself
still has no network.

```bash
tsbox run fetch.ts --driver gvisor --sdk http --grant http:host=api.github.com
```

```ts
import { fetch } from "@tsbox/http";

const r = await fetch("https://api.github.com/repos/denoland/deno");
console.log(r.status, r.json<{ stargazers_count: number }>().stargazers_count);

await fetch("https://api.example.org/items", {
  method: "POST",
  headers: { "content-type": "application/json" },
  body: JSON.stringify({ name: "x" }),
});
```

## API

```ts
function fetch(url: string, init?: FetchInit): Promise<FetchResponse>;

interface FetchInit {
  method?: "GET" | "HEAD" | "POST" | "PUT" | "PATCH" | "DELETE";
  headers?: Record<string, string>;
  body?: string;
}

interface FetchResponse {
  readonly status: number;
  readonly ok: boolean;          // 200–299
  readonly url: string;          // after redirects
  readonly headers: Record<string, string>;
  readonly body: string;
  json<T = unknown>(): T;
}
```

This is **not** the Web `fetch`: bodies are strings, and the response is fully buffered.

Errors (`SdkError`): `permission_denied` (host not granted), `too_large`, `timeout`, `unavailable`.

## Grants

| Right | Type | Example |
|---|---|---|
| `host` (required, multiple) | host pattern | `api.github.com`, `*.example.org` |

```bash
--grant http:host=api.github.com --grant 'http:host=*.example.org'
```

## Settings

| Setting | Default | Meaning |
|---|---|---|
| `maxBody` | `1Mi` | largest response body |
| `timeout` | `10s` | time limit per request |
| `userAgent` | `tsbox-http/0.1` | `User-Agent` header |
| `allowHTTP` | `false` | also allow unencrypted `http://` |
| `allowPrivate` | `false` | allow private, loopback and link-local addresses |

```bash
--sdk-config http:timeout=5s --sdk-config http:maxBody=256Ki
```

The whole result – body as a JSON string (quotes and newlines count twice) plus headers – must fit **1020 KiB**;
otherwise `fetch` fails with `too_large`.

## Protections

- **HTTPS only** unless `allowHTTP`.
- **Host allowlist** checked for the URL and for **every redirect**.
- **IP check while connecting**: private, loopback and link-local addresses are refused – against SSRF and DNS
  rebinding (the check happens on the actual connection, not only at DNS resolution).
- **No proxy, no cookies.**
- Size and time limits per request.

## Limits

| Method | Rate | Burst | Concurrency | Max params | Max result | Timeout |
|---|---|---|---|---|---|---|
| `fetch` | 10/s | 20 | 4 | 256 KiB | 1020 KiB | 30 s |
