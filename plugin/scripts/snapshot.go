package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode/utf8"
)

// The three go command outputs replacedrift reads. A snapshot holds one
// module's outputs, either run fresh in its directory or loaded from files
// saved with -save.
const (
	editFile  = "edit.json"  // go mod edit -json
	listFile  = "list.json"  // go list -m -json all
	graphFile = "graph.txt"  // go mod graph
	gomodFile = "go.mod.txt" // optional copy of go.mod for line numbers, renamed so tools do not take the snapshot for a module
)

type modVersion struct {
	Path    string
	Version string `json:",omitempty"`
}

type editReplace struct {
	Old modVersion
	New modVersion
}

// modFile is the output of go mod edit -json.
type modFile struct {
	Module  modVersion
	Go      string
	Require []struct {
		Path     string
		Version  string
		Indirect bool
	}
	Exclude []modVersion
	Replace []editReplace
}

// listModule is one entry of go list -m -json all.
type listModule struct {
	Path    string
	Version string
	Dir     string
	GoMod   string
	Main    bool
	Replace *listModule
	Error   *struct{ Err string }
}

type node struct{ Path, Version string }

func (n node) String() string {
	if n.Version == "" {
		return n.Path
	}
	return n.Path + "@" + n.Version
}

type edge struct{ From, To node }

type snapshot struct {
	Label string // directory or snapshot folder, for messages
	Edit  modFile
	List  []listModule
	Graph []edge
	GoMod []byte // may be nil

	main     string
	selected map[string]listModule // by path, without the main module
	problems []string
}

func (s *snapshot) problemf(format string, args ...any) {
	s.problems = append(s.problems, fmt.Sprintf(format, args...))
}

// checkText rejects input that can't be the output of a go command: empty,
// binary, invalid UTF-8.
func checkText(name string, b []byte) string {
	if len(bytes.TrimSpace(b)) == 0 {
		return name + " is empty"
	}
	if bytes.IndexByte(b, 0) >= 0 || !utf8.Valid(b) {
		return name + " is binary or not UTF-8 text"
	}
	return ""
}

// parseSnapshot reads the three outputs and checks that they agree with
// each other. Every problem found means the result can't be trusted.
func parseSnapshot(label string, edit, list, graph, gomod []byte) *snapshot {
	s := &snapshot{Label: label, GoMod: gomod, selected: map[string]listModule{}}
	s.parseEdit(edit)
	s.parseList(list)
	s.parseGraph(graph)
	if len(s.problems) == 0 {
		s.crossCheck()
	}
	return s
}

func (s *snapshot) parseEdit(b []byte) {
	if p := checkText(editFile+" (go mod edit -json)", b); p != "" {
		s.problemf("%s", p)
		return
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(&s.Edit); err != nil {
		s.problemf("%s (go mod edit -json) isn't valid output: %v%s", editFile, err, firstLineHint(b))
		return
	}
	if _, err := dec.Token(); err != io.EOF {
		s.problemf("%s (go mod edit -json) has extra data after the JSON object", editFile)
		return
	}
	if s.Edit.Module.Path == "" {
		s.problemf("%s (go mod edit -json) names no module, so go.mod has no module line", editFile)
		return
	}
	for _, r := range s.Edit.Replace {
		if r.Old.Path == "" || r.New.Path == "" {
			s.problemf("%s (go mod edit -json) has a replace with an empty path", editFile)
		}
	}
}

// firstLineHint shows the start of input that failed to parse, which is
// usually an error message from the go command.
func firstLineHint(b []byte) string {
	line := strings.TrimSpace(string(b))
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	if len(line) > 160 {
		line = line[:160] + "..."
	}
	if line == "" || strings.HasPrefix(line, "{") {
		return ""
	}
	return fmt.Sprintf(". It starts with %q", line)
}

func (s *snapshot) parseList(b []byte) {
	if p := checkText(listFile+" (go list -m -json all)", b); p != "" {
		s.problemf("%s", p)
		return
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	for {
		var m listModule
		err := dec.Decode(&m)
		if err == io.EOF {
			break
		}
		if err != nil {
			s.problemf("%s (go list -m -json all) isn't valid output, or was cut off: %v%s", listFile, err, firstLineHint(b))
			return
		}
		if m.Path == "" {
			s.problemf("%s (go list -m -json all) has an entry with no module path", listFile)
			return
		}
		if m.Error != nil {
			s.problemf("go list reported an error for %s: %s", m.Path, m.Error.Err)
		}
		s.List = append(s.List, m)
	}
	mains := 0
	for _, m := range s.List {
		if m.Main {
			mains++
			s.main = m.Path
			continue
		}
		if !validVersion(m.Version) {
			s.problemf("%s (go list -m -json all) lists %s with no valid version %q", listFile, m.Path, m.Version)
			continue
		}
		if _, dup := s.selected[m.Path]; dup {
			s.problemf("%s (go list -m -json all) lists %s twice", listFile, m.Path)
		}
		s.selected[m.Path] = m
	}
	if mains != 1 {
		s.problemf("%s (go list -m -json all) should list exactly one main module first and lists %d", listFile, mains)
	}
}

func parseNode(f string) (node, bool) {
	path, ver, found := strings.Cut(f, "@")
	if path == "" || (found && ver == "") {
		return node{}, false
	}
	return node{path, ver}, true
}

func (s *snapshot) parseGraph(b []byte) {
	if len(b) == 0 {
		// A module with no dependencies on Go older than 1.21 has an empty
		// graph. crossCheck rejects an empty graph when go list shows
		// dependencies.
		return
	}
	if p := checkText(graphFile+" (go mod graph)", b); p != "" && len(bytes.TrimSpace(b)) > 0 {
		s.problemf("%s", p)
		return
	}
	if b[len(b)-1] != '\n' {
		s.problemf("%s (go mod graph) doesn't end with a newline, so it was cut off", graphFile)
		return
	}
	for i, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			s.problemf("%s (go mod graph) line %d isn't two module names: %q", graphFile, i+1, trimTo(line, 120))
			return
		}
		from, ok1 := parseNode(f[0])
		to, ok2 := parseNode(f[1])
		if !ok1 || !ok2 || to.Version == "" {
			s.problemf("%s (go mod graph) line %d isn't two module names: %q", graphFile, i+1, trimTo(line, 120))
			return
		}
		s.Graph = append(s.Graph, edge{from, to})
	}
}

