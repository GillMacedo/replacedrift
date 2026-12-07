// Command replacedrift checks the replace and exclude directives in a Go
// module's go.mod against the module graph the go command builds, and
// reports the ones that hold a dependency back, no longer apply, or do
// nothing.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

const version = "0.1.0"

const (
	exitOK        = 0
	exitFindings  = 1
	exitUsage     = 2
	exitUntrusted = 3
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("replacedrift", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fail := fs.Bool("fail", false, "exit 1 when a replace is held back or not applied")
	asJSON := fs.Bool("json", false, "print the result as JSON")
	asMarkdown := fs.Bool("markdown", false, "print the result as Markdown")
	recursive := fs.Bool("r", false, "check every module below each directory")
	loadDir := fs.String("load", "", "read a snapshot saved with -save instead of running go")
	saveDir := fs.String("save", "", "save the go command outputs to this directory, for -load later")
	showVersion := fs.Bool("version", false, "print the version")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: replacedrift [-fail] [-json|-markdown] [-r] [-save DIR] [MODULE_DIR ...]")
		fmt.Fprintln(stderr, "       replacedrift [-fail] [-json|-markdown] -load SNAPSHOT_DIR")
		fs.PrintDefaults()
		fmt.Fprintln(stderr, "exit codes: 0 done, 1 problems found with -fail, 2 usage, 3 input can't be trusted")
	}
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if *showVersion {
		fmt.Fprintln(stdout, "replacedrift", version)
		return exitOK
	}
	if *asJSON && *asMarkdown {
		fmt.Fprintln(stderr, "replacedrift: choose either -json or -markdown")
		return exitUsage
	}
	dirs := fs.Args()
	if *loadDir != "" && (len(dirs) > 0 || *saveDir != "" || *recursive) {
		fmt.Fprintln(stderr, "replacedrift: -load reads one snapshot and takes no directories, -save or -r")
		return exitUsage
	}
	if len(dirs) == 0 && *loadDir == "" {
		dirs = []string{"."}
	}
	if *recursive {
		var all []string
		for _, d := range dirs {
			found, err := findModules(d)
			if err != nil {
				fmt.Fprintf(stderr, "replacedrift: %v\n", err)
				return exitUsage
			}
			all = append(all, found...)
		}
		if len(all) == 0 {
			fmt.Fprintf(stderr, "replacedrift: no go.mod found below %s\n", strings.Join(dirs, ", "))
			return exitUntrusted
		}
		dirs = all
	}
	if *saveDir != "" && len(dirs) != 1 {
		fmt.Fprintln(stderr, "replacedrift: -save works with one module directory")
		return exitUsage
	}

	var reports []report
	if *loadDir != "" {
		if st, err := os.Stat(*loadDir); err != nil || !st.IsDir() {
			fmt.Fprintf(stderr, "replacedrift: -load needs a snapshot directory: %s\n", *loadDir)
			return exitUsage
		}
		edit, list, graph, gomod, err := load(*loadDir)
		if err != nil {
			reports = append(reports, untrusted(*loadDir, err))
		} else {
			reports = append(reports, analyze(parseSnapshot(*loadDir, edit, list, graph, gomod)))
		}
	}
	for _, d := range dirs {
		if st, err := os.Stat(d); err != nil || !st.IsDir() {
			fmt.Fprintf(stderr, "replacedrift: not a directory: %s\n", d)
			return exitUsage
		}
		edit, list, graph, gomod, err := collect(d)
		if err != nil {
			reports = append(reports, untrusted(d, err))
			continue
		}
		if *saveDir != "" {
			if err := save(*saveDir, edit, list, graph, gomod); err != nil {
				fmt.Fprintf(stderr, "replacedrift: %v\n", err)
				return exitUsage
			}
		}
		reports = append(reports, analyze(parseSnapshot(d, edit, list, graph, gomod)))
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		enc.Encode(reports)
	} else if *asMarkdown {
		printMarkdown(stdout, reports)
	} else {
		printText(stdout, reports)
	}
	code := exitOK
	for _, r := range reports {
		if !r.Trusted {
			return exitUntrusted
		}
		if *fail {
			for _, f := range r.Findings {
				if f.Problem {
					code = exitFindings
				}
			}
		}
	}
	return code
}

