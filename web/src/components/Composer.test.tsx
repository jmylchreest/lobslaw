import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { Composer, SEEDED_SEND_GUARD_MS } from "./Composer";

type Handlers = { onKeyDown: (event: unknown) => void; onChange: (event: unknown) => void; onFocus: () => void; onSubmit: (event: unknown) => void };
const captured = vi.hoisted(() => ({ textarea: undefined as undefined | Handlers, form: undefined as undefined | Handlers }));
function capture(type: unknown, props: Record<string, unknown>) {
  if (type === "textarea") captured.textarea = props as Handlers;
  if (type === "form") captured.form = props as Handlers;
}
vi.mock("react/jsx-runtime", async (original) => {
  const actual = await original<typeof import("react/jsx-runtime")>();
  const jsx = (type: unknown, props: Record<string, unknown>, key?: string) => {
    capture(type, props);
    return actual.jsx(type as never, props, key);
  };
  return { ...actual, jsx, jsxs: jsx };
});
vi.mock("react/jsx-dev-runtime", async (original) => {
  const actual = await original<typeof import("react/jsx-dev-runtime")>();
  const jsxDEV: typeof actual.jsxDEV = (type, props, ...rest) => {
    capture(type, props as Record<string, unknown>);
    return actual.jsxDEV(type, props, ...rest);
  };
  return { ...actual, jsxDEV };
});
vi.mock("./Uploads", () => ({
  FilePreview: () => null,
  useUploads: () => ({ policy: undefined, error: "", selected: [], addFiles: vi.fn(), removeFile: vi.fn(), retryFile: vi.fn() }),
}));

const render = (props: Partial<Parameters<typeof Composer>[0]> = {}) => renderToStaticMarkup(
  <Composer conversation="bot:bracken" draft="" onChange={() => {}} onSend={() => {}} busy={false} {...props} />,
);

it("keeps the console's text Send button and visible hint unless a caller opts in", () => {
  const html = render();
  expect(html).toContain('<button class="btn primary" type="submit" disabled="">Send</button>');
  expect(html).toContain('<div class="composer-hint">Enter to send · Shift + Enter for a new line</div>');
  expect(html).not.toContain("aria-describedby");
  expect(html).not.toContain("composer-send");
  expect(render({ draft: "Hello", busy: true })).toContain('<button class="btn primary" type="submit" disabled="">Sending…</button>');
});

it("docks the box with its tools, a visible hint tied to the field and a text Send, on the opt-in path", () => {
  const html = render({ draft: "Hello", docked: <button type="button" className="hb-command" aria-label="New schedule">/schedule</button> });
  expect(html).toMatch(/<div class="composer-in docked"><div class="composer-field grow">.*?<\/div><div class="composer-tools">/s);
  expect(html).toMatch(/<div class="composer-tools">.*?aria-label="Attach files".*?<button type="button" class="hb-command" aria-label="New schedule">\/schedule<\/button><span class="composer-hint" id="([^"]+)">Enter to send<\/span><button class="btn primary composer-send" type="submit">Send<\/button><\/div>/s);
  const [, hint] = html.match(/<span class="composer-hint" id="([^"]+)">/)!;
  expect(html).toMatch(new RegExp(`<textarea[^>]*aria-describedby="${hint}"`));
  expect(html).not.toContain('<div class="composer-hint">');
  expect(render({ draft: "", docked: <></> })).toContain('<button class="btn primary composer-send" type="submit" disabled="">Send</button>');
});

it("puts Stop in Send's place on the docked path, under the same name", () => {
  const stop = { draft: "Hello", busy: true, onStop: () => {} };
  expect(render(stop)).toContain('<button class="btn stop-response" type="button" aria-label="Stop response"><span class="stop-icon" aria-hidden="true"></span>Stop</button>');
  const docked = render({ ...stop, docked: <></> });
  expect(docked).toContain('<button class="btn stop-response composer-stop" type="button" aria-label="Stop response"><span class="stop-icon" aria-hidden="true"></span>Stop</button>');
  expect(docked).toContain("Your reply continues if you close this tab.");
});

it("keeps busy and report context on the docked path", () => {
  expect(render({ draft: "Hello", busy: true, docked: <></> })).toContain('<button class="btn primary composer-send" type="submit" disabled="">Sending…</button>');
  const html = render({ context: <span>Report</span>, docked: <></> });
  const [, describedBy] = html.match(/<textarea[^>]*aria-describedby="([^"]+)"/)!;
  expect(describedBy.split(" ")).toHaveLength(2);
  expect(describedBy).toMatch(/-context .*-hint$/);
});

it("labels estimated context usage and describes withheld tool output", () => {
  const html = render({ contextUsage: { promptTokens: "64", windowTokens: "128", approximate: true, toolOutputWithheld: true } });
  expect(html).toContain('aria-label="Context used for the last reply"');
  expect(html).toContain('aria-valuetext="about 64 of 128 tokens"');
  expect(html).toMatch(/<meter[^>]+aria-describedby="([^"]+)"[^>]+max="128" value="64"><\/meter><span id="\1">Some older results no longer fit<\/span>/);
});

