import { expect, it, vi } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { Composer } from "./Composer";

vi.mock("./Uploads", () => ({
  useUploads: () => ({ policy: undefined, error: "", selected: [], addFiles: () => {}, removeFile: () => {}, retryFile: () => {} }),
  FilePreview: () => null,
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
