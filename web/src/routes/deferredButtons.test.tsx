import { renderToStaticMarkup } from "react-dom/server";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { forgetAll } from "../lib/decisions";
import { api, ApiError, type Bot, type InboxItem, type TaskApproval } from "../api";
import { NewBot } from "./NewBot";
import { Approval } from "./BotRoom";
import { TaskCard } from "./TaskApprovals";
import { GitHubPanel } from "../features/github-connection";
import { LiveJobCard } from "../hearth/LiveJobCard";

const state = vi.hoisted(() => ({
  index: 0,
  values: [] as unknown[],
  setters: [] as ReturnType<typeof vi.fn>[],
  buttons: [] as { children?: unknown; onClick?: () => void; className?: string; "aria-label"?: string }[],
  pending: false,
  tasks: [] as Promise<void>[],
  navigate: vi.fn(),
  notify: vi.fn(),
}));
vi.mock("react", async (original) => ({
  ...(await original<typeof import("react")>()),
  useState: (initial: unknown) => {
    const index = state.index++;
    const value = index in state.values ? state.values[index] : typeof initial === "function" ? initial() : initial;
    const setter = vi.fn();
    state.setters.push(setter);
    return [value, setter];
  },
  useTransition: () => [state.pending, (action: () => Promise<void>) => state.tasks.push(action())],
}));
vi.mock("react/jsx-runtime", async (original) => {
  const actual = await original<typeof import("react/jsx-runtime")>();
  const jsx: typeof actual.jsx = (type, props, key) => {
    if (type === "button") state.buttons.push(props as (typeof state.buttons)[number]);
    return actual.jsx(type, props, key);
  };
  return { ...actual, jsx, jsxs: jsx };
});
vi.mock("react/jsx-dev-runtime", async (original) => {
  const actual = await original<typeof import("react/jsx-dev-runtime")>();
  const jsxDEV: typeof actual.jsxDEV = (type, props, key, isStaticChildren, source, self) => {
    if (type === "button") state.buttons.push(props as (typeof state.buttons)[number]);
    return actual.jsxDEV(type, props, key, isStaticChildren, source, self);
  };
  return { ...actual, jsxDEV };
});
vi.mock("react-router-dom", () => ({
  Link: ({ to, children }: { to: string; children: React.ReactNode }) => <a href={to}>{children}</a>,
  useNavigate: () => state.navigate,
  useSearchParams: () => [new URLSearchParams()],
}));
// The pause on a new request is covered in the browser.
vi.mock("../lib/holdNew", () => ({ HELD_WHY: "", useHeldWhileNew: () => ({ fresh: false, guard: (act: () => void) => act }) }));
vi.mock("../App", () => ({ Page: ({ children }: { children: React.ReactNode }) => <div>{children}</div> }));
vi.mock("../components/Mascot", () => ({ Mascot: () => null }));
vi.mock("../components/ui", async (original) => ({
  ...(await original<typeof import("../components/ui")>()),
  useLoad: () => ({ data: [], reload: vi.fn() }),
}));
vi.mock("../components/Motion", async (original) => ({
  ...(await original<typeof import("../components/Motion")>()),
  useFeedback: () => state.notify,
}));

beforeEach(() => {
  vi.restoreAllMocks();
  state.index = 0;
  state.values = [];
  state.setters = [];
  state.buttons = [];
  state.pending = false;
  state.tasks = [];
  state.navigate.mockReset();
  state.notify.mockReset();
  forgetAll();
});

function click(label: string) {
  const button = state.buttons.find((button) => button.children === label || button["aria-label"] === label);
  expect(button).toBeDefined();
  button!.onClick!();
}

const bot = { id: "fern/one?two", display_name: "Fern" } as Bot;
const task: TaskApproval = {
  id: "task/one",
  actor: "bot:fern",
  revision: "9007199254740993",
  state: "TASK_APPROVAL_STATE_WAITING",
};

function newBot() {
  state.values[0] = { id: " fern ", display_name: " Fern ", description: " Reports ", instructions: " Check totals " };
  const onCreated = vi.fn();
  const html = renderToStaticMarkup(<NewBot onCreated={onCreated} />);
  return {
    html,
    onCreated,
    submit: () => state.buttons.find((button) => button.className === "btn primary")!.onClick!(),
  };
}

describe("create bot button", () => {
  it("keeps the trimmed payload, blocks duplicate clicks and navigates after refresh", async () => {
    const create = vi.spyOn(api, "createBot").mockResolvedValue(bot);
    const { submit, onCreated } = newBot();
    submit();
    submit();
    expect(create).toHaveBeenCalledExactlyOnceWith({
      group_id: undefined,
      id: "fern",
      display_name: "Fern",
      description: "Reports",
      instructions: "Check totals",
    });
    await Promise.all(state.tasks);
    expect(onCreated).toHaveBeenCalledOnce();
    expect(state.notify).toHaveBeenCalledWith("Fern created");
    expect(state.navigate).toHaveBeenCalledWith("/bots/fern%2Fone%3Ftwo", { state: undefined });
  });

  it("keeps a creation error and allows another attempt", async () => {
    const error = new Error("Cannot create bot");
    vi.spyOn(api, "createBot").mockRejectedValueOnce(error).mockResolvedValueOnce(bot);
    const { submit, onCreated } = newBot();
    submit();
    await Promise.all(state.tasks);
    expect(state.setters[3]).toHaveBeenCalledWith(error);
    expect(onCreated).not.toHaveBeenCalled();
    expect(state.navigate).not.toHaveBeenCalled();
    submit();
    await Promise.all(state.tasks);
    expect(onCreated).toHaveBeenCalledOnce();
  });

  it("keeps the spinner and exact pending label", () => {
    state.pending = true;
    const { html } = newBot();
    expect(html).toMatch(
      /<button[^>]*disabled=""[^>]*><span class="btn-spinner" aria-hidden="true"><\/span>Creating…<\/button>/,
    );
  });
});

