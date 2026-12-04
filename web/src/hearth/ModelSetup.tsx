import { useState, type FormEvent } from "react";
import { Link } from "react-router-dom";
import { Icon } from "./Icon";

const providers = {
  openrouter: { name: "OpenRouter", endpoint: "https://openrouter.ai/api/v1/chat/completions" },
  openai: { name: "OpenAI", endpoint: "https://api.openai.com/v1/chat/completions" },
  anthropic: { name: "Anthropic", endpoint: "https://api.anthropic.com/v1/messages" },
  ollama: { name: "Ollama on the compute host", endpoint: "http://127.0.0.1:11434/v1/chat/completions" },
  custom: { name: "Custom OpenAI-compatible API", endpoint: "" },
} as const;

type Provider = keyof typeof providers;
type Credential = "env" | "file" | "bitwarden" | "op" | "none";

const credentialLabels = {
  env: "Environment variable name",
  file: "Absolute path to the secret file",
  bitwarden: "Bitwarden item name or ID",
  op: "1Password secret reference (vault/item/field)",
  none: "",
} satisfies Record<Credential, string>;

function quote(value: string) {
  // TOML basic strings require DEL to be escaped as well as C0 controls.
  return JSON.stringify(value).replace(/\u007f/g, "\\u007f");
}

function modelEndpoint(value: string, hasCredential: boolean) {
  const url = new URL(value);
  if (!["https:", "http:"].includes(url.protocol) || url.username || url.password || url.search || url.hash) {
    throw new Error("Enter an HTTP(S) URL without credentials, a query string, or a fragment.");
  }
  if (hasCredential && url.protocol !== "https:") throw new Error("Use HTTPS when the model endpoint takes an API key.");
  return url.href;
}

function secretReference(kind: Credential, input: string) {
  const value = input.trim();
  switch (kind) {
    case "env":
      if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(value)) throw new Error("Enter the name of an environment variable.");
      return { reference: `env:${value}` };
    case "file":
      if (!value.startsWith("/")) throw new Error("Enter an absolute path on the compute node.");
      return { reference: `file:${value}` };
    case "bitwarden":
      if (!value) throw new Error("Enter a Bitwarden item name or ID.");
      return { reference: `bw:${value}`, vault: { label: "bw", driver: "bitwarden" } };
    case "op": {
      const path = value.replace(/^op:\/\//, "");
      const parts = path.split("/");
      if (parts.length !== 3 || parts.some(part => !part.trim())) throw new Error("Enter a 1Password vault, item and field.");
      return { reference: `op:${path}`, vault: { label: "op", driver: "onepassword" } };
    }
    case "none":
      return { reference: "" };
  }
}

