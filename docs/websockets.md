# WebSockets

A `fetch` handler can accept a WebSocket connection with an API like the one of Cloudflare Workers. tsboxd's
gateway speaks the protocol (RFC 6455) with the client; every message travels as a frame of the box
protocol. The box still has no network and no port.

```ts
export default {
  fetch(req: Request): Response {
    if (req.headers.get("upgrade") !== "websocket") return new Response("expected websocket", { status: 426 });
    const { 0: client, 1: server } = new WebSocketPair();
    server.accept();
    server.addEventListener("message", (e) => server.send(e.data));   // text as string, binary as ArrayBuffer
    server.addEventListener("close", (e) => console.log("closed", e.code, e.reason));
    return new Response(null, { status: 101, webSocket: client });
  },
};
```

`tsbox.json`:

```json
"http": { "hosts": ["chat.example.com"], "webSocket": {
  "maxConns": 100, "maxMessage": "64Ki", "rate": "50/s", "idleTimeout": "5m", "origins": ["https://app.example.com"] } }
```

Without `http.webSocket` the gateway answers upgrades with 501. The server end offers `accept()`,
`send(string | ArrayBuffer | ArrayBufferView)`, `close(code?, reason?)`,
`addEventListener("message" | "close" | "error")`, `onmessage` / `onclose` and `readyState`. Messages that
arrive before `accept()` are buffered, at most 256. It works with every runtime (v8, quickjs, deno) and driver.

## How it works

1. The gateway checks the handshake.
   - Only a GET with `Upgrade: websocket`, `Connection: upgrade`, version 13, a valid key and no body is
     accepted; otherwise 400, other upgrades such as h2c get 501.
   - Then it checks the **Origin** and reserves a slot for the box, the tenant and the client address.
   - Only then the script sees the request, with `Upgrade: websocket` among its headers.
2. If the script answers with `status: 101` and `webSocket`, the gateway takes over the TCP connection
   (hijack). Any other answer goes out as usual and the slot is released.
3. Client messages reach the box as the `ws` event of `@tsbox/serve`: `{id, type, data | b64}`.
   - The script sends in batches with the method `ws`: `{items: [{id, data | b64 | close}]}`.
   - Exactly one batch is in flight at a time, so the order holds, also across connections (broadcast).

## Limits and protection

| Limit | Default | Behaviour |
|---|---|---|
| `maxConns` per box | 100 (at most 10000) | 429 at the handshake beyond it |
| per client address | `--ws-max-conns-per-ip 32` | 429 |
| per tenant (plan) | `--ws-tenant-conns a=200 --ws-tenant-conns '*=100'` (needs `--tenant-label`) | 429 |
| `maxMessage` | 64Ki (at most 512Ki: one message fits one frame of the box protocol) | close 1009; a length field over the limit is refused before anything is read or allocated; fragments count together |
| `rate` per connection | 50/s, burst for 2 s | close 1008 |
| `idleTimeout` | 5m (5s to 24h) | close 1001 without any frame from the client; the gateway pings every 30 s |
| slow reader | 64 messages or 1 MiB send buffer, 10 s write timeout | close 1008, or the connection is cut |
| full event queue of the box | – | close 1013 |

- **Cross-site WebSocket hijacking:** browsers always send `Origin`. Allowed are only the request's own host,
  the list `origins` (`"*"` allows every origin) and clients without Origin (no browser). `Origin: null` and
  foreign sites get 403. Cookies never reach the box anyway.
- **Protocol errors** close the connection: unmasked client frames (1002), RSV bits set (no extensions or
  compression, 1002), control frames over 125 bytes or fragmented (1002), invalid UTF-8 in text (1007).
- **Idle stop of the box:** a box with open WebSockets is not stopped by its `idleTimeout`; every connection
  counts as a running request. Plans bound that with `maxConns` and `--ws-tenant-conns`. After the last close
  the idle stop applies again.
- **Clean close:** stop, restart, the end or a hang of the script (watchdog) and the end of the daemon close
  every connection with 1001.

Not supported: compression (permessage-deflate), a hibernation API, and WebSocket clients in the box (the
box has no network). Code: `ws.go`, `serve.go`, `js/core/worker.ts`.
