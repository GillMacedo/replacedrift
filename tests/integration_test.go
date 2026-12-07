// Package tests builds replacedrift, serves the made-up modules in
// examples/modules through a file-based module proxy, and checks what
// replacedrift says against what the go command really builds and runs.
// Nothing here uses the network.
package tests

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var (
	bin      string // the replacedrift binary
	examples string // absolute path of examples/
	goEnv    []string
)

func TestMain(m *testing.M) {
	code, err := setup(m)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(code)
}

func setup(m *testing.M) (int, error) {
	tmp, err := os.MkdirTemp("", "replacedrift-it")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(tmp)
	examples, _ = filepath.Abs("../examples")
	bin = filepath.Join(tmp, "replacedrift")
	cmd := exec.Command("go", "build", "-o", bin, "./plugin/scripts")
	cmd.Dir = ".."
	if out, err := cmd.CombinedOutput(); err != nil {
		return 0, fmt.Errorf("build: %v\n%s", err, out)
	}
	proxy := filepath.Join(tmp, "proxy")
	if err := buildProxy(filepath.Join(examples, "modules"), proxy); err != nil {
		return 0, err
	}
	cache := filepath.Join(tmp, "modcache")
	for _, kv := range os.Environ() {
		switch strings.SplitN(kv, "=", 2)[0] {
		case "GOPROXY", "GOMODCACHE", "GOFLAGS", "GOSUMDB", "GONOSUMDB", "GOPRIVATE", "GOWORK", "GOTOOLCHAIN":
			continue
		}
		goEnv = append(goEnv, kv)
	}
	goEnv = append(goEnv, "GOPROXY=file://"+filepath.ToSlash(proxy), "GOMODCACHE="+cache, "GOSUMDB=off", "GOTOOLCHAIN=local")
	code := m.Run()
	// The module cache is read-only on disk, so make it writable to delete.
	filepath.WalkDir(cache, func(p string, d fs.DirEntry, err error) error {
		if err == nil {
			os.Chmod(p, 0o755)
		}
		return nil
	})
	return code, nil
}

// buildProxy writes a GOPROXY directory for each examples/modules/PATH@VERSION.
func buildProxy(src, proxy string) error {
	var dirs []string
	filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && strings.Contains(d.Name(), "@") {
			dirs = append(dirs, p)
			return filepath.SkipDir
		}
		return err
	})
	if len(dirs) == 0 {
		return fmt.Errorf("no modules in %s", src)
	}
	lists := map[string][]string{}
	for _, dir := range dirs {
		rel, _ := filepath.Rel(src, dir)
		path, ver, _ := strings.Cut(filepath.ToSlash(rel), "@")
		at := filepath.Join(proxy, filepath.FromSlash(path), "@v")
		if err := os.MkdirAll(at, 0o755); err != nil {
			return err
		}
		mod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err != nil {
			return err
		}
		os.WriteFile(filepath.Join(at, ver+".mod"), mod, 0o644)
		os.WriteFile(filepath.Join(at, ver+".info"), []byte(`{"Version":"`+ver+`","Time":"2026-01-01T00:00:00Z"}`), 0o644)
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			r, _ := filepath.Rel(dir, p)
			w, err := zw.Create(path + "@" + ver + "/" + filepath.ToSlash(r))
			if err != nil {
				return err
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			_, err = w.Write(b)
			return err
		})
		if err != nil {
			return err
		}
		zw.Close()
		os.WriteFile(filepath.Join(at, ver+".zip"), buf.Bytes(), 0o644)
		lists[at] = append(lists[at], ver)
	}
	for at, vers := range lists {
		os.WriteFile(filepath.Join(at, "list"), []byte(strings.Join(vers, "\n")+"\n"), 0o644)
	}
	return nil
}

// copyModule copies an example module to a temp dir, so tests can break
// it without touching the repo.
func copyModule(t *testing.T, name string) string {
	t.Helper()
	dst := filepath.Join(t.TempDir(), name)
	src := filepath.Join(examples, name)
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		r, _ := filepath.Rel(src, p)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, r), 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, r), b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

type finding struct {
	Kind      string
	Problem   bool
	Module    string
	Selected  string
	Builds    string
	Dir       string
	Requirers []struct{ Module, Wants string }
}

