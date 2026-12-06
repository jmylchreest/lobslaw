import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { ApiError } from "../api";
import { Err } from "./ui";

const render = (error: Error, signIn?: "code" | "token") => renderToStaticMarkup(<Err error={error} signIn={signIn} />);

describe("error cards", () => {
  it.each([
    [401, "You’ve been signed out. Sign in to continue."],
    [403, "You’re not allowed to do that."],
    [404, "We couldn’t find that."],
    [409, "This has changed since you opened it."],
    [429, "Too many tries. Give it a moment."],
    [502, "The server didn’t answer. Try again shortly."],
    [503, "This is switched off or isn’t available on this server."],
  ] as const)("leads status %s with a plain sentence and keeps the node's words", (status, sentence) => {
    expect(render(new ApiError(status, "engineering has 200 pending items"))).toBe(
      `<div class="err"><p>${sentence}</p><p class="err-detail">engineering has 200 pending items</p></div>`);
  });

  it("shows the node's own message when there is no plainer sentence", () => {
    expect(render(new ApiError(422, "the schedule needs a time"))).toBe('<div class="err"><p>the schedule needs a time</p></div>');
  });

  it("never shows a status code", () => {
    expect(render(new ApiError(500, ""))).toBe('<div class="err"><p>Something went wrong. Please try again.</p></div>');
  });

  it.each([new TypeError("Failed to fetch"), new ApiError(0, "network")])("says the server can't be reached instead of %s", error => {
    expect(render(error)).toBe('<div class="err"><p>We can’t reach the server.</p></div>');
  });

  it("explains a rejected sign-in code without the server's CLI advice", () => {
    expect(render(new ApiError(401, "run `lobslaw login` again"), "code")).toBe('<div class="err"><p>That code didn’t work. Codes work once and expire after five minutes.</p></div>');
  });

  it("explains a rejected sign-in token instead of saying the person was signed out", () => {
    expect(render(new ApiError(401, "token expired"), "token")).toBe('<div class="err"><p>That token wasn’t accepted. Check it’s complete and hasn’t expired.</p><p class="err-detail">token expired</p></div>');
  });

  it("keeps server text as text", () => {
    expect(render(new ApiError(400, "<script>alert(1)</script>"))).toContain("&lt;script&gt;");
  });
});
