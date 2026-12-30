export interface Status { saved?: string; error?: string }

/** Always present, so a new message is announced. */
export function SaveStatus({ status }: { status: Status }) {
  return <div className="hb-save-status">
    <span role="status">{status.saved}</span>
    <span role="alert">{status.error}</span>
  </div>;
}
