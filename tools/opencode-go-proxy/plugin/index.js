// Route configured opencode-go models through the local go-proxy forwarder
// configured in opencode.json -> plugins[].options:
//   upstream:  opencode.ai (target host)
//   forwarder: 127.0.0.1:18082 (local go-proxy listen address)
//   models:    ["opencode-go/muse-ember-1.1", ...]
// All other models keep their normal direct connection.
//
// The native opencode-go provider is untouched, so OpenCode manages the Go
// session token and x-opencode-session header automatically.
export default {
  id: "opencode-go-proxy",
  setup(ctx) {
    const options = ctx.options ?? {};
    const upstream = String(options.upstream ?? "opencode.ai").replace(/^https?:\/\//, "").replace(/\/+$/, "");
    const forwarder = String(options.forwarder ?? "127.0.0.1:18082").replace(/^https?:\/\//, "").replace(/\/+$/, "");
    const models = new Set(Array.isArray(options.models) ? options.models : []);
    const shouldProxy = (model) => !!model && models.has(`${model.providerID}/${model.id}`);

    ctx.session.hook("http.request", (event) => {
      const req = event.request;
      if (!shouldProxy(event.model)) return;
      if (!req.url.startsWith(`https://${upstream}/`)) return;
      const target = `http://${forwarder}` + req.url.slice(`https://${upstream}`.length);
      const headers = new Headers(req.headers);
      const init = { method: req.method, headers };
      if (req.method !== "GET" && req.method !== "HEAD") init.body = req.body;
      event.request = new Request(target, init);
    });
    // These models may use the OpenAI Responses WebSocket channel by default.
    ctx.session.hook("experimental.ws.handshake", (event) => {
      if (!shouldProxy(event.model)) return;
      if (!event.url.startsWith(`wss://${upstream}/`)) return;
      event.url = `ws://${forwarder}` + event.url.slice(`wss://${upstream}`.length);
    });
  },
};
