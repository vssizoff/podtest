package problem

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"unicode/utf8"
)

const luaPackageConfig = "scripted_lua.json"

type luaPackageLanguage struct {
	Code          string   `json:"code"`
	Title         string   `json:"title"`
	Image         string   `json:"image"`
	Argv          []string `json:"argv"`
	Containerfile *string  `json:"containerfile"`
}

// Package recipes use the same runtime contract as UI-authored languages,
// but carry the recipe as a separate file in the source ZIP.
func readLuaPackageLanguages(files map[string][]byte) (map[string]LuaLanguageInput, error) {
	raw, exists := files[luaPackageConfig]
	if !exists {
		return nil, nil
	}
	var config struct {
		Version   int                  `json:"version"`
		Languages []luaPackageLanguage `json:"languages"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if len(raw) > 64<<10 || !utf8.Valid(raw) || decoder.Decode(&config) != nil || decoder.Decode(new(any)) != io.EOF {
		return nil, fmt.Errorf("%w: %s must be a UTF-8 JSON object up to 64 KiB with version and languages", ErrInvalid, luaPackageConfig)
	}
	if config.Version != 1 || len(config.Languages) < 1 || len(config.Languages) > 16 {
		return nil, fmt.Errorf("%w: %s requires version 1 and 1–16 custom languages", ErrInvalid, luaPackageConfig)
	}
	languages := make(map[string]LuaLanguageInput, len(config.Languages))
	for _, language := range config.Languages {
		code := language.Code
		if !luaLanguageCode.MatchString(code) {
			return nil, fmt.Errorf("%w: invalid language code %q in %s", ErrInvalid, code, luaPackageConfig)
		}
		if _, duplicate := languages[code]; duplicate {
			return nil, fmt.Errorf("%w: duplicate language %q in %s", ErrInvalid, code, luaPackageConfig)
		}
		in := LuaLanguageInput{Title: language.Title, LuaRuntime: LuaRuntime{Image: language.Image, Argv: language.Argv}}
		if language.Containerfile != nil {
			name := *language.Containerfile
			if len(name) > 100 || !luaBuildPath.MatchString(name) {
				return nil, fmt.Errorf("%w: language %q needs a Containerfile path relative to build/%s/", ErrInvalid, code, code)
			}
			path := "build/" + code + "/" + name
			if len(files[path]) == 0 {
				return nil, fmt.Errorf("%w: missing or empty %s", ErrInvalid, path)
			}
			in.Containerfile = string(files[path])
		}
		if err := in.validate(code); err != nil {
			return nil, fmt.Errorf("%s language %q: %w", luaPackageConfig, code, err)
		}
		languages[code] = in
	}
	return languages, nil
}

func (meta *revisionManifest) addLuaPackageLanguages(languages map[string]LuaLanguageInput) error {
	codes := slices.Sorted(maps.Keys(languages))
	for _, code := range codes {
		if slices.Contains(meta.Languages, code) {
			return fmt.Errorf("%w: language %q is already enabled on the draft; remove it there to use %s", ErrInvalid, code, luaPackageConfig)
		}
		meta.Languages = append(meta.Languages, code)
		meta.LuaRuntimes[code] = languages[code].LuaRuntime
	}
	slices.Sort(meta.Languages)
	meta.packageLanguages = languages
	meta.PackageLanguageCodes = codes
	return nil
}
