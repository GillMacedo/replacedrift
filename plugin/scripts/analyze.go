package main

import (
	"fmt"
	"sort"
	"strings"
)

// Finding kinds. The first two are problems: the build doesn't get what
// go.mod or the dependencies say it should. The rest are notes.
const (
	kindHeldBack   = "held-back"    // replacement older than the graph needs
	kindNotApplied = "not-applied"  // version-specific replace that matches nothing
	kindUnused     = "unused"       // replaced module isn't in the build
	kindPinned     = "pinned"       // replacement equals the selected version
	kindAhead      = "ahead"        // replacement newer than go.mod says
	kindFork       = "fork"         // replaced by another module path
	kindLocal      = "local"        // replaced by a directory
	kindIncompat   = "incompatible" // +incompatible on one side only
	kindExclNoop   = "exclude-unused"
	kindExclActive = "exclude-active"
)

var problemKinds = map[string]bool{kindHeldBack: true, kindNotApplied: true}

type requirer struct {
	Module  string // path@version, or the main module path
	Wants   string // version it requires
	IsMain  bool   `json:",omitempty"`
	Missing bool   `json:"-"`
}

type finding struct {
	Kind      string
	Problem   bool
	Directive string
	Line      int        `json:",omitempty"`
	Comment   string     `json:",omitempty"`
	Module    string     // the replaced or excluded module
	Selected  string     `json:",omitempty"` // version the graph selects
	Builds    string     `json:",omitempty"` // what the build uses instead
	Requirers []requirer `json:",omitempty"`
	Message   string
}

type report struct {
	Module   string
	Label    string
	Replaces int
	Excludes int
	Trusted  bool
	Problems []string `json:",omitempty"`
	Findings []finding
}

func analyze(s *snapshot) report {
	r := report{Module: s.Edit.Module.Path, Label: s.Label, Replaces: len(s.Edit.Replace), Excludes: len(s.Edit.Exclude), Trusted: len(s.problems) == 0, Problems: s.problems, Findings: []finding{}}
	if !r.Trusted {
		r.Module = s.main
		if s.Edit.Module.Path != "" {
			r.Module = s.Edit.Module.Path
		}
		return r
	}
	lines := directiveLines(s.GoMod)
	for _, rep := range s.Edit.Replace {
		f := s.checkReplace(rep)
		f.Directive = replaceText(rep)
		position := lines.entry("replace", rep.Old.Path, rep.Old.Version)
		f.Line = position.line
		f.Problem = problemKinds[f.Kind]
		if f.Problem {
			f.Comment = position.comment
		}
		r.Findings = append(r.Findings, f)
	}
	for _, ex := range s.Edit.Exclude {
		f := s.checkExclude(ex)
		f.Directive = "exclude " + ex.Path + " " + ex.Version
		f.Line = lines.find("exclude", ex.Path, ex.Version)
		r.Findings = append(r.Findings, f)
	}
	sort.SliceStable(r.Findings, func(i, j int) bool {
		return rank(r.Findings[i].Kind) < rank(r.Findings[j].Kind)
	})
	return r
}

func rank(kind string) int {
	order := []string{kindHeldBack, kindNotApplied, kindUnused, kindIncompat, kindFork, kindPinned, kindAhead, kindLocal, kindExclActive, kindExclNoop}
	for i, k := range order {
		if k == kind {
			return i
		}
	}
	return len(order)
}

func replaceText(r editReplace) string {
	old := r.Old.Path
	if r.Old.Version != "" {
		old += " " + r.Old.Version
	}
	return "replace " + old + " => " + fmtTarget(r.New)
}

// requirersAbove lists the modules in the build whose go.mod asks for
// path at a version above floor. Only the main module and the selected
// version of each module count, because other versions aren't built.
func (s *snapshot) requirersAbove(path, floor string) []requirer {
	var out []requirer
	for _, e := range s.Graph {
		if e.To.Path != path || compareVersions(e.To.Version, floor) <= 0 {
			continue
		}
		if e.From.Version == "" {
			out = append(out, requirer{Module: e.From.Path + " (this module's go.mod)", Wants: e.To.Version, IsMain: true})
			continue
		}
		if m, ok := s.selected[e.From.Path]; ok && m.Version == e.From.Version {
			out = append(out, requirer{Module: e.From.String(), Wants: e.To.Version})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].IsMain != out[j].IsMain {
			return out[i].IsMain
		}
		if c := compareVersions(out[i].Wants, out[j].Wants); c != 0 {
			return c > 0
		}
		return out[i].Module < out[j].Module
	})
	return out
}

