package problem

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"podtest/internal/db"
)

var luaImageID = regexp.MustCompile(`^(sha256:)?[a-f0-9]{64}$`)
var luaRegistryImage = regexp.MustCompile(`^[a-z0-9]+([.-][a-z0-9]+)+(/[a-z0-9]+([._-][a-z0-9]+)*)+@sha256:[a-f0-9]{64}$`)
var luaLanguageCode = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
var luaBuildPath = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*(/[a-zA-Z0-9_][a-zA-Z0-9_.-]*)*$`)

type LuaRuntime struct {
	Image         string   `json:"image"`
	Argv          []string `json:"argv"`
	Containerfile string   `json:"containerfile,omitempty"`
}

type LuaLanguageInput struct {
	Title string `json:"title"`
	LuaRuntime
}

func (runtime LuaRuntime) validate() error {
	if (!luaImageID.MatchString(runtime.Image) && (len(runtime.Image) > 255 || !luaRegistryImage.MatchString(runtime.Image))) || len(runtime.Argv) == 0 || len(runtime.Argv) > 16 || !strings.HasPrefix(runtime.Argv[0], "/") {
		return fmt.Errorf("%w: provide a full local image ID or registry image pinned by digest, and an absolute executable in argv", ErrInvalid)
	}
	if len(runtime.Containerfile) > 16<<10 || !utf8.ValidString(runtime.Containerfile) || strings.ContainsRune(runtime.Containerfile, 0) {
		return fmt.Errorf("%w: Containerfile must be UTF-8, at most 16 KiB and contain no NUL", ErrInvalid)
	}
	if _, err := runtime.containerInstructions(); err != nil {
		return err
	}
	for _, arg := range runtime.Argv {
		if len(arg) > 1024 || strings.ContainsRune(arg, 0) {
			return fmt.Errorf("%w: argv entries must be at most 1024 bytes and contain no NUL", ErrInvalid)
		}
	}
	return nil
}

// A parsed author instruction. Exactly one field is set: COPY instructions
// carry a source from build/<language>/ and an absolute destination, RUN
// instructions carry the shell command verbatim.
type luaContainerInstruction struct {
	copySource      string
	copyDestination string
	run             string
}

// Accept only instructions we can replay in a fixed single-stage build. Never
// pass the original author recipe to the Podman build API.
func (runtime LuaRuntime) containerInstructions() ([]luaContainerInstruction, error) {
	if runtime.Containerfile == "" {
		return nil, nil
	}
	var instructions []luaContainerInstruction
	copies := 0
	from := false
	isSpace := func(r rune) bool { return r == ' ' || r == '\t' || r == '\r' || r == '\v' || r == '\f' }
	for _, line := range strings.Split(runtime.Containerfile, "\n") {
		line = strings.TrimFunc(line, isSpace)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.FieldsFunc(line, isSpace)
		if !from && len(fields) == 2 && strings.EqualFold(fields[0], "FROM") && (fields[1] == runtime.Image || fields[1] == "$BASE") {
			from = true
			continue
		}
		if !from {
			return nil, fmt.Errorf("%w: Containerfile must start with FROM $BASE and supports only COPY and RUN instructions", ErrInvalid)
		}
		switch {
		case strings.EqualFold(fields[0], "COPY"):
			if len(fields) != 3 || len(fields[1]) > 100 || len(fields[2]) > 200 || !luaBuildPath.MatchString(fields[1]) || !strings.HasPrefix(fields[2], "/") || !luaBuildPath.MatchString(fields[2][1:]) || copies >= 32 {
				return nil, fmt.Errorf("%w: COPY requires <file> /<destination> with up to 32 copies", ErrInvalid)
			}
			copies++
			instructions = append(instructions, luaContainerInstruction{copySource: fields[1], copyDestination: fields[2]})
		case strings.EqualFold(fields[0], "RUN"):
			command := strings.TrimSpace(line[len(fields[0]):])
			if command == "" || strings.HasSuffix(command, "\\") {
				return nil, fmt.Errorf("%w: RUN requires a non-empty single-line command without a trailing backslash", ErrInvalid)
			}
			instructions = append(instructions, luaContainerInstruction{run: command})
		default:
			return nil, fmt.Errorf("%w: Containerfile supports only COPY and RUN instructions after FROM", ErrInvalid)
		}
	}
	if !from || len(instructions) == 0 {
		return nil, fmt.Errorf("%w: Containerfile requires FROM and at least one COPY or RUN instruction", ErrInvalid)
	}
	return instructions, nil
}

func (in *LuaLanguageInput) validate(code string) error {
	in.Title = strings.TrimSpace(in.Title)
	if !luaLanguageCode.MatchString(code) || in.Title == "" || len([]rune(in.Title)) > 100 || strings.ContainsRune(in.Title, 0) {
		return fmt.Errorf("%w: provide a lowercase language code and a title of up to 100 characters", ErrInvalid)
	}
	return in.LuaRuntime.validate()
}

func (m Manager) SetLuaLanguage(ctx context.Context, problem, rev, user, code string, in LuaLanguageInput) error {
	if err := in.validate(code); err != nil {
		return err
	}
	return db.Tx(ctx, m.Pool, func(tx pgx.Tx) error {
		if err := draft(ctx, tx, problem, rev); err != nil {
			return err
		}
		var format string
		if err := tx.QueryRow(ctx, `SELECT execution_format FROM problem_revisions WHERE id=$1`, rev).Scan(&format); err != nil {
			return err
		}
		if format != "scripted_lua" {
			return fmt.Errorf("%w: custom image languages are only supported for Scripted Lua", ErrInvalid)
		}
		if err := checkLuaLanguageCode(ctx, tx, code); err != nil {
			return err
		}
		return storeLuaLanguage(ctx, tx, problem, rev, user, code, in)
	})
}

func checkLuaLanguageCode(ctx context.Context, tx pgx.Tx, code string) error {
	var reserved bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM languages WHERE problem_id IS NULL AND code=$1)`, code).Scan(&reserved); err != nil {
		return err
	}
	if reserved {
		return fmt.Errorf("%w: language code %q is reserved for a built-in language", ErrInvalid, code)
	}
	return nil
}

