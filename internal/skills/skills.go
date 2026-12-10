// Package skills holds the skills kovan ships in its binary. They are written
// to a dir of kovan's own in the kovan home, so a CLI's skills dir links to a
// path that stays put across upgrades while its content follows the binary.
package skills

import (
	"bytes"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

//go:embed builtin
var builtin embed.FS

// Dir is where kovan writes its built-in skills, one <name>/ per skill.
func Dir(home string) string { return filepath.Join(home, "builtin", "skills") }

// Names lists the built-in skills.
func Names() []string {
	entries, _ := builtin.ReadDir("builtin")
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out
}

// Install writes every built-in skill under Dir(home), rewriting a file only
// when its content differs. A link anywhere on
// the way (builtin, its skills dir, a skill's dir or file) is the user's
// doing, so nothing is written through it.
func Install(home string) error {
	err := fs.WalkDir(builtin, "builtin", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := builtin.ReadFile(name)
		if err != nil {
			return err
		}
		dst := filepath.Join(Dir(home), filepath.FromSlash(name[len("builtin/"):]))
		if throughLink(home, dst) {
			return nil
		}
		if cur, err := os.ReadFile(dst); err == nil && bytes.Equal(cur, data) {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		return os.WriteFile(dst, data, 0o644)
	})
	if err != nil {
		return fmt.Errorf("install built-in skills: %w", err)
	}
	return nil
}

// throughLink reports whether any element of dst below home is a link.
func throughLink(home, dst string) bool {
	rel, err := filepath.Rel(home, dst)
	if err != nil {
		return true
	}
	p := home
	for _, el := range strings.Split(rel, string(filepath.Separator)) {
		p = filepath.Join(p, el)
		if info, err := os.Lstat(p); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}
