package main

import (
	"errors"
	"io"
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

// brokenReader returns its text and then an error instead of the end of input.
type brokenReader struct{ io.Reader }

func (r brokenReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err == io.EOF {
		err = errors.New("connection lost")
	}
	return n, err
}

func TestUnfinishedStatementsDoNotRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	const setup = "create table t (id int primary key); insert into t values (1);"
	if _, _, err := runShell(t, false, setup, path); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := run([]string{path}, brokenReader{strings.NewReader("delete from t\n")}, &out, &out, false); err == nil {
		t.Error("the read error was not returned")
	}
	if _, _, err := runShell(t, true, "delete from t\n", path); err != nil {
		t.Error(err)
	}
	if _, _, err := runShell(t, false, "begin; delete from t;", path); err == nil {
		t.Error("a script that ends inside a transaction reported success")
	}
	got, _, err := runShell(t, false, "", "-c", "select id from t", path)
	if err != nil || got != "id\n1\n" {
		t.Fatalf("table contains %q, %v; want the original row", got, err)
	}
}

func TestShellKeepsQuotedTextAndIgnoresComments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	script := "create table t (\n  id int primary key, -- the id;\n  note text);\ninsert into t values (1, 'x\r\ny');\n"
	if _, _, err := runShell(t, false, script, path); err != nil {
		t.Fatal(err)
	}
	got, _, err := runShell(t, false, "", "-c", "select id from t where note = 'x\r\ny'", path)
	if err != nil || got != "id\n1\n" {
		t.Fatalf("got %q, %v; the line ending inside quotes was changed", got, err)
	}
}

func TestErrorsDoNotReachTheTerminalRaw(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	script := "create table t (k text primary key); insert into t values ('\x1b]0;x\x07'); insert into t values ('\x1b]0;x\x07');\n"
	_, errOut, err := runShell(t, true, script, path)
	if err != nil || !strings.Contains(errOut, "duplicate primary key") || strings.ContainsAny(errOut, "\x1b\x07") {
		t.Fatalf("printed %q, %v; want the error without control characters", errOut, err)
	}
}
