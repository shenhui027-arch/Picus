-- +goose Up
CREATE TABLE catalog_versions (
  id          bigserial PRIMARY KEY,
  category    text NOT NULL,
  entry_key   text NOT NULL,
  version     integer NOT NULL,
  op          text NOT NULL CHECK (op IN ('create','update','delete','restore','rollback','file_change','import')),
  source      text NOT NULL CHECK (source IN ('ui','file','upgrade')),
  layer       text NOT NULL CHECK (layer IN ('ui','file')),
  file        text NOT NULL DEFAULT '',
  before_yaml text,
  after_yaml  text,
  actor       text,
  note        text NOT NULL DEFAULT '',
  rollback_of bigint REFERENCES catalog_versions(id),
  created_at  timestamptz NOT NULL DEFAULT now(),
  UNIQUE (category, entry_key, version)
);

CREATE INDEX catalog_versions_recent ON catalog_versions (category, created_at DESC);

CREATE TABLE catalog_files (
  category text NOT NULL,
  path     text NOT NULL,
  sha256   text NOT NULL,
  content  text NOT NULL,
  seen_at  timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (category, path)
);

-- +goose Down
DROP TABLE catalog_files;
DROP TABLE catalog_versions;
