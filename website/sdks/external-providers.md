# External providers

An external provider is a **host process** in any language that speaks tsbox's provider protocol over
stdin/stdout. tsbox starts it on demand and keeps one process per SDK and configuration; scripts are sessions
inside it.

::: warning Trusted code
External providers run on the host, outside every sandbox, with the rights of tsboxd (the user `tsbox` for
the system daemon of `tsbox setup`). Install only providers whose code you trust – like Docker plugins.
:::

## Framing

Every message is a frame: a **4-byte big-endian length** followed by a **JSON object**, at most 1 MiB. A frame of
length 0 or above 1 MiB is a protocol error.

```
┌──────────────┬───────────────────────────────┐
│ u32 BE length│ {"t":"call","sid":"…",…}       │
└──────────────┴───────────────────────────────┘
```

Write each frame in one piece; stdout belongs to the protocol – log with `log` frames (or stderr).

## Messages

| tsbox → provider | provider → tsbox | Purpose |
|---|---|---|
| `init {p: {proto, sdk, version, config}}` | `init_ok` | once per process; `config` holds the resolved settings (secrets included) |
| `open {sid, p: {box, script, grants}}` | `opened {sid}` or `opened {sid, err}` | a script session starts |
| `call {sid, id, m, p}` | `ret {sid, id, p}` or `ret {sid, id, err: {code, msg}}` | a method call |
| | `emit {sid, name, p}` | event to the script (if it subscribed) |
| `close {sid}` | | the script session ended |
| `ping {id}` | `pong {id}` | liveness |
| | `log {level, msg}` | a message in the daemon's log |

- `box` is `{name, storage, labels}`, `script` is `{name, sha256}`, `grants` maps each right to its values.
- Calls of one session can arrive concurrently (up to the method's `concurrency`); answer each by its `id`.
- The core has already checked the method name, grants, sizes and rates. **Check the content yourself.**

## Error codes

Use one of these in `err.code` (other codes reach the script too, but are counted as `other` in the metrics):

`invalid_argument`, `permission_denied`, `not_found`, `rate_limited`, `too_large`, `timeout`, `unavailable`,
`quota_exceeded`, `internal`.

## Lifecycle

- tsbox starts the process when the first box needs the SDK.
- If the process dies, open calls fail with `unavailable`; the next `open` starts it again.
- `tsbox sdk add` / `rm` ask every reachable tsboxd to end the SDK's provider processes, and refuse while a running
  box uses the SDK.

## Minimal provider in Go

```go
package main

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
)

type frame struct {
	T   string          `json:"t"`
	SID string          `json:"sid,omitempty"`
	ID  uint64          `json:"id,omitempty"`
	M   string          `json:"m,omitempty"`
	P   json.RawMessage `json:"p,omitempty"`
	Err *ferr           `json:"err,omitempty"`
}

type ferr struct {
	Code string `json:"code"`
	Msg  string `json:"msg,omitempty"`
}

var out = bufio.NewWriter(os.Stdout)

func send(f frame) {
	b, _ := json.Marshal(f)
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(b)))
	out.Write(hdr[:])
	out.Write(b)
	out.Flush()
}

func main() {
	in := bufio.NewReader(os.Stdin)
	for {
		var hdr [4]byte
		if _, err := io.ReadFull(in, hdr[:]); err != nil {
			return
		}
		n := binary.BigEndian.Uint32(hdr[:])
		if n == 0 || n > 1<<20 {
			os.Exit(2)
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(in, buf); err != nil {
			return
		}
		var f frame
		if json.Unmarshal(buf, &f) != nil {
			os.Exit(2)
		}
		switch f.T {
		case "init":
			send(frame{T: "init_ok"})
		case "open":
			send(frame{T: "opened", SID: f.SID})
		case "ping":
			send(frame{T: "pong", ID: f.ID})
		case "call":
			if f.M == "hello" {
				send(frame{T: "ret", SID: f.SID, ID: f.ID, P: json.RawMessage(`{"text":"hi"}`)})
			} else {
				send(frame{T: "ret", SID: f.SID, ID: f.ID, Err: &ferr{Code: "not_found", Msg: "unknown method"}})
			}
		}
	}
}
```

`tsbox sdk init <name> --provider go` generates a complete version of this; `--provider deno` one in TypeScript.
The bundled [`echo`](./echo) SDK shows events.

## Testing conformance

```bash
tsbox sdk test ./my-sdk --grant my-sdk:right=value
```

starts the provider and checks the handshake, `open` (with placeholders for required rights), that an unknown
method answers `not_found`, and `close`.
