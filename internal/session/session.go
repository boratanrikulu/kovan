// Package session is the source of truth for a running agent (a "tab"): a
// manifest file under ~/.kovan/sessions, one per tab, keyed by the tab's unique
// tmux session name. Many tabs can share one worktree (a "workspace"), so the
// manifest is keyed by the tab, not the worktree. The board reads every manifest
// in the index; gates resolve the acting tab by its agent CLI's session id.
package session

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/boratanrikulu/kovan/internal/config"
	"gopkg.in/yaml.v3"
)

// NewID returns a random UUIDv4, used as the agent's session id when its CLI
// takes one up front (Claude Code), so its transcript lands at a known path.
func NewID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate session id: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// Manifest records everything the board and the lifecycle commands need to
// know about one agent.
type Manifest struct {
	ID           string            `yaml:"id"`
	Title        string            `yaml:"title"`
	Repo         string            `yaml:"repo"`
	RepoRoot     string            `yaml:"repo_root"`
	Worktree     string            `yaml:"worktree"`
	Branch       string            `yaml:"branch"`
	Base         string            `yaml:"base"`
	InPlace      bool              `yaml:"in_place,omitempty"` // the worktree IS the repo checkout: no separate dir, no new branch
	Quick        bool              `yaml:"quick,omitempty"`    // a throwaway task: launched with its title as the goal, no task protocol
	Tmux         string            `yaml:"tmux"`
	Agent        string            `yaml:"agent"`
	Account      string            `yaml:"account,omitempty"`    // kovan's account label
	SessionID    string            `yaml:"session_id,omitempty"` // the agent CLI's session id; locates the transcript
	Sessions     map[string]string `yaml:"sessions,omitempty"`   // the session id of each other agent CLI this tab ran under, so switching back resumes it
	State        string            `yaml:"state"`                // working | needs-you | idle, kept live by the gate hook
	Archived     bool              `yaml:"archived,omitempty"`   // set aside: tmux killed, worktree kept, hidden from the default board
	Pinned       bool              `yaml:"pinned,omitempty"`     // kept at the top of the board; pure metadata, no lifecycle effect
	Color        string            `yaml:"color,omitempty"`      // board row tint, a palette name (red, blue, …); pure tagging
	Mode         string            `yaml:"mode,omitempty"`       // hook-seen permission mode; the board prefers the transcript's
	TaskMode     string            `yaml:"task_mode,omitempty"`  // the task's working style: code | review | analyze | write | …; the gates resolve posture and write paths live from it
	Effort       string            `yaml:"effort,omitempty"`
	Summary      string            `yaml:"summary,omitempty"`    // last monitor summary; anything scanning the index reads it without a tmux capture
	SummaryAt    time.Time         `yaml:"summary_at,omitempty"` // when that summary was generated
	LastActivity time.Time         `yaml:"last_activity,omitempty"`
	CreatedAt    time.Time         `yaml:"created_at"`
	Extra        []Workspace       `yaml:"extra,omitempty"`  // worktrees in other repos this agent also works in
	Gate         *GatePass         `yaml:"gate,omitempty"`   // the last command a gate denied, for a CLI that cannot ask
	Parent       string            `yaml:"parent,omitempty"` // the tmux name of the agent that started this one
}

// GatePass is a gated command waiting on the user's approval: the command (or
// the edited files), and whether the user has approved it for this turn.
type GatePass struct {
	Key      string `yaml:"key"`
	Approved bool   `yaml:"approved,omitempty"`
}

// Workspace is one repo checkout an agent works in. The primary is spelled out in
// the manifest's own fields, since it is the agent's cwd and keys its task docs;
// the others live in Extra.
type Workspace struct {
	Repo     string `yaml:"repo"`
	RepoRoot string `yaml:"repo_root"`
	Worktree string `yaml:"worktree"`
	Branch   string `yaml:"branch"`
	Base     string `yaml:"base,omitempty"`
	Adopted  bool   `yaml:"adopted,omitempty"` // existed before kovan recorded it, so removal leaves it on disk
}

// Workspaces returns every checkout the agent works in, the primary first.
func (m *Manifest) Workspaces() []Workspace {
	primary := Workspace{Repo: m.Repo, RepoRoot: m.RepoRoot, Worktree: m.Worktree, Branch: m.Branch, Base: m.Base}
	return append([]Workspace{primary}, m.Extra...)
}

