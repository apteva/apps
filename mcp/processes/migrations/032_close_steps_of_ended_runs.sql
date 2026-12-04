-- Before 0.30.2, cancelling a workflow run closed only pending/scheduled
-- steps, and a run failed by a required step left its other branches live.
-- Close the steps still claiming work in runs that already ended.
INSERT INTO process_step_events(step_id,actor,state,error,created_at)
SELECT s.id,'migration','cancelled','Run already ended ('||r.state||'); step closed by Processes 0.30.2',strftime('%Y-%m-%dT%H:%M:%fZ','now')
FROM process_step_runs s JOIN process_runs r ON r.id=s.run_id
WHERE r.state IN ('cancelled','failed') AND s.state IN ('pending','scheduled','ready','running','waiting','blocked');

UPDATE process_step_runs
SET state='cancelled',
    error=CASE WHEN error='' THEN 'Run already ended; step closed by Processes 0.30.2' ELSE error END,
    updated_by='migration',
    updated_at=strftime('%Y-%m-%dT%H:%M:%fZ','now'),
    revision=revision+1,
    retain_worker=0
WHERE state IN ('pending','scheduled','ready','running','waiting','blocked')
  AND run_id IN (SELECT id FROM process_runs WHERE state IN ('cancelled','failed'));
