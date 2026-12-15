-- Leave original IDs, evidence, status constraints and archived copies intact.
CREATE TABLE destinations (
 id TEXT PRIMARY KEY, project_id TEXT NOT NULL, platform TEXT NOT NULL, account_ref TEXT NOT NULL,
 name TEXT NOT NULL, kind TEXT NOT NULL DEFAULT 'account', external_id TEXT NOT NULL DEFAULT '',
 source TEXT NOT NULL DEFAULT 'external', install_id INTEGER NOT NULL DEFAULT 0, account_id INTEGER NOT NULL DEFAULT 0,
 profile_id INTEGER NOT NULL DEFAULT 0, handle TEXT NOT NULL DEFAULT '', url TEXT NOT NULL DEFAULT '',
 brand_id TEXT NOT NULL DEFAULT '', archived INTEGER NOT NULL DEFAULT 0, enabled INTEGER NOT NULL DEFAULT 0,
 storage_install_id INTEGER NOT NULL DEFAULT 0, interval_minutes INTEGER NOT NULL DEFAULT 15,
 full_minutes INTEGER NOT NULL DEFAULT 1440, next_at TEXT NOT NULL DEFAULT '', last_success TEXT NOT NULL DEFAULT '',
 last_full TEXT NOT NULL DEFAULT '', connection TEXT NOT NULL DEFAULT 'unknown', coverage TEXT NOT NULL DEFAULT '{}',
 complete_until TEXT NOT NULL DEFAULT '', revision INTEGER NOT NULL DEFAULT 1,
 UNIQUE(project_id,platform,account_ref)
);
CREATE TABLE destination_brands (
 project_id TEXT NOT NULL,destination_id TEXT NOT NULL REFERENCES destinations(id),brand_id TEXT NOT NULL REFERENCES brands(id),
 PRIMARY KEY(project_id,destination_id,brand_id)
);
ALTER TABLE posts ADD COLUMN destination_id TEXT NOT NULL DEFAULT '';
ALTER TABLE posts ADD COLUMN details TEXT NOT NULL DEFAULT '{}';
INSERT INTO destinations(id,project_id,platform,account_ref,name)
 SELECT 'd-'||min(id),project_id,lower(destination),account_ref,trim(lower(destination)||' '||account_ref)
 FROM posts GROUP BY project_id,lower(destination),account_ref;
UPDATE posts SET destination_id=(SELECT id FROM destinations d WHERE d.project_id=posts.project_id
 AND d.platform=lower(posts.destination) AND d.account_ref=posts.account_ref);
INSERT OR IGNORE INTO destination_brands SELECT project_id,destination_id,brand_id FROM posts;
UPDATE destinations SET source='social',install_id=CAST(substr(account_ref,8) AS INTEGER),
 account_id=CAST(substr(account_ref,instr(account_ref,':account:')+9) AS INTEGER)
 WHERE account_ref=printf('social:%d:account:%d',CAST(substr(account_ref,8) AS INTEGER),CAST(substr(account_ref,instr(account_ref,':account:')+9) AS INTEGER))
 AND CAST(substr(account_ref,8) AS INTEGER)>0 AND CAST(substr(account_ref,instr(account_ref,':account:')+9) AS INTEGER)>0;
