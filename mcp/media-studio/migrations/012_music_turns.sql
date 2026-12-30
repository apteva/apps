CREATE TABLE music_turns (
  project_id TEXT NOT NULL,
  connection_id INTEGER NOT NULL,
  generation_id INTEGER PRIMARY KEY,
  turns TEXT NOT NULL
);
CREATE TRIGGER music_turns_cleanup AFTER DELETE ON generations
BEGIN
  DELETE FROM music_turns WHERE generation_id = OLD.id AND project_id = OLD.project_id;
END;