// WorkspaceFor returns the agent's workspace containing dir, the deepest one
// when they nest.
func (m *Manifest) WorkspaceFor(dir string) (Workspace, bool) {
	var best Workspace
	found := false
	for _, w := range m.Workspaces() {
		if contains(w.Worktree, dir) && (!found || len(w.Worktree) > len(best.Worktree)) {
			best, found = w, true
		}
	}
	return best, found
}

// contains reports whether dir is root or inside it, separator-aware so
// /w/a-1 does not contain /w/a-10.
func contains(root, dir string) bool {
	return root != "" && (dir == root || strings.HasPrefix(dir, root+string(filepath.Separator)))
}

// manifestRel is the legacy pre-tabs manifest path, one per worktree. loadEntry
// reads it once to migrate an old session into the index-resident layout.
const manifestRel = ".kovan/session.yaml"

// manifestFile is where a tab's manifest lives: index-resident, keyed by its
// unique tmux session name, so one worktree can host many tabs.
func manifestFile(dir, tmux string) string {
	return filepath.Join(dir, tmux+".yaml")
}

// Write persists the manifest into the index, keyed by the tab's tmux name. It
// is written atomically (temp + rename) because the gate hook updates it
// concurrently with the board reading it.
func (m *Manifest) Write() error {
	dir, err := indexDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create session index: %w", err)
	}
	data, err := yaml.Marshal(m)
	if err != nil {
		return fmt.Errorf("marshal manifest: %w", err)
	}
	return writeAtomic(manifestFile(dir, m.Tmux), data)
}

