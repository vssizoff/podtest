UPDATE outbox_events
SET topic = 'podtest.judging.jobs.v1', publish_token = NULL, publish_reserved_until = NULL
WHERE topic = 'podtest.judging.lua.v1' AND published_at IS NULL;
