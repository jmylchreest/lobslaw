import { describe, expect, it } from "vitest";
import { readFileSync } from "node:fs";

const css = readFileSync(new URL("./workshop.css", import.meta.url), "utf8");
const sharedCss = readFileSync(new URL("../styles.css", import.meta.url), "utf8");

function scopeTokens(stylesheet, selector) {
  const scope = stylesheet.split(`${selector} {`)[1].split("\n}")[0];
  return Object.fromEntries([...scope.matchAll(/(--[\w-]+):\s*([^;{}]+);/g)]
    .map(([, name, value]) => [name, value.trim()]));
}

const defaults = scopeTokens(sharedCss, ":root");
const hobTokens = scopeTokens(css, ".hb");
const tokens = { ...defaults, ...hobTokens };
function resolve(value, values = tokens) {
  const token = /^var\((--[\w-]+)\)$/.exec(value);
  return token ? resolve(values[token[1]], values) : value;
}
function colour(value) {
  value = resolve(value);
  expect(value).toMatch(/^#[\da-f]{6}$/i);
  return value;
}
function luminance(value) {
  const hex = colour(value);
  return [0.2126, 0.7152, 0.0722].reduce((sum, weight, index) => {
    const channel = parseInt(hex.slice(1 + index * 2, 3 + index * 2), 16) / 255;
    return sum + weight * (channel <= 0.04045 ? channel / 12.92 : ((channel + 0.055) / 1.055) ** 2.4);
  }, 0);
}
function contrast(foreground, background) {
  const a = luminance(foreground), b = luminance(background);
  return (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05);
}
function declaration(selector, property, stylesheet = css) {
  const rule = stylesheet.replace(/\/\*[\s\S]*?\*\//g, "").split("}")
    .find(rule => rule.slice(0, rule.indexOf("{")).trim() === selector);
  const value = rule?.split("{")[1].match(new RegExp(`(?:^|;)\\s*${property}:\\s*([^;]+)`))?.[1].trim();
  expect(value, `${selector} ${property}`).toBeDefined();
  return value;
}
const surfaces = ["ground", "card", "deep", "moss-light", "amber"].map(name => `var(--hb-${name})`);

describe("Hob contrast", () => {
  it("themes shared text roles without changing the dark console's sizes", () => {
    const roles = [
      ["small", "11.5px", [".st", ".ms-hint", ".err b", ".login-help code", ".ev-meta", ".ev-act",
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
    expect(defaults["--primary-background"]).toBe("linear-gradient(180deg, var(--brand-hi), var(--brand))");
  });
  it("keeps paused routine text readable without fading it", () => {
    expect(resolve(declaration(".routine.off", "opacity", sharedCss))).toBe("1");
    expect(defaults["--routine-off-opacity"]).toBe("0.6");
    expect(contrast("var(--mid)", "var(--hb-card)")).toBeGreaterThanOrEqual(4.5);
  });
  for (const name of ["ink", "muted", "faint", "moss", "ember"]) {
    it(`${name} text passes AA on every workshop paper surface`, () => {
      for (const surface of surfaces) {
        expect(contrast(`var(--hb-${name})`, surface), `${name} on ${surface}`).toBeGreaterThanOrEqual(4.5);
      }
    });
  }
  it("keeps faint visibly lighter than muted", () => {
    expect(contrast("var(--hb-faint)", "var(--hb-muted)")).toBeGreaterThan(1.2);
    expect(luminance("var(--hb-faint)")).toBeGreaterThan(luminance("var(--hb-muted)"));
  });
  it("keeps inherited status colours readable", () => {
    for (const name of ["hi", "mid", "low", "brand", "brand-hi", "ok", "busy", "warn", "bad", "idle"]) {
      for (const surface of surfaces) expect(contrast(`var(--${name})`, surface)).toBeGreaterThanOrEqual(4.5);
    }
  });
  it("checks badges, account initials and enabled and disabled primary buttons", () => {
    for (const selector of [".hb-badge", ".hb-badge.waiting", ".hb-badge.delivered,.hb-badge.working",
      ".hb-badge.failed,.hb-badge.denied,.hb-badge.uncertain", ".hb-user", ".hb-btn.primary",
      ]) {
      expect(contrast(declaration(selector, "color"), declaration(selector, "background")), selector).toBeGreaterThanOrEqual(4.5);
    }
    expect(contrast(declaration(".hb :is(button, input, select, textarea):disabled", "color"),
      declaration(".hb :is(.btn, .hb-btn):disabled", "background"))).toBeGreaterThanOrEqual(4.5);
    expect(contrast(declaration(".hb-btn.primary", "color"),
      declaration(".hb-btn.primary:hover:not(:disabled)", "background")))
      .toBeGreaterThanOrEqual(4.5);
    expect(contrast(declaration(".btn.primary", "color", sharedCss),
      declaration(".btn.primary", "background", sharedCss))).toBeGreaterThanOrEqual(4.5);
    expect(declaration(".hb :is(button, input, select, textarea):disabled", "opacity")).toBe("1");
  });
  it("keeps focus rings and control boundaries above 3:1", () => {
    expect(declaration(".hb :is(a, button, input, select, textarea, summary, [tabindex]:not([tabindex='-1'])):focus-visible", "outline"))
      .toBe("2px solid var(--hb-focus)");
    for (const surface of surfaces) {
      expect(contrast("var(--hb-control)", surface)).toBeGreaterThanOrEqual(3);
      expect(contrast("var(--hb-focus)", surface)).toBeGreaterThanOrEqual(3);
    }
    expect(contrast("var(--hb-focus)", declaration(".hb-user", "background"))).toBeGreaterThanOrEqual(3);
    expect(contrast(declaration(".status-mark", "color", sharedCss), "var(--hb-moss)")).toBeGreaterThanOrEqual(3);
  });
  it("uses a 12px floor and an 11px tracked uppercase eyebrow", () => {
    expect(parseFloat(tokens["--hb-text-small"])).toBeGreaterThanOrEqual(12);
    expect(parseFloat(tokens["--hb-text-eyebrow"])).toBeGreaterThanOrEqual(11);
    expect(declaration(".hb-eyebrow", "text-transform")).toBe("uppercase");
    expect(parseFloat(declaration(".hb-eyebrow", "letter-spacing"))).toBeGreaterThan(0);
    expect(css).not.toMatch(/font(?:-size)?:[^;{}]*\b(?:9|10|11)px/);
  });
});