export function ModelSetup() {
  const [provider, setProvider] = useState<Provider>("openrouter");
  const [label, setLabel] = useState("openrouter");
  const [model, setModel] = useState("");
  const [customEndpoint, setCustomEndpoint] = useState("");
  const [credential, setCredential] = useState<Credential>("env");
  const [reference, setReference] = useState("OPENROUTER_API_KEY");
  const [output, setOutput] = useState<{ label: string; config: string }>();
  const [error, setError] = useState("");
  const [copyStatus, setCopyStatus] = useState("");
  const local = provider === "ollama";
  const custom = provider === "custom";

  function clearOutput() {
    setOutput(undefined);
    setError("");
    setCopyStatus("");
  }

  function changeProvider(value: Provider) {
    clearOutput();
    setProvider(value);
    setLabel(value);
    setModel("");
    setCredential(value === "ollama" ? "none" : "env");
    setReference(value === "ollama" ? "" : `${value.toUpperCase()}_API_KEY`);
  }

  function generate(event: FormEvent) {
    event.preventDefault();
    clearOutput();
    const name = label.trim();
    if (!/^[a-z0-9][a-z0-9_-]*$/.test(name) || !model.trim()) {
      setError("Enter a model ID and a label using lowercase letters, numbers, hyphens or underscores.");
      return;
    }
    try {
      const endpoint = custom ? modelEndpoint(customEndpoint.trim(), credential !== "none") : providers[provider].endpoint;
      const { reference: ref, vault } = secretReference(credential, reference);
      const lines = [
        "[[compute.providers]]",
        `label = ${quote(name)}`,
        `endpoint = ${quote(endpoint)}`,
        `model = ${quote(model.trim())}`,
      ];
      if (provider === "anthropic") lines.push('driver = "anthropic"');
      if (ref) lines.push(`api_key_ref = ${quote(ref)}`);
      lines.push(`trust_tier = "${local ? "local" : "public"}"`, 'capabilities = ["function-calling"]');
      if (vault) lines.push("", "# Add this vault once. Reuse it if this label is already configured.", "[[secrets.providers]]", `label = ${quote(vault.label)}`, `driver = ${quote(vault.driver)}`);
      setOutput({ label: name, config: lines.join("\n") + "\n" });
    } catch (err) {
      setError(err instanceof Error ? err.message : "Check the model settings.");
    }
  }

  async function copyConfig(config: string) {
    try {
      await navigator.clipboard.writeText(config);
      setCopyStatus("Configuration copied.");
    } catch {
      setCopyStatus("Select the generated configuration and copy it manually.");
    }
  }

  return <div className="hb-page">
    <nav className="hb-breadcrumb" aria-label="Breadcrumb">
      <Link to="/settings/delivery"><Icon name="back" size={16}/> Settings</Link><span>/</span><span>Models</span>
    </nav>
    <h1>Set up a model</h1>
    <p>Choose a provider and a model that supports tool calling. Generate a configuration block to add to the compute node.</p>
    <div className="hb-form-layout">
      <form className="hb-job-form" onSubmit={generate} onChange={clearOutput}>
        <div className="hb-field">
          <label htmlFor="model-provider">Provider</label>
          <select id="model-provider" value={provider} onChange={e => changeProvider(e.target.value as Provider)}>
            {Object.entries(providers).map(([id, preset]) => <option key={id} value={id}>{preset.name}</option>)}
          </select>
        </div>
        {custom && <div className="hb-field">
          <label htmlFor="model-endpoint">Chat completions URL</label>
          <input id="model-endpoint" type="url" required value={customEndpoint} onChange={e => setCustomEndpoint(e.target.value)}/>
          <small>Use the full chat completions URL and HTTPS if the endpoint takes an API key.</small>
        </div>}
        <div className="hb-field">
          <label htmlFor="model-id">Model ID</label>
          <input id="model-id" required value={model} onChange={e => setModel(e.target.value)} spellCheck={false}/>
          <small>Copy the exact ID from your provider’s model list.</small>
        </div>
        <div className="hb-field">
          <label htmlFor="model-label">Configuration label</label>
          <input id="model-label" required value={label} onChange={e => setLabel(e.target.value)} spellCheck={false}/>
          <small>Use a different label for each model you add.</small>
        </div>
        {!local && <div className="hb-field">
          <label htmlFor="model-credential">Where is the API key stored?</label>
          <select id="model-credential" value={credential} onChange={e => {
            const value = e.target.value as Credential;
            setCredential(value);
            setReference(value === "env" ? `${provider.toUpperCase()}_API_KEY` : "");
          }}>
            <option value="env">Environment variable</option>
            <option value="file">Mounted secret file</option>
            <option value="bitwarden">Bitwarden</option>
            <option value="op">1Password</option>
            {custom && <option value="none">No API key</option>}
          </select>
          {credential !== "none" && <>
            <label htmlFor="model-reference">{credentialLabels[credential]}</label>
            <input id="model-reference" autoComplete="off" required value={reference} onChange={e => setReference(e.target.value)} spellCheck={false}/>
            <small>Enter where the compute node can find the key, not the key itself.</small>
          </>}
        </div>}
        {local && <p>Pull the model in Ollama on the compute host. To allow the loopback endpoint, add <code>127.0.0.1/32</code> to <code>egress_allow_ranges</code> under <code>[security]</code>. That setting applies to the whole node.</p>}
        {error && <p className="hb-notice" role="alert">{error}</p>}
        <button className="hb-btn primary" type="submit">Generate configuration</button>
      </form>
      <aside className="hb-form-aside">
        <h2>Apply it on the compute node</h2>
        <ol>
          <li>Add the block to <code>config.toml</code>. To update a model, replace its existing block instead of adding a duplicate label.</li>
          <li>Make the referenced credential available to the Lobslaw service. Bitwarden and 1Password need their CLI configured on that node.</li>
          <li>Run <code>lobslaw doctor --config /path/to/config.toml</code>, restart the compute node, then send a chat message to test.</li>
        </ol>
        {output && <p>To make this the default chat model, set <code>main = {quote(output.label)}</code> under <code>[compute.roles]</code>. Keep any existing main role timeout if it uses the inline table form.</p>}
      </aside>
    </div>
    {output && <section className="hb-form-narrow hb-job-form" aria-label="Generated configuration">
      <label htmlFor="generated-model-config">Generated configuration</label>
      <textarea id="generated-model-config" readOnly rows={output.config.split("\n").length} value={output.config}/>
      <button className="hb-btn" type="button" onClick={() => void copyConfig(output.config)}>Copy configuration</button>
      {copyStatus && <p role="status">{copyStatus}</p>}
    </section>}
  </div>;
}
