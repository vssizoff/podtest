ALTER TABLE languages ADD COLUMN problem_id uuid REFERENCES problems;
ALTER TABLE languages DROP CONSTRAINT languages_code_key;
CREATE UNIQUE INDEX languages_global_code ON languages(code) WHERE problem_id IS NULL;
CREATE UNIQUE INDEX languages_problem_code ON languages(problem_id,code) WHERE problem_id IS NOT NULL;
ALTER TABLE problem_revision_languages ADD COLUMN lua_runtime jsonb, ADD COLUMN lua_title text;
