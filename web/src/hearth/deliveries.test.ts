import { expect, it } from "vitest";
import { deliveryUpdate } from "./presentation";
import type { Delivery } from "./model";

const delivery = (id: string): Delivery => ({ id, date: "2026-12-06T10:00:00Z", title: "Workshop brief", bot: "pip", team: "ours", kind: "result", artifact: "report", text: id, read: false, archived: false });

it("sends versions only for a real group, so single updates keep the original request shape", () => {
  expect(deliveryUpdate([delivery("one")], { read: true })).toEqual({ id: "one", body: { read: true } });
  expect(deliveryUpdate([delivery("new"), delivery("old")], { archived: true }))
    .toEqual({ id: "new", body: { archived: true, versions: ["old"] } });
  expect(deliveryUpdate([], { read: true })).toBeUndefined();
});