// ReadByTmux loads a tab's manifest from the index by its tmux session name.
// A name that could step out of the index is refused, since commands an agent
// runs pass it through.
func ReadByTmux(tmux string) (*Manifest, error) {
	if tmux == "" || tmux == "." || tmux == ".." || strings.ContainsAny(tmux, `/\`) {
		return nil, fmt.Errorf("invalid session name %q", tmux)
	}
	dir, err := indexDir()
	if err != nil {
		return nil, err
	}
	return loadEntry(dir, tmux)
}

// loadEntry reads a tab's manifest by tmux name, transparently migrating a
// pre-tabs entry (an index pointer file holding a worktree path, with the
// manifest inside the worktree) to the index-resident layout on first read.
//
// Migration only ever *writes* the index-resident copy; it never removes the
// legacy pointer here. List() runs concurrently from every agent's gate hook, so
// a delete on this path would race a sibling that has the file mid-flight. The
// inert legacy pointer is retired safely by List once the .yaml is in place.
func loadEntry(dir, tmux string) (*Manifest, error) {
	if data, err := os.ReadFile(manifestFile(dir, tmux)); err == nil {
		// The .yaml is canonical and confirmed present, so retiring any leftover
		// legacy pointer of the same name can't lose data, even under concurrency.
		_ = os.Remove(filepath.Join(dir, tmux))
		return unmarshalManifest(data)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	legacy := filepath.Join(dir, tmux)
	wt, err := os.ReadFile(legacy)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(string(trimNewline(wt)), manifestRel))
	if err != nil {
		return nil, err
	}
	m, err := unmarshalManifest(data)
	if err != nil {
		return nil, err
	}
	_ = m.Write() // adopt the index-resident layout
	return m, nil
}

func unmarshalManifest(data []byte) (*Manifest, error) {
	var m Manifest
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse manifest: %w", err)
	}
	return &m, nil
}

// FindFrom returns the tab whose primary worktree contains dir, choosing the
// deepest match. found is false when no agent's primary contains dir. Only
// primaries count: a hook from a plain claude session run inside an agent's
// extra worktree must not be taken for that agent. Tabs sharing a worktree are
// equally good answers; callers that need the acting tab resolve it by session
// id instead.
func FindFrom(dir string) (m *Manifest, found bool, err error) {
	all, err := List()
	if err != nil {
		return nil, false, err
	}
	for _, c := range all {
		if contains(c.Worktree, dir) && (m == nil || len(c.Worktree) > len(m.Worktree)) {
			m = c
		}
	}
	return m, m != nil, nil
}

// FindWorkspace returns the tab with any workspace (primary or extra) holding
// dir, and that workspace, choosing the deepest match. It answers "whose
// worktree is this", for the apps and for refusing to take over another
// agent's worktree.
func FindWorkspace(dir string) (m *Manifest, w Workspace, found bool, err error) {
	all, err := List()
	if err != nil {
		return nil, Workspace{}, false, err
	}
	for _, c := range all {
		if cw, ok := c.WorkspaceFor(dir); ok && (m == nil || len(cw.Worktree) > len(w.Worktree)) {
			m, w = c, cw
		}
	}
	return m, w, m != nil, nil
}

// FindBySessionID returns the tab with the given agent session id, used by the
// gate hook to resolve the acting tab even when several share a worktree.
func FindBySessionID(id string) (m *Manifest, found bool, err error) {
	if id == "" {
		return nil, false, nil
	}
	all, err := List()
	if err != nil {
		return nil, false, err
	}
	for _, c := range all {
		if c.SessionID == id {
			return c, true, nil
		}
	}
	return nil, false, nil
}

// List returns every tab's manifest from the index. It is a read path: it never
// deletes an index-resident manifest, because every agent's gate hook calls List
// concurrently and a delete here would race a sibling mid-write. The only file it
// retires is a dead *legacy* pointer — one with no .yaml and an unreadable
// worktree manifest — which no concurrent migration can be resurrecting.
func List() ([]*Manifest, error) {
	dir, err := indexDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read session index: %w", err)
	}
	seen := map[string]bool{}
	var out []*Manifest
	for _, e := range entries {
		if e.IsDir() || strings.HasSuffix(e.Name(), ".tmp") {
			continue // skip in-flight atomic writes
		}
		tmux := strings.TrimSuffix(e.Name(), ".yaml")
		if seen[tmux] {
			continue // a migrating entry may briefly have both <tmux> and <tmux>.yaml
		}
		seen[tmux] = true
		m, err := loadEntry(dir, tmux)
		if err != nil {
			// Unreadable: an index-resident .yaml is self-contained, so only a
			// legacy pointer fails here. Retire it iff no .yaml exists for it, so a
			// concurrently-migrated entry is never deleted.
			if _, statErr := os.Stat(manifestFile(dir, tmux)); os.IsNotExist(statErr) {
				os.Remove(filepath.Join(dir, tmux))
			}
			continue
		}
		out = append(out, m)
	}
	return out, nil
}

// Pointer returns the worktree path of the tab registered under a tmux name. It
// resolves a tab even if its worktree was deleted, so the lifecycle commands can
// still clean it up. ok is false when no such tab exists.
func Pointer(name string) (worktree string, ok bool, err error) {
	m, err := ReadByTmux(name)
	if os.IsNotExist(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return m.Worktree, true, nil
}

// RemovePointer deletes a tab's index entry (and any not-yet-migrated legacy
// pointer of the same name).
func RemovePointer(name string) error {
	dir, err := indexDir()
	if err != nil {
		return err
	}
	for _, p := range []string{manifestFile(dir, name), filepath.Join(dir, name)} {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// writeAtomic writes data to path via a temp file and rename, so a concurrent
// reader never sees a half-written manifest.
func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "session-*.tmp")
	if err != nil {
		return fmt.Errorf("write manifest: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("write manifest: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("write manifest: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("write manifest: %w", err)
	}
	return nil
}

// Lock takes the session index's write lock and returns its release. Hook
// processes run concurrently (a CLI fires several around parallel tool calls),
// and each reads a manifest, decides, and writes it back: without the lock one
// would write over another's change. Only callers that read, then write,
// need it.
//
// The lock file sits next to the index, not in it: List prunes every entry it
// can't read as a manifest, and a pruned lock file locks nothing.
func Lock() (unlock func(), err error) {
	dir, err := indexDir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(filepath.Dir(dir), "sessions.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

// Update re-reads the tab's manifest under the lock, applies fn and writes it
// back, so a change another process made since the caller last read it is
// kept.
func Update(tmux string, fn func(*Manifest) error) error {
	unlock, err := Lock()
	if err != nil {
		return err
	}
	defer unlock()
	m, err := ReadByTmux(tmux)
	if err != nil {
		return err
	}
	if err := fn(m); err != nil {
		return err
	}
	return m.Write()
}

func indexDir() (string, error) {
	home, err := config.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "sessions"), nil
}

func trimNewline(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		b = b[:len(b)-1]
	}
	return b
}
