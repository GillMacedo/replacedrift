package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const snaps = "../../examples/snapshots"

func TestCompareVersions(t *testing.T) {
	ordered := []string{
		"v0.0.0-00010101000000-000000000000",
		"v0.0.0-20200101000000-abcdefabcdef",
		"v0.1.0",
		"v1.0.0-alpha",
		"v1.0.0-alpha.1",
		"v1.0.0-alpha.beta",
		"v1.0.0-beta.2",
		"v1.0.0-beta.11",
		"v1.0.0-rc.1",
		"v1.0.0",
		"v1.2.0",
		"v1.10.0",
		"v2.0.0+incompatible",
		"v12.0.0+incompatible",
	}
	for i := range ordered {
		for j := range ordered {
			got := compareVersions(ordered[i], ordered[j])
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got != want {
				t.Errorf("compare(%s, %s) = %d, want %d", ordered[i], ordered[j], got, want)
			}
		}
	}
	if compareVersions("v1.0.0+incompatible", "v1.0.0") != 0 {
		t.Error("build metadata should be ignored")
	}
	for _, bad := range []string{"", "1.0.0", "v1.0", "v1.0.0-", "v01.0.0", "v1.0.0-a..b", "v1.0.0+", "latest"} {
		if validVersion(bad) {
			t.Errorf("%q should be invalid", bad)
		}
	}
}

type files map[string][]byte

func readSnap(t *testing.T, name string) files {
	t.Helper()
	f := files{}
	for _, n := range []string{editFile, listFile, graphFile, gomodFile} {
		b, err := os.ReadFile(filepath.Join(snaps, name, n))
		if err != nil {
			t.Fatal(err)
		}
		f[n] = b
	}
	return f
}

func parse(f files) *snapshot {
	return parseSnapshot("test", f[editFile], f[listFile], f[graphFile], f[gomodFile])
}

// cutObjects keeps the first n JSON objects of a go list -m -json stream,
// so the cut falls exactly between two objects and still parses.
func cutObjects(t *testing.T, b []byte, keep func(total int) int) []byte {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(b))
	var objs []json.RawMessage
	for dec.More() {
		var m json.RawMessage
		if err := dec.Decode(&m); err != nil {
			t.Fatal(err)
		}
		objs = append(objs, m)
	}
	var out []byte
	for _, o := range objs[:keep(len(objs))] {
		out = append(append(out, o...), '\n')
	}
	return out
}

func cutLines(b []byte, keep func(total int) int) []byte {
	lines := strings.SplitAfter(string(b), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return []byte(strings.Join(lines[:keep(len(lines))], ""))
}

const failedGo = "go: example.com/foo@v1.2.3: reading https://proxy.golang.org/example.com/foo/@v/v1.2.3.mod: 404 Not Found\n"

// Each of the three outputs, broken in each way, with the other two real,
// must leave the snapshot untrusted. The quiet cilium snapshot is the one
// that would otherwise print a clean result.
func TestBrokenSnapshotFilesAreUntrusted(t *testing.T) {
	for _, base := range []string{"cilium", "cortex"} {
		real := readSnap(t, base)
		if s := parse(real); len(s.problems) != 0 {
			t.Fatalf("%s: real snapshot has problems: %v", base, s.problems)
		}
		for _, file := range []string{editFile, listFile, graphFile} {
			orig := real[file]
			muts := map[string][]byte{
				"empty":               {},
				"blank":               []byte("\n\n"),
				"garbage":             garbage(3000),
				"half":                orig[:len(orig)/2],
				"failed go":           []byte(failedGo),
				"build error":         []byte("# example.com/x\n./main.go:3:2: undefined: lib.Foo\n"),
				"first half of lines": cutLines(orig, func(n int) int { return n / 2 }),
				"one line":            cutLines(orig, func(int) int { return 1 }),
			}
			if file == listFile {
				muts["objects, all but last"] = cutObjects(t, orig, func(n int) int { return n - 1 })
				muts["objects, first only"] = cutObjects(t, orig, func(int) int { return 1 })
				muts["objects, first tenth"] = cutObjects(t, orig, func(n int) int { return n / 10 })
			}
			for name, b := range muts {
				f := files{}
				for k, v := range real {
					f[k] = v
				}
				f[file] = b
				s := parse(f)
				if len(s.problems) == 0 {
					t.Errorf("%s %s %s: no problem found", base, file, name)
				}
				if r := analyze(s); r.Trusted || len(r.Findings) != 0 {
					t.Errorf("%s %s %s: report is trusted or has findings", base, file, name)
				}
			}
		}
	}
}

func TestMixedSnapshotsAreUntrusted(t *testing.T) {
	a, b := readSnap(t, "cilium"), readSnap(t, "cortex")
	for _, file := range []string{editFile, listFile, graphFile} {
		f := files{}
		for k, v := range a {
			f[k] = v
		}
		f[file] = b[file]
		if s := parse(f); len(s.problems) == 0 {
			t.Errorf("cilium with cortex's %s: no problem found", file)
		}
	}
}

func garbage(n int) []byte {
	b := make([]byte, n)
	x := uint32(2463534242)
	for i := range b {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		b[i] = byte(x)
	}
	return b
}

func copySnap(t *testing.T, name string) string {
	t.Helper()
	dst := filepath.Join(t.TempDir(), name)
	os.MkdirAll(dst, 0o755)
	for _, n := range []string{editFile, listFile, graphFile, gomodFile, manifestFile} {
		b, err := os.ReadFile(filepath.Join(snaps, name, n))
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dst, n), b, 0o644)
	}
	return dst
}