func storeLuaLanguage(ctx context.Context, tx pgx.Tx, problem, rev, user, code string, in LuaLanguageInput) error {
	config, err := json.Marshal(in.LuaRuntime)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO languages(code,title,created_by,problem_id) VALUES($1,$2,$3,$4)
		ON CONFLICT (problem_id,code) WHERE problem_id IS NOT NULL DO NOTHING`, code, in.Title, user, problem); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO problem_revision_languages(revision_id,language_id,lua_runtime,lua_title)
		SELECT $1,id,$4,$5 FROM languages WHERE problem_id=$2 AND code=$3
		ON CONFLICT(revision_id,language_id) DO UPDATE SET lua_runtime=excluded.lua_runtime,lua_title=excluded.lua_title`, rev, problem, code, config, in.Title)
	return err
}

type LuaLanguage struct {
	Language
	Runtime *LuaRuntime `json:"runtime,omitempty"`
}

func (m Manager) configureLuaExecution(meta *revisionManifest, runnerBytes int) error {
	custom := len(meta.LuaRuntimes) != 0
	if custom && (!m.EnableLua || !m.EnableLuaImages || meta.RunnerVersion != 1) {
		return fmt.Errorf("%w: custom Lua images are not enabled on this deployment", ErrInvalid)
	}
	if !m.EnableLua || meta.RunnerVersion != 1 {
		return nil
	}
	for _, language := range meta.Languages {
		if language == "posix_sh" {
			continue
		}
		runtime, ok := meta.LuaRuntimes[language]
		if !ok {
			if !custom {
				return nil // Preserve legacy diagnostic revisions.
			}
			return fmt.Errorf("%w: language %q has no Lua runtime", ErrInvalid, language)
		}
		if err := runtime.validate(); err != nil {
			return err
		}
	}
	if runnerBytes > 256<<10 {
		return fmt.Errorf("%w: runner.lua exceeds 256 KiB", ErrInvalid)
	}
	meta.ExecutionReady = true
	return nil
}

func (meta *revisionManifest) prepareLuaBuilds(files map[string][]byte) error {
	for code, runtime := range meta.LuaRuntimes {
		instructions, err := runtime.containerInstructions()
		if err != nil {
			return err
		}
		total := 0
		for _, instruction := range instructions {
			if instruction.copySource == "" {
				continue
			}
			file, ok := files["build/"+code+"/"+instruction.copySource]
			total += len(file)
			if !ok || len(file) > 1<<20 || total > 3<<20 {
				return fmt.Errorf("%w: invalid or missing build/%s/%s (limit 1 MiB per file, 3 MiB total)", ErrInvalid, code, instruction.copySource)
			}
		}
	}
	return nil
}

func (m Manager) RevisionLanguages(ctx context.Context, problem, rev string) ([]LuaLanguage, error) {
	rows, err := m.Pool.Query(ctx, `SELECT l.code,coalesce(x.lua_title,l.title),x.lua_runtime
		FROM problem_revisions r JOIN problem_revision_languages x ON x.revision_id=r.id JOIN languages l ON l.id=x.language_id
		WHERE r.problem_id=$1 AND r.id=$2 ORDER BY l.code`, problem, rev)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (item LuaLanguage, err error) {
		err = row.Scan(&item.Code, &item.Title, &item.Runtime)
		return
	})
}
