import { useEffect, useId, useMemo, useRef, useState, type KeyboardEvent } from "react";
import { useNavigate } from "react-router-dom";
import type { Bot } from "../api";
import type { Page } from "./page";
import { Icon } from "../ui/icon";
import { HobPortrait as Portrait } from "../features/hob-portrait";
import { searchWorkspace } from "../lib/model";
import { setThemePreference, useHearthTheme } from "../lib/hearthTheme";
import { chatPath } from "../lib/presentation";
import {
  askOption, commandGroups, commandKey, enabled, focusDraftAfterRelease, isAppPath, WorkspaceSearch,
  type CommandGroup, type CommandOption, type WorkspaceState,
} from "./commandItems";

type Props = { pages: readonly Page[]; open: boolean; onClose: () => void; bots: Bot[]; coordinator?: Bot; demo: boolean; onNewJob: () => void };

/** The ⌘K bar: a modal dialog with a combobox input over a listbox of local items, hobs and workspace results. */
export function CommandBar({ pages, open, onClose, bots, coordinator, demo, onNewJob }: Props) {
  const dialog = useRef<HTMLDialogElement>(null);
  const input = useRef<HTMLInputElement>(null);
  const navigate = useNavigate();
  const [text, setText] = useState("");
  const [workspace, setWorkspace] = useState<WorkspaceState>({ status: "idle" });
  const [active, setActive] = useState<string>();
  const search = useMemo(() => new WorkspaceSearch(searchWorkspace, setWorkspace), []);

  useEffect(() => {
    const element = dialog.current;
    if (!element) return;
    if (open && !element.open) {
      element.showModal();
      input.current?.focus();
    }
    if (!open && element.open) element.close();
  }, [open]);

  useEffect(() => () => search.stop(), [search]);

  function close() {
    search.stop();
    setText("");
    setWorkspace({ status: "idle" });
    setActive(undefined);
    onClose();
  }

  const { theme } = useHearthTheme();
  const groups = commandGroups({ pages, text, bots, demo, theme, workspace });
  const ask = askOption(text, coordinator);
  const options = [...groups.flatMap(g => g.options), ...(ask ? [ask] : [])];
  const current = options.find(o => o.key === active && enabled(o)) ? active : options.find(enabled)?.key;

  function change(value: string) {
    setText(value);
    setActive(undefined);
    search.update(value);
  }

  /** heldKey is the key that chose the option, still down while this runs; a click passes none. */
  function activate(option: CommandOption, heldKey?: string) {
    if (!enabled(option)) return;
    if (option.kind === "ask") {
      // Close now and drop the focus the dialog returns to its opener, which may be the composer the held Enter must not reach.
      dialog.current?.close();
      (document.activeElement as HTMLElement | null)?.blur();
    }
    // Closed first, so New job takes the focus after the dialog hands it back.
    if (option.kind === "job") dialog.current?.close();
    close();
    switch (option.kind) {
      case "ask":
        navigate(chatPath(coordinator?.id), { state: { firstTask: option.text } });
        focusDraftAfterRelease(option.text, heldKey, chatPath(coordinator?.id));
        break;
      case "job":
        onNewJob();
        break;
      case "theme":
        setThemePreference(option.theme);
        break;
      case "link":
        window.open(option.href, "_blank", "noopener,noreferrer");
        break;
      case "result":
        if (isAppPath(option.result.link)) navigate(option.result.link);
        break;
      default:
        navigate(option.to);
    }
  }

  function onKeyDown(event: KeyboardEvent<HTMLInputElement>) {
    const outcome = commandKey(event.key, options, current);
    if (!outcome) return;
    event.preventDefault();
    if ("close" in outcome) close();
    else if ("activate" in outcome) activate(outcome.activate, event.key);
    else setActive(outcome.active);
  }

  return (
    <dialog ref={dialog} className="hb-command-bar" aria-label="Search and commands" onCancel={(event) => { event.preventDefault(); close(); }}
      onClick={(event) => { if (event.target === dialog.current) close(); }}>
      {open && <CommandPanel text={text} onText={change} onKeyDown={onKeyDown} input={input} groups={groups} ask={ask}
        active={current} onActive={setActive} onActivate={activate} workspace={workspace} />}
    </dialog>
  );
}

