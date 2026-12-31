import type { SettingRow } from "../../api";
import { CopyButton } from "../../ui/copy-button";
import "./node-settings.css";

/** A setting that only config.toml can change. */
export function FileSetting({ row, writer }: { row: SettingRow; writer: boolean }) {
  const state = row.secret ? "Hidden" : row.set ? "Set" : "Not set";
  return <li className="hb-file-setting">
    <div>
      <code className="hb-file-key">{row.key}</code>
      <span>{row.kind}</span>
      <span data-state={state}>{state}</span>
    </div>
    {writer && row.toml && <div className="hb-file-toml">
      <code>{row.toml}</code>
      <CopyButton text={row.toml} label={`Copy TOML for ${row.key}`} name={row.key} />
    </div>}
  </li>;
}
