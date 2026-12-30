import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { Bubble, Initial, Message, MessageBody } from ".";

it("draws a hob's line: a face, then the name, a note and the time above the words", () => {
  const html = renderToStaticMarkup(<Message data-message-id="reply-1"><i /><MessageBody name="Fern" note="asked" time={<time>15:04</time>}><p>Done.</p></MessageBody></Message>);
  expect(html).toBe('<div data-message-id="reply-1" class="msg"><i></i><div class="grow"><div class="from">Fern<span class="hb-msg-note">asked</span><time>15:04</time></div><p>Done.</p></div></div>');
});

it("marks the reader's own line, one that has just arrived and any extra kind", () => {
  expect(renderToStaticMarkup(<Message mine arriving className="hb-request">x</Message>)).toBe('<div class="msg me message-arrival hb-request">x</div>');
});

it("keeps what screen readers hear: roles, busy and a labelled region", () => {
  const html = renderToStaticMarkup(<Message role="status" aria-busy="true"><MessageBody section aria-labelledby="q" name="Fern">x</MessageBody></Message>);
  expect(html).toContain('<div role="status" aria-busy="true" class="msg"><section aria-labelledby="q" class="grow">');
});

it("has bubbles, bare text and an initial that is not read out", () => {
  expect(renderToStaticMarkup(<Bubble>Hi</Bubble>)).toBe('<div class="bubble">Hi</div>');
  expect(renderToStaticMarkup(<MessageBody text>Hi</MessageBody>)).toBe('<div class="grow txt">Hi</div>');
  expect(renderToStaticMarkup(<Initial name="Sam" />)).toBe('<span class="hb-you" aria-hidden="true">S</span>');
});
