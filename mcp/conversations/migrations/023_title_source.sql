-- Who named a conversation decides whether its lead agent may rename it with
-- conversations_update:
--   default  still the placeholder "Chat": the agent may name it
--   agent    named by conversations_update: the agent may rename it
--   operator a person named it: never changed by an agent
--   fixed    an agent topic title the agent finds it by again, or a name
--            from a transport or app: never changed by an agent
-- Rows inserted without a source (transport onboarding) are fixed.
ALTER TABLE conversations ADD COLUMN title_source TEXT NOT NULL DEFAULT 'fixed';
UPDATE conversations SET title_source = CASE
  WHEN title = 'Chat' AND origin <> 'agent' THEN 'default'
  WHEN origin = 'web' THEN 'operator'
  ELSE 'fixed' END;
