import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { ChangeRequest } from "./ChangeRequest";

const render = (target: string) => renderToStaticMarkup(<ChangeRequest hob="Pip" others={[{ id: "fern", name: "Fern" }]} text="" onText={() => {}}
  target={target} onTarget={() => {}} action={() => {}} onSubmit={() => {}} busy={false} disabled={false} />);

it("asks the same hob by default and hands off to another", () => {
  expect(render("")).toContain(">Ask for changes</button>");
  expect(render("")).toContain("Hand off to Fern");
  expect(render("fern")).toContain(">Hand off</button>");
});
