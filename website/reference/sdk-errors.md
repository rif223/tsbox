# SDK error codes

A failed SDK call throws an `SdkError` in the script:

```ts
import { SdkError } from "@tsbox/core";
import { kv } from "@tsbox/kv";

try {
  await kv.set("big", hugeValue);
} catch (e) {
  if (e instanceof SdkError) console.error(e.code, e.message);
}
```

| Code | Raised by | Meaning |
|---|---|---|
| `not_found` | core / provider | the SDK is not active, the method does not exist (same answer for both), or the provider's object does not exist |
| `permission_denied` | core / provider | the right is not granted, or the content is not allowed (e.g. a host not in the allowlist) |
| `too_large` | core / provider | parameters or result above the method's `maxParams` / `maxResult` |
| `rate_limited` | core | above the method's rate and burst for this script |
| `timeout` | core | no answer within the method's timeout |
| `invalid_argument` | provider | the parameters are invalid |
| `quota_exceeded` | provider | e.g. the kv quota is exhausted |
| `unavailable` | core / provider | the provider is not available (an external provider died; the script is ending) |
| `internal` | core | any other error of a provider – the details are only in the host log |

Providers may define their own codes; they reach the script unchanged and are counted as `other` in
`tsbox_sdk_calls_total`.

## Handling errors well

```ts
import { SdkError } from "@tsbox/core";
import { fetch } from "@tsbox/http";

async function withRetry<T>(fn: () => Promise<T>, tries = 5): Promise<T> {
  for (let i = 0; ; i++) {
    try {
      return await fn();
    } catch (e) {
      const retryable = e instanceof SdkError && ["rate_limited", "timeout", "unavailable"].includes(e.code);
      if (!retryable || i >= tries - 1) throw e;
      await new Promise((r) => setTimeout(r, 2 ** i * 200));
    }
  }
}

const r = await withRetry(() => fetch("https://api.github.com/rate_limit"));
```

Do not retry `permission_denied`, `not_found`, `invalid_argument`, `too_large` or `quota_exceeded` – they will not
change without an operator.
