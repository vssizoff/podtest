package problem

import (
	"errors"
	"strings"
	"testing"
)

func TestLuaImageAdmission(t *testing.T) {
	runtime := LuaRuntime{Image: strings.Repeat("a", 64), Argv: []string{"/usr/bin/python3", "/podtest-source"}}
	for _, tc := range []struct {
		name      string
		images    bool
		languages []string
		runtimes  map[string]LuaRuntime
		ready     bool
		invalid   bool
	}{
		{name: "legacy shell", languages: []string{"posix_sh"}, ready: true},
		{name: "legacy diagnostic", languages: []string{"posix_sh", "python314"}},
		{name: "multiple runtimes", images: true, languages: []string{"posix_sh", "custom_python"}, runtimes: map[string]LuaRuntime{"custom_python": runtime}, ready: true},
		{name: "rollout disabled", languages: []string{"custom_python"}, runtimes: map[string]LuaRuntime{"custom_python": runtime}, invalid: true},
		{name: "missing runtime", images: true, languages: []string{"custom_python", "python314"}, runtimes: map[string]LuaRuntime{"custom_python": runtime}, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager := Manager{EnableLua: true, EnableLuaImages: tc.images}
			meta := revisionManifest{RunnerVersion: 1, Languages: tc.languages, LuaRuntimes: tc.runtimes}
			err := manager.configureLuaExecution(&meta, 128)
			if (tc.invalid && !errors.Is(err, ErrInvalid)) || (!tc.invalid && err != nil) || meta.ExecutionReady != tc.ready {
				t.Fatalf("got execution_ready=%t, error=%v", meta.ExecutionReady, err)
			}
		})
	}
}

func TestLuaContainerfile(t *testing.T) {
	image := "registry.example.org/team/runtime@sha256:" + strings.Repeat("a", 64)
	runtime := LuaRuntime{Image: image, Argv: []string{"/opt/launcher", "/podtest-source"}}
	for _, tc := range []struct {
		name, recipe string
		valid        bool
		needsContext bool
	}{
		{"copy from revision", "FROM $BASE\nCOPY bin/launcher /opt/launcher", true, true},
		{"literal base", "FROM " + image + "\nCOPY bin/launcher /opt/launcher", true, true},
		{"copy and install", "FROM $BASE\nCOPY requirements.txt /tmp/requirements.txt\nRUN pip install --no-cache-dir -r /tmp/requirements.txt", true, true},
		{"run only", "FROM $BASE\nRUN apk add --no-cache curl", true, false},
		{"different base", "FROM other.example.org/base\nCOPY bin/launcher /opt/launcher", false, false},
		{"unknown instruction", "FROM $BASE\nENV FOO=bar", false, false},
		{"empty command", "FROM $BASE\nRUN", false, false},
		{"continuation", "FROM $BASE\nRUN echo test \\", false, false},
		{"remote file", "FROM $BASE\nADD https://example.org/file /opt/file", false, false},
		{"outside context", "FROM $BASE\nCOPY ../launcher /opt/launcher", false, false},
		{"second stage", "FROM $BASE\nCOPY bin/launcher /opt/launcher\nFROM $BASE", false, false},
		{"no instructions", "FROM $BASE", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configured := runtime
			configured.Containerfile = tc.recipe
			err := configured.validate()
			if (tc.valid && err != nil) || (!tc.valid && !errors.Is(err, ErrInvalid)) {
				t.Fatalf("validate: %v", err)
			}
			if !tc.valid {
				return
			}
			manifest := revisionManifest{LuaRuntimes: map[string]LuaRuntime{"custom": configured}}
			if tc.needsContext {
				if err := manifest.prepareLuaBuilds(nil); !errors.Is(err, ErrInvalid) {
					t.Fatalf("missing context: %v", err)
				}
			}
			files := map[string][]byte{
				"build/custom/bin/launcher":     []byte("#!/bin/sh\n"),
				"build/custom/requirements.txt": []byte("requests\n"),
			}
			if err := manifest.prepareLuaBuilds(files); err != nil {
				t.Fatal(err)
			}
		})
	}
	runtime.Image = "registry.example.org/team/runtime:latest"
	if err := runtime.validate(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("mutable tag: %v", err)
	}
}