func runCLI(args ...string) (int, string) {
	var out, errb bytes.Buffer
	code := run(args, &out, &errb)
	return code, out.String() + errb.String()
}

// A snapshot file cut at the end of a line still parses, so -load checks
// each file against the SHA-256 that -save wrote.
func TestLoadRefusesChangedFiles(t *testing.T) {
	for _, file := range []string{editFile, listFile, graphFile, gomodFile, manifestFile} {
		for _, how := range []string{"drop last line", "empty", "garbage", "delete"} {
			dir := copySnap(t, "cilium")
			p := filepath.Join(dir, file)
			b, _ := os.ReadFile(p)
			switch how {
			case "drop last line":
				os.WriteFile(p, cutLines(b, func(n int) int { return n - 1 }), 0o644)
			case "empty":
				os.WriteFile(p, nil, 0o644)
			case "garbage":
				os.WriteFile(p, garbage(500), 0o644)
			case "delete":
				os.Remove(p)
			}
			for _, args := range [][]string{{"-load", dir}, {"-fail", "-load", dir}, {"-json", "-load", dir}} {
				code, out := runCLI(args...)
				if code != exitUntrusted {
					t.Errorf("%s %s %v: exit %d, want 3\n%s", file, how, args, code, out)
				}
				if strings.Contains(out, "No replace is held back") {
					t.Errorf("%s %s: printed a clean result", file, how)
				}
			}
		}
	}
}

func findingsByKind(r report) map[string][]finding {
	m := map[string][]finding{}
	for _, f := range r.Findings {
		m[f.Kind] = append(m[f.Kind], f)
	}
	return m
}

func loadReport(t *testing.T, name string) report {
	t.Helper()
	edit, list, graph, gomod, err := load(filepath.Join(snaps, name))
	if err != nil {
		t.Fatal(err)
	}
	r := analyze(parseSnapshot(name, edit, list, graph, gomod))
	if !r.Trusted {
		t.Fatalf("%s untrusted: %v", name, r.Problems)
	}
	return r
}

// The real snapshots: cortex holds back a module that Prometheus requires,
// thanos holds back one its own require line raised, rancher has a
// +incompatible pair that can't be ranked, and cilium has only a fork.
func TestRealSnapshots(t *testing.T) {
	k := findingsByKind(loadReport(t, "cortex"))
	if hb := k[kindHeldBack]; len(hb) != 1 || hb[0].Module != "github.com/ionos-cloud/sdk-go/v6" || hb[0].Builds != "v6.0.4" || hb[0].Selected != "v6.3.5" ||
		len(hb[0].Requirers) != 1 || hb[0].Requirers[0].Module != "github.com/prometheus/prometheus@v0.309.1" || hb[0].Line != 348 {
		t.Errorf("cortex held-back: %+v", hb)
	}
	if len(k[kindUnused]) != 2 || len(k[kindExclNoop]) != 1 || len(k[kindFork]) != 5 {
		t.Errorf("cortex notes: %d unused, %d exclude, %d fork", len(k[kindUnused]), len(k[kindExclNoop]), len(k[kindFork]))
	}

	k = findingsByKind(loadReport(t, "thanos"))
	if hb := k[kindHeldBack]; len(hb) != 1 || hb[0].Module != "capnproto.org/go/capnp/v3" || len(hb[0].Requirers) != 1 || !hb[0].Requirers[0].IsMain ||
		!strings.Contains(hb[0].Message, "Only this module's own require line") {
		t.Errorf("thanos held-back: %+v", hb)
	}

	k = findingsByKind(loadReport(t, "rancher"))
	if inc := k[kindIncompat]; len(inc) != 1 || inc[0].Module != "k8s.io/client-go" || inc[0].Problem {
		t.Errorf("rancher incompatible: %+v", inc)
	}
	for _, f := range k[kindHeldBack] {
		if f.Module == "k8s.io/client-go" {
			t.Error("client-go v12.0.0+incompatible vs v0.37.3 reported as held back")
		}
	}

	r := loadReport(t, "cilium")
	for _, f := range r.Findings {
		if f.Problem {
			t.Errorf("cilium: unexpected problem %+v", f)
		}
	}
}

