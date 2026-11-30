# Processes 0.27.0

A step waiting on a timer shows as waiting, not blocked, and a short recheck
keeps its worker.

- Before, a Processes timer wait was saved as `blocked`, so the run showed
  "Blocked" and the overview flagged "Run blocked" while the step was only
  waiting. On 2026-11-30 the H Sites Patreon payout run looked blocked three
  times in three minutes while it polled Patreon browser actions.
- Each of those waits also released the worker, so every wake started a new
  worker that searched its tools and re-read earlier results again.
- Now a timer wait is saved as `waiting`. The run is waiting, the run view
  shows "Waiting · resumes 14:30" and flow steps show "Resumes in 20 min".
  The overview flags it only if it hasn't resumed 5 minutes after its wake time.
- Timers under 5 minutes are refused. The worker is told to keep the step
  `running`, save the accepted operation IDs in `output`, `pace(sleep)` on the
  same worker and recheck the same IDs. The step stays running and keeps its
  context.
- A `hold` still parks as `blocked`: it needs an operator.
- Steps parked on a timer by 0.26.x (saved as `blocked`) still resume, and an
  operator can still resume a waiting timer early.
- The "recoverable output checkpoint" refusal now says what to send.
