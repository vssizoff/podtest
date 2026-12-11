package problem

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestLuaPackageLanguages(t *testing.T) {
	entry := `{"code":"python_custom","title":"Python custom","image":"` + strings.Repeat("a", 64) + `","argv":["/usr/local/bin/python","/podtest-source"],"containerfile":"Containerfile"}`
	second := `{"code":"shell_custom","title":"Shell custom","image":"` + strings.Repeat("b", 64) + `","argv":["/bin/sh","/podtest-source"]}`
	const recipe = "FROM $BASE\nCOPY launcher.py /opt/launcher.py\n"
	const recipePath = "build/python_custom/Containerfile"
	config := func(entries string) []byte {
		return []byte(`{"version":1,"languages":[` + entries + `]}`)
	}
	files := map[string][]byte{
		luaPackageConfig:                  config(entry + "," + second),
		recipePath:                        []byte(recipe),
		"build/python_custom/launcher.py": []byte("print('hello')\n"),
	}
	languages, err := readLuaPackageLanguages(files)
	if err != nil {
		t.Fatal(err)
	}
	if got := languages["python_custom"]; got.Title != "Python custom" || got.Containerfile != recipe {
		t.Fatalf("unexpected normalized language: %+v", got)
	}
	if got := languages["shell_custom"]; got.Title != "Shell custom" || got.Image != strings.Repeat("b", 64) || got.Containerfile != "" || !slices.Equal(got.Argv, []string{"/bin/sh", "/podtest-source"}) {
		t.Fatalf("unexpected second language: %+v", got)
	}
	meta := revisionManifest{Languages: []string{"posix_sh"}, RunnerVersion: 1, LuaRuntimes: map[string]LuaRuntime{}}
	if err := meta.addLuaPackageLanguages(languages); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(meta.Languages, []string{"posix_sh", "python_custom", "shell_custom"}) {
		t.Fatalf("unexpected language list: %v", meta.Languages)
	}
	if err := meta.prepareLuaBuilds(files); err != nil {
		t.Fatal(err)
	}
	if err := meta.addLuaPackageLanguages(languages); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected a conflict with existing draft language, got %v", err)
	}
	for _, tc := range []struct {
		name, entries, recipe string
	}{
		{"duplicate code", entry + "," + entry, recipe},
		{"path outside context", strings.Replace(entry, `"Containerfile"`, `"../Containerfile"`, 1), recipe},
		{"missing recipe", entry, ""},
		{"unsupported instruction", entry, "FROM $BASE\nENV FOO=bar\n"},
		{"unknown field", strings.TrimSuffix(entry, "}") + `,"extra":true}`, recipe},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string][]byte{luaPackageConfig: config(tc.entries), recipePath: []byte(tc.recipe)}
			if _, err := readLuaPackageLanguages(files); !errors.Is(err, ErrInvalid) {
				t.Fatalf("expected invalid package, got %v", err)
			}
		})
	}
}