func TestExitCodes(t *testing.T) {
	cases := []struct {
		args []string
		want int
	}{
		{[]string{"-load", snaps + "/cortex"}, exitOK},
		{[]string{"-fail", "-load", snaps + "/cortex"}, exitFindings},
		{[]string{"-load", snaps + "/cilium"}, exitOK},
		{[]string{"-fail", "-load", snaps + "/cilium"}, exitOK},
		{[]string{"-load", snaps + "/nope"}, exitUsage},
		{[]string{"-load", snaps + "/cilium", "."}, exitUsage},
		{[]string{"-bogus"}, exitUsage},
		{[]string{"/definitely/not/here"}, exitUsage},
		{[]string{"-version"}, exitOK},
	}
	for _, c := range cases {
		if code, out := runCLI(c.args...); code != c.want {
			t.Errorf("%v: exit %d, want %d\n%s", c.args, code, c.want, out)
		}
	}
	// A directory with no go.mod can't be checked.
	if code, _ := runCLI(t.TempDir()); code != exitUntrusted {
		t.Errorf("empty dir: exit %d, want 3", code)
	}
	if code, _ := runCLI("-load", t.TempDir()); code != exitUntrusted {
		t.Errorf("empty snapshot dir: exit %d, want 3", code)
	}
}

func TestDirectiveLinesKeepAdjacentReplaceComments(t *testing.T) {
	gomod := []byte("// Pin until upstream lands the fix\n// See issue 42\nreplace a => a v1.0.0\n\n// Applies to the block\nreplace (\n\t// Temporary pin\n\tb => b v1.0.0\n\tc => c v1.0.0 // inline note\n\t// A detached note\n\n\td => d v1.0.0\n)\n")
	idx := directiveLines(gomod)
	for path, want := range map[string]string{
		"a": "Pin until upstream lands the fix\nSee issue 42", "b": "Temporary pin", "c": "", "d": "",
	} {
		if got := idx.entry("replace", path, "").comment; got != want {
			t.Errorf("%s comment = %q, want %q", path, got, want)
		}
	}
}

func TestHeldBackCommentIsReported(t *testing.T) {
	dir := filepath.Join(snaps, "cortex")
	comment := "the v6.0.5851 Prometheus depends on doesn't seem to exist anymore?"
	code, text := runCLI("-load", dir)
	if code != 0 || !strings.Contains(text, "// "+comment) {
		t.Fatalf("exit %d, expected held-back comment in text output:\n%s", code, text)
	}
	code, raw := runCLI("-json", "-load", dir)
	var reports []report
	if err := json.Unmarshal([]byte(raw), &reports); code != 0 || err != nil || len(reports) != 1 {
		t.Fatalf("exit %d, could not read JSON report: %v\n%s", code, err, raw)
	}
	for _, finding := range reports[0].Findings {
		if finding.Kind == kindHeldBack && finding.Comment == comment {
			return
		}
	}
	t.Fatal("held-back comment is missing from JSON output")
}

func TestDirectiveLines(t *testing.T) {
	gomod := []byte("module x\n\nreplace a => a v1.0.0 // pin\n\nreplace (\n\tb v1.0.0 => ../b\n\t\"c\" => d v2.0.0\n)\nexclude e v1.0.0\n")
	idx := directiveLines(gomod)
	for _, c := range []struct {
		verb, path, ver string
		want            int
	}{
		{"replace", "a", "", 3},
		{"replace", "b", "v1.0.0", 6},
		{"replace", "b", "", 0},
		{"replace", "c", "", 7},
		{"exclude", "e", "v1.0.0", 9},
	} {
		if got := idx.find(c.verb, c.path, c.ver); got != c.want {
			t.Errorf("%s %s %s: line %d, want %d", c.verb, c.path, c.ver, got, c.want)
		}
	}
}
