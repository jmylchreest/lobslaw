import { Check } from "../../ui/check";
import { Field } from "../../ui/field";
import type { WatchFields } from "../../hearth/watchFields";

/** The password, the exact fix and the follow-up job. */
export function Connection({ fields, set, sample }: { fields: WatchFields; set: (change: Partial<WatchFields>) => void; sample: boolean }) {
  const form = fields.protocol === "form";
  return <>
    {!sample && (
      <Field label="API format">
        {props => (
          <select {...props} value={fields.protocol} onChange={e => set({ protocol: e.target.value })}>
            <option value="">JSON over HTTPS</option>
            <option value="form">Form actions · WHMCS-style</option>
          </select>
        )}
      </Field>
    )}
    {form ? <>
      <Field label="Read action">
        {props => <input {...props} required value={fields.readAction} onChange={e => set({ readAction: e.target.value })} />}
      </Field>
      <Field label="Identifier">
        {props => <input {...props} required autoComplete="off" value={fields.identifier} onChange={e => set({ identifier: e.target.value })} />}
      </Field>
    </> : (
      <Field label="Credential header">
        {props => (
          <select {...props} value={fields.header} onChange={e => set({ header: e.target.value })}>
            <option>Authorization</option>
            <option>X-API-Key</option>
          </select>
        )}
      </Field>
    )}
    <Field label="Key or token">
      {props => <input {...props} type="password" autoComplete="off" value={fields.key} onChange={e => set({ key: e.target.value })} />}
    </Field>
    <Check checked={fields.fix} onChange={fix => set({ fix })}>Apply a specific fix on a match</Check>
    {fields.fix ? <>
      <Field label="Fix endpoint (POST)">
        {props => <input {...props} required value={fields.fixUrl} onChange={e => set({ fixUrl: e.target.value })} />}
      </Field>
      {form && (
        <Field label="Fix action">
          {props => <input {...props} required value={fields.fixAction} onChange={e => set({ fixAction: e.target.value })} />}
        </Field>
      )}
      <Field label="JSON request">
        {props => <textarea {...props} rows={2} value={fields.fixBody} onChange={e => set({ fixBody: e.target.value })} />}
      </Field>
      <Check required checked={fields.consent} onChange={consent => set({ consent })}>
        On a match, run this exact action once and check the result.
      </Check>
    </> : (
      <Field label="Investigation to assign on a match (optional)">
        {props => <textarea {...props} rows={3} maxLength={2000} value={fields.investigation} onChange={e => set({ investigation: e.target.value })} />}
      </Field>
    )}
  </>;
}
