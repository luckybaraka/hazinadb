package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runShell(t *testing.T, interactive bool, input string, args ...string) (out, errOut string, err error) {
	t.Helper()
	var o, e strings.Builder
	err = run(args, strings.NewReader(input), &o, &e, interactive)
	return o.String(), e.String(), err
}

func TestScriptThenCommandThenCheck(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	script := "create table t (id int primary key,\n  note text);\ninsert into t values (1, 'a;\nb'), (2, 'c');\nselect id from t"
	out, _, err := runShell(t, false, script, path)
	if err != nil || out != "2 rows changed\nid\n1\n2\n" {
		t.Fatalf("script printed %q, %v", out, err)
	}
	out, _, err = runShell(t, false, "", "-c", "select * from t where id = 1", path)
	if err != nil || out != "id  note\n1   a;\uFFFDb\n" {
		t.Fatalf("command printed %q, %v", out, err)
	}
	out, _, err = runShell(t, false, "", "-check", path)
	if err != nil || !strings.HasPrefix(out, "ok: ") {
		t.Fatalf("check printed %q, %v", out, err)
	}
}

func TestScriptStopsAtFirstError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	_, _, err := runShell(t, false, "select * from missing;\ncreate table t (id int primary key);", path)
	if err == nil {
		t.Fatal("the error was not returned")
	}
	if _, _, err := runShell(t, false, "", "-c", "select * from t", path); err == nil {
		t.Fatal("the script continued after an error")
	}
}

func TestInteractiveShellContinuesAfterError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	out, errOut, err := runShell(t, true, "bogus;\nbegin;\nrollback;\nexit\n", path)
	if err != nil || !strings.Contains(errOut, "syntax error") {
		t.Fatalf("got %q, %v", errOut, err)
	}
	if want := "hazinadb> hazinadb> hazinadb*> hazinadb> "; out != want {
		t.Fatalf("prompts are %q, want %q", out, want)
	}
}

func TestCheckDoesNotCreateFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.db")
	if _, _, err := runShell(t, false, "", "-check", path); !os.IsNotExist(err) {
		t.Fatalf("got %v, want a not-exist error", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("check created the file")
	}
}
