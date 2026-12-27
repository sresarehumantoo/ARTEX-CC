package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"unicode"
	"unicode/utf16"

	"github.com/SREsAreHumanToo/ARTEX-CC/store"
)

func cmdAssets(args []string) {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	os.Exit(runAssets(ctx, args, os.Getenv, os.Stdout, os.Stderr))
}

func assetsUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: artex-cc assets set-aside [command] [flags]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "  (none)                         List the asset logins and details the upgrade could not give to an engagement")
	fmt.Fprintln(w, "  show ID                        Print the details of an entry, and its logins with --logins")
	fmt.Fprintln(w, "  assign ID...|--all --task N    Give entries to an engagement")
	fmt.Fprintln(w, "  purge ID...|--all              Delete entries for good")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "An entry is shared when several engagements recorded the asset, former when one did")
	fmt.Fprintln(w, "and so did a deleted one, and orphaned when none that still exists did.")
}

func runAssets(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		assetsUsage(stderr)
		return 1
	}
	switch args[0] {
	case "set-aside":
	case "-h", "--help", "help":
		assetsUsage(stderr)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown assets command: %s\n", args[0])
		assetsUsage(stderr)
		return 1
	}
	args = args[1:]
	if len(args) == 0 {
		return setAsideList(ctx, nil, getenv, stdout, stderr)
	}
	switch args[0] {
	case "show":
		return setAsideShow(ctx, args[1:], getenv, stdout, stderr)
	case "assign":
		return setAsideAssign(ctx, args[1:], getenv, stdout, stderr)
	case "purge":
		return setAsidePurge(ctx, args[1:], getenv, stdout, stderr)
	case "-h", "--help", "help":
		assetsUsage(stderr)
		return 0
	}
	if strings.HasPrefix(args[0], "-") {
		return setAsideList(ctx, args, getenv, stdout, stderr)
	}
	fmt.Fprintf(stderr, "unknown assets set-aside command: %s\n", args[0])
	assetsUsage(stderr)
	return 1
}

func openSetAside(ctx context.Context, dsn string, getenv func(string) string) (*store.Store, error) {
	keys, err := store.LoadCredentialKeys(getenv)
	if err != nil {
		return nil, err
	}
	if dsn == "" {
		dsn = getenv("ARTEX_PG")
	}
	if dsn == "" {
		return nil, errors.New("--pg or ARTEX_PG is required")
	}
	s, err := store.OpenExisting(ctx, dsn)
	if errors.Is(err, store.ErrSchemaMismatch) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("failed to open store: %w", err)
	}
	s.SetCredentialKeys(keys)
	return s, nil
}

func entryIDs(args []string) ([]int64, error) {
	var ids []int64
	for _, a := range args {
		id, err := strconv.ParseInt(a, 10, 64)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("not the id of an entry: %q", a)
		}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}

// printable keeps text a target or client chose from controlling the terminal.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return ' '
	}, s)
}

// escaped is JSON with every character that printable would replace written as
// an escape, so that a login stays exact.
func escaped(encoded string) string {
	var b strings.Builder
	for _, r := range encoded {
		switch hi, lo := utf16.EncodeRune(r); {
		case unicode.IsPrint(r) || r == '\n':
			b.WriteRune(r)
		case r > 0xffff:
			fmt.Fprintf(&b, `\u%04x\u%04x`, hi, lo)
		default:
			fmt.Fprintf(&b, `\u%04x`, r)
		}
	}
	return b.String()
}

func joinIDs(ids []int64) string {
	if len(ids) == 0 {
		return "-"
	}
	var out []string
	for _, id := range ids {
		out = append(out, strconv.FormatInt(id, 10))
	}
	return strings.Join(out, ", ")
}

func tally(entries []store.SetAsideEntry) string {
	logins := 0
	for _, e := range entries {
		logins += e.Logins
	}
	count := func(n int, one, many string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %s", n, many)
	}
	return count(len(entries), "entry", "entries") + " with " + count(logins, "login", "logins")
}