type PanelProps = {
  text: string; onText: (value: string) => void; onKeyDown: (event: KeyboardEvent<HTMLInputElement>) => void;
  input?: React.Ref<HTMLInputElement>; groups: CommandGroup[]; ask?: CommandOption; active?: string;
  onActive: (key: string) => void; onActivate: (option: CommandOption) => void; workspace: WorkspaceState;
};

/** The input and listbox. Kept apart from the dialog so its markup can be checked without a browser. */
export function CommandPanel({ text, onText, onKeyDown, input, groups, ask, active, onActive, onActivate, workspace }: PanelProps) {
  const id = useId();
  const optionId = (key: string) => `${id}-${key}`;
  const results = workspace.status === "done" ? groups.find(g => g.key === "workspace")?.options.length ?? 0 : undefined;
  const option = (o: CommandOption) => (
    <li key={o.key} id={optionId(o.key)} role="option" aria-selected={o.key === active} aria-disabled={enabled(o) ? undefined : true}
      className={`hb-command-option${o.kind === "ask" ? " hb-command-ask" : ""}`}
      onMouseMove={() => enabled(o) && o.key !== active && onActive(o.key)}
      onMouseDown={(event) => event.preventDefault()} onClick={() => onActivate(o)}>
      <OptionBody option={o} />
    </li>
  );
  return (
    <div className="hb-command-panel">
      <div className="hb-command-input">
        <Icon name="search" size={18} />
        <input ref={input} role="combobox" aria-expanded="true" aria-controls={`${id}-list`} aria-autocomplete="list"
          aria-activedescendant={active ? optionId(active) : undefined} aria-label="Search or ask anything"
          placeholder="Search or ask anything" value={text} onChange={(e) => onText(e.target.value)} onKeyDown={onKeyDown}
          autoComplete="off" spellCheck={false} />
        <kbd aria-hidden="true">Esc</kbd>
      </div>
      <ul className="hb-command-list" role="listbox" id={`${id}-list`} aria-label="Results">
        {groups.map(group => (
          <li key={group.key} role="presentation">
            <ul role="group" aria-labelledby={`${id}-${group.key}-label`}>
              <li role="presentation" id={`${id}-${group.key}-label`} className="hb-eyebrow hb-command-label">{group.label}</li>
              {group.options.map(option)}
              {group.key === "workspace" && <WorkspaceNote workspace={workspace} />}
            </ul>
          </li>
        ))}
        {ask && option(ask)}
      </ul>
      <p className="sr-only" role="status" aria-live="polite">
        {results === undefined ? "" : `${results} ${results === 1 ? "result" : "results"}`}
      </p>
    </div>
  );
}

function WorkspaceNote({ workspace }: { workspace: WorkspaceState }) {
  if (workspace.status === "loading")
    return <li role="presentation" className="hb-command-note"><span className="hb-spinner" aria-hidden="true" /> Searching your workspace…</li>;
  if (workspace.status === "error")
    return <li role="presentation" className="hb-command-note error"><Icon name="alert" size={14} /> Search is unavailable right now</li>;
  if (workspace.status === "done" && !workspace.results.length)
    return <li role="presentation" className="hb-command-note">No matches in your workspace</li>;
  return null;
}

// Titles, snippets and meta lines can carry any text, bidi controls included, so each renders as isolated plain text.
function OptionBody({ option }: { option: CommandOption }) {
  switch (option.kind) {
    case "go":
    case "job":
      return <><Icon name={option.icon} size={16} /><span className="hb-command-text">{option.label}</span>{option.meta && <small><bdi>{option.meta}</bdi></small>}</>;
    case "link":
      return <><Icon name={option.icon} size={16} /><span className="hb-command-text">{option.label}<span className="sr-only"> (opens in a new tab)</span></span></>;
    case "theme":
      return <><Icon name={option.icon} size={16} /><span className="hb-command-text">{option.label}</span></>;
    case "hob":
      return <><Portrait bot={option.bot} size={20} /><span className="hb-command-text"><bdi>{option.label}</bdi></span><small><bdi>{option.meta}</bdi></small></>;
    case "result":
      return <>
        <Icon name={option.icon} size={16} />
        <span className="hb-command-text"><bdi>{option.result.title}</bdi>{option.result.snippet && <small className="hb-command-snippet"><bdi>{option.result.snippet}</bdi></small>}</span>
        <small><bdi>{option.meta}</bdi></small>
      </>;
    case "ask":
      return <><Icon name="chat" size={16} /><span className="hb-command-text hb-command-asked"><b>Ask {option.who}:</b> <bdi>{option.text}</bdi></span></>;
  }
}