describe("conversation approval buttons", () => {
  const ask = { id: "prompt/one", reason: "Read this source?", action: "read", resource: "<script>source</script>" };
  it("submits one answer and retains the success lock until the prompt is removed", async () => {
    const resolve = vi.spyOn(api, "resolvePrompt").mockResolvedValue({});
    const onAnswered = vi.fn();
    const html = renderToStaticMarkup(<Approval ask={ask} onAnswered={onAnswered} />);
    expect(html).toContain("&lt;script&gt;source&lt;/script&gt;");
    click("Approve: Read this source?");
    click("Deny: Read this source?");
    await Promise.all(state.tasks);
    expect(resolve).toHaveBeenCalledExactlyOnceWith("prompt/one", true);
    expect(state.setters[0]).toHaveBeenCalledWith(true);
    expect(onAnswered).toHaveBeenCalledOnce();
  });

  it("warns when part of what it asks about is hidden", () => {
    const shown = (resource: string) => renderToStaticMarkup(<Approval ask={{ ...ask, resource }} onAnswered={vi.fn()} />);
    expect(shown("https://x.example/?t=[REDACTED]")).toContain("The hidden part will run too.");
    expect(shown("https://x.example/")).not.toContain("hidden part");
  });

  it("displays an answer failure and permits retry", async () => {
    const error = new Error("Prompt expired");
    const resolve = vi.spyOn(api, "resolvePrompt").mockRejectedValueOnce(error).mockResolvedValueOnce({});
    const onAnswered = vi.fn();
    renderToStaticMarkup(<Approval ask={ask} onAnswered={onAnswered} />);
    click("Deny: Read this source?");
    await Promise.all(state.tasks);
    expect(state.setters[1]).toHaveBeenCalledWith(error);
    expect(onAnswered).not.toHaveBeenCalled();
    click("Deny: Read this source?");
    await Promise.all(state.tasks);
    expect(resolve).toHaveBeenCalledTimes(2);
    expect(onAnswered).toHaveBeenCalledOnce();
  });
});

describe("task decision buttons", () => {
  it("keeps the exact inspected task revision and waits for reload before notifying", async () => {
    const decide = vi.spyOn(api, "decideTask").mockResolvedValue({ record: task });
    let complete!: () => void;
    const reload = vi.fn(
      () =>
        new Promise<void>((resolve) => {
          complete = resolve;
        }),
    );
    renderToStaticMarkup(<TaskCard task={task} reload={reload} compact />);
    click("Approve once");
    click("Deny");
    expect(decide).toHaveBeenCalledExactlyOnceWith(task, "once", undefined);
    await vi.waitFor(() => expect(reload).toHaveBeenCalledOnce());
    expect(state.notify).not.toHaveBeenCalled();
    complete();
    await vi.waitFor(() => expect(state.notify).toHaveBeenCalledWith("Task decision saved"));
  });

  it("keeps a refusal to say again, and does not announce success", async () => {
    vi.spyOn(api, "decideTask").mockRejectedValue(new ApiError(409, "Revision conflict"));
    const reload = vi.fn();
    renderToStaticMarkup(<TaskCard task={task} reload={reload} />);
    click("Deny");
    // Let the refusal settle.
    await new Promise(resolve => setTimeout(resolve));
    state.buttons = [];
    const html = renderToStaticMarkup(<TaskCard task={task} reload={reload} />);
    expect(html).toContain("Revision conflict");
    expect(reload).not.toHaveBeenCalled();
    expect(state.notify).not.toHaveBeenCalled();
  });

  it("disables the decision fieldset while pending", () => {
    vi.spyOn(api, "decideTask").mockReturnValue(new Promise(() => {}));
    renderToStaticMarkup(<TaskCard task={task} reload={vi.fn()} />);
    click("Deny");
    const html = renderToStaticMarkup(<TaskCard task={task} reload={vi.fn()} />);
    expect(html).toContain('<fieldset class="task-decision" disabled="">');
  });
});

it("keeps the GitHub device-flow text literal and protects the new tab", () => {
  state.values[0] = { connected: false, pending: true };
  state.values[1] = { url: "https://github.com/login/device", code: "<img src=x>" };
  const html = renderToStaticMarkup(<GitHubPanel demo={false} />);
  expect(html).toContain('target="_blank" rel="noopener noreferrer"');
  expect(html).toContain("&lt;img src=x&gt;");
});

it("re-reads a queued job step before cancelling it, without an optimistic update", async () => {
  state.values[1] = true;
  const item = { id: "work/one", recipient: "fern", subject: "Check totals", status: "pending" } as InboxItem;
  const read = vi.spyOn(api, "readItem").mockResolvedValue(item);
  const cancel = vi.spyOn(api, "actOnItem").mockResolvedValue(item);
  const onChanged = vi.fn();
  renderToStaticMarkup(
    <LiveJobCard
      job={{ id: "job", at: 0, steps: [{ item, status: "queued" }] }}
      title="Report"
      reports={[]}
      names={new Map()}
      onChanged={onChanged}
    />,
  );
  click("Stop step: Check totals");
  click("Stop step: Check totals");
  expect(read).toHaveBeenCalledExactlyOnceWith("fern", "work/one");
  expect(state.setters[3]).not.toHaveBeenCalled();
  await Promise.all(state.tasks);
  expect(cancel).toHaveBeenCalledExactlyOnceWith("fern", "work/one", "cancel");
  expect(state.setters[3]).toHaveBeenCalledOnce();
  expect(onChanged).toHaveBeenCalledOnce();
});