// printSetAside prints the entries, then the goals of the engagements they can
// belong to.
func printSetAside(w io.Writer, s *store.Store, entries []store.SetAsideEntry) error {
	var taskIDs []int64
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tREASON\tLOGINS\tENGAGEMENTS\tASSET")
	for _, e := range entries {
		fmt.Fprintf(tw, "%d\t%s\t%d\t%s\t%s\n", e.ID, e.Reason, e.Logins, joinIDs(e.TaskIDs), printable(e.Asset))
		taskIDs = append(taskIDs, e.TaskIDs...)
	}
	tw.Flush()
	fmt.Fprintln(w)
	slices.Sort(taskIDs)
	taskIDs = slices.Compact(taskIDs)
	if len(taskIDs) == 0 {
		return nil
	}
	fmt.Fprintln(tw, "ENGAGEMENT\tGOAL")
	for _, id := range taskIDs {
		t, err := s.GetTask(id)
		if err != nil {
			return err
		}
		if t != nil {
			fmt.Fprintf(tw, "%d\t%s\n", id, printable(t.Goal))
		}
	}
	tw.Flush()
	fmt.Fprintln(w)
	return nil
}

func setAsideList(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("assets set-aside", flag.ContinueOnError)
	pg := pgDSN(fs)
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "unexpected argument: %s\n", fs.Arg(0))
		return 2
	}
	s, err := openSetAside(ctx, *pg, getenv)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer s.Close()
	entries, err := s.ListSetAside(ctx)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if len(entries) == 0 {
		fmt.Fprintln(stdout, "Nothing is set aside.")
		return 0
	}
	if err := printSetAside(stdout, s, entries); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, tally(entries))
	return 0
}

func setAsideShow(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("assets set-aside show", flag.ContinueOnError)
	pg := pgDSN(fs)
	showLogins := fs.Bool("logins", false, "print the logins, decrypted with ARTEX_CREDENTIAL_KEY, and not only their number")
	pos, code, ok := parseInterspersed(fs, args, stderr)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		fmt.Fprintln(stderr, "usage: artex-cc assets set-aside show ID [--logins] [--pg DSN]")
		return 2
	}
	ids, err := entryIDs(pos)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	s, err := openSetAside(ctx, *pg, getenv)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer s.Close()
	e, err := s.GetSetAside(ctx, ids[0])
	if err != nil {
		fmt.Fprintf(stderr, "entry %d: %v\n", ids[0], err)
		return 1
	}
	if err := printSetAside(stdout, s, []store.SetAsideEntry{e}); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	// 0.15 and earlier recorded assets without an engagement under 0.
	if gone := slices.DeleteFunc(e.GoneTaskIDs, func(id int64) bool { return id == 0 }); len(gone) > 0 {
		fmt.Fprintf(stdout, "Deleted engagements that recorded it: %s\n\n", joinIDs(gone))
	}
	var details bytes.Buffer
	if err := json.Indent(&details, []byte(printable(string(e.Details))), "", "  "); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, details.String())
	if !*showLogins {
		return 0
	}
	logins, err := s.OpenSetAsideLogins(e)
	if err != nil {
		fmt.Fprintf(stderr, "entry %d: %v\n", e.ID, err)
		return 1
	}
	fmt.Fprintln(stdout, "\nLogins:")
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false) // a password has to be readable as it is
	for _, l := range logins {
		dec := json.NewDecoder(strings.NewReader(l))
		dec.UseNumber()
		var v any
		if err := errors.Join(dec.Decode(&v), enc.Encode(v)); err != nil {
			fmt.Fprintf(stderr, "entry %d: a login is not JSON\n", e.ID)
			return 1
		}
	}
	fmt.Fprint(stdout, escaped(out.String()))
	return 0
}

