import { useEffect, useLayoutEffect, useMemo, useRef, useState, type ContextType } from "react";
import { flushSync } from "react-dom";
import { useLocation, useNavigate, type Params } from "react-router-dom";
import { useChatReports } from "../components/ChatSessions";
import { ChatButton, ChatPanel, focusComposer, isChatShortcut, setPanelOpen, usePanelFits, usePanelOpen, type ChatPanelHandle } from "../features/chat-panel";
import { HobChat } from "../hearth/HobChat";
import { botName, hobRole, reportVersion } from "../hearth/presentation";
import { usePhoneLayout } from "../hearth/WorkspaceHeader";
import type { Beside } from "./beside";
import { useFrameDesk, type Desk } from "./DeskProvider";
import type { Page } from "./page";

const applePlatform = () => typeof navigator !== "undefined" && /Mac|iPhone|iPad/.test(navigator.platform);

/** Decides the panel's hob, attachment and focus. */
export function useChatBeside(page: Page | undefined, params: Readonly<Params>) {
  const desk = useFrameDesk();
  const { state, bots, coordinator } = desk;
  const location = useLocation();
  const navigate = useNavigate();
  const phone = usePhoneLayout();
  const fits = usePanelFits() && !phone;
  const open = usePanelOpen();
  const chat = state ? page?.chat : undefined;
  const owner = chat?.(params, desk as Desk);
  const [pick, setPick] = useState<{ owner?: string; bot?: string; returning?: boolean }>({});
  // A choice by hand lasts until a page with its own hob opens.
  if (chat && (pick.returning || pick.owner !== owner)) setPick({ owner, bot: pick.returning || !owner ? pick.bot : undefined });
  const [lent, setLent] = useState<string>();
  const hob = chat && (bots.find(bot => bot.id === lent) ?? bots.find(bot => bot.id === pick.bot) ?? bots.find(bot => bot.id === owner) ?? coordinator);
  const shown = !!hob && fits && open;
  const { reports, attach } = useChatReports();
  const panel = useRef<ChatPanelHandle>(null);
  const button = useRef<HTMLButtonElement>(null);
  const after = useRef<"composer" | "widen">(undefined);
  const chatPath = (bot: string) => {
    const path = `/bots/${encodeURIComponent(bot)}`, about = reports[bot];
    return about ? `${path}?${new URLSearchParams({ report: about.id, version: String(about.version) })}` : path;
  };
  const from = { panelFrom: location.pathname + location.search };
  const scroll = useRef(0);

  // A link can name a report. Each is taken once, so Back does not bring a removed one back.
  const taken = useRef(new Set<string>());
  const talking = page?.layout === "chat" ? params.botId ?? coordinator?.id : undefined;
  const query = new URLSearchParams(location.search);
  const about = { id: query.get("report") ?? "", version: Number(query.get("version")) };
  // Until the version turns up, the draft keeps its own report.
  const found = !!state && bots.some(bot => bot.id === talking) && !!reportVersion(state, desk.team?.id, talking!, about);
  useLayoutEffect(() => {
    if (!found || !talking || taken.current.has(location.key)) return;
    taken.current.add(location.key);
    attach(talking, about);
  }, [found, talking, location.key, location.search, attach]);

  function show() {
    flushSync(() => setPanelOpen(true));
    panel.current?.composer();
  }
  function hide() {
    flushSync(() => setPanelOpen(false));
    // The header may be out of sight, and the page should not jump to it.
    button.current?.focus({ preventScroll: true });
  }

  const calls: NonNullable<ContextType<typeof Beside>> = {
    ask(bot, about) {
      flushSync(() => {
        setLent(undefined);
        setPick({ owner, bot });
        attach(bot, about);
        setPanelOpen(true);
      });
      panel.current?.composer();
    },
    lend(bot) {
      setLent(bot);
      return () => setLent(undefined);
    },
    putBack(to, bot) {
      after.current = "widen";
      scroll.current = (location.state as { panelScroll?: number } | null)?.panelScroll ?? 0;
      setPick({ bot, returning: true });
      setPanelOpen(true);
      navigate(to);
    },
  };
  const latest = useRef(calls);
  latest.current = calls;
  // Stays the same, so pages do not redraw with the frame.
  const beside = useMemo<ContextType<typeof Beside>>(() => fits ? {
    ask: (...args) => latest.current.ask(...args),
    putBack: (...args) => latest.current.putBack(...args),
    lend: (...args) => latest.current.lend(...args),
  } : undefined, [fits]);

  // Focus moves in the same draw as the new page.
  useLayoutEffect(() => {
    const next = after.current;
    after.current = undefined;
    if (next === "widen") {
      panel.current?.widen();
      window.scrollTo({ top: scroll.current, behavior: "instant" });
    }
    if (next !== "composer") return;
    const main = document.getElementById("hearth-main");
    return focusComposer(main, main);
  }, [location.key]);

  const toggle = useRef(() => {});
  toggle.current = () => {
    if (!open) return show();
    if (document.activeElement?.closest(".hb-chat-panel")) hide();
    else setPanelOpen(false);
  };
  const keys = !!hob && fits;
  useEffect(() => {
    if (!keys) return;
    const press = (event: KeyboardEvent) => {
      if (!isChatShortcut(event) || document.querySelector("dialog[open]")) return;
      event.preventDefault();
      toggle.current();
    };
    document.addEventListener("keydown", press);
    return () => document.removeEventListener("keydown", press);
  }, [keys]);

  const identity = hob && { id: hob.id, name: botName(bots, hob.id) };
  return {
    beside,
    /** The hob whose thread is on screen beside the page. */
    shown: shown ? hob.id : undefined,
    button: identity && !shown && !phone ? fits
      ? <ChatButton ref={button} hob={identity} onOpen={show} title={`Show chat (${applePlatform() ? "⌘J" : "Ctrl J"})`} />
      : <ChatButton hob={identity} to={chatPath(identity.id)} state={from} onFollow={event => { if (!event.metaKey && !event.ctrlKey && !event.shiftKey) after.current = "composer"; }} />
      : undefined,
    panel: shown && identity ? <ChatPanel ref={panel} hob={{ ...identity, role: hob.enabled ? hobRole(hob) : "Disabled", note: state?.demo ? "Scripted preview · no model connected" : undefined }}
      others={bots.filter(bot => bot.id !== hob.id && bot.enabled).map(bot => ({ id: bot.id, name: botName(bots, bot.id) }))}
      onPick={bot => { setLent(undefined); setPick({ owner, bot }); }} onClose={hide}
      onWiden={() => {
        after.current = "composer";
        navigate(chatPath(hob.id), { state: { ...from, panelScroll: window.scrollY } });
      }}>
      <HobChat bot={hob} panel />
    </ChatPanel>
      // Holds the space until the hobs are known, so the page stays put.
      : chat && !hob && fits && open && desk.read.hobs === undefined ? <div className="hb-chat-panel" aria-hidden="true" /> : undefined,
  };
}
