---
sidebar_position: 6
---

# Scheduler

Cron-style task scheduling, raft-replicated, agent-runnable.

## Two flavours

| Type | When | Created by |
|---|---|---|
| **Scheduled task** | cron expression — repeating | `schedule_create` builtin |
| **Commitment** | one-shot at a specific time | `commitment_create` builtin |

The scheduler runs both. Scheduled tasks recur until cancelled; commitments run once.

## Automation blueprints in Hearth

In the Hearth console, open **Schedules → New schedule** and choose a starting point:

| Blueprint | Default schedule | Inbox report |
|---|---|---|
| Morning brief | Weekdays at 08:00 | Today's deadlines, priorities and blockers |
| Weekly review | Mondays at 09:00 | Last week's progress and priorities to carry forward |
| Evening wind-down | Daily at 18:00 | What got done, what's left and where to start tomorrow |

The draft uses your workshop timezone. Edit the job, assignee, timing and any
source material it should use. Select **Preview first run** to check the date
and time. **Create recurring schedule** is the step that enables the job.
Results arrive in the Inbox, and you can pause or run the schedule from
**Schedules**.

```mermaid
flowchart LR
    Blueprint["Choose a blueprint"] --> Draft["Edit the draft"]
    Draft --> Preview["Preview the first run"]
    Preview --> Approve["Create recurring schedule"]
    Approve --> Schedule["Save to the Hearth schedule list"]
    Schedule --> Inbox["Deliver results to the Inbox"]
```

## Anatomy

```protobuf
message ScheduledTask {
  string id              = 1;  // ULID
  string name            = 2;
  string created_for     = 3;
  string cron            = 4;  // standard 6-field cron (with seconds)
  string prompt          = 5;
  string status          = 6;  // active | paused | cancelled
  google.protobuf.Timestamp created_at  = 7;
  google.protobuf.Timestamp last_run    = 8;
  google.protobuf.Timestamp next_run    = 9;
  string user_timezone   = 10;
}
```

Cron expressions use [robfig/cron](https://github.com/robfig/cron) syntax. Examples:

| Expression | Means |
|---|---|
| `0 0 9 * * *` | daily at 09:00 |
| `0 0 */2 * * *` | every 2 hours, on the hour |
| `0 30 8 * * MON` | every Monday at 08:30 |
| `@daily` | shorthand for `0 0 0 * * *` |

## Anchoring `next_run`

A subtle bug we hit: `cron.Next(time.Now())` returns the *next* firing after now. So a task created at 09:30 with `0 0 9 * * *` (9am daily) returns *tomorrow* at 9am, not today at 9am you'd expect.

Fix: anchor at `created_at` rather than `time.Now()` when computing the first `next_run`. After the first fire, `last_run` is the anchor.

```go
func taskNextRun(task *ScheduledTask, now time.Time) time.Time {
    schedule, _ := cron.ParseStandard(task.Cron)
    anchor := task.LastRun.AsTime()
    if anchor.IsZero() {
        anchor = task.CreatedAt.AsTime()  // <-- not now!
    }
    return schedule.Next(anchor)
}
```

Now a task created at 09:30 with "9am daily" fires today (because Next(09:30 yesterday) = 09:00 today, then 09:00 tomorrow, etc.).

## Firing

The scheduler sleeps until the next task is due, and wakes early when a task or
commitment is written anywhere in the cluster — the raft apply is the signal, so
a task created on another node is picked up when it replicates rather than at the
next tick. A periodic re-check (60s) backstops a lost wake. None of this is
configurable.

A user-owned schedule spawns a fresh agent turn as its owner. The message includes
the task's ID, name and saved prompt, with instructions not to recreate the
schedule and to save progress using `schedule_update(id=<task id>, checkpoint=...)`.
The next run receives that checkpoint as untrusted reference data. It also
receives the previous run's error, if any, as untrusted reference data; successful
user task responses are not saved for the next run, so keep any state you need in
the checkpoint.

Bot-owned schedules receive the same progress instructions and checkpoint, plus
the previous inbox result and error. Their notification instructions follow
`notify_on`. User task notification behaviour is unchanged; the task's prompt
should say when to notify. Shared schedules retain their approved prompt.
For one-shot work, see [Commitments](/features/commitments).

## Storage

Tasks live in raft, always. The full list is replicated across the cluster and
survives leader failover: the new leader's scheduler picks up where the old one
left off, and `last_run` makes a re-fire idempotent rather than duplicated.

## Time zones

Cron expressions are interpreted in `user_timezone`:

- User's `[[user]]` pref takes precedence.
- Cluster default (`[gateway] default_timezone`) next.
- UTC if neither is set.

So `0 0 9 * * *` for a user in `Europe/London` fires at 09:00 BST during DST and 09:00 GMT outside it.

## Pausing and cancelling

```
schedule_pause(id="01HX...")     # status → paused; ticker skips it
schedule_resume(id="01HX...")    # status → active; recalculates next_run
schedule_cancel(id="01HX...")    # status → cancelled; record retained for audit
```

## Common patterns

```
"every weekday at 8am, summarise what's in my unread email"
"every Sunday at 6pm, ask me what I want to do this week"
"every 30 minutes, check the deploy job and notify me if it failed"
```

Last one is interesting — the prompt is a check, the agent only notifies if conditions are met. No notification = scheduled work that ran silently.

## Reference

- `internal/scheduler/scheduler.go` — ticker, fire-due, taskNextRun
- `internal/compute/builtin_schedule.go` — agent-facing CRUD
- `pkg/proto/lobslaw/v1/lobslaw.proto` — `ScheduledTask` message
- `internal/node/wire_compute.go` — `runTaskAsAgentTurn` glue
