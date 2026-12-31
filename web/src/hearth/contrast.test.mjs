import { describe, expect, it } from "vitest";
import { readFileSync } from "node:fs";

const css = readFileSync(new URL("./workshop.css", import.meta.url), "utf8");
const tokensCss = readFileSync(new URL("../ui/styles/tokens.css", import.meta.url), "utf8");
const sharedCss = readFileSync(new URL("../styles.css", import.meta.url), "utf8");
const todayCss = readFileSync(new URL("./styles/today.css", import.meta.url), "utf8");
const drawerCss = readFileSync(new URL("./styles/drawer.css", import.meta.url), "utf8");
const scheduleCss = readFileSync(new URL("./styles/schedule.css", import.meta.url), "utf8");
const inboxCss = readFileSync(new URL("./styles/inbox.css", import.meta.url), "utf8");
const teamCss = readFileSync(new URL("./styles/team.css", import.meta.url), "utf8");
const commandCss = readFileSync(new URL("./styles/command-bar.css", import.meta.url), "utf8");
const progressCss = readFileSync(new URL("./styles/progress.css", import.meta.url), "utf8");

function scopeTokens(stylesheet, selector) {
  const scope = stylesheet.split(`${selector} {`)[1]?.split("\n}")[0] ?? "";
  return Object.fromEntries([...scope.matchAll(/(--[\w-]+):\s*([^;{}]+);/g)]
    .map(([, name, value]) => [name, value.trim()]));
}

const defaults = scopeTokens(sharedCss, ":root");
const tokens = { ...defaults, ...scopeTokens(tokensCss, ".hb") };
// Each theme scope overrides the light tokens on the same .hb element, so its aliases resolve against it.
const themes = [["light", tokens]];
const dark = scopeTokens(tokensCss, '.hb[data-theme="dark"]');
if (Object.keys(dark).length) themes.push(["dark", { ...tokens, ...dark }]);

