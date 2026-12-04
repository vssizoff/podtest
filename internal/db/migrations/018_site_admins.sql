CREATE TABLE site_admins (
 user_id uuid PRIMARY KEY REFERENCES users,
 bootstrap boolean NOT NULL DEFAULT false,
 granted_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX site_admins_bootstrap ON site_admins(bootstrap) WHERE bootstrap;

INSERT INTO site_admins(user_id,bootstrap)
SELECT user_id,true FROM auth_sessions ORDER BY created_at,id LIMIT 1;

CREATE INDEX submissions_global_order ON submissions(submitted_at DESC,id DESC);
