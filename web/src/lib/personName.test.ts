import { expect, it } from "vitest";
import { personName } from "./personName";

it.each([
  [undefined, ""], ["", ""], ["user:amira", "Amira"], ["8805536611", "8805536611"],
  ["user:8805536611", "8805536611"], ["bot:fern", "Fern"], ["service:timer", "Service:timer"],
])("tidies an unnamed principal %s without inventing a name", (id, name) => {
  expect(personName(id)).toBe(name);
});

it("uses the reader's name as written and falls back to their tidied id", () => {
  expect(personName("user:amira", "user:amira", "e.e. cummings")).toBe("e.e. cummings");
  expect(personName("user:amira", "user:amira")).toBe("Amira");
  expect(personName("user:someone-else", "user:amira", "Amira")).toBe("Someone-else");
});

it("uses authorised roster names and tidies a missing or unnamed hob", () => {
  const bots = [{ id: "chief", display_name: "Bracken" }, { id: "fern", display_name: "" }];
  expect(personName("bot:chief", "", "", bots)).toBe("Bracken");
  expect(personName("bot:fern", "", "", bots)).toBe("Fern");
  expect(personName("bot:missing", "", "", bots)).toBe("Missing");
});
