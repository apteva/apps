-- Calls that just ended, for the live call view.
CREATE INDEX idx_calls_ended ON calls(project_id,ended_at) WHERE ended_at<>'';
