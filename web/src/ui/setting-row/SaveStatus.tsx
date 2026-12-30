export interface Status { saved?: string; error?: string }

/** Always present, so a new message is announced. */
export function SaveStatus({ status, id }: { status: Status; id?: string }) {
  return <div className="hb-save-status" id={id}>
    <span role="status">{status.saved}</span>
    <span role="alert">{status.error}</span>
  </div>;
}
