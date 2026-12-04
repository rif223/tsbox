# Gateway in production

The [gateway](/guide/http-gateway) is plain HTTP on one address. For TLS, host names per box or authentication,
put a reverse proxy in front.

## Recommended layout

```
internet ──HTTPS──▶ reverse proxy (TLS, host names) ──HTTP──▶ 127.0.0.1:8080 tsboxd gateway ──▶ boxes
```

```ini
# systemctl edit tsboxd
[Service]
Environment=TSBOX_GATEWAY=127.0.0.1:8080
```

- **Bind the gateway to `127.0.0.1`** and let only the proxy reach it.
- **Never put it on the origin of the API or a web UI.** All exposed boxes share the gateway's origin.
- Set a `token` for boxes that are not public.

## Caddy

A host name per box:

```
bot.example.com {
	rewrite * /bot{uri}
	reverse_proxy 127.0.0.1:8080
}
```

All boxes under one host name:

```
boxes.example.com {
	reverse_proxy 127.0.0.1:8080
}
```

## nginx

```nginx
server {
    listen 443 ssl;
    server_name bot.example.com;
    # ssl_certificate …

    location / {
        proxy_pass http://127.0.0.1:8080/bot/;
        proxy_set_header Host $host;
        client_max_body_size 512k;
    }
}
```

::: tip Forwarded headers
The gateway sets `X-Forwarded-For`, `-Proto`, `-Host` and `-Prefix` itself and drops client values – what the
script sees is the gateway's view (i.e. the proxy's address). If you need the original client address, pass it in
a header of your own and validate it in the script.
:::

## Limits to plan for

| | |
|---|---|
| Request and response bodies | 512 KiB |
| Answer time | `timeout`, default 30 s, max 5 min |
| Rate per box | `rate` 50/s, `burst` 100 |
| Concurrent requests per box | `concurrency` 16, max 256 |
| WebSockets, SSE, streaming | not supported (501 for upgrades) |

## Monitoring

`tsbox_gateway_requests_total{box,code}` counts requests by box and status code; `GET /v1/routes` lists exposed
boxes and endpoints.
