-- Caches of the public OSV vulnerability database (https://osv.dev). They
-- hold public advisory data only, keyed by package, and are shared by all
-- organizations; no organization or repository is recorded.

CREATE TABLE osv_package_queries (
    ecosystem   text NOT NULL,
    name        text NOT NULL,
    version     text NOT NULL,
    -- [{"id": "...", "modified": "..."}] as returned by OSV.
    vulns       jsonb NOT NULL,
    checked_at  timestamptz NOT NULL,
    PRIMARY KEY (ecosystem, name, version)
);

CREATE TABLE osv_advisories (
    id          text PRIMARY KEY,
    modified    text NOT NULL,
    data        jsonb NOT NULL,
    fetched_at  timestamptz NOT NULL
);