func trimTo(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

// crossCheck makes sure the three outputs describe the same module at the
// same time. A list or graph cut between two entries still parses, and
// this is what catches it.
func (s *snapshot) crossCheck() {
	if s.main != s.Edit.Module.Path {
		s.problemf("go list's main module %s isn't go.mod's module %s", s.main, s.Edit.Module.Path)
		return
	}
	targets := map[string]bool{}
	mainInGraph := false
	for _, e := range s.Graph {
		if e.From.Version == "" {
			if e.From.Path != s.main {
				s.problemf("%s (go mod graph) starts from %s, not from the main module %s", graphFile, e.From.Path, s.main)
				return
			}
			mainInGraph = true
		}
		targets[e.To.String()] = true
	}
	if len(s.selected) > 0 && !mainInGraph {
		s.problemf("%s (go mod graph) has no requirement of the main module %s, so it's empty, cut off or from another module", graphFile, s.main)
		return
	}
	var missing []string
	for path, m := range s.selected {
		if !targets[path+"@"+m.Version] {
			missing = append(missing, path+"@"+m.Version)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		s.problemf("%d modules that go list selects aren't in %s (go mod graph), such as %s, so one of them was cut off or they come from different runs", len(missing), graphFile, missing[0])
		return
	}
	// MVS selects one version of every module path in the graph, at least
	// as high as any edge asks for, so every path must be in the list.
	for _, e := range s.Graph {
		if e.To.Path == "go" || e.To.Path == "toolchain" || e.To.Path == s.main {
			continue
		}
		m, ok := s.selected[e.To.Path]
		if !ok {
			s.problemf("%s (go mod graph) requires %s, which isn't in %s (go list -m -json all), so the list was cut off or comes from another run", graphFile, e.To, listFile)
			return
		}
		if validVersion(e.To.Version) && compareVersions(m.Version, e.To.Version) < 0 {
			s.problemf("%s (go mod graph) requires %s, but go list selects the older %s, so the outputs come from different runs", graphFile, e.To, m.Version)
			return
		}
	}
	for _, r := range s.Edit.Require {
		m, ok := s.selected[r.Path]
		if !ok {
			s.problemf("go.mod requires %s, which isn't in %s (go list -m -json all), so the list was cut off or comes from another run", r.Path, listFile)
			return
		}
		if validVersion(r.Version) && compareVersions(m.Version, r.Version) < 0 {
			s.problemf("go.mod requires %s %s, but go list selects the older %s, so the outputs come from different runs", r.Path, r.Version, m.Version)
			return
		}
	}
	for _, r := range s.Edit.Replace {
		m, ok := s.selected[r.Old.Path]
		if !ok {
			continue
		}
		applies := r.Old.Version == "" || r.Old.Version == m.Version
		if !applies {
			continue
		}
		// A version-specific replace wins over a wildcard one.
		if r.Old.Version == "" && s.specificReplaceFor(r.Old.Path, m.Version) {
			continue
		}
		if m.Replace == nil || m.Replace.Path != r.New.Path || m.Replace.Version != r.New.Version {
			s.problemf("go.mod replaces %s with %s, but go list doesn't show that replacement, so the outputs come from different runs", r.Old.Path, fmtTarget(r.New))
			return
		}
	}
}

func (s *snapshot) specificReplaceFor(path, version string) bool {
	for _, r := range s.Edit.Replace {
		if r.Old.Path == path && r.Old.Version == version {
			return true
		}
	}
	return false
}

func fmtTarget(m modVersion) string {
	if m.Version == "" {
		return m.Path
	}
	return m.Path + " " + m.Version
}
