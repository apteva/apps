-- 0.12.0 adds "scheduled" to the default workflow and drops "idea" and "brief"
-- from the default formats, where they repeated status names.

-- A project that never saved settings lives on the built-in lists. If it already
-- has content, pin the formats that content may use; statuses follow the new
-- default, which only adds one.
INSERT INTO editorial_settings(project_id,revision,data)
SELECT DISTINCT i.project_id,1,'{"formats":["idea","brief","article","video","podcast","social_post","newsletter","campaign","refresh"]}'
FROM editorial_items i
WHERE NOT EXISTS (SELECT 1 FROM editorial_settings s WHERE s.project_id=i.project_id);

-- Untouched default workflows gain the new status. Customised ones stay as the
-- project wrote them.
UPDATE editorial_settings
SET revision=revision+1,
 data=json_set(data,'$.statuses',json('["idea","brief","in_progress","review","ready","scheduled","published"]'))
WHERE json_extract(data,'$.statuses')='["idea","brief","in_progress","review","ready","published"]';
