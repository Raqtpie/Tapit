-- +goose Up
PRAGMA application_id = 0x54415049;
CREATE TABLE devices (
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL CHECK (length(trim(name)) > 0),
    created_at INTEGER NOT NULL,
    revoked_at INTEGER CHECK (revoked_at >= created_at)
);

CREATE TABLE device_links (
    device_id TEXT PRIMARY KEY NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    peer_pin TEXT NOT NULL UNIQUE CHECK (length(peer_pin) = 64),
    channel TEXT NOT NULL UNIQUE CHECK (length(channel) = 64),
    relay TEXT NOT NULL CHECK (length(trim(relay)) > 0)
);

CREATE TABLE agent_commands (
    device_id TEXT NOT NULL REFERENCES devices(id),
    request_id TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (device_id, request_id)
);

-- +goose Down
DROP TABLE agent_commands;
DROP TABLE device_links;
DROP TABLE devices;
