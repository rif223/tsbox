# tsbox.json reference

The project file for [`tsbox up` / `down`](/guide/projects). Strict JSON: unknown fields are errors. Paths are
relative to the file. UTF-8 (with or without BOM) or UTF-16.

```ts
interface File {
  name?: string;                    // project name; default: directory name
  boxes: Record<string, Box>;       // box key → box; the box is named "<project>-<key>"
}

interface Box {
  driver: "gvisor" | "firecracker" | "dev";   // required
  limits?: {
    memory?: Size;                  // default max(128Mi, 48Mi + 64Mi·scripts), at least 32Mi
    cpu?: number;                   // default 0.5 (0.1 – 64)
    startCpu?: number;              // default 0 (off); between cpu and 64
    pids?: number;                  // default max(64, 32 + 24·scripts) (8 – 4096)
  };
  restart?: Restart;                // default "no"
  storage?: string;                 // kv storage area; default: the box name
  profile?: string;                 // rootfs profile; default "default"
  labels?: Record<string, string>;  // keys "tsbox.*" are reserved
  expose?: boolean;                 // reachable through the gateway at /<box>/; activates serve
  sdks?: Record<string, Sdk>;       // SDK name → activation
  scripts: Record<string, Script>;  // script name → script
}

interface Sdk {
  path?: string;                        // SDK directory (instead of a bundled/installed SDK by name)
  grants?: Record<string, string[]>;    // right → values
  config?: Record<string, string>;      // setting → value; secrets only as "env:NAME" / "file:path"
}

interface Script {
  entry: string;                    // path to the .ts file
  params?: unknown;                 // JSON for script.params (not secret; ≤ 64 KiB, Windows dev ≤ 8 KiB)
  restart?: Restart;                // overrides the box's policy
  limits?: {
    heap?: Size;                    // default 64Mi (at least 16Mi)
    rss?: Size;                     // default 0 = only the box limit
    threads?: number;               // default 32 (at least 12)
    timeout?: Duration;             // default "0" = unlimited
    watchdog?: Duration;            // default "10s"; "0" = off
  };
  health?: {                        // an empty object turns the check on with the defaults
    interval?: Duration;            // default "30s"
    timeout?: Duration;             // default "5s"
    retries?: number;               // default 3
    startPeriod?: Duration;         // default "0"
    onUnhealthy?: "none" | "restart";
  };
}

type Size = number | string;        // bytes, or "512Ki", "128Mi", "1Gi"
type Duration = string;             // "500ms", "30s", "5m", "1h", "0"
type Restart = "no" | "on-failure" | `on-failure:${number}` | "always";
```

## Example

```json
{
  "name": "demo",
  "boxes": {
    "bot": {
      "driver": "gvisor",
      "limits": { "memory": "256Mi", "cpu": 0.5, "startCpu": 2, "pids": 64 },
      "restart": "on-failure:5",
      "storage": "bot",
      "profile": "default",
      "labels": { "team": "a" },
      "sdks": {
        "kv": {},
        "http": { "grants": { "host": ["api.github.com"] } },
        "own": { "path": "./sdks/own", "config": { "token": "env:OWN_TOKEN" } }
      },
      "scripts": {
        "main": {
          "entry": "src/bot.ts",
          "params": { "x": 1 },
          "limits": { "heap": "64Mi", "rss": "96Mi", "threads": 32, "timeout": "0", "watchdog": "10s" },
          "health": { "interval": "30s", "timeout": "5s", "retries": 3, "startPeriod": "0", "onUnhealthy": "restart" }
        },
        "cron": { "entry": "src/cron.ts", "restart": "always" }
      }
    }
  }
}
```

## Labels set by tsbox

| Label | Meaning |
|---|---|
| `tsbox.project` | the project name |
| `tsbox.project-dir` | the directory of the file – `up`/`down` refuse boxes of another directory |
| `tsbox.spec-hash` | hash over the specification and the sources – `up` recreates the box when it changes |