function resolve(value, values = tokens) {
  const token = /^var\((--[\w-]+)\)$/.exec(value);
  return token ? resolve(values[token[1]], values) : value;
}
function colour(value, values) {
  value = resolve(value, values);
  expect(value).toMatch(/^#[\da-f]{6}$/i);
  return value;
}
function luminance(value, values) {
  const hex = colour(value, values);
  return [0.2126, 0.7152, 0.0722].reduce((sum, weight, index) => {
    const channel = parseInt(hex.slice(1 + index * 2, 3 + index * 2), 16) / 255;
    return sum + weight * (channel <= 0.04045 ? channel / 12.92 : ((channel + 0.055) / 1.055) ** 2.4);
  }, 0);
}
function contrast(foreground, background, values = tokens) {
  const a = luminance(foreground, values), b = luminance(background, values);
  return (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05);
}
function declaration(selector, property, stylesheet = css) {
  const rule = stylesheet.replace(/\/\*[\s\S]*?\*\//g, "").split("}")
    .find(rule => rule.slice(0, rule.indexOf("{")).trim() === selector);
  const value = rule?.split("{")[1].match(new RegExp(`(?:^|;)\\s*${property}:\\s*([^;]+)`))?.[1].trim();
  expect(value, `${selector} ${property}`).toBeDefined();
  return value;
}
const hb = name => `var(--hb-${name})`;
const surfaces = ["ground", "card", "deep", "raised", "moss-light", "amber", "ember-light", "soft-rule"].map(hb);
const textTokens = ["ink", "body", "muted", "faint", "moss", "leaf", "moss-deep", "ember", "danger"];

describe("Hob contrast", () => {
  it("themes shared text roles without changing the dark console's sizes", () => {
    const roles = [
      ["small", "11.5px", [".st", ".ms-hint", ".ev-meta", ".ev-act",
        ".ev.handoff .ev-meta b", ".panel-empty code", ".task-state-badge", ".source-caption",
        ".source-name", ".source-original .disclosure-toggle"]],
      ["caption", "11px", [".composer-hint", ".attachment-meta", ".message-file small",
        ".waiting-secs", ".receipt", ".routine-top code", ".source-kind"]],
      ["label", "10px", [".lbl"]],
      ["tag", "10.5px", [".tag", ".receipt code", ".receipt-num"]],
      ["receipt-label", "9.5px", [".receipt-lbl"]],
      ["disclosure-icon", "10px", [".ev-chevron"]],
    ];
    for (const [role, originalSize, selectors] of roles) {
      const token = `var(--text-${role})`;
      expect(resolve(token, defaults)).toBe(originalSize);
      expect(parseFloat(resolve(token))).toBeGreaterThanOrEqual(role.includes("label") ? 11 : 12);
      for (const selector of selectors) expect(declaration(selector, "font-size", sharedCss)).toBe(token);
    }
    expect(declaration(".source-original pre", "font", sharedCss)).toBe("var(--text-small)/1.6 var(--mono)");
    expect(css).not.toContain(".hb :is(.st");
    expect(css).not.toContain(".hb :is(.lbl");
    expect(defaults["--primary-background"]).toBe("var(--brand)");
  });
  it("keeps paused routine text readable without fading it", () => {
    expect(resolve(declaration(".routine.off", "opacity", sharedCss))).toBe("1");
    expect(defaults["--routine-off-opacity"]).toBe("0.6");
    expect(contrast("var(--mid)", "var(--hb-card)")).toBeGreaterThanOrEqual(4.5);
  });
  for (const [theme, values] of themes) {
    describe(`${theme} theme`, () => {
      for (const name of textTokens) {
        it(`${name} text passes AA on every workshop surface`, () => {
          for (const surface of surfaces) {
            expect(contrast(hb(name), surface, values), `${name} on ${surface}`).toBeGreaterThanOrEqual(4.5);
          }
        });
      }
      it("keeps faint visibly apart from muted, lighter in light and dimmer in dark", () => {
        expect(contrast(hb("faint"), hb("muted"), values)).toBeGreaterThan(1.2);
        const [faint, muted] = [luminance(hb("faint"), values), luminance(hb("muted"), values)];
        if (theme === "light") expect(faint).toBeGreaterThan(muted);
        else expect(faint).toBeLessThan(muted);
      });
      it("keeps inherited status colours readable", () => {
        for (const name of ["hi", "mid", "low", "brand", "brand-hi", "ok", "busy", "warn", "bad", "idle"]) {
          for (const surface of surfaces) expect(contrast(`var(--${name})`, surface, values), `${name} on ${surface}`).toBeGreaterThanOrEqual(4.5);
        }
      });
      it("checks text on solid fills, badges, counts, account initials and primary buttons", () => {
        for (const [fg, bg] of [["--hb-ember-fill-ink", "--hb-ember-fill"], ["--hb-danger-ink", "--hb-danger"],
          ["--hb-danger", "--hb-danger-light"], ["--primary-ink", "--hb-button-hover"], ["--hb-moss-deep", "--hb-moss-light"],
          ["--hb-card", "--hb-ink"]]) {
          expect(contrast(`var(${fg})`, `var(${bg})`, values), `${fg} on ${bg}`).toBeGreaterThanOrEqual(4.5);
        }
        for (const selector of [".hb-badge", ".hb-badge.waiting", ".hb-badge.delivered,.hb-badge.working",
          ".hb-badge.failed,.hb-badge.denied,.hb-badge.uncertain", ".hb-count", ".hb-tab-count", ".hb-tab-count.attention", ".hb-decision-pill",
          ".hb-user", ".hb-btn.primary", ".hb-tag", ".hb-tag.moss", ".hb-tag.next"]) {
          expect(contrast(declaration(selector, "color"), declaration(selector, "background"), values), selector).toBeGreaterThanOrEqual(4.5);
        }
        expect(contrast(declaration(".hb :is(button, input, select, textarea):disabled", "color"),
          declaration(".hb :is(.btn, .hb-btn):disabled", "background"), values)).toBeGreaterThanOrEqual(4.5);
        expect(contrast(declaration(".hb-btn.primary", "color"),
          declaration(".hb-btn.primary:hover:not(:disabled)", "background"), values)).toBeGreaterThanOrEqual(4.5);
      });
      it("checks the chat's status chips, avatar initial and time chip", () => {
        for (const selector of [".hb-live-job-status", ".hb-live-job-status.working", ".hb-live-job-status.done",
          ".hb-live-job-status:is(.waiting, .uncertain)", ".hb-live-job-status.failed", ".hb-you", ".hb-today-time"]) {
          expect(contrast(declaration(selector, "color", todayCss), declaration(selector, "background", todayCss), values), selector).toBeGreaterThanOrEqual(4.5);
        }
        for (const [selector, surface] of [[".hb-request-strip > p", "amber"], [".hb-request-context", "card"], [".hb-drawer-head p", "card"], [".hb-drawer-notice", "amber"]]) {
          expect(contrast(declaration(selector, "color", drawerCss), hb(surface), values), selector).toBeGreaterThanOrEqual(4.5);
        }
        for (const selector of [".hb-file-tag", ".hb-command", ".hb-today-connect"]) {
          expect(contrast(declaration(selector, "color", todayCss), hb("card"), values), selector).toBeGreaterThanOrEqual(4.5);
        }
        // The running step's stripes show the card between them, so the ring colour must hold 3:1 on the card.
        expect(declaration(".hb-live-job-segments i[data-status=working]", "background", todayCss)).toMatch(/^repeating-linear-gradient\(90deg, var\(--hb-moss-ring\) 0 6px, transparent 6px 9px\)$/);
        expect(contrast(hb("moss-ring"), hb("card"), values), "running stripe on the card").toBeGreaterThanOrEqual(3);
      });
      it("keeps file cards readable on every tint", () => {
        for (const tint of ["green", "peach", "blue"]) {
          expect(contrast(hb(`tint-${tint}-ink`), hb(`tint-${tint}`), values), tint).toBeGreaterThanOrEqual(4.5);
        }
        for (const text of ["ink", "muted"]) {
          expect(contrast(hb(text), hb("file-body"), values), `${text} on the card body`).toBeGreaterThanOrEqual(4.5);
        }
      });
      it("keeps focus rings, control boundaries, status rings and progress above 3:1", () => {
        for (const surface of surfaces) {
          expect(contrast(hb("control"), surface, values), `control on ${surface}`).toBeGreaterThanOrEqual(3);
          expect(contrast(hb("focus"), surface, values), `focus on ${surface}`).toBeGreaterThanOrEqual(3);
        }
        // Channel rows sit on ground, and the selected row is moss-light.
        for (const ring of ["moss-ring", "ember-ring", "idle-ring"]) {
          for (const surface of ["deep", "ground", "raised", "card", "moss-light"]) {
            expect(contrast(hb(ring), hb(surface), values), `${ring} on ${surface}`).toBeGreaterThanOrEqual(3);
          }
        }
        expect(contrast(hb("moss-ring"), hb("soft-rule"), values), "moss-ring on the progress track").toBeGreaterThanOrEqual(3);
        // The job card's pending step segment is the rule colour.
        for (const step of ["step-done", "step-wait"]) {
          expect(contrast(hb(step), hb("rule"), values), `${step} beside a pending step`).toBeGreaterThanOrEqual(3);
        }
        // The selected header tab is marked by a 2px bar on the header.
        expect(contrast(hb("button"), hb("card"), values)).toBeGreaterThanOrEqual(3);
      });
      it("keeps selection cues above 3:1, since the selected fills alone barely differ", () => {
        for (const [fg, bg] of [["focus", "moss-light"], ["moss", "moss-light"], ["moss", "card"], ["control", "soft-rule"], ["button", "ground"]]) {
          expect(contrast(hb(fg), hb(bg), values), `${fg} on ${bg}`).toBeGreaterThanOrEqual(3);
        }
        const pills = readFileSync(new URL("../ui/pills/pills.css", import.meta.url), "utf8");
        expect(pills).toMatch(/\.hb-pill-choice label:has\(:checked\) \{[^}]*box-shadow: inset 0 0 0 1px var\(--hb-control\)/);
      });
      it("keeps the Inbox tags, selected row and Team chips readable", () => {
        for (const selector of [".hb-file-type", ".hb-file-type.pdf", ".hb-file-type.csv", ".hb-row-tile", ".hb-version-chip"]) {
          const background = selector === ".hb-version-chip" ? hb("card") : declaration(selector, "background", inboxCss);
          expect(contrast(declaration(selector, "color", inboxCss), background, values), selector).toBeGreaterThanOrEqual(4.5);
        }
        // A selected row keeps its fill under the pointer, with heavier text.
        expect(declaration(".hb-inbox-row.on:hover, .hb-inbox-row.on:active", "background-image", inboxCss)).toBe("none");
        expect(declaration(".hb-inbox-row.on", "background-color", inboxCss)).toBe(hb("moss-light"));
        expect(declaration(".hb-inbox-row.on .hb-row-top strong", "font-weight", inboxCss)).toBe("700");
        expect(inboxCss).toContain("@media (forced-colors: active) { .hb-inbox-row.on { outline: 2px solid Highlight;");
        expect(contrast(hb("focus"), hb("moss-light"), values)).toBeGreaterThanOrEqual(3);
        // The pressed Archived icon takes the selected segment's card fill and control ring, 3:1 on the list ground.
        const narrow = inboxCss.slice(inboxCss.indexOf("@media (max-width: 875px)"));
        for (const property of ["background-color", "box-shadow"]) {
          expect(declaration(".hb-archived[aria-pressed=true]", property, narrow), property).toBe(declaration(".hb-segments button[aria-pressed=true]", property, inboxCss));
        }
        expect(contrast(hb("control"), declaration(".hb-inbox-list", "background", inboxCss), values)).toBeGreaterThanOrEqual(3);
        for (const selector of [".hb-row-top time", ".hb-row-summary"]) {
          expect(contrast(declaration(selector, "color", inboxCss), hb("moss-light"), values), selector).toBeGreaterThanOrEqual(4.5);
        }
        for (const selector of [".hb-team-chip", ".hb-team-chip.asks", ".hb-team-chip.working", ".hb-team-tag", ".hb-team-tag.delivered", ".hb-team-tag.asks", ".hb-team-time"]) {
          expect(contrast(declaration(selector, "color", teamCss), declaration(selector, "background", teamCss), values), selector).toBeGreaterThanOrEqual(4.5);
        }
        // Card portraits ring the hob's status across a 2px gap of the card colour.
        expect(declaration(".hb-team-portrait.asks", "box-shadow", teamCss)).toBe("0 0 0 2px var(--hb-raised), 0 0 0 4px var(--hb-ember-ring)");
      });
      it("keeps hob progress readable wherever it shows", () => {
        // The fill shows the percent against its track, in the bar and in a job card's step segment.
        expect(contrast(declaration(".hb-progress-bar > i", "background", progressCss), declaration(".hb-progress-bar", "background", progressCss), values)).toBeGreaterThanOrEqual(3);
        expect(declaration(".hb-live-job-segments i[data-fill]", "background", todayCss)).toBe("var(--hb-fill-paint) 0 0 / var(--hb-fill) 100% no-repeat, var(--hb-soft-rule)");
        expect(declaration(".hb-live-job-segments i[data-fill]", "--hb-fill-paint", todayCss)).toBe("repeating-linear-gradient(90deg, var(--hb-moss-ring) 0 6px, transparent 6px 9px)");
        expect(declaration(".hb-live-job-segments i[data-fill][data-status=done]", "--hb-fill-paint", todayCss)).toBe("linear-gradient(var(--hb-step-done), var(--hb-step-done))");
        expect(contrast(hb("step-done"), hb("soft-rule"), values), "done fill on the track").toBeGreaterThanOrEqual(3);
        for (const surface of ["card", "raised", "deep"]) {
          for (const selector of [".hb-progress-note", ".hb-work-progress-meta"]) {
            expect(contrast(declaration(selector, "color", progressCss), hb(surface), values), `${selector} on ${surface}`).toBeGreaterThanOrEqual(4.5);
          }
          expect(contrast(declaration(".hb-progress-note :is(strong, bdi)", "color", progressCss), hb(surface), values), `step on ${surface}`).toBeGreaterThanOrEqual(4.5);
        }
        // The hob list's status line sits on its own row, selected or not.
        for (const surface of ["ground", "moss-light"]) {
          expect(contrast(declaration(".hb-channel-status", "color"), hb(surface), values), `status on ${surface}`).toBeGreaterThanOrEqual(4.5);
          expect(contrast(declaration(".hb-channel-percent", "color"), hb(surface), values), `percent on ${surface}`).toBeGreaterThanOrEqual(4.5);
        }
        expect(contrast(declaration(".hb-team-percent", "color", teamCss), hb("raised"), values)).toBeGreaterThanOrEqual(4.5);
      });
    });
  }
  it("uses one focus ring everywhere, with the dark console's status mark still legible", () => {
    expect(declaration(".hb :is(a, button, input, select, textarea, summary, [tabindex]:not([tabindex='-1'])):focus-visible", "outline"))
      .toBe("2px solid var(--hb-focus)");
    expect(contrast(declaration(".status-mark", "color", sharedCss), "var(--hb-moss)")).toBeGreaterThanOrEqual(3);
    expect(declaration(".hb :is(button, input, select, textarea):disabled", "opacity")).toBe("1");
    expect(contrast(declaration(".btn.primary", "color", sharedCss),
      declaration(".btn.primary", "background", sharedCss))).toBeGreaterThanOrEqual(4.5);
  });
  it("marks the command bar's active option with a fill, weight and forced-colours outline", () => {
    expect(declaration(".hb-command-option[aria-selected=true]", "font-weight", commandCss)).toBe("600");
    expect(commandCss).toContain("@media (forced-colors: active) { .hb-command-option[aria-selected=true] { outline: 2px solid Highlight;");
    expect(declaration(".hb-command-option[aria-selected=true]", "background-image", commandCss)).toBe("linear-gradient(var(--hb-press), var(--hb-press))");
    expect(declaration(".hb-command-bar", "background", commandCss)).toBe("var(--hb-raised)");
    // --hb-press is ink mixed in at a percentage over the surface; blend it over the bar's raised surface.
    const blend = (values) => {
      const [, percent] = resolve(hb("press"), values).match(/var\(--hb-ink\)\s+([\d.]+)%/);
      const over = colour(hb("raised"), values), ink = colour(hb("ink"), values), share = Number(percent) / 100;
      const channel = (hex, i) => parseInt(hex.slice(1 + i * 2, 3 + i * 2), 16);
      return `#${[0, 1, 2].map(i => Math.round(channel(ink, i) * share + channel(over, i) * (1 - share)).toString(16).padStart(2, "0")).join("")}`;
    };
    for (const [theme, values] of themes) {
      const fill = blend(values);
      expect(contrast(hb("focus"), fill, { ...values, "--fill": fill }), `${theme}: focus on the press fill ${fill}`).toBeGreaterThanOrEqual(3);
    }
  });
  it("uses a 12px floor and a sentence-case eyebrow at body size", () => {
    expect(parseFloat(tokens["--hb-text-small"])).toBeGreaterThanOrEqual(12);
    expect(parseFloat(tokens["--hb-text-eyebrow"])).toBeGreaterThanOrEqual(11);
    expect(css).not.toMatch(/\.hb-eyebrow \{[^}]*uppercase/);
    expect(declaration(".hb-eyebrow", "font")).toContain("var(--hb-text-body)");
    expect(css).not.toMatch(/font(?:-size)?:[^;{}]*\b(?:9|10|11)px/);
    expect(todayCss).not.toMatch(/font(?:-size)?:[^;{}]*\b(?:9|10|11)px/);
    expect(drawerCss).not.toMatch(/font(?:-size)?:[^;{}]*\b(?:9|10|11)px/);
    expect(scheduleCss).not.toMatch(/font(?:-size)?:[^;{}]*\b(?:9|10|11)px/);
    expect(tokensCss).not.toMatch(/font(?:-size)?:[^;{}]*\b(?:9|10|11)px/);
    expect(commandCss).not.toMatch(/font(?:-size)?:[^;{}]*\b(?:9|10|11)px/);
  });
});
