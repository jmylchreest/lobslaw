import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, api } from "../api";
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
  vi.stubGlobal("localStorage", { getItem: vi.fn().mockReturnValue(null), setItem: vi.fn() });
  state.error = null;
  state.pending = false;
});

afterEach(() => vi.unstubAllGlobals());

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

describe("sign-in guidance", () => {
  it("greets a first-time visitor and explains Hob and the first steps", () => {
    const { html } = render();
    expect(html).toContain('id="login-title">Sign in to Hob</h1>');
    expect(html).not.toContain("Welcome back");
    expect(html).toContain("Give a job to an AI team on your own server. It asks before it acts.");
    expect(html).toContain('href="https://github.com/jmylchreest/lobslaw#try-the-workshop">See how Hob works</a>');
    expect(html).toContain("<li>Ask the server’s owner to add you and give you a login token.</li>");
    expect(html).toContain("<li>On the server, run <code>lobslaw login --config &lt;path&gt;</code> with your login token.</li>");
    expect(html).toContain("<li>Enter the code here within five minutes.</li>");
    expect(html).toContain('href="https://github.com/jmylchreest/lobslaw/blob/main/docs/user/getting-started/sign-in.md">How to get a login token</a>');
    expect(html).toContain("Sign in with a token (advanced)");
  });

  it.each(["code", "jwt"])("remembers successful %s sign-in with only a non-secret flag and welcomes returning visitors", async (field) => {
    vi.spyOn(api, "loginCode").mockResolvedValue({ user_id: "user:test" });
    vi.spyOn(api, "login").mockResolvedValue({ user_id: "user:test" });
    const { action } = render();
    const data = new FormData();
    data.set(field, field === "code" ? "123456" : "secret-token");
    await action(null, data);
    expect(localStorage.setItem).toHaveBeenCalledExactlyOnceWith("hob:signed-in:v1", "true");
    vi.mocked(localStorage.getItem).mockReturnValue("true");
    expect(render().html).toContain('id="login-title">Welcome back</h1>');
    expect(localStorage.getItem).toHaveBeenCalledWith("hob:signed-in:v1");
  });

  it("does not mark a failed sign-in as successful", async () => {
    vi.spyOn(api, "loginCode").mockRejectedValue(new ApiError(401, "expired"));
    const { action } = render();
    const data = new FormData();
    data.set("code", "123456");
    await action(null, data);
    expect(localStorage.setItem).not.toHaveBeenCalled();
    expect(render().html).toContain('id="login-title">Sign in to Hob</h1>');
  });

  it("still permits sign-in when browser storage is blocked", async () => {
    vi.mocked(localStorage.getItem).mockImplementation(() => { throw new Error("Storage blocked"); });
    vi.mocked(localStorage.setItem).mockImplementation(() => { throw new Error("Storage blocked"); });
    vi.spyOn(api, "loginCode").mockResolvedValue({ user_id: "user:test" });
    const { html, action, onIn } = render();
    expect(html).toContain("Sign in to Hob");
    const data = new FormData();
    data.set("code", "123456");
    expect(await action(null, data)).toBeNull();
    expect(onIn).toHaveBeenCalledOnce();
  });

  it("explains a wrong or expired code and keeps technical detail behind Details without a retry button", () => {
    state.error = new ApiError(401, "invalid or expired login code");
    const { html } = render();
    expect(html).toContain("That code didn’t work. Codes work once and expire after five minutes.");
    expect(html).not.toContain("invalid or expired login code");
    expect(html).not.toContain("Try again");
  });

  it("puts a code error under the code field and ties the two together", () => {
    state.error = new ApiError(401, "invalid or expired login code");
    const { html } = render();
    const field = html.slice(html.indexOf('<div class="field">'), html.indexOf("</form>"));
    expect(field).toMatch(/<input[^>]*aria-describedby="code-hint code-error"[^>]*aria-invalid="true"/);
    expect(field).toContain('<div class="login-error" id="code-error" role="alert">');
    expect(html.match(/role="alert"/g)).toHaveLength(1);
  });
});
