/** Holds the reply to one POST until the address changes, before the page does. */
export const answeredOnLeaving = (page, path) => page.addInitScript(wanted => {
  const send = window.fetch, push = window.history.pushState;
  let leave;
  const left = new Promise(resolve => { leave = resolve; });
  window.fetch = async (to, init) => {
    const reply = await send(to, init);
    if (init?.method !== "POST" || !String(to).endsWith(wanted)) return reply;
    const text = await reply.text();
    window.answered = true;
    await left;
    return { ok: reply.ok, status: reply.status, headers: reply.headers, text: async () => text };
  };
  window.history.pushState = function pushState(...change) { push.apply(this, change); leave(); };
}, path);