it("shows reported usage even above capacity, and hides the meter without a window", () => {
  const html = render({ contextUsage: { promptTokens: "129", windowTokens: "128" } });
  expect(html).toContain('aria-valuetext="129 of 128 tokens"');
  expect(html).toContain('max="128" value="128"');
  expect(html).not.toContain("Some older results no longer fit");
  expect(render({ contextUsage: { promptTokens: "129" } })).not.toContain("<meter");
  expect(render()).not.toContain("<meter");
});

const key = (name: string, repeat = false) => ({ key: name, shiftKey: false, repeat, nativeEvent: { isComposing: false }, preventDefault: vi.fn() });
const SEEDED = Date.UTC(2026, 11, 9, 12);

function composer(seededAt?: number) {
  const onSend = vi.fn();
  renderToStaticMarkup(<Composer conversation="bot:bracken" draft="what changed?" seededAt={seededAt} onChange={vi.fn()} onSend={onSend} busy={false} />);
  return { onSend, textarea: captured.textarea!, form: captured.form! };
}

describe("Composer Enter", () => {
  beforeEach(() => {
    vi.stubGlobal("window", { matchMedia: () => ({ matches: false }) });
    vi.useFakeTimers();
    vi.setSystemTime(SEEDED);
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("sends on a single Enter", () => {
    const { onSend, textarea } = composer();
    textarea.onKeyDown(key("Enter"));
    expect(onSend).toHaveBeenCalledOnce();
  });

  // A key still held from elsewhere, such as the Enter that chose Ask Bracken in the command bar, must never send.
  it("never sends on a repeated Enter, and still keeps it from adding a line", () => {
    const { onSend, textarea } = composer();
    const event = key("Enter", true);
    textarea.onKeyDown(event);
    expect(onSend).not.toHaveBeenCalled();
    expect(event.preventDefault).toHaveBeenCalledOnce();
  });

  describe("after a seeded draft", () => {
    it("sends nothing on press, 30 ms, press", () => {
      const { onSend, textarea } = composer(SEEDED);
      textarea.onKeyDown(key("Enter"));
      vi.advanceTimersByTime(30);
      textarea.onKeyDown(key("Enter"));
      expect(onSend).not.toHaveBeenCalled();
    });

    it("sends on Enter once the guard has passed", () => {
      const { onSend, textarea } = composer(SEEDED);
      vi.advanceTimersByTime(SEEDED_SEND_GUARD_MS);
      textarea.onKeyDown(key("Enter"));
      expect(onSend).toHaveBeenCalledOnce();
    });

    // With Enter held through the command bar, focus only lands on release, so the hold counts from focus.
    it("sends nothing when focus arrives late and Enter follows inside the guard", () => {
      const { onSend, textarea } = composer(SEEDED);
      vi.advanceTimersByTime(450);
      textarea.onFocus();
      vi.advanceTimersByTime(80);
      textarea.onKeyDown(key("Enter"));
      expect(onSend).not.toHaveBeenCalled();
    });

    it("sends nothing on Shift then Enter inside the guard", () => {
      const { onSend, textarea } = composer(SEEDED);
      textarea.onKeyDown({ ...key("Shift"), shiftKey: true });
      textarea.onKeyDown(key("Enter"));
      expect(onSend).not.toHaveBeenCalled();
    });

    it("sends on Enter straight after the reader types", () => {
      const { onSend, textarea } = composer(SEEDED);
      textarea.onChange({ target: { value: "what changed? today" } });
      textarea.onKeyDown(key("Enter"));
      expect(onSend).toHaveBeenCalledOnce();
    });

    it("sends on Enter straight after any other key", () => {
      const { onSend, textarea } = composer(SEEDED);
      textarea.onKeyDown(key("ArrowLeft"));
      textarea.onKeyDown(key("Enter"));
      expect(onSend).toHaveBeenCalledOnce();
    });

    it("holds Enter the same way in the docked box", () => {
      const onSend = vi.fn();
      renderToStaticMarkup(<Composer conversation="bot:bracken" draft="what changed?" seededAt={SEEDED} onChange={vi.fn()} onSend={onSend} busy={false} docked={<></>} />);
      captured.textarea!.onKeyDown(key("Enter"));
      expect(onSend).not.toHaveBeenCalled();
      vi.advanceTimersByTime(SEEDED_SEND_GUARD_MS);
      captured.textarea!.onKeyDown(key("Enter"));
      expect(onSend).toHaveBeenCalledOnce();
    });

    it("keeps the Send button live throughout", () => {
      const { onSend, form } = composer(SEEDED);
      form.onSubmit({ preventDefault: vi.fn() });
      expect(onSend).toHaveBeenCalledOnce();
    });
  });
});
