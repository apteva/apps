-- Preserve historical messages. An upgrade never resumes work or grants approval.
UPDATE mission_events SET open=0 WHERE open=1;
UPDATE missions SET waiting_reason='operator'
WHERE status='waiting' AND waiting_reason='question';
