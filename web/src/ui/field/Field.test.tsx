import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { Field } from "./Field";

it("ties the label, hint and error to the control", () => {
  const html = renderToStaticMarkup(<Field label="Quiet from" hint="Local time" error="Choose a time">{props => <input type="time" {...props} />}</Field>);
  const [, id] = html.match(/<label for="([^"]+)">Quiet from<\/label>/)!;
  expect(html).toContain(`id="${id}" aria-describedby="${id}-hint ${id}-error" aria-invalid="true"`);
});

it("describes nothing when there is nothing to say", () => {
  const html = renderToStaticMarkup(<Field label="Name">{props => <input {...props} />}</Field>);
  expect(html).not.toContain("aria-");
});
