package main

import (
	"fmt"
	"io"
	"strings"
)

var markdownEscape = strings.NewReplacer(
	"&", "&amp;", "<", "&lt;", ">", "&gt;", "|", "&#124;", "\\", "&#92;",
	"[", "&#91;", "]", "&#93;", "*", "&#42;", "_", "&#95;", "`", "&#96;", "\r", " ", "\n", " ",
)

func printMarkdown(w io.Writer, reports []report) {
	for _, r := range reports {
		name := r.Module
		if name == "" {
			name = r.Label
		}
		fmt.Fprintf(w, "## %s\n\n", markdownEscape.Replace(name))
		if !r.Trusted {
			fmt.Fprintln(w, "Input could not be checked.")
			for _, problem := range r.Problems {
				fmt.Fprintf(w, "- %s\n", markdownEscape.Replace(problem))
			}
			fmt.Fprintln(w)
			continue
		}
		fmt.Fprintf(w, "%s, %s.\n\n", plural(r.Replaces, "replace"), plural(r.Excludes, "exclude"))
		if len(r.Findings) == 0 {
			fmt.Fprint(w, "Nothing to check.\n\n")
			continue
		}
		var notes []finding
		fmt.Fprint(w, "### Problems\n\n")
		problems := 0
		for _, f := range r.Findings {
			if !f.Problem {
				notes = append(notes, f)
				continue
			}
			problems++
			fmt.Fprintf(w, "- **%s** %s", markdownEscape.Replace(f.Kind), markdownEscape.Replace(f.Directive))
			if f.Line > 0 {
				fmt.Fprintf(w, " (go.mod:%d)", f.Line)
			}
			fmt.Fprintf(w, "\n  %s\n", markdownEscape.Replace(f.Message))
			for _, q := range f.Requirers {
				fmt.Fprintf(w, "  - %s requires %s\n", markdownEscape.Replace(q.Module), markdownEscape.Replace(q.Wants))
			}
		}
		if problems == 0 {
			fmt.Fprintln(w, "No replace is held back or unapplied.")
		}
		fmt.Fprint(w, "\n### Notes\n\n")
		if len(notes) == 0 {
			fmt.Fprint(w, "None.\n\n")
			continue
		}
		fmt.Fprintln(w, "| Kind | Directive | Detail |")
		fmt.Fprintln(w, "| --- | --- | --- |")
		for _, f := range notes {
			fmt.Fprintf(w, "| %s | %s | %s |\n", markdownEscape.Replace(f.Kind), markdownEscape.Replace(f.Directive), markdownEscape.Replace(f.Message))
		}
		fmt.Fprintln(w)
	}
}
