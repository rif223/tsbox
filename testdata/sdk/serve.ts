// @tsbox/serve test script: the path after the route selects the behavior.
import { ready, script } from "@tsbox/core";
import { serve } from "@tsbox/serve";

serve(async (req, info) => {
  const path = new URL(req.url).pathname.replace(/^\/hooks\/[a-z0-9-]+/, "");
  switch (path) {
    case "/echo":
      return new Response(await req.text(), {
        status: 201,
        headers: { "x-echo": req.headers.get("x-in") ?? "", "set-cookie": "a=1", "connection": "close" },
      });
    case "/info":
      return Response.json({
        method: req.method,
        script: script.name,
        url: req.url,
        remote: info.remoteAddr,
        fwdFor: req.headers.get("x-forwarded-for"),
        fwdHost: req.headers.get("x-forwarded-host"),
      });
    case "/slow":
      await new Promise(() => {});
      break;
    case "/throw":
      throw new Error("boom");
    case "/big":
      return new Response("x".repeat(600 << 10));
  }
  return new Response("not here", { status: 404 });
});
ready();
