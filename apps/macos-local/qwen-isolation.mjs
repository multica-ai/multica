import fs from "node:fs";
import path from "node:path";
import { randomBytes } from "node:crypto";
import { modelEndpoint, startQwenRelay } from "./qwen-relay.mjs";

const literal = name => `(literal ${JSON.stringify(name)})`;
const subtree = name => `(subpath ${JSON.stringify(name)})`;

export function qwenAgentPolicy({ home, source, agentHome, resources, executable, ports, privateRun = false }) {
  const allowedFiles = [subtree(agentHome), literal(executable)];
  if (privateRun) {
    // Do not assume projects and other runs live under the login HOME.
    allowedFiles.push(...["/System/Library", "/System/Cryptexes", "/System/Volumes/Preboot/Cryptexes",
      "/usr/bin", "/usr/lib", "/usr/share", "/bin", "/sbin", "/private/var/db/timezone"].map(subtree),
    ...["/", "/System/Volumes/Preboot", "/dev/null", "/dev/urandom"].map(literal));
  } else {
    allowedFiles.push(subtree(resources));
  }
  return `(version 1)(allow default)
    (deny network-outbound)
    (allow network-outbound ${ports.map(port => `(remote ip "localhost:${port}")`).join(" ")})
    (deny mach-lookup)(deny mach-priv-task-port)(deny appleevent-send)
    (deny file-write*)
    (allow file-write* ${subtree(agentHome)} ${literal("/dev/null")})
    (deny file-read-data (require-all ${privateRun ? "" : subtree(home)}
       ${allowedFiles.map(filter => `(require-not ${filter})`).join(" ")}))
    (deny file-read-data ${literal(source)})`;
}

export async function prepareQwen({ pinFile, home, agentHome }) {
  const pin = JSON.parse(fs.readFileSync(pinFile, "utf8"));
  const [providerId, model] = pin.selection.split("/");
  if (!/^custom-[a-zA-Z0-9-]+$/.test(providerId) || !model || pin.selection !== `${providerId}/${model}`) {
    throw Error("Qwen relay needs a pinned custom provider and model");
  }
  const source = fs.realpathSync(path.join(home, ".qwen/settings.json"));
  const provider = JSON.parse(fs.readFileSync(source, "utf8")).providers?.[providerId];
  if (provider?.protocol !== "anthropic" || modelEndpoint(provider.baseUrl) !== pin.endpoint ||
      !provider.models?.some(entry => entry.model === model) || typeof provider.apiKey !== "string" || !provider.apiKey) {
    throw Error("Qwen provider settings no longer match the pinned model service");
  }
  const executable = fs.realpathSync(path.join(home, ".local/bin/qwen"));
  const configDir = path.join(agentHome, ".qwen");
  fs.mkdirSync(configDir, { recursive: true });
  const token = randomBytes(32).toString("hex");
  const relay = await startQwenRelay({ endpoint: pin.endpoint, model, apiKey: provider.apiKey, token });
  try {
    const next = path.join(configDir, `settings-${randomBytes(8).toString("hex")}.json`);
    fs.writeFileSync(next, JSON.stringify({
      security: { auth: { selectedType: "anthropic" } },
      model: { name: pin.selection },
      providers: { [providerId]: {
        protocol: "anthropic", baseUrl: `http://127.0.0.1:${relay.port}`, apiKey: token,
        displayName: "Multica Qwen", models: [{ model }],
      } },
    }), { flag: "wx", mode: 0o600 });
    fs.renameSync(next, path.join(configDir, "settings.json"));
    return { ...relay, selection: pin.selection, source, executable, configDir };
  } catch (err) {
    relay.close();
    throw err;
  }
}