type report struct {
	Module   string
	Trusted  bool
	Problems []string
	Findings []finding
}

func drift(t *testing.T, args ...string) ([]report, int, string) {
	t.Helper()
	cmd := exec.Command(bin, append([]string{"-json"}, args...)...)
	cmd.Env = goEnv
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	var reps []report
	if out.Len() > 0 {
		if err := json.Unmarshal(out.Bytes(), &reps); err != nil {
			t.Fatalf("bad JSON: %v\n%s", err, out.String())
		}
	}
	return reps, code, errb.String()
}

// exitOf runs replacedrift in text mode and returns the exit code.
func exitOf(t *testing.T, args ...string) (int, string) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = goEnv
	out, err := cmd.CombinedOutput()
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), string(out)
	} else if err != nil {
		t.Fatal(err)
	}
	return 0, string(out)
}

func goRun(t *testing.T, dir string) string {
	t.Helper()
	cmd := exec.Command("go", "run", ".")
	cmd.Dir = dir
	cmd.Env = append(goEnv, "GOFLAGS=-mod=readonly")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go run in %s: %v\n%s", dir, err, out)
	}
	return string(out)
}

func byKind(r report) map[string]finding {
	m := map[string]finding{}
	for _, f := range r.Findings {
		m[f.Kind] = f
	}
	return m
}

func TestShopHeldBackMatchesWhatRuns(t *testing.T) {
	dir := copyModule(t, "shop")
	reps, code, stderr := drift(t, dir)
	if code != 0 || len(reps) != 1 || !reps[0].Trusted {
		t.Fatalf("exit %d, %+v, %s", code, reps, stderr)
	}
	k := byKind(reps[0])
	hb, ok := k["held-back"]
	if !ok || hb.Module != "example.com/lib" || hb.Selected != "v1.5.0" || hb.Builds != "v1.2.0" || !hb.Problem {
		t.Fatalf("held-back: %+v", hb)
	}
	var who []string
	for _, q := range hb.Requirers {
		who = append(who, q.Module+" "+q.Wants)
	}
	if strings.Join(who, ";") != "example.com/shop (this module's go.mod) v1.5.0;example.com/b@v1.0.0 v1.5.0" {
		t.Errorf("requirers: %v", who)
	}
	if f := k["not-applied"]; f.Module != "example.com/b" || f.Selected != "v1.0.0" || !f.Problem {
		t.Errorf("not-applied: %+v", f)
	}
	if f := k["unused"]; f.Module != "example.com/gone" || f.Problem {
		t.Errorf("unused: %+v", f)
	}
	// Ground truth: the program really runs the old lib and gets the
	// rounding bug that b's go.mod asked to avoid.
	out := goRun(t, dir)
	if !strings.Contains(out, "lib "+hb.Builds+",") || !strings.Contains(out, "84 cents") {
		t.Errorf("go run printed %q, replacedrift said the build uses %s", out, hb.Builds)
	}
	if c, _ := exitOf(t, "-fail", dir); c != 1 {
		t.Errorf("-fail exit %d, want 1", c)
	}
}

func TestShopFixedStaysQuiet(t *testing.T) {
	dir := copyModule(t, "shop-fixed")
	reps, code, stderr := drift(t, "-fail", dir)
	if code != 0 || len(reps) != 1 || !reps[0].Trusted || len(reps[0].Findings) != 0 {
		t.Fatalf("exit %d, %+v, %s", code, reps, stderr)
	}
	if out := goRun(t, dir); !strings.Contains(out, "lib v1.5.0,") || !strings.Contains(out, "86 cents") {
		t.Errorf("go run printed %q", out)
	}
	_, text := exitOf(t, dir)
	if !strings.Contains(text, "0 replaces, 0 excludes. Nothing to check.") {
		t.Errorf("text: %s", text)
	}
}

