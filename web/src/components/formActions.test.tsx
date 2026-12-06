import { renderToStaticMarkup } from "react-dom/server";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { SubmitButton, useAsyncAction } from "./ui";

const status = vi.hoisted(() => ({ pending: false }));
const transitions = vi.hoisted(() => ({ pending: false, tasks: [] as Promise<void>[] }));

vi.mock("react-dom", async importOriginal => ({
  ...await importOriginal<typeof import("react-dom")>(),
  useFormStatus: () => status,
}));
vi.mock("react", async importOriginal => ({
  ...await importOriginal<typeof import("react")>(),
  // Exercise our lock with deferred work; React owns the pending lifecycle.
  useTransition: () => [transitions.pending, (action: () => Promise<void>) => {
    transitions.tasks.push(action());
  }],
}));

beforeEach(() => {
  status.pending = false;
  transitions.pending = false;
  transitions.tasks = [];
});

function actionHook() {
  let value!: ReturnType<typeof useAsyncAction>;
  function Probe() {
    value = useAsyncAction();
    return null;
  }
  renderToStaticMarkup(<Probe />);
  return value;
}

function deferred() {
  let resolve!: () => void;
  let reject!: (reason: Error) => void;
  const promise = new Promise<void>((yes, no) => {
    resolve = yes;
    reject = no;
  });
  return { promise, resolve, reject };
}

describe("SubmitButton", () => {
  it("preserves console and Hob classes, children and validation disabling", () => {
    for (const className of ["btn primary login-wide", "hb-btn primary"]) {
      const html = renderToStaticMarkup(
        <SubmitButton className={className} pendingLabel="Saving…">Save</SubmitButton>,
      );
      expect(html).toContain(`class="${className}"`);
      expect(html).toContain('type="submit"');
      expect(html).toContain('aria-busy="false"');
      expect(html).toContain(">Save</button>");
      expect(html).not.toContain("disabled");
    }
    expect(renderToStaticMarkup(<SubmitButton disabled pendingLabel="Saving…">Save</SubmitButton>)).toContain('disabled=""');
  });

  it("reads form pending status and renders the exact pending label", () => {
    status.pending = true;
    const html = renderToStaticMarkup(
      <SubmitButton pendingLabel={<><span className="btn-spinner" aria-hidden="true" />Signing in…</>}>
        Sign in with code
      </SubmitButton>,
    );
    expect(html).toContain('disabled=""');
    expect(html).toContain('aria-busy="true"');
    expect(html).toContain('class="btn-spinner" aria-hidden="true"');
    expect(html).toContain("Signing in…");
    expect(html).not.toContain("Sign in with code");
  });

  it("disables a second form while its sibling sign-in form is busy", () => {
    const html = renderToStaticMarkup(<SubmitButton busy pendingLabel="Signing in…">Sign in with token</SubmitButton>);
    expect(html).toContain('disabled=""');
    expect(html).toContain('aria-busy="true"');
    expect(html).toContain(">Signing in…</button>");
  });
});

describe("useAsyncAction", () => {
  it("blocks repeated calls before pending renders and admits another after completion", async () => {
    const { run } = actionHook();
    const first = deferred();
    const action = vi.fn(() => first.promise);
    run(action);
    run(action);
    expect(action).toHaveBeenCalledTimes(1);
    first.resolve();
    await Promise.all(transitions.tasks);
    run(action);
    expect(action).toHaveBeenCalledTimes(2);
    await Promise.all(transitions.tasks);
  });

  it("releases the lock on failure without swallowing the error", async () => {
    const { run } = actionHook();
    const first = deferred();
    run(() => first.promise);
    const failed = expect(transitions.tasks[0]).rejects.toThrow("Node did not answer");
    first.reject(new Error("Node did not answer"));
    await failed;
    const retry = vi.fn(async () => {});
    run(retry);
    expect(retry).toHaveBeenCalledOnce();
    await transitions.tasks[1];
  });

  it("also releases the lock after a synchronous failure", async () => {
    const { run } = actionHook();
    run(() => { throw new Error("Permission denied"); });
    await expect(transitions.tasks[0]).rejects.toThrow("Permission denied");
    const retry = vi.fn(async () => {});
    run(retry);
    expect(retry).toHaveBeenCalledOnce();
    await transitions.tasks[1];
  });

  it("reports transition pending state", () => {
    transitions.pending = true;
    expect(actionHook().pending).toBe(true);
  });
});
