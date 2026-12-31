// Demo Showcase — shared surface client.
//
// Every Multica surface runs as ONE classic script inside a sandboxed iframe
// with an opaque origin: no cookies, no localStorage, no direct network calls.
// The only capability the frame has is the private MessagePort the host hands
// it before this script runs; everything else — reading the issue, writing
// storage, invoking a hook — is a request over that port, which the host
// performs on the signed-in user's own session. The surface holds no credential
// and can never do more than the person looking at it.
//
// In a real plugin you would `import { multica } from "@multica/plugin-sdk"`.
// Like the other examples, this file inlines the SDK's shapes (context, issue +
// comments, storage.user, storage.workspace, data, hooks.invoke, ui.resize) so
// a surface needs nothing beyond `node build/bundle.mjs` concatenating this
// file with ui/src/panel.js or ui/src/page.js. The theme tokens the host pushes
// are applied to :root as CSS custom properties, which is what every rule below
// styles against.

const bridgePending = new Map();
const bridgePort = globalThis.__multicaPluginBridgePortV2;
let bridgeSequence = 0;

if (!(bridgePort instanceof MessagePort)) throw new Error("Multica surface bridge is unavailable");
delete globalThis.__multicaPluginBridgePortV2;
bridgePort.onmessage = (message) => {
  const payload = message.data;
  if (payload?.kind === "theme") return applyThemeTokens(payload.theme);
  const entry = bridgePending.get(payload?.id);
  if (!entry) return;
  bridgePending.delete(payload.id);
  clearTimeout(entry.timer);
  if (payload.ok) entry.resolve(payload.data);
  else entry.reject(Object.assign(new Error(payload.error), { status: payload.status }));
};
bridgePort.start();

function applyThemeTokens(theme) {
  for (const [name, value] of Object.entries(theme ?? {})) {
    document.documentElement.style.setProperty(name, value);
  }
}

// Same call shape and timeout as @multica/plugin-sdk's bridge.request.
function bridgeCall(method, path, body) {
  const id = `r${++bridgeSequence}`;
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      bridgePending.delete(id);
      reject(Object.assign(new Error(`Multica did not answer ${method} ${path} in time`), { status: 408 }));
    }, 15000);
    bridgePending.set(id, { resolve, reject, timer });
    bridgePort.postMessage({ id, kind: "action", method, path, body });
  });
}

function resizeToContent() {
  // The host clamps this; asking for the content height is the normal case.
  bridgePort.postMessage({ id: `resize${Date.now()}`, kind: "ui.resize", height: document.body.scrollHeight + 16 });
}

function statusOf(error) {
  return error?.status ? `${error.message} (HTTP ${error.status})` : error?.message ?? String(error);
}

// Same call shapes as @multica/plugin-sdk + its extensions, inlined here.
function storageApi(scope) {
  return {
    list: async () => (await bridgeCall("GET", `/storage/${scope}`))?.keys ?? [],
    get: async (key) => {
      try {
        return (await bridgeCall("GET", `/storage/${scope}/${encodeURIComponent(key)}`))?.value ?? null;
      } catch (error) {
        if (error.status === 404) return null; // A missing key is an ordinary outcome.
        throw error;
      }
    },
    set: (key, value) => bridgeCall("PUT", `/storage/${scope}/${encodeURIComponent(key)}`, { value }),
    delete: (key) => bridgeCall("DELETE", `/storage/${scope}/${encodeURIComponent(key)}`),
  };
}

const multica = {
  context: { get: () => bridgeCall("GET", "/context") },
  issue: {
    get: (issueId) => bridgeCall("GET", `/issues/${encodeURIComponent(issueId)}`),
    comments: async (issueId) =>
      (await bridgeCall("GET", `/issues/${encodeURIComponent(issueId)}/comments`))?.comments ?? [],
    comment: (issueId, content) =>
      bridgeCall("POST", `/issues/${encodeURIComponent(issueId)}/comments`, { content }),
  },
  storage: { user: storageApi("user"), workspace: storageApi("workspace") },
  data: {
    list: async (entity) => (await bridgeCall("GET", `/data/${encodeURIComponent(entity)}`))?.items ?? [],
    get: (entity, id) => bridgeCall("GET", `/data/${encodeURIComponent(entity)}/${encodeURIComponent(id)}`),
    create: (entity, fields) => bridgeCall("POST", `/data/${encodeURIComponent(entity)}`, fields),
    // PATCH, not PUT: the host applies only the fields present, and host-owned
    // columns (id, created_at) stay untouched.
    update: (entity, id, patch) =>
      bridgeCall("PATCH", `/data/${encodeURIComponent(entity)}/${encodeURIComponent(id)}`, patch),
    delete: (entity, id) => bridgeCall("DELETE", `/data/${encodeURIComponent(entity)}/${encodeURIComponent(id)}`),
  },
  hooks: {
    // The `ui` trigger: the surface asks the HOST to call the plugin's own
    // server, so the call is signed, rate limited, bounded to the granted
    // `net:` domains, and issued a short-lived callback token. A surface
    // fetching its own backend directly would have none of that.
    invoke: async (hookKey, input) => {
      const issue = (await multica.context.get()).issue;
      return bridgeCall("POST", `/hooks/${encodeURIComponent(hookKey)}`, {
        trigger: "ui",
        issue_id: issue?.id,
        input,
      });
    },
  },
  ui: { resize: resizeToContent },
};
