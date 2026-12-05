import { renderToStaticMarkup } from "react-dom/server";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "../api";
import { SignIn } from "./LoginGate";

const state = vi.hoisted(() => ({
  action: undefined as ((previous: Error | null, data: FormData) => Promise<Error | null>) | undefined,
  error: null as Error | null,
  pending: false,
}));

vi.mock("react", async importOriginal => ({
  ...await importOriginal<typeof import("react")>(),
  useActionState: (action: typeof state.action) => {
    state.action = action;
    return [state.error, () => {}, state.pending];
  },
}));

beforeEach(() => {
  vi.restoreAllMocks();
  state.error = null;
  state.pending = false;
});

function render() {
  const onIn = vi.fn();
  const html = renderToStaticMarkup(<SignIn onIn={onIn} onClearError={() => {}} error={null} />);
  return { html, onIn, action: state.action! };
}

describe("sign-in actions", () => {
  it("normalizes the submitted code and refreshes the session after success", async () => {
    const login = vi.spyOn(api, "loginCode").mockResolvedValue({ user_id: "user:test" });
    const { action, onIn } = render();
    const data = new FormData();
    data.set("code", "123 456");
    expect(await action(null, data)).toBeNull();
    expect(login).toHaveBeenCalledExactlyOnceWith("123456");
    expect(onIn).toHaveBeenCalledOnce();
  });

  it("uses the token API for the alternate form", async () => {
    const login = vi.spyOn(api, "login").mockResolvedValue({ user_id: "user:test" });
    const { action, onIn } = render();
    const data = new FormData();
    data.set("jwt", "test-jwt");
    expect(await action(null, data)).toBeNull();
    expect(login).toHaveBeenCalledExactlyOnceWith("test-jwt");
    expect(onIn).toHaveBeenCalledOnce();
  });

  it("returns the original error for display and allows a successful retry", async () => {
    const error = new Error("Invalid sign-in code");
    vi.spyOn(api, "loginCode").mockRejectedValueOnce(error).mockResolvedValueOnce({ user_id: "user:test" });
    const { action, onIn } = render();
    const data = new FormData();
    data.set("code", "123456");
    expect(await action(null, data)).toBe(error);
    expect(onIn).not.toHaveBeenCalled();
    expect(await action(error, data)).toBeNull();
    expect(onIn).toHaveBeenCalledOnce();
  });

  it("keeps sign-in pending text, spinner and form busy state", () => {
    state.pending = true;
    const { html } = render();
    expect(html).toContain('class="login-form" aria-busy="true"');
    expect(html).toContain('class="btn-spinner" aria-hidden="true"');
    expect(html).toContain("Signing in…");
    expect(html).toMatch(/<input[^>]*id="code"[^>]*disabled=""/);
  });

  it("escapes server errors and hides the previous failure during a retry", () => {
    state.error = new Error("<script>alert('server')</script>");
    expect(render().html).toContain("&lt;script&gt;");
    expect(render().html).not.toContain("<script>alert(");
    state.pending = true;
    expect(render().html).not.toContain("&lt;script&gt;");
  });
});
