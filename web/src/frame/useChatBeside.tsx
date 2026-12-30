import { useEffect, useLayoutEffect, useMemo, useRef, useState, type ContextType } from "react";
import { flushSync } from "react-dom";
import { useLocation, useNavigate, type Params } from "react-router-dom";
import { ChatButton, ChatPanel, focusComposer, setPanelOpen, usePanelFits, usePanelOpen, type ChatPanelHandle } from "../features/chat-panel";
import { isDockShortcut } from "../hearth/boardCards";
import { HobChat, type Attached } from "../hearth/HobChat";
import { botName, hobRole } from "../hearth/presentation";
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
  const wanted = state && page?.chat ? page.chat(params, desk as Desk) ?? coordinator?.id : undefined;
  const named = wanted && (bots.some(bot => bot.id === wanted) ? wanted : coordinator?.id);
  const [pick, setPick] = useState<{ named?: string; bot?: string }>({});
  // A choice by hand lasts until a page names another hob.
  if (named && pick.named !== named) setPick({ named, bot: pick.named ? undefined : pick.bot });
  const hob = named ? bots.find(bot => bot.id === pick.bot) ?? bots.find(bot => bot.id === named) : undefined;
  const shown = !!hob && fits && open;
  const [report, setReport] = useState<Attached & { bot: string }>();
  const attached = report && report.bot === hob?.id ? report : undefined;
  const panel = useRef<ChatPanelHandle>(null);
  const button = useRef<HTMLButtonElement>(null);
  const after = useRef<"composer" | "widen">(undefined);
  const chatPath = (bot: string, about?: Attached) => {
    const path = bot === coordinator?.id ? "/" : `/bots/${encodeURIComponent(bot)}`;
    return about?.id ? `${path}?${new URLSearchParams({ report: about.id, version: String(about.version) })}` : path;
  };
  const from = () => ({ panelFrom: location.pathname + location.search });

  function show() {
    flushSync(() => setPanelOpen(true));
    panel.current?.composer();
  }
  function hide() {
    flushSync(() => setPanelOpen(false));
    button.current?.focus();
  }

  const calls: NonNullable<ContextType<typeof Beside>> = {
    ask(bot, about) {
      flushSync(() => {
        setPick({ named, bot });
        setReport({ bot, ...about });
        setPanelOpen(true);
      });
      panel.current?.composer();
    },
    putBack(to, bot, about) {
      after.current = "widen";
      setPick(current => ({ named: current.named, bot }));
      setReport(about.id ? { bot, ...about } : undefined);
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
  } : undefined, [fits]);

  // Focus moves in the same draw as the new page.
  useLayoutEffect(() => {
    const next = after.current;
    after.current = undefined;
    if (next === "widen") panel.current?.widen();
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
      if (!isDockShortcut(event) || document.querySelector("dialog[open]")) return;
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
      : <ChatButton hob={identity} to={chatPath(identity.id)} state={from()} onFollow={event => { if (!event.metaKey && !event.ctrlKey && !event.shiftKey) after.current = "composer"; }} />
      : undefined,
    panel: shown && identity ? <ChatPanel ref={panel} hob={{ ...identity, role: hobRole(hob), note: state?.demo ? "Scripted preview · no model connected" : undefined }}
      others={bots.filter(bot => bot.id !== hob.id && bot.enabled).map(bot => ({ id: bot.id, name: botName(bots, bot.id) }))}
      onPick={bot => setPick({ named, bot })} onClose={hide}
      onWiden={() => {
        after.current = "composer";
        navigate(chatPath(hob.id, attached), { state: from() });
      }}>
      <HobChat bot={hob} panel attached={attached} onDetach={() => setReport(undefined)} />
    </ChatPanel> : undefined,
  };
}
