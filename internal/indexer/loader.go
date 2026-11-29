package indexer

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

//go:embed definitions/*.yaml
var embedded embed.FS

// LoadError reports a definition file that could not be used.
type LoadError struct {
	Path string
	Err  error
}

func (e *LoadError) Error() string { return e.Path + ": " + e.Err.Error() }

func (e *LoadError) Unwrap() error { return e.Err }

// Load returns the embedded definitions with those in userDir applied on
// top: a user definition with the same id replaces the embedded one. Files
// ending in .yaml or .yml are read; a missing userDir is not a problem. A
// file that cannot be read or is invalid is skipped and reported in
// problems. The result is sorted by id.
func Load(userDir string) (defs []*Definition, problems []*LoadError) {
	byID := map[string]*Definition{}

	names, err := fs.Glob(embedded, "definitions/*.yaml")
	if err != nil {
		problems = append(problems, &LoadError{Path: "definitions", Err: err})
	}
	for _, name := range names {
		def, err := readDefinition(embedded, name)
		if err != nil {
			problems = append(problems, &LoadError{Path: "embedded " + path.Base(name), Err: err})
			continue
		}
		if def.Content == "" {
			problems = append(problems, &LoadError{Path: "embedded " + path.Base(name), Err: errors.New("content is required")})
			continue
		}
		def.Source, def.Path = SourceEmbedded, path.Base(name)
		byID[def.ID] = def
	}

	userDefs, userProblems := loadUserDir(userDir)
	problems = append(problems, userProblems...)
	for _, def := range userDefs {
		byID[def.ID] = def
	}

	for _, def := range byID {
		defs = append(defs, def)
	}
	slices.SortFunc(defs, func(a, b *Definition) int { return strings.Compare(a.ID, b.ID) })
	return defs, problems
}

func loadUserDir(dir string) (defs []*Definition, problems []*LoadError) {
	if dir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, []*LoadError{{Path: dir, Err: err}}
	}
	seen := map[string]string{}
	for _, e := range entries {
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if e.IsDir() || (ext != ".yaml" && ext != ".yml") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		def, err := readDefinition(os.DirFS(dir), e.Name())
		if err != nil {
			problems = append(problems, &LoadError{Path: p, Err: err})
			continue
		}
		if other, dup := seen[def.ID]; dup {
			problems = append(problems, &LoadError{Path: p, Err: fmt.Errorf("id %q is already defined in %s", def.ID, other)})
			continue
		}
		seen[def.ID] = p
		def.Source, def.Path = SourceUser, p
		defs = append(defs, def)
	}
	return defs, problems
}

// maxDefinitionSize bounds a definition file, which is a few kilobytes in
// practice.
const maxDefinitionSize = 1 << 20

func readDefinition(fsys fs.FS, name string) (*Definition, error) {
	info, err := fs.Stat(fsys, name)
	if err != nil {
		return nil, err
	}
	if info.Size() > maxDefinitionSize {
		return nil, fmt.Errorf("file is larger than %d bytes", maxDefinitionSize)
	}
	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		return nil, err
	}
	return ParseDefinition(data)
}