func untrusted(label string, err error) report {
	return report{Label: label, Problems: []string{err.Error()}, Findings: []finding{}}
}

func printText(w io.Writer, reports []report) {
	for i, r := range reports {
		if i > 0 {
			fmt.Fprintln(w)
		}
		if !r.Trusted {
			name := r.Label
			if r.Module != "" {
				name = r.Module + " (" + r.Label + ")"
			}
			fmt.Fprintf(w, "%s: CAN'T CHECK. The input can't be trusted, so there is no result:\n", name)
			for _, p := range r.Problems {
				fmt.Fprintf(w, "  - %s\n", p)
			}
			continue
		}
		problems, notes := 0, 0
		for _, f := range r.Findings {
			if f.Problem {
				problems++
			} else {
				notes++
			}
		}
		head := fmt.Sprintf("%s (%s): %s, %s.", r.Module, r.Label, plural(r.Replaces, "replace"), plural(r.Excludes, "exclude"))
		if r.Replaces+r.Excludes == 0 {
			fmt.Fprintln(w, head+" Nothing to check.")
			continue
		}
		if problems == 0 {
			fmt.Fprintf(w, "%s No replace is held back or unapplied. %s.\n", head, plural(notes, "note"))
		} else {
			fmt.Fprintf(w, "%s %s, %s.\n", head, plural(problems, "problem"), plural(notes, "note"))
		}
		var lastNote string
		for _, f := range r.Findings {
			loc := ""
			if f.Line > 0 {
				loc = fmt.Sprintf("  (go.mod:%d)", f.Line)
			}
			if !f.Problem {
				if f.Kind != lastNote {
					fmt.Fprintf(w, "\n%s: %s\n", strings.ToUpper(f.Kind), noteHeads[f.Kind])
					lastNote = f.Kind
				}
				extra := ""
				if f.Selected != "" && f.Kind != kindLocal && f.Kind != kindPinned {
					extra = ", graph selects " + f.Selected
				}
				fmt.Fprintf(w, "  %s%s%s\n", f.Directive, extra, loc)
				continue
			}
			fmt.Fprintln(w)
			fmt.Fprintf(w, "%s  %s%s\n", strings.ToUpper(f.Kind), f.Directive, loc)
			for _, l := range wrap(f.Message, 76) {
				fmt.Fprintf(w, "  %s\n", l)
			}
			max := 8
			for j, q := range f.Requirers {
				if j == max {
					fmt.Fprintf(w, "    and %d more\n", len(f.Requirers)-max)
					break
				}
				fmt.Fprintf(w, "    %s requires %s\n", q.Module, q.Wants)
			}
		}
	}
}

// noteHeads explain each kind of note once in text output. The JSON output
// has a message for each finding.
var noteHeads = map[string]string{
	kindUnused:     "the replaced module isn't in the build list, so these do nothing",
	kindIncompat:   "one side is a +incompatible tag, which Go ranks by number, not date, so check which is older",
	kindFork:       "another module path replaces every version, so check that it has the changes up to the selected version",
	kindPinned:     "the replacement is the version the graph selects anyway. A dependency that later needs a newer one will be held back",
	kindAhead:      "the replacement is newer than the graph selects. Raising the require line would do the same",
	kindLocal:      "a directory replaces the module. Modules that import this one don't get it, and go install with a version refuses it",
	kindExclActive: "a module requires the excluded version, so Go uses the next one",
	kindExclNoop:   "nothing in the graph requires the excluded version, so these do nothing",
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func wrap(s string, width int) []string {
	var lines []string
	line := ""
	for _, w := range strings.Fields(s) {
		if line != "" && len(line)+1+len(w) > width {
			lines = append(lines, line)
			line = w
			continue
		}
		if line == "" {
			line = w
		} else {
			line += " " + w
		}
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}