func TestLocalReplacementIncludesItsReportedDirectory(t *testing.T) {
	dir := copyModule(t, "shop")
	local := filepath.Join(dir, "local-lib")
	if err := os.Mkdir(local, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(local, "go.mod"), []byte("module example.com/lib\n\ngo 1.20\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "mod", "edit", "-replace=example.com/lib=./local-lib")
	cmd.Dir = dir
	cmd.Env = goEnv
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go mod edit: %v\n%s", err, out)
	}
	reports, code, stderr := drift(t, dir)
	if code != 0 || len(reports) != 1 || !reports[0].Trusted {
		t.Fatalf("exit %d, %+v, %s", code, reports, stderr)
	}
	finding := byKind(reports[0])["local"]
	if filepath.Clean(finding.Dir) != local {
		t.Errorf("local Dir = %q, want %q", finding.Dir, local)
	}
}

func TestShopSnapshotRoundTrip(t *testing.T) {
	dir := copyModule(t, "shop")
	snap := filepath.Join(t.TempDir(), "snap")
	fresh, code, _ := drift(t, "-save", snap, dir)
	if code != 0 {
		t.Fatalf("save exit %d", code)
	}
	loaded, code, _ := drift(t, "-load", snap)
	if code != 0 {
		t.Fatalf("load exit %d", code)
	}
	a, _ := json.Marshal(fresh[0].Findings)
	b, _ := json.Marshal(loaded[0].Findings)
	if !bytes.Equal(a, b) {
		t.Errorf("findings differ:\nfresh  %s\nloaded %s", a, b)
	}
}

// Every broken go.mod, and a missing go.sum, must exit 3 with and without
// -fail, and never print a result.
func TestBrokenModuleIsUntrusted(t *testing.T) {
	good, _ := os.ReadFile(filepath.Join(examples, "shop", "go.mod"))
	cases := map[string]func(dir string){
		"empty go.mod":   func(d string) { os.WriteFile(filepath.Join(d, "go.mod"), nil, 0o644) },
		"blank go.mod":   func(d string) { os.WriteFile(filepath.Join(d, "go.mod"), []byte("\n\n"), 0o644) },
		"garbage go.mod": func(d string) { os.WriteFile(filepath.Join(d, "go.mod"), garbage(2000), 0o644) },
		"go.mod cut":     func(d string) { os.WriteFile(filepath.Join(d, "go.mod"), good[:len(good)/2], 0o644) },
		"build error text": func(d string) {
			os.WriteFile(filepath.Join(d, "go.mod"), []byte("# example.com/shop\n./main.go:7:2: undefined: lib.Foo\n"), 0o644)
		},
		"no go.sum": func(d string) { os.Remove(filepath.Join(d, "go.sum")) },
		"no go.mod": func(d string) { os.Remove(filepath.Join(d, "go.mod")) },
		"unknown module": func(d string) {
			os.WriteFile(filepath.Join(d, "go.mod"), append(good, []byte("\nrequire example.com/missing v1.0.0\n")...), 0o644)
		},
	}
	for name, breakIt := range cases {
		t.Run(name, func(t *testing.T) {
			dir := copyModule(t, "shop")
			breakIt(dir)
			for _, args := range [][]string{{dir}, {"-fail", dir}, {"-json", dir}} {
				code, out := exitOf(t, args...)
				if code != 3 {
					t.Errorf("%v: exit %d, want 3\n%s", args, code, out)
				}
				if strings.Contains(out, "No replace is held back") || strings.Contains(out, "Nothing to check") {
					t.Errorf("%v printed a result for broken input:\n%s", args, out)
				}
			}
		})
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

func TestRecursiveFindsEveryModule(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"shop", "shop-fixed"} {
		src := copyModule(t, name)
		os.Rename(src, filepath.Join(root, name))
	}
	// vendor and testdata are skipped, as the go command skips them.
	os.MkdirAll(filepath.Join(root, "shop", "testdata", "x"), 0o755)
	os.WriteFile(filepath.Join(root, "shop", "testdata", "x", "go.mod"), []byte("garbage"), 0o644)
	reps, code, stderr := drift(t, "-r", "-fail", root)
	if code != 1 || len(reps) != 2 {
		t.Fatalf("exit %d, %d reports, %s", code, len(reps), stderr)
	}
	// One broken module makes the whole run untrusted.
	os.WriteFile(filepath.Join(root, "shop-fixed", "go.mod"), nil, 0o644)
	if c, _ := exitOf(t, "-r", root); c != 3 {
		t.Errorf("exit %d with one broken module, want 3", c)
	}
	if c, _ := exitOf(t, "-r", t.TempDir()); c != 3 {
		t.Errorf("exit %d with no modules, want 3", c)
	}
}
