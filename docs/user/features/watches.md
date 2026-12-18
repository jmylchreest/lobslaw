# Watches

A **watch** checks something on a cadence and only messages you when the answer changes.

> **You:** tell me when the BA117 fare for 3 March drops below £200
>
> **Bot:** Watching the BA117 fare, hourly for the next week.
>
> **Bot:** Now watching the BA117 fare: it is £212.00.
>
> *(nine quiet checks later)*
>
> **Bot:** Update on the BA117 fare: it dropped to £189.00.

A scheduled task would message you every hour; a one-shot commitment would check once. A watch remembers what it saw last time and stays silent until that changes.

If the turn that sets up a watch has read untrusted content, such as a web page or email, creating it needs your approval, because the prompt will run again unattended.

## How a check works

Each check runs your prompt as a fresh agent turn. The turn ends by calling `watch_report` with one short canonical fact (`price: £212.00`), and lobslaw compares that fact with the previous one. Rewording is not a change: the previous fact is shown to the next check so it reports in the same shape.

| Outcome | Message | Next check |
|---|---|---|
| First report | yes, the starting value | after `every` |
| Changed | yes, once | back to `every` |
| Unchanged | no | 1.5× longer, up to 24h |
| No report (tool broke, provider down) | no | 1.5× longer; after `max_failures` in a row the watch stops and says why |
| Expiry reached | yes, it says it stopped | none |

A watch never ends in silence: expiry, repeated failure and unreadable settings each send a message, and that message is retried before the watch is recorded as stopped. A change that could not be delivered is not treated as known, so the next check finds it again.

A check can only report. It cannot message you, ask another bot, or create reminders, schedules or watches, however the page it read was worded; only lobslaw decides what you hear.

## Creating

```
watch_create(
  subject: "the BA117 fare",
  prompt:  "Find the cheapest economy fare for BA117 LHR-JFK on 3 March; state is the price like £212.00",
  every:   "1h",      # default 1h, clamped to 5m..24h
  until:   "168h",    # duration or RFC3339; default 7 days, at most 90
)
```

`max_failures` (default 5, at most 20) sets how many failed checks in a row stop the watch.

## Listing and cancelling

`watch_list` shows each watch's last observation, when it last changed, when it checks next and how far it has backed off, so "are you still watching that?" is answered from the record. `include_ended=true` adds watches that expired or stopped. `watch_cancel(id=...)` stops one. You only ever see and cancel your own.

## Where you're told

A watch messages you in the chat you created it from, or on the channels bound to you in `[[user]].channels`. The REST console cannot be messaged later, so a watch created there goes to your bound channels; with none bound, `watch_create` refuses rather than run checks nobody will hear about.

## What a check can do

Each check can fetch web pages, search the web, read the clock and report what it saw. Nothing else: it cannot read your memory, past conversations, files or calendar, cannot save anything, and cannot message anyone, use MCP tools or skills, or schedule work. So a page that tries to talk the check into something has nothing private to reach and nobody to tell. The one thing such a page could still do is get the check to put the watch's own prompt or the fetched page into a web address it requests, within the node's egress policy.

## Upgrading a cluster

Watches need data contract 4. Until every node runs a release that supports it and the cluster activates it, the watch tools are hidden and `watch_create` says the upgrade has to finish first. Activation is automatic once every node is ready; `lobslaw cluster upgrade status` shows where it stands. No restart is needed afterwards.

## Reference

- `internal/watch` — the handler, backoff and report validation
- `internal/tools/watch.go` — the four builtins
- `docs/dev/SCHEDULER.md` — how a watch re-arms through the scheduler