func (s *snapshot) checkReplace(rep editReplace) finding {
	f := finding{Module: rep.Old.Path}
	m, inBuild := s.selected[rep.Old.Path]
	if !inBuild {
		f.Kind = kindUnused
		f.Message = fmt.Sprintf("%s isn't in the build list, so this replace does nothing. It may be left over from a dependency that was removed.", rep.Old.Path)
		return f
	}
	f.Selected = m.Version
	if rep.Old.Version != "" && rep.Old.Version != m.Version {
		f.Kind = kindNotApplied
		f.Message = fmt.Sprintf("This only replaces %s %s, and the build selects %s, so the replacement isn't used. If it carried a fix or a fork, the build has lost it, probably since %s was upgraded.", rep.Old.Path, rep.Old.Version, m.Version, rep.Old.Path)
		return f
	}
	if rep.Old.Version == "" && s.specificReplaceFor(rep.Old.Path, m.Version) {
		f.Kind = kindNotApplied
		f.Message = fmt.Sprintf("Another replace for %s %s takes precedence, so this one isn't used.", rep.Old.Path, m.Version)
		return f
	}
	if rep.New.Version == "" {
		f.Kind = kindLocal
		f.Builds = "directory " + rep.New.Path
		f.Message = fmt.Sprintf("The build uses the directory %s in place of %s %s. Modules that import this one don't get the replacement, and go install with a version refuses modules that have replace directives.", rep.New.Path, rep.Old.Path, m.Version)
		return f
	}
	f.Builds = rep.New.Version
	if rep.New.Path == rep.Old.Path && isIncompatible(rep.New.Version) != isIncompatible(m.Version) {
		f.Kind = kindIncompat
		f.Message = fmt.Sprintf("The build uses %s and the graph selects %s. One of them is a +incompatible tag from before the module had a go.mod, and Go ranks those by number, not by date, so it can't tell which is older. Check the dates of both tags.", rep.New.Version, m.Version)
		return f
	}
	if rep.New.Path != rep.Old.Path {
		f.Kind = kindFork
		f.Builds = rep.New.Path + " " + rep.New.Version
		f.Requirers = s.requirersAbove(rep.Old.Path, "v0.0.0-0")
		f.Message = fmt.Sprintf("Another module path replaces every version of %s. The graph selects %s. Versions of different paths can't be compared, so check that the replacement has the changes up to %s.", rep.Old.Path, m.Version, m.Version)
		return f
	}
	switch c := compareVersions(rep.New.Version, m.Version); {
	case c < 0:
		f.Kind = kindHeldBack
		f.Requirers = s.requirersAbove(rep.Old.Path, rep.New.Version)
		deps := 0
		for _, q := range f.Requirers {
			if !q.IsMain {
				deps++
			}
		}
		msg := fmt.Sprintf("The build uses %s, but the module graph selects %s.", rep.New.Version, m.Version)
		switch deps {
		case 0:
			msg += " Only this module's own require line asks for the newer version, maybe raised by an update tool, and the replace overrides it without a warning."
		case 1:
			msg += " A dependency requires a newer version and gets older code than it declared, with no warning from Go."
		default:
			msg += fmt.Sprintf(" %d dependencies require a newer version and get older code than they declared, with no warning from Go.", deps)
		}
		f.Message = msg
	case c == 0:
		f.Kind = kindPinned
		f.Message = fmt.Sprintf("The replacement is the version the graph selects anyway, so it has no effect today. When a dependency starts to require a newer %s, this replace will hold it back without a warning.", rep.Old.Path)
	default:
		f.Kind = kindAhead
		f.Message = fmt.Sprintf("The build uses %s, newer than the %s the graph selects. Raising the require line to %s would say the same without a replace.", rep.New.Version, m.Version, rep.New.Version)
	}
	return f
}

func (s *snapshot) checkExclude(ex modVersion) finding {
	f := finding{Module: ex.Path, Kind: kindExclNoop}
	if m, ok := s.selected[ex.Path]; ok {
		f.Selected = m.Version
	}
	for _, e := range s.Graph {
		if e.To.Path == ex.Path && e.To.Version == ex.Version {
			from := e.From.String()
			if e.From.Version == "" {
				from = e.From.Path + " (this module's go.mod)"
			}
			f.Requirers = append(f.Requirers, requirer{Module: from, Wants: ex.Version})
		}
	}
	if len(f.Requirers) > 0 {
		f.Kind = kindExclActive
		f.Message = fmt.Sprintf("Some modules require the excluded %s, so Go uses the next version it finds, %s here.", ex.Version, orNone(f.Selected))
		return f
	}
	f.Message = fmt.Sprintf("Nothing in the module graph requires %s %s, so this exclude has no effect today.", ex.Path, ex.Version)
	return f
}

func orNone(v string) string {
	if v == "" {
		return "none"
	}
	return v
}

// lineIndex maps directives in go.mod text to line numbers. It is only
// used to point at lines, never to decide anything.
type directiveLine struct {
	verb    string
	words   []string
	line    int
	comment string
}

type lineIndex []directiveLine

func directiveLines(gomod []byte) lineIndex {
	var idx lineIndex
	block := ""
	var preceding []string
	for i, raw := range strings.Split(string(gomod), "\n") {
		if comment, ok := strings.CutPrefix(strings.TrimSpace(raw), "//"); ok {
			preceding = append(preceding, strings.TrimSpace(comment))
			continue
		}
		comment := strings.Join(preceding, "\n")
		preceding = nil
		line := raw
		if c := strings.Index(line, "//"); c >= 0 {
			line = line[:c]
		}
		w := strings.Fields(line)
		if len(w) == 0 {
			continue
		}
		if block != "" {
			if w[0] == ")" {
				block = ""
				continue
			}
			idx = append(idx, directiveLine{block, unquote(w), i + 1, comment})
			continue
		}
		if len(w) == 2 && w[1] == "(" {
			block = w[0]
			continue
		}
		idx = append(idx, directiveLine{w[0], unquote(w[1:]), i + 1, comment})
	}
	return idx
}

func unquote(w []string) []string {
	out := make([]string, len(w))
	for i, s := range w {
		out[i] = strings.Trim(s, "\"`")
	}
	return out
}

func (idx lineIndex) find(verb, path, version string) int {
	return idx.entry(verb, path, version).line
}

func (idx lineIndex) entry(verb, path, version string) directiveLine {
	for _, d := range idx {
		if d.verb != verb || len(d.words) == 0 || d.words[0] != path {
			continue
		}
		hasVersion := len(d.words) > 1 && d.words[1] != "=>"
		if version == "" && !hasVersion {
			return d
		}
		if version != "" && hasVersion && d.words[1] == version {
			return d
		}
	}
	return directiveLine{}
}

func isIncompatible(v string) bool { return strings.HasSuffix(v, "+incompatible") }
