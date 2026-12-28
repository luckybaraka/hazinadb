// Command hazinadb is a shell for HazinaDB files.
//
//	hazinadb app.db                  open an interactive shell
//	hazinadb app.db < script.sql     run a script
//	hazinadb -c "SELECT ..." app.db  run one query text
//	hazinadb -check app.db           verify the file
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"unicode"

	"github.com/luckybaraka/hazinadb"
)

func main() {
	info, err := os.Stdin.Stat()
	interactive := err == nil && info.Mode()&os.ModeCharDevice != 0
	if err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, interactive); err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			printError(os.Stderr, err)
		}
		os.Exit(1)
	}
}

func run(args []string, in io.Reader, out, errOut io.Writer, interactive bool) (err error) {
	flags := flag.NewFlagSet("hazinadb", flag.ContinueOnError)
	flags.SetOutput(errOut)
	command := flags.String("c", "", "run this SQL and exit")
	check := flags.Bool("check", false, "verify the file and exit")
	flags.Usage = func() {
		fmt.Fprintln(errOut, "usage: hazinadb [-c SQL | -check] FILE")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		flags.Usage()
		return errors.New("expected one database file")
	}
	path := flags.Arg(0)
	if *check {
		// Opening creates missing files, which would hide a mistyped name.
		if _, err := os.Stat(path); err != nil {
			return err
		}
	}
	db, err := hazinadb.Open(path, nil)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	if *check {
		return printCheck(db, out)
	}

	s := db.Session()
	defer s.Close()
	show := func(r *hazinadb.Result) error { return printResult(out, r) }
	if *command != "" {
		interactive = false
		err = s.Run(*command, show)
	} else {
		err = shell(s, in, out, errOut, interactive, show)
	}
	if err == nil && !interactive && s.InTx() {
		return errors.New("the script ended without COMMIT, its transaction was rolled back")
	}
	return err
}

// shell runs statements as soon as a line completes them. In a script the first
// error ends the run. In an interactive shell it is printed.
func shell(s *hazinadb.Session, in io.Reader, out, errOut io.Writer, interactive bool, show func(*hazinadb.Result) error) error {
	// Lines are read with their original endings, which may be part of quoted
	// text that is stored.
	lines := bufio.NewReader(in)
	var pending strings.Builder
	for {
		if interactive {
			fmt.Fprint(out, prompt(s, pending.Len() > 0))
		}
		line, readErr := lines.ReadString('\n')
		if readErr != nil && readErr != io.EOF {
			// The last statement may be cut off, so it must not run.
			return readErr
		}
		if interactive && pending.Len() == 0 {
			switch strings.TrimSpace(line) {
			case "exit", "quit", ".exit", ".quit":
				return nil
			}
		}
		pending.WriteString(line)
		if readErr == io.EOF {
			break
		}
		if !strings.Contains(line, ";") || !hazinadb.Complete(pending.String()) {
			continue
		}
		err := s.Run(pending.String(), show)
		pending.Reset()
		if err != nil {
			if !interactive {
				return err
			}
			printError(errOut, err)
		}
	}
	if interactive {
		// Leaving with Ctrl-D abandons an unfinished statement.
		fmt.Fprintln(out)
		return nil
	}
	return s.Run(pending.String(), show)
}

func prompt(s *hazinadb.Session, continued bool) string {
	switch {
	case continued:
		return "     ...> "
	case s.InTx():
		return "hazinadb*> "
	}
	return "hazinadb> "
}

func printResult(out io.Writer, r *hazinadb.Result) error {
	if r.Columns == nil {
		if r.RowsAffected > 0 {
			fmt.Fprintf(out, "%d rows changed\n", r.RowsAffected)
		}
		return nil
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	line := make([]string, len(r.Columns))
	for i, c := range r.Columns {
		line[i] = printable(c)
	}
	fmt.Fprintln(w, strings.Join(line, "\t"))
	for _, row := range r.Rows {
		for i, v := range row {
			line[i] = printable(fmt.Sprint(v))
		}
		fmt.Fprintln(w, strings.Join(line, "\t"))
	}
	return w.Flush()
}

// printError prints an error, which may quote stored text. Joined errors are
// separated by newlines, so those are kept.
func printError(out io.Writer, err error) {
	for line := range strings.SplitSeq(err.Error(), "\n") {
		fmt.Fprintln(out, "error:", printable(line))
	}
}

// printable replaces control characters, so that stored text cannot break the
// table or send escape sequences to the terminal.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return '\uFFFD'
	}, s)
}

func printCheck(db *hazinadb.DB, out io.Writer) error {
	st, err := db.Check()
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "ok: %d pages (%d meta, %d tree, %d free list, %d free)\n",
		st.Total, st.Meta, st.Tree, st.FreeList, st.Free)
	return nil
}
