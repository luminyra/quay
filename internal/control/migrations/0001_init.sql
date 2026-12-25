-- The schema of quay's control plane. Until 1.0 this migration changes in
-- place instead of gaining new ones.

-- The draft: every provider, client policy, cluster and route as editors left
-- it, published or not. version rises with each change, so that two editors
-- cannot overwrite each other unawares.
CREATE TABLE quay_resources (
	kind TEXT NOT NULL CHECK (kind IN ('provider', 'client_policy', 'cluster', 'route')),
	name TEXT NOT NULL,
	spec JSONB NOT NULL,
	version BIGINT NOT NULL CHECK (version > 0),
	updated_by TEXT NOT NULL,
	updated_at TIMESTAMPTZ NOT NULL,
	PRIMARY KEY (kind, name)
);

-- Published revisions, which never change. document is what gateways get.
CREATE TABLE quay_revisions (
	number BIGINT PRIMARY KEY CHECK (number > 0),
	document TEXT NOT NULL,
	resources JSONB NOT NULL,
	sha256 TEXT NOT NULL,
	message TEXT NOT NULL,
	author TEXT NOT NULL,
	restored_from BIGINT REFERENCES quay_revisions (number),
	created_at TIMESTAMPTZ NOT NULL
);

-- One row: the revision that gateways run, and how far the Consul copy got.
CREATE TABLE quay_state (
	singleton BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
	active BIGINT REFERENCES quay_revisions (number),
	consul_revision BIGINT NOT NULL DEFAULT 0,
	consul_error TEXT NOT NULL DEFAULT '',
	consul_at TIMESTAMPTZ
);
INSERT INTO quay_state DEFAULT VALUES;

-- The gateways, as they last reported.
CREATE TABLE quay_nodes (
	name TEXT PRIMARY KEY,
	address TEXT NOT NULL DEFAULT '',
	quay_version TEXT NOT NULL DEFAULT '',
	revision BIGINT NOT NULL DEFAULT 0,
	rejected_revision BIGINT NOT NULL DEFAULT 0,
	error TEXT NOT NULL DEFAULT '',
	started_at TIMESTAMPTZ,
	seen_at TIMESTAMPTZ NOT NULL
);

-- Who changed what, newest last.
CREATE TABLE quay_audit (
	id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	at TIMESTAMPTZ NOT NULL,
	actor TEXT NOT NULL,
	action TEXT NOT NULL,
	kind TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL DEFAULT '',
	revision BIGINT NOT NULL DEFAULT 0,
	detail JSONB NOT NULL DEFAULT '{}'
);
-- The log is read a page at a time, newest first, by who made a change, what
-- they did, what they did it to, or when. A mix of these reads the index of
-- one and checks the rest.
CREATE INDEX quay_audit_actor ON quay_audit (actor, id);
CREATE INDEX quay_audit_action ON quay_audit (action, id);
CREATE INDEX quay_audit_kind ON quay_audit (kind, id);
CREATE INDEX quay_audit_name ON quay_audit (name, id);
CREATE INDEX quay_audit_at ON quay_audit (at);
