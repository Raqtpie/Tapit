-- +goose Up
CREATE TABLE push_subscriptions (
    device_id TEXT PRIMARY KEY NOT NULL REFERENCES device_links(device_id) ON DELETE CASCADE,
    platform TEXT NOT NULL CHECK (platform IN ('fcm', 'apns')),
    token TEXT NOT NULL CHECK (length(token) > 0),
    approval INTEGER NOT NULL CHECK (approval IN (0, 1)),
    done INTEGER NOT NULL CHECK (done IN (0, 1)),
    CHECK (approval OR done)
);

CREATE TABLE push_routes (
    route TEXT PRIMARY KEY NOT NULL CHECK (length(route) = 32 AND route NOT GLOB '*[^0-9a-f]*'),
    device_id TEXT NOT NULL REFERENCES push_subscriptions(device_id) ON DELETE CASCADE,
    agent TEXT NOT NULL,
    session_id TEXT NOT NULL,
    expires_at INTEGER NOT NULL
);
CREATE INDEX push_routes_device ON push_routes(device_id);
CREATE INDEX push_routes_expiry ON push_routes(expires_at);

-- Revocation keeps the device record and its replay protection.
-- +goose StatementBegin
CREATE TRIGGER revoke_push AFTER UPDATE OF revoked_at ON devices
WHEN NEW.revoked_at IS NOT NULL
BEGIN
    DELETE FROM push_subscriptions WHERE device_id = NEW.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER expire_push_routes AFTER INSERT ON push_routes
BEGIN
    DELETE FROM push_routes WHERE expires_at <= unixepoch('subsec') * 1000;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER expire_push_routes;
DROP TRIGGER revoke_push;
DROP TABLE push_routes;
DROP TABLE push_subscriptions;
