# WebSockets (rtbench-Prototyp)

Ein `fetch`-Handler kann eine WebSocket-Verbindung annehmen, mit einer API wie bei Cloudflare Workers.
Das Gateway von tsboxd spricht das Protokoll (RFC 6455) mit dem Client. Jede Nachricht läuft als Frame
durch das bestehende Box-Protokoll. Die Box bekommt weiterhin kein Netz und keinen Port.

```ts
export default {
  fetch(req: Request): Response {
    if (req.headers.get("upgrade") !== "websocket") return new Response("expected websocket", { status: 426 });
    const { 0: client, 1: server } = new WebSocketPair();
    server.accept();
    server.addEventListener("message", (e) => server.send(e.data));   // Text als string, binär als ArrayBuffer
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

Ohne `http.webSocket` antwortet das Gateway auf Upgrades mit 501. Auf dem Server-Ende stehen
`accept()`, `send(string | ArrayBuffer | ArrayBufferView)`, `close(code?, reason?)`,
`addEventListener("message" | "close" | "error")`, `onmessage` / `onclose` und `readyState` bereit.
Nachrichten, die vor `accept()` eintreffen, werden gepuffert, höchstens 256.

## Ablauf

1. Das Gateway prüft den Handshake.
   - Erlaubt ist nur ein GET mit `Upgrade: websocket`, `Connection: upgrade`, Version 13, einem gültigen
     Schlüssel und ohne Body. Sonst gibt es 400, für andere Upgrades wie h2c 501.
   - Danach prüft es das **Origin** und belegt einen Platz für Box, Mandant und Client-Adresse.
   - Erst dann sieht das Skript die Anfrage, mit `Upgrade: websocket` im Header.
2. Antwortet das Skript mit `status: 101` und `webSocket`, übernimmt das Gateway die TCP-Verbindung
   (Hijack). Jede andere Antwort geht normal hinaus, und der Platz wird freigegeben.
3. Nachrichten vom Client kommen als Event `ws` von `@tsbox/serve` in die Box: `{id, type, data | b64}`.
   - Das Skript sendet gebündelt über die Methode `ws`: `{items: [{id, data | b64 | close}]}`.
   - Es ist immer genau ein Bündel unterwegs, deshalb bleibt die Reihenfolge erhalten, auch über
     Verbindungen hinweg (Broadcast).

## Grenzen und Schutz

| Grenze | Standard | Verhalten |
|---|---|---|
| `maxConns` pro Box | 100 (höchstens 10000) | darüber 429 beim Handshake |
| pro Client-Adresse | `--ws-max-conns-per-ip 32` | 429 |
| pro Mandant (Plan) | `--ws-tenant-conns a=200 --ws-tenant-conns '*=100'` (braucht `--tenant-label`) | 429 |
| `maxMessage` | 64Ki (höchstens 512Ki, eine Nachricht passt in einen Frame) | Close 1009; ein Längenfeld über der Grenze wird abgelehnt, bevor gelesen oder Speicher belegt wird; Fragmente zählen zusammen |
| `rate` pro Verbindung | 50/s, Burst für 2 s | Close 1008 |
| `idleTimeout` | 5m (5s bis 24h) | Close 1001 ohne jeden Frame des Clients; das Gateway pingt alle 30 s |
| langsamer Leser | 64 Nachrichten oder 1 MiB Sendepuffer, 10 s Schreib-Timeout | Close 1008 bzw. Abbruch |
| volle Event-Queue der Box | – | Close 1013 |

- **Cross-Site WebSocket Hijacking:** Browser senden immer `Origin`. Erlaubt sind nur der eigene Host der
  Anfrage, die Liste `origins` (`"*"` erlaubt alles) und Clients ohne Origin, also keine Browser.
  `Origin: null` und fremde Seiten bekommen 403. Cookies erreichen die Box ohnehin nie.
- **Protokollfehler** schließen die Verbindung:
  - Client-Frames ohne Maske (1002),
  - gesetzte RSV-Bits, denn es gibt keine Extensions oder Kompression (1002),
  - Steuerframes über 125 Byte oder fragmentiert (1002),
  - ungültiges UTF-8 in Text (1007).
- **Leerlauf der Box:** Eine Box mit offenen WebSockets wird nicht durch `idleTimeout` gestoppt; jede
  Verbindung zählt als laufende Anfrage. Die Pläne begrenzen das über `maxConns` und
  `--ws-tenant-conns`. Nach dem letzten Close greift der Leerlauf-Stopp wieder.
- **Sauberes Schließen:** Stopp, Neustart, Ende oder Hängen des Skripts (Watchdog) und Daemon-Ende
  schließen jede Verbindung mit 1001.

Der Prototyp unterstützt keine Kompression (permessage-deflate), keine Hibernation API und keinen
`fetch()` mit WebSocket-Client in der Box (die Box hat kein Netz). Code: `ws.go`, `serve.go`,
`js/core/worker.ts`.
