/** Holds the reply to one POST, or to the read after it, until the address changes but the page has not. */
export const answeredOnLeaving = (page, path, reread) => page.addInitScript(([wanted, after]) => {
  const send = window.fetch, push = window.history.pushState;
  let leave, sent = false;
  const left = new Promise(resolve => { leave = resolve; });
  window.fetch = async (to, init) => {
    const reply = await send(to, init), posted = init?.method === "POST" && String(to).endsWith(wanted);
    if (after ? !sent || !String(to).endsWith(after) : !posted) {
      if (posted) sent = true;
      return reply;
    }
    const text = await reply.text();
    window.answered = true;
    await left;
    return { ok: reply.ok, status: reply.status, headers: reply.headers, text: async () => text };
  };
  window.history.pushState = function pushState(...change) { push.apply(this, change); leave(); };
}, [path, reread]);
