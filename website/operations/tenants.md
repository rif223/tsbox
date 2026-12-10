# Multi-tenant setups

tsboxd can enforce **quotas per tenant**. A tenant is a group of boxes with the same value of a label.

## Configure

```bash
tsbox daemon --tenant-label tenant --tenant-quota boxes=10,memory=2Gi,cpu=4,pids=1024
# or TSBOX_TENANT_LABEL=tenant TSBOX_TENANT_QUOTA=boxes=10,memory=2Gi,cpu=4,pids=1024
```

Label the boxes:

```bash
tsbox run -d --label tenant=acme --name acme-bot --driver gvisor bot.ts
```

```jsonc
"bot": { "labels": { "tenant": "acme" }, … }
```

## What is counted

| Quota | Counts |
|---|---|
| `boxes` | **all** boxes of the tenant – also stopped ones, also those the daemon has not loaded since its start |
| `memory` | sum of the memory **limits** of the tenant's **running** boxes |
| `cpu` | sum of the CPU limits of running boxes |
| `pids` | sum of the PID limits of running boxes |

Quotas are checked at every start and update. Exceeding one fails with the error code `quota` (HTTP 409). Boxes
without the label have no quota. Quotas sum the **limits**, not the measured use; starts of the same tenant are
serialized for the check, so two starts cannot both squeeze in.

## Usage

```bash
curl --unix-socket /run/tsbox/tsboxd.sock http://tsboxd/v1/tenants
```

and the metrics `tsbox_tenant_*`.

## Different quotas per tenant (Go)

The CLI gives every tenant the same quota. In Go, decide per tenant:

```go
e, _ := tsbox.New(ctx, tsbox.WithTenantQuotas("tenant", func(tenant string) tsbox.Quota {
	if tenant == "enterprise" {
		q, _ := tsbox.ParseQuota("boxes=100,memory=32Gi,cpu=32")
		return q
	}
	q, _ := tsbox.ParseQuota("boxes=5,memory=1Gi,cpu=2")
	return q
}))
```

## Building a multi-user service

tsboxd has **no authentication** – the socket is the only access control, and access equals the daemon's user
(`tsbox` under the unit of `tsbox setup`, root under a system daemon that runs as root). For a service where
untrusted users create boxes:

1. Run tsboxd as the system daemon with `TSBOX_REQUIRE_ISOLATION=1`.
2. Put **your own authenticated API** in front of the socket; never give users the socket.
3. Set the tenant label in your API from the authenticated user – never from user input.
4. Validate what users may pass: only allow SDKs and grants you intend (e.g. no external providers, only certain
   hosts for `http`).
5. Set tenant quotas and per-box limits.
6. Expose boxes only through the gateway behind a reverse proxy, and never on your API's origin.

See the [hardening checklist](/security/hardening).
