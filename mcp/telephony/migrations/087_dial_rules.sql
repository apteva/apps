-- Countries ordinary outbound calls may reach, as calling codes, e.g.
-- ["33","32"]. Empty, the default, allows any country.
ALTER TABLE forwarding_rules ADD COLUMN dial_country_codes TEXT NOT NULL DEFAULT '[]';