func setAsideAssign(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("assets set-aside assign", flag.ContinueOnError)
	taskID := fs.Int64("task", 0, "id of the engagement to give the entries to (required)")
	all := fs.Bool("all", false, "assign every entry that lists the engagement, shared ones included, whose logins can be another engagement's")
	dryRun := fs.Bool("dry-run", false, "check and count without changing anything")
	pg := pgDSN(fs)
	pos, code, ok := parseInterspersed(fs, args, stderr)
	if !ok {
		return code
	}
	if *taskID <= 0 || *all == (len(pos) > 0) {
		fmt.Fprintln(stderr, "usage: artex-cc assets set-aside assign ID...|--all --task N [--dry-run] [--pg DSN]")
		return 2
	}
	ids, err := entryIDs(pos)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	s, err := openSetAside(ctx, *pg, getenv)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer s.Close()
	engagement := func() error {
		t, err := s.GetTask(*taskID)
		if err == nil && t == nil {
			err = fmt.Errorf("engagement %d does not exist", *taskID)
		}
		return errors.Join(err, ctx.Err())
	}
	if err := engagement(); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	var unnamed []store.SetAsideEntry
	if *all {
		entries, err := s.ListSetAside(ctx)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		for _, e := range entries {
			if slices.Contains(e.TaskIDs, *taskID) {
				ids = append(ids, e.ID)
			} else if len(e.TaskIDs) == 0 {
				unnamed = append(unnamed, e)
			}
		}
	}

	var assigned, kept []store.SetAsideEntry
	var others []int64
	failed := 0
	var stopped error
	for _, id := range ids {
		e, err := s.AssignSetAside(ctx, id, *taskID, *dryRun)
		if err != nil {
			if stopped = engagement(); stopped != nil {
				break
			}
			fmt.Fprintf(stderr, "entry %d: %v\n", id, err)
			failed++
			continue
		}
		assigned = append(assigned, e)
		if len(e.TaskIDs) > 0 {
			kept = append(kept, e)
			others = append(others, e.TaskIDs...)
		}
	}

	stay := "stay"
	if *dryRun {
		stay = "would stay"
		fmt.Fprintf(stdout, "Dry run: nothing was changed. %s to assign to engagement %d.\n", tally(assigned), *taskID)
	} else {
		fmt.Fprintf(stdout, "Assigned %s to engagement %d.\n", tally(assigned), *taskID)
	}
	if len(kept) > 0 {
		slices.Sort(others)
		fmt.Fprintf(stdout, "Of these, %s %s set aside for the other engagements that recorded the asset (%s). "+
			"Nothing says which of them recorded a login, so engagement %d can get theirs. Assign the entries to them too, or purge them.\n",
			tally(kept), stay, joinIDs(slices.Compact(others)), *taskID)
	}
	if len(unnamed) > 0 {
		fmt.Fprintf(stdout, "Left out: %s that no engagement is named for. If they are engagement %d's, assign them by id.\n", tally(unnamed), *taskID)
	}
	if stopped != nil {
		fmt.Fprintf(stderr, "stopped before the last entry: %v\nNothing is lost: the entries not assigned are still set aside.\n", stopped)
		return 1
	}
	if failed > 0 {
		fmt.Fprintf(stderr, "%d not assigned. What is still set aside stays as it was.\n", failed)
		return 1
	}
	return 0
}

func setAsidePurge(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("assets set-aside purge", flag.ContinueOnError)
	all := fs.Bool("all", false, "delete every entry")
	dryRun := fs.Bool("dry-run", false, "print what would be deleted without deleting it")
	pg := pgDSN(fs)
	pos, code, ok := parseInterspersed(fs, args, stderr)
	if !ok {
		return code
	}
	if *all == (len(pos) > 0) {
		fmt.Fprintln(stderr, "usage: artex-cc assets set-aside purge ID...|--all [--dry-run] [--pg DSN]")
		return 2
	}
	ids, err := entryIDs(pos)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	s, err := openSetAside(ctx, *pg, getenv)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer s.Close()
	purged, err := s.PurgeSetAside(ctx, ids, *dryRun)
	if err != nil {
		fmt.Fprintf(stderr, "nothing was deleted: %v\n", err)
		return 1
	}
	if len(purged) == 0 {
		fmt.Fprintln(stdout, "Nothing is set aside.")
		return 0
	}
	// They are gone, so say so even if the goals cannot be read.
	err = printSetAside(stdout, s, purged)
	if *dryRun {
		fmt.Fprintf(stdout, "Dry run: nothing was deleted. %s to delete.\n", tally(purged))
	} else {
		fmt.Fprintf(stdout, "Deleted %s.\n", tally(purged))
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
