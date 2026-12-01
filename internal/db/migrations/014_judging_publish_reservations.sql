ALTER TABLE outbox_events ADD COLUMN publish_token uuid;
ALTER TABLE outbox_events ADD COLUMN publish_reserved_until timestamptz;
ALTER TABLE outbox_events ADD CHECK ((publish_token IS NULL) = (publish_reserved_until IS NULL));
