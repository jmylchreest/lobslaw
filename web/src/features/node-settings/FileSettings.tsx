import type { SettingRow } from "../../api";
import { FileSetting } from "./FileSetting";

export function FileSettings({ rows, writer }: { rows: readonly SettingRow[]; writer: boolean }) {
  return <ul className="hb-file-settings">{rows.map(row => <FileSetting key={row.key} row={row} writer={writer} />)}</ul>;
}
