import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { SettingRow } from "./SettingRow";

it("names and describes the control it is given", () => {
  const html = renderToStaticMarkup(<SettingRow label="Time zone" hint="For schedules" control={props => <select {...props} />} />);
  const [, label] = html.match(/aria-labelledby="([^"]+)"/)!, [, hint] = html.match(/aria-describedby="([^"]+)"/)!;
  expect(html).toContain(`id="${label}">Time zone</p>`);
  expect(html).toContain(`id="${hint}">For schedules</p>`);
});

it("keeps both live regions before there is anything to say", () => {
  expect(renderToStaticMarkup(<SettingRow label="Sound" status={{}} />)).toContain('<span role="status"></span><span role="alert"></span>');
  expect(renderToStaticMarkup(<SettingRow label="Sound" />)).not.toContain("role=");
});
