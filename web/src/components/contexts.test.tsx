import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { BotDirectory, useBotName } from "./BotDirectory";
import { ChatSessionsProvider, useChatSessions } from "./ChatSessions";
import { UploadsProvider, useUploads } from "./Uploads";
import { HobPortrait, PortraitFaces } from "../features/hob-portrait";

function Name({ id }: { id: string }) {
  return <span>{useBotName(id)}</span>;
}

function Sessions() {
  const { sessions, send, recover } = useChatSessions();
  const { selected, addFiles } = useUploads("bot:worker");
  return <span>{JSON.stringify({
    sessions, selected, send: typeof send, recover: typeof recover, addFiles: typeof addFiles,
  })}</span>;
}

describe("React 19 context providers and reads", () => {
  it("keeps directory names, id fallbacks and text escaping", () => {
    const html = renderToStaticMarkup(
      <BotDirectory bots={[{ id: "worker", display_name: "<worker>" }]}>
        <Name id="worker" /><Name id="unknown" />
      </BotDirectory>,
    );
    expect(html).toBe("<span>&lt;worker&gt;</span><span>unknown</span>");
    expect(renderToStaticMarkup(<Name id="fallback" />)).toBe("<span>fallback</span>");
  });

  it("provides upload and chat state through their existing nesting", () => {
    const html = renderToStaticMarkup(<UploadsProvider><ChatSessionsProvider><Sessions /></ChatSessionsProvider></UploadsProvider>);
    expect(html).toContain("&quot;sessions&quot;:{}");
    expect(html).toContain("&quot;selected&quot;:[]");
    for (const method of ["send", "recover", "addFiles"]) {
      expect(html).toContain(`&quot;${method}&quot;:&quot;function&quot;`);
    }
  });

  it("keeps missing-provider errors", () => {
    expect(() => renderToStaticMarkup(<Sessions />)).toThrow("ChatSessionsProvider is required");
    function Uploads() {
      useUploads("worker");
      return null;
    }
    expect(() => renderToStaticMarkup(<Uploads />)).toThrow("UploadsProvider is required");
  });

  it("reads the workshop portrait face instead of using the id fallback", () => {
    const html = renderToStaticMarkup(
      <PortraitFaces value={new Map([["worker", "researcher"]])}><HobPortrait bot="worker" state="waiting" /></PortraitFaces>,
    );
    expect(html).toContain('src="/hob/portrait-researcher.webp"');
  });
});