CREATE INDEX ix_pub_dest ON posts(project_id,destination_id,external_post_id);
CREATE INDEX ix_pub_page ON posts(project_id,created_at DESC,id DESC);
CREATE INDEX ix_pub_asset_sha ON assets(project_id,sha256);
CREATE INDEX ix_pub_asset_file ON assets(project_id,storage_install_id,storage_file_id);
CREATE INDEX ix_pub_identity_reverse ON post_external_identities(project_id,post_id);
CREATE TABLE import_keys (
 project_id TEXT NOT NULL,destination_id TEXT NOT NULL,source_key TEXT NOT NULL,post_id TEXT NOT NULL REFERENCES posts(id),
 PRIMARY KEY(project_id,destination_id,source_key)
);
CREATE TABLE sync_runs (
 id TEXT PRIMARY KEY,project_id TEXT NOT NULL,destination_id TEXT NOT NULL REFERENCES destinations(id),
 source TEXT NOT NULL,mode TEXT NOT NULL,status TEXT NOT NULL DEFAULT 'running',started_at TEXT NOT NULL,
 finished_at TEXT NOT NULL DEFAULT '',checkpoint TEXT NOT NULL DEFAULT '',expected INTEGER NOT NULL DEFAULT 0,
 observed INTEGER NOT NULL DEFAULT 0,created INTEGER NOT NULL DEFAULT 0,updated INTEGER NOT NULL DEFAULT 0,
 unchanged INTEGER NOT NULL DEFAULT 0,errors INTEGER NOT NULL DEFAULT 0,unmatched INTEGER NOT NULL DEFAULT 0,
 message TEXT NOT NULL DEFAULT '',coverage TEXT NOT NULL DEFAULT '{}',options TEXT NOT NULL DEFAULT '{}',
 lease TEXT NOT NULL DEFAULT '',lease_until TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX ix_running ON sync_runs(project_id,destination_id) WHERE status='running';
CREATE INDEX ix_sync_runs ON sync_runs(project_id,started_at DESC,id DESC);
CREATE TABLE sync_batches (
 project_id TEXT NOT NULL,run_id TEXT NOT NULL REFERENCES sync_runs(id),batch_key TEXT NOT NULL,
 digest TEXT NOT NULL,result TEXT NOT NULL,PRIMARY KEY(project_id,run_id,batch_key)
);
CREATE TABLE sync_seen (
 project_id TEXT NOT NULL,run_id TEXT NOT NULL,post_id TEXT NOT NULL,last_seen TEXT NOT NULL,
 PRIMARY KEY(project_id,run_id,post_id)
);
CREATE INDEX ix_seen_latest ON sync_seen(project_id,post_id,last_seen DESC);
CREATE TABLE review_issues (
 project_id TEXT NOT NULL,destination_id TEXT NOT NULL,post_id TEXT NOT NULL DEFAULT '',kind TEXT NOT NULL,
 message TEXT NOT NULL,state TEXT NOT NULL DEFAULT 'open',revision INTEGER NOT NULL DEFAULT 1,updated_at TEXT NOT NULL,
 PRIMARY KEY(project_id,destination_id,post_id,kind)
);
CREATE TABLE inventory_audit (
 project_id TEXT NOT NULL,entity_id TEXT NOT NULL,action TEXT NOT NULL,details TEXT NOT NULL,recorded_at TEXT NOT NULL
);
CREATE INDEX ix_inv_audit ON inventory_audit(project_id,entity_id);
INSERT INTO review_issues(project_id,destination_id,post_id,kind,message,updated_at)
 SELECT project_id,destination_id,id,'duplicate','Multiple legacy records share this identity',CURRENT_TIMESTAMP
 FROM posts WHERE external_post_id<>'' AND (project_id,destination_id,external_post_id) IN
 (SELECT project_id,destination_id,external_post_id FROM posts GROUP BY project_id,destination_id,external_post_id HAVING count(*)>1);
CREATE INDEX ix_pub_legacy_native ON posts(project_id, lower(destination),account_ref,external_post_id);
CREATE INDEX ix_pub_events_revision ON post_events(project_id,post_id,status);
CREATE INDEX ix_inv_dest_runs ON sync_runs(project_id,destination_id,status);

CREATE TABLE social_checks(project_id TEXT NOT NULL,post_id TEXT NOT NULL,last_check TEXT NOT NULL,PRIMARY KEY(project_id,post_id));
CREATE TABLE media_mappings(project_id TEXT NOT NULL,destination_id TEXT NOT NULL,brand_id TEXT NOT NULL,media_id TEXT NOT NULL,asset_id TEXT NOT NULL,
 PRIMARY KEY(project_id,destination_id,brand_id,media_id,asset_id));
CREATE INDEX ix_pub_draft ON posts(project_id,destination_id,json_extract(details,'$.metadata.social_post_id')) WHERE external_post_id='';
