CREATE TABLE batch_keys (
    key varchar(64) PRIMARY KEY,
    applied_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX batch_keys_applied_at ON batch_keys (applied_at);
