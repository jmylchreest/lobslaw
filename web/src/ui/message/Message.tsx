import type { ComponentPropsWithoutRef, ReactNode } from "react";
import "./message.css";

/** One line of a conversation: a face, then words. */
export function Message({ mine, arriving, className, ...rest }: ComponentPropsWithoutRef<"div"> & { mine?: boolean; arriving?: boolean }) {
  return <div {...rest} className={["msg", mine && "me", arriving && "message-arrival", className].filter(Boolean).join(" ")} />;
}

type BodyProps = Omit<ComponentPropsWithoutRef<"div">, "className"> & {
  name?: ReactNode; note?: ReactNode; time?: ReactNode;
  /** A labelled region, such as a request waiting on the reader. */
  section?: boolean;
  /** The body is the text itself, with no name above it. */
  text?: boolean;
};

export function MessageBody({ name, note, time, section, text, children, ...rest }: BodyProps) {
  const Tag = section ? "section" : "div";
  return <Tag {...rest} className={text ? "grow txt" : "grow"}>
    {name !== undefined && <div className="from">{name}{note && <span className="hb-msg-note">{note}</span>}{time}</div>}
    {children}
  </Tag>;
}

/** The older console's bubble for the reader's own words. */
export const Bubble = ({ children }: { children: ReactNode }) => <div className="bubble">{children}</div>;

/** Stands in for a face the reader doesn't have. */
export const Initial = ({ name }: { name: string }) => <span className="hb-you" aria-hidden="true">{name.slice(0, 1)}</span>;
