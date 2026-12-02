ALTER TABLE courses ADD COLUMN open_registration boolean NOT NULL DEFAULT false;
ALTER TABLE contest_participants ADD COLUMN direct_registration boolean NOT NULL DEFAULT true;
ALTER TABLE problem_statements ADD COLUMN format text NOT NULL DEFAULT 'markdown' CHECK (format IN ('markdown','latex','polygon_latex'));
CREATE INDEX ON course_memberships(user_id,course_id) WHERE role='student';

CREATE FUNCTION course_contest_student(contest uuid, student uuid) RETURNS boolean
LANGUAGE sql STABLE AS $$
 SELECT EXISTS (
  SELECT FROM course_contests link JOIN courses c ON c.id=link.course_id
  JOIN course_memberships m ON m.course_id=c.id AND m.role='student'
  WHERE link.contest_id=contest AND m.user_id=student AND c.archived_at IS NULL
 );
$$;

INSERT INTO contest_participants(contest_id,user_id,direct_registration)
SELECT DISTINCT l.contest_id,m.user_id,false FROM course_contests l
JOIN courses c ON c.id=l.course_id AND c.archived_at IS NULL
JOIN contests t ON t.id=l.contest_id AND t.archived_at IS NULL
JOIN course_memberships m ON m.course_id=c.id AND m.role='student'
ON CONFLICT(contest_id,user_id) DO UPDATE SET status='active',direct_registration=false
WHERE contest_participants.status='inactive';

CREATE INDEX ON submissions(contest_id,submitted_at DESC,id DESC);
