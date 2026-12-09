package api

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/google/uuid"
	"golang.org/x/net/publicsuffix"
)

// Workspace is where a Bash command runs: relative paths resolve against
// Cwd, and the gate reads scripts only below Root. The zero value resolves
// against the server's own directory and reads no scripts. With Drop, the
// gate opens, stats and lists files only as the conversation's executor, UID
// and GID, and does none of these when it has no executor ids. Proxies are
// the host:port addresses of the recording proxy and the SOCKS5 listener,
// which a command may name without them counting as targets.
type Workspace struct {
	Root     string
	Cwd      string
	Drop     bool
	UID, GID int
	Proxies  []string
}

// commandWorkspace is conversation id's workspace, with cwd, the directory
// the hook reports the command runs in, when it is inside it.
func (r *Runner) commandWorkspace(id, cwd string) Workspace {
	ws := Workspace{Drop: r.shell.Drop, Proxies: r.proxy.Listeners}
	if u, err := uuid.Parse(id); err != nil || u.String() != id {
		return ws
	}
	if ws.Drop {
		ws.UID, ws.GID = r.execIDsOf(id)
	}
	root, err := filepath.EvalSymlinks(filepath.Join(r.dataDir, chatWorkspacesDir, id))
	if err != nil {
		return ws
	}
	ws.Root, ws.Cwd = root, root
	if cwd != "" {
		if c, err := filepath.EvalSymlinks(cwd); err == nil && within(c, root) {
			ws.Cwd = c
		}
	}
	return ws
}

func (ws Workspace) path(p string) string {
	if filepath.IsAbs(p) || ws.Cwd == "" {
		return p
	}
	return filepath.Join(ws.Cwd, p)
}

func within(p, root string) bool {
	return p == root || strings.HasPrefix(p, root+string(filepath.Separator))
}

// segment is a simple command: its words, with brace lists and sequences
// expanded; feed, the index of the segment a pipe feeds it the output of,
// -1 for none or pipeGroup for a group's, such as (a; b) | c; subst, set
// when one of its words held a command or process substitution, whose text
// the words leave out; and limited, set when the brace expansions of its
// command line went past maxBraceWords or maxBraceText, or a word with one
// held a quoted brace or comma, which the gate does not tell apart; and
// raw, the text of each of its words as written, quotes and expansions
// included, one per word before brace expansion and one for each word that
// is only a substitution, which words leave out.
type segment struct {
	words   []string
	feed    int
	subst   bool
	limited bool
	raw     []string
}

const pipeGroup = -2

// shellSegments is the words of the simple commands of shellPipeline(cmd).
func shellSegments(cmd string) [][]string {
	var out [][]string
	for _, seg := range shellPipeline(cmd) {
		out = append(out, seg.words)
	}
	return out
}

// shellPipeline splits cmd into its simple commands. It understands quotes,
// $'...' escapes, backslashes, comments, unquoted brace expansion and the
// separators ; & | ( ) and newlines, which is enough to find each command's name and
// arguments and what a pipe feeds it; it expands nothing else. A $( or `
// command substitution, or a <( or >( process substitution, is a segment
// of its own, and the command it sits in goes on after it.
func shellPipeline(cmd string) []segment {
	var segs []segment
	var words, raws []string
	i, start := 0, -1
	cur := &strings.Builder{}
	inWord, brace, litBrace := false, false, false
	// subOnly marks a word that so far is only substitutions, which expand
	// to words the reader does not know rather than to an empty one.
	subOnly := false
	litVars := 0
	feed, subst, limited := -1, false, false
	braced := 0
	// open holds the double quotes, substitutions and subshells in a
	// substitution still open, innermost last: " for a quote, $ for $(, `
	// for a backtick and ( for a subshell. outer holds the command each
	// open substitution sits in.
	var open []byte
	type frame struct {
		words, raws             []string
		start                   int
		cur                     *strings.Builder
		inWord, brace, litBrace bool
		subOnly                 bool
		litVars                 int
		feed                    int
		subst                   bool
		limited                 bool
	}
	var outer []frame
	inner := func() byte {
		if len(open) == 0 {
			return 0
		}
		return open[len(open)-1]
	}
	// lit notes a quoted brace or comma in the last len(t) bytes of the
	// word, past those of a ${...} parameter, which braceSplit skips too.
	lit := func(t string) {
		w := cur.String()
		for k := len(w) - len(t); k < len(w); k++ {
			switch {
			case w[k] == '{' && k > 0 && w[k-1] == '$':
				litVars++
			case w[k] == '}' && litVars > 0:
				litVars--
			case w[k] == '{' || w[k] == '}' || w[k] == ',' && litVars == 0:
				litBrace = true
			}
		}
	}
	// begin notes where the word at cmd[i] starts, if none has.
	begin := func() {
		if start < 0 {
			start = i
		}
	}
	endWord := func() {
		if start >= 0 {
			raws = append(raws, cmd[start:i])
			start = -1
		}
		if !inWord {
			return
		}
		switch {
		case subOnly && cur.Len() == 0:
		case brace:
			ws, ok := braceExpand(cur.String(), maxBraceWords-braced)
			braced += len(ws)
			words = append(words, ws...)
			limited = limited || !ok || litBrace
		default:
			words = append(words, cur.String())
		}
		cur.Reset()
		inWord, brace, litBrace, subOnly, litVars = false, false, false, false, 0
	}
	endSeg := func() {
		endWord()
		if len(words) > 0 {
			segs = append(segs, segment{words: words, feed: feed, subst: subst, limited: limited, raw: raws})
			words, feed, subst, limited = nil, -1, false, false
		}
		raws = nil
	}
	openSub := func(c byte) {
		outer = append(outer, frame{words, raws, start, cur, inWord, brace, litBrace, subOnly, litVars, feed, subst, limited})
		words, raws, start, inWord, brace, litBrace, subOnly, litVars = nil, nil, -1, false, false, false, false, 0
		feed, subst, limited = -1, false, false
		cur = &strings.Builder{}
		open = append(open, c)
	}
	closeSub := func() {
		endSeg()
		f := outer[len(outer)-1]
		outer = outer[:len(outer)-1]
		open = open[:len(open)-1]
		// The substitution is part of the word it sits in, or starts one.
		words, raws, start, inWord, brace, litBrace, litVars = f.words, f.raws, f.start, true, f.brace, f.litBrace, f.litVars
		subOnly = f.subOnly || !f.inWord
		feed, subst, limited = f.feed, true, f.limited
		cur = f.cur
	}
	for ; i < len(cmd); i++ {
		c := cmd[i]
		if inner() == '"' {
			switch {
			case c == '"':
				open = open[:len(open)-1]
				inWord = true
			case c == '\\' && i+1 < len(cmd) && strings.IndexByte("$`\"\\\n", cmd[i+1]) >= 0:
				i++
				if cmd[i] != '\n' {
					cur.WriteByte(cmd[i])
					inWord = true
				}
			case c == '$' && i+1 < len(cmd) && cmd[i+1] == '(':
				openSub('$')
				i++
			case c == '`':
				openSub('`')
			default:
				cur.WriteByte(c)
				lit(cmd[i : i+1])
				inWord = true
			}
			continue
		}
		switch {
		case c == '\'':
			begin()
			inWord = true
			j := strings.IndexByte(cmd[i+1:], '\'')
			if j < 0 {
				j = len(cmd) - i - 1
			}
			cur.WriteString(cmd[i+1 : i+1+j])
			lit(cmd[i+1 : i+1+j])
			i += j + 1
		case c == '$' && i+1 < len(cmd) && cmd[i+1] == '\'':
			begin()
			inWord = true
			n := cur.Len()
			i = ansiCString(cmd, i+2, cur)
			lit(cur.String()[n:])
		case c == '"', c == '$' && i+1 < len(cmd) && cmd[i+1] == '"':
			begin()
			inWord = true
			if c == '$' {
				i++
			}
			open = append(open, '"')
		case c == ')' && inner() == '$', c == '`' && inner() == '`':
			closeSub()
		case c == ')' && inner() == '(':
			endSeg()
			open = open[:len(open)-1]
		case c == '`':
			begin()
			openSub('`')
		case (c == '$' || c == '<' || c == '>') && i+1 < len(cmd) && cmd[i+1] == '(':
			begin()
			openSub('$')
			if c == '>' {
				feed = pipeGroup
			}
			i++
		case c == '(' && len(open) > 0:
			endSeg()
			open = append(open, '(')
		case c == '\\' && i+1 < len(cmd):
			if cmd[i+1] != '\n' {
				begin()
			}
			i++
			if cmd[i] != '\n' {
				cur.WriteByte(cmd[i])
				lit(cmd[i : i+1])
				inWord = true
			}
		case c == ' ' || c == '\t':
			endWord()
		case c == '&' && redirOp(cur.String()), c == '|' && redirOp(cur.String()) && strings.HasSuffix(cur.String(), ">"),
			c == '&' && i+1 < len(cmd) && cmd[i+1] == '>' && (i == 0 || cmd[i-1] != '&'):
			// >&, <&, >| and &> are redirections, not separators.
			if c == '&' && !redirOp(cur.String()) {
				endWord()
			}
			cur.WriteByte(c)
			inWord = true
		case c == '#' && !inWord:
			for i+1 < len(cmd) && cmd[i+1] != '\n' {
				i++
			}
		case c == '|':
			pending := inWord || len(words) > 0
			endSeg()
			switch {
			case i+1 < len(cmd) && cmd[i+1] == '|':
				i++
				feed = -1
			case pending:
				feed = len(segs) - 1
			default:
				feed = pipeGroup
			}
			if i+1 < len(cmd) && cmd[i+1] == '&' {
				i++
			}
		case c == '(' || c == ')':
			endSeg()
		case strings.IndexByte(";&\n", c) >= 0:
			endSeg()
			feed = -1
		default:
			// An unquoted < or > starts a redirection, which ends the word
			// before it unless that word is the file descriptor it names or
			// the start of the same operator, such as <<<.
			if (c == '<' || c == '>') && inWord && (cur.Len() == 0 || strings.Trim(cur.String(), "0123456789<>&") != "") {
				endWord()
			}
			begin()
			brace = brace || c == '{' && (cur.Len() == 0 || !strings.HasSuffix(cur.String(), "$"))
			cur.WriteByte(c)
			inWord = true
		}
	}
	// A quote left open moves i past the end.
	i = len(cmd)
	for len(outer) > 0 {
		for inner() != '$' && inner() != '`' {
			open = open[:len(open)-1]
		}
		closeSub()
	}
	endSeg()
	return segs
}

// maxBraceWords bounds how many words the brace expansions in one command
// line make, and maxBraceText how much text one word's expansion builds.
const (
	maxBraceWords = 1024
	maxBraceText  = 1 << 20
)

// braceExpand expands the brace lists, as in a{b,c}d, and sequences, as in
// {1..3} or {a..e}, in w as bash does, into at most limit words; ok is false
// past that or past maxBraceText, with the words so far.
func braceExpand(w string, limit int) (words []string, ok bool) {
	text := 0
	var expand func(w string) bool
	expand = func(w string) bool {
		if text += len(w); text > maxBraceText {
			return false
		}
		pre, alts, post, found := braceSplit(w)
		if !found {
			if len(words) >= limit {
				return false
			}
			words = append(words, w)
			return true
		}
		if alts == nil {
			return false
		}
		for _, a := range alts {
			if !expand(pre + a + post) {
				return false
			}
		}
		return true
	}
	ok = expand(w)
	if len(words) == 0 {
		words = []string{w}
	}
	return words, ok
}

// braceSplit finds the first brace expression in w: the text before it, its
// alternatives, nil for a sequence longer than maxBraceWords, and the text
// after it.
func braceSplit(w string) (pre string, alts []string, post string, found bool) {
	type open struct {
		at     int
		commas []int
	}
	var stack []open
	first, last := open{at: -1}, 0
	for j := 0; j < len(w); j++ {
		switch w[j] {
		case '{':
			stack = append(stack, open{at: j})
		case ',':
			if len(stack) > 0 {
				stack[len(stack)-1].commas = append(stack[len(stack)-1].commas, j)
			}
		case '}':
			if len(stack) == 0 {
				continue
			}
			o := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if o.at > 0 && w[o.at-1] == '$' || first.at >= 0 && first.at < o.at {
				continue
			}
			if o.commas != nil {
				first, last = o, j
				continue
			}
			if j-o.at <= 64 {
				if _, ok := braceSequence(w[o.at+1 : j]); ok {
					first, last = o, j
				}
			}
		}
	}
	if first.at < 0 {
		return "", nil, "", false
	}
	if first.commas == nil {
		seq, _ := braceSequence(w[first.at+1 : last])
		return w[:first.at], seq, w[last+1:], true
	}
	start := first.at + 1
	for _, c := range first.commas {
		alts = append(alts, w[start:c])
		start = c + 1
	}
	return w[:first.at], append(alts, w[start:last]), w[last+1:], true
}

// braceSequence expands x..y or x..y..step, of integers or of single
// letters, and is false for anything else; the words are nil past
// maxBraceWords.
func braceSequence(s string) ([]string, bool) {
	parts := strings.Split(s, "..")
	if len(parts) != 2 && len(parts) != 3 {
		return nil, false
	}
	step := 1
	if len(parts) == 3 {
		n, err := strconv.Atoi(parts[2])
		if err != nil {
			return nil, false
		}
		step = max(n, -n, 1)
	}
	from, err1 := strconv.Atoi(parts[0])
	to, err2 := strconv.Atoi(parts[1])
	letters := len(parts[0]) == 1 && len(parts[1]) == 1 && isAlpha(parts[0][0]) && isAlpha(parts[1][0])
	switch {
	case letters:
		from, to = int(parts[0][0]), int(parts[1][0])
	case err1 != nil || err2 != nil:
		return nil, false
	}
	if max(from, -from, to, -to) > 1<<30 || max(to-from, from-to)/step >= maxBraceWords {
		return nil, true
	}
	width := 0
	if !letters && (zeroPadded(parts[0]) || zeroPadded(parts[1])) {
		width = max(len(parts[0]), len(parts[1]))
	}
	dir := 1
	if to < from {
		dir = -1
	}
	var out []string
	for n := from; (n-to)*dir <= 0; n += dir * step {
		if letters {
			out = append(out, string(rune(n)))
		} else {
			out = append(out, fmt.Sprintf("%0*d", width, n))
		}
	}
	return out, true
}

func zeroPadded(n string) bool {
	n = strings.TrimPrefix(n, "-")
	return len(n) > 1 && n[0] == '0'
}

func isAlpha(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// globNames are the programs whose arguments the gate reads, which a
// program word that is a glob pattern, such as /usr/bin/nm?p, may run.
var globNames = func() []string {
	names := []string{"eval", "echo", "printf", "cat", "su", "watch", "script", "find", "parallel", "python", "python2", "python3", "pypy", "pypy3"}
	for _, w := range commandWrappers {
		if isAlpha(w[0]) && !slices.Contains([]string{"if", "elif", "then", "else", "while", "until", "do"}, w) {
			names = append(names, w)
		}
	}
	names = append(names, shells...)
	for n := range interpreters {
		names = append(names, n)
	}
	for n := range hostTools {
		names = append(names, n)
	}
	slices.Sort(names)
	return slices.Compact(names)
}()

// commandNames are the programs prog may run: its base name, or, when that
// is a glob pattern, each of globNames it matches, all of them when it has
// a bracket form path.Match reads otherwise than bash, such as [[:alpha:]]
// or []a].
func commandNames(prog string) []string {
	name := filepath.Base(prog)
	if !strings.ContainsAny(name, "*?[") {
		return []string{name}
	}
	name = strings.ReplaceAll(name, "[!", "[^")
	if strings.Contains(name, "[:") || strings.Contains(name, "[=") || strings.Contains(name, "[.") {
		return globNames
	}
	var out []string
	for _, n := range globNames {
		ok, err := path.Match(name, n)
		if err != nil {
			return globNames
		}
		if ok {
			out = append(out, n)
		}
	}
	return out
}

// wrapped is the command prog runs as a wrapper such as sudo, when prog is
// a glob pattern that names a wrapper as well as other programs, which is
// how simpleCommand reads it, so both readings get checked.
func wrapped(prog string, args []string) []string {
	if !hasName(prog, commandWrappers...) {
		return nil
	}
	return args
}

func hasName(prog string, names ...string) bool {
	return slices.ContainsFunc(commandNames(prog), func(n string) bool { return slices.Contains(names, n) })
}

// ansiCString writes the text of a $'...' string whose body starts at
// cmd[i] to b, with its backslash escapes decoded as bash does, and returns
// the index of its closing quote.
func ansiCString(cmd string, i int, b *strings.Builder) int {
	for ; i < len(cmd) && cmd[i] != '\''; i++ {
		if cmd[i] == '\\' && i+1 < len(cmd) {
			i = escape(cmd, i, false, b)
			continue
		}
		b.WriteByte(cmd[i])
	}
	return i
}

// unescape is s with its backslash escapes decoded as echo -e and printf's
// %b do; stop is set at a \c, where they write nothing more.
func unescape(s string) (text string, stop bool) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			if s[i+1] == 'c' {
				return b.String(), true
			}
			i = escape(s, i, true, &b)
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String(), false
}

// escape writes the text of the backslash escape at s[i] to b and returns
// the index of its last byte. An octal escape is \nnn, as in $'...' and
// printf's format, or with echo, \0nnn, as echo -e reads it.
func escape(s string, i int, echo bool, b *strings.Builder) int {
	i++
	c := s[i]
	if j := strings.IndexByte(`abefnrtvE`, c); j >= 0 {
		b.WriteByte("\a\b\x1b\f\n\r\t\v\x1b"[j])
		return i
	}
	base, digits, set := 16, 0, "0123456789abcdefABCDEF"
	switch c {
	case 'x':
		digits = 2
	case 'u':
		digits = 4
	case 'U':
		digits = 8
	case '0', '1', '2', '3', '4', '5', '6', '7':
		base, digits, set = 8, 3, "01234567"
		switch {
		case !echo:
			i--
		case c != '0':
			b.WriteByte('\\')
			b.WriteByte(c)
			return i
		}
	case 'c':
		if i+1 < len(s) {
			i++
			b.WriteByte(s[i] & 0x1f)
		}
		return i
	case '\\', '\'', '"', '?':
		b.WriteByte(c)
		return i
	default:
		b.WriteByte('\\')
		b.WriteByte(c)
		return i
	}
	j := i + 1
	for j < len(s) && j-i <= digits && strings.IndexByte(set, s[j]) >= 0 {
		j++
	}
	if j == i+1 {
		if echo && c == '0' {
			b.WriteByte(0)
			return i
		}
		b.WriteByte('\\')
		b.WriteByte(c)
		return i
	}
	v, _ := strconv.ParseUint(s[i+1:j], base, 32)
	if c == 'u' || c == 'U' {
		b.WriteRune(rune(v))
	} else {
		b.WriteByte(byte(v))
	}
	return j - 1
}

var (
	assignWord   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	redirectWord = regexp.MustCompile(`^([0-9]*(<>|>\||>&|<&|>>?|<<?<?)|&>>?)`)
)

// commandWrappers run the command after their own options, as do the shell
// reserved words that can start a segment. wrapperValues are each wrapper's
// options that take a value, which combine getopt style, and wrapperLongs
// its long options that take none, both of which a unique prefix of a long
// option names, as getopt_long reads it. wrapperOperands counts the
// operands a wrapper takes before the command, such as timeout's duration,
// and wrapperAttach are the options that make one act on running processes
// instead, so that it runs no command.
var (
	commandWrappers = []string{"sudo", "doas", "env", "nohup", "exec", "time", "command", "nice", "timeout", "stdbuf", "setsid", "busybox", "runuser", "proxychains", "proxychains4", "xargs", "ionice", "taskset", "flock", "chrt", "unbuffer", "strace", "if", "elif", "then", "else", "while", "until", "do", "{", "!"}
	wrapperValues   = map[string][]string{
		"sudo":         {"-u", "-g", "-h", "-p", "-C", "-D", "-U", "-r", "-t", "-T", "-R", "--user", "--group", "--host", "--prompt", "--close-from", "--chdir", "--other-user", "--role", "--type", "--command-timeout", "--chroot"},
		"doas":         {"-u", "-C"},
		"runuser":      {"-u", "-g", "-G", "-w", "-s", "--user", "--group", "--supp-group", "--whitelist-environment", "--shell"},
		"env":          {"-u", "-C", "--unset", "--chdir"},
		"exec":         {"-a"},
		"time":         {"-f", "-o", "--format", "--output"},
		"nice":         {"-n", "--adjustment"},
		"timeout":      {"-s", "-k", "--signal", "--kill-after"},
		"stdbuf":       {"-i", "-o", "-e", "--input", "--output", "--error"},
		"proxychains":  {"-f"},
		"proxychains4": {"-f"},
		"xargs":        {"-a", "-d", "-E", "-I", "-L", "-n", "-P", "-s", "--arg-file", "--delimiter", "--max-args", "--max-procs", "--max-chars", "--process-slot-var"},
		"ionice":       {"-c", "-n", "--class", "--classdata"},
		"flock":        {"-w", "-E", "--wait", "--timeout", "--conflict-exit-code"},
		"chrt":         {"-T", "-P", "-D", "--sched-runtime", "--sched-period", "--sched-deadline"},
		"strace": {
			"-a", "-b", "-e", "-E", "-I", "-o", "-O", "-p", "-P", "-s", "-S", "-u", "-U", "-X",
			"--abbrev", "--argv0", "--attach", "--columns", "--const-print-style", "--decode-pids", "--detach-on",
			"--env", "--fault", "--inject", "--interruptible", "--kvm", "--output", "--raw", "--read",
			"--signal", "--stack-trace-frame-limit", "--status", "--string-limit", "--summary-columns",
			"--summary-sort-by", "--summary-syscall-overhead", "--syscall-limit", "--trace", "--trace-fds",
			"--trace-path", "--user", "--verbose", "--write",
		},
	}
	wrapperLongs = map[string][]string{
		"sudo":    {"--askpass", "--bell", "--background", "--edit", "--help", "--login", "--list", "--non-interactive", "--preserve-env", "--preserve-groups", "--remove-timestamp", "--reset-timestamp", "--set-home", "--shell", "--stdin", "--validate", "--version"},
		"runuser": {"--login", "--preserve-environment", "--pty", "--fast", "--command", "--session-command", "--help", "--version"},
		"env":     {"--ignore-environment", "--null", "--split-string", "--block-signal", "--default-signal", "--ignore-signal", "--list-signal-handling", "--debug", "--help", "--version"},
		"time":    {"--append", "--portability", "--verbose", "--quiet", "--help", "--version"},
		"nice":    {"--help", "--version"},
		"nohup":   {"--help", "--version"},
		"timeout": {"--foreground", "--preserve-status", "--verbose", "--help", "--version"},
		"stdbuf":  {"--help", "--version"},
		"setsid":  {"--ctty", "--fork", "--wait", "--help", "--version"},
		"xargs":   {"--null", "--eof", "--replace", "--max-lines", "--interactive", "--no-run-if-empty", "--exit", "--open-tty", "--show-limits", "--verbose", "--help", "--version"},
		"ionice":  {"--pid", "--pgid", "--uid", "--ignore", "--help", "--version"},
		"taskset": {"--all-tasks", "--pid", "--cpu-list", "--help", "--version"},
		"flock":   {"--shared", "--exclusive", "--unlock", "--nonblock", "--nb", "--close", "--no-fork", "--verbose", "--fcntl", "--help", "--version"},
		"chrt":    {"--all-tasks", "--batch", "--deadline", "--fifo", "--idle", "--other", "--rr", "--ext", "--reset-on-fork", "--pid", "--max", "--verbose", "--help", "--version"},
		"strace": {
			"--absolute-timestamps", "--always-show-pid", "--daemonize", "--debug", "--decode-fds", "--failed-only",
			"--follow-forks", "--help", "--instruction-pointer", "--kill-on-exit", "--no-abbrev", "--output-append-mode",
			"--output-separately", "--quiet", "--relative-timestamps", "--seccomp-bpf", "--stack-trace", "--strings-in-hex",
			"--successful-only", "--summary", "--summary-only", "--summary-wall-clock", "--syscall-number",
			"--syscall-times", "--tips", "--version",
		},
	}
	wrapperOperands = map[string]int{"timeout": 1, "taskset": 1, "chrt": 1, "flock": 1}
	wrapperAttach   = map[string][]string{
		"taskset": {"-p", "--pid"},
		"chrt":    {"-p", "--pid"},
		"ionice":  {"-p", "-P", "-u", "--pid", "--pgid", "--uid"},
	}
)

// simpleCommand is the program a segment runs, as written, and its
// arguments, past variable assignments, redirections, the function and
// coproc keywords and their names, and wrappers such as sudo, env and
// timeout.
func simpleCommand(words []string) (string, []string) {
	var ws []string
	for i := 0; i < len(words); i++ {
		w := words[i]
		if m := redirectWord.FindString(w); m != "" {
			if m == w {
				i++
			}
			continue
		}
		ws = append(ws, w)
	}
	for len(ws) > 0 {
		for len(ws) > 0 && assignWord.MatchString(ws[0]) {
			ws = ws[1:]
		}
		if len(ws) == 0 {
			return "", nil
		}
		switch {
		case ws[0] == "function":
			ws = ws[min(2, len(ws)):]
			continue
		case ws[0] == "coproc" && len(ws) > 2 && slices.Contains(compoundWords, ws[2]):
			ws = ws[2:]
			continue
		case ws[0] == "coproc":
			ws = ws[1:]
			continue
		}
		prog := ws[0]
		names := commandNames(prog)
		if len(names) == 0 || slices.ContainsFunc(names, func(n string) bool { return !slices.Contains(commandWrappers, n) }) {
			return prog, ws[1:]
		}
		name := names[0]
		if name == "runuser" && !runuserUser(ws[1:]) {
			return prog, ws[1:]
		}
		if _, ok := flockCommand(ws[1:]); name == "flock" && ok {
			return prog, ws[1:]
		}
		var attach bool
		if ws, attach = wrapperArgs(name, ws[1:]); attach {
			return "", nil
		}
	}
	return "", nil
}

// compoundWords start a compound command, which a coproc given a name runs.
var compoundWords = []string{"{", "if", "while", "until", "for", "select", "case", "[["}

// wrapperArgs is args, those of wrapper name, past its options and
// operands. attach is set when an option makes it act on running
// processes, so that it runs no command.
func wrapperArgs(name string, args []string) (rest []string, attach bool) {
	values, longs, pids := wrapperValues[name], wrapperLongs[name], wrapperAttach[name]
	ws := args
opts:
	for len(ws) > 0 {
		flag := ws[0]
		switch {
		case strings.HasPrefix(flag, "--"):
			flag = longOption(flag, values, longs, pids)
			long, _, _ := strings.Cut(flag, "=")
			attach = attach || slices.Contains(pids, long)
		case strings.HasPrefix(flag, "-"):
			if f, _, _ := shortFlag(flag, pids, values); slices.Contains(pids, f) {
				attach = true
			}
			if f, _, attached := shortFlag(flag, values); !attached {
				flag = f
			}
		}
		switch {
		case flag == "--":
			ws = ws[1:]
			break opts
		case slices.Contains(values, flag) && len(ws) > 1:
			ws = ws[2:]
		case strings.HasPrefix(ws[0], "-") || assignWord.MatchString(ws[0]):
			ws = ws[1:]
		default:
			break opts
		}
	}
	return ws[min(wrapperOperands[name], len(ws)):], attach
}

// longOption is a, a long option, with its name in full when it is a unique
// prefix of one of known, as getopt_long reads an abbreviation.
func longOption(a string, known ...[]string) string {
	name, val, hasVal := strings.Cut(a, "=")
	match, ambiguous := "", false
	for _, k := range known {
		for _, o := range k {
			switch {
			case o == name:
				return a
			case len(name) > 2 && strings.HasPrefix(o, "--") && strings.HasPrefix(o, name) && o != match:
				ambiguous = ambiguous || match != ""
				match = o
			}
		}
	}
	switch {
	case match == "" || ambiguous:
		return a
	case hasVal:
		return match + "=" + val
	}
	return match
}

// flockCommand is the command line flock runs through sh -c when given -c
// or --command after its lock file, which it reads only in that place.
func flockCommand(args []string) (string, bool) {
	ws, _ := wrapperArgs("flock", args)
	if len(ws) > 1 && (ws[0] == "-c" || ws[0] == "--command") {
		return ws[1], true
	}
	return "", false
}

// runuserUser reports whether runuser's args give -u or --user, which makes
// it run the command after its options instead of reading -c as su does.
func runuserUser(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return false
		case strings.HasPrefix(a, "--"):
			long, _, hasVal := strings.Cut(longOption(a, suValues, suLongs, []string{"--user"}), "=")
			if long == "--user" {
				return true
			}
			if slices.Contains(suValues, long) && !hasVal {
				i++
			}
		case slices.Contains(suValues, a):
			i++
		case len(a) > 1 && a[0] == '-':
			for j := 1; j < len(a); j++ {
				if a[j] == 'u' {
					return true
				}
				if slices.Contains(suValues, "-"+a[j:j+1]) {
					if j == len(a)-1 {
						i++
					}
					break
				}
			}
		}
	}
	return false
}

// shells take a command line as the argument to -c.
var shells = []string{"bash", "sh", "dash", "zsh", "ash", "ksh"}

// inlineCommand is the command line prog, run with args, takes as an
// argument and runs: a shell's -c string, or the words eval joins.
func inlineCommand(prog string, args []string) (string, bool) {
	var lines []string
	for _, r := range []struct {
		names []string
		read  func([]string) (string, bool)
	}{
		{[]string{"eval"}, func(a []string) (string, bool) { return strings.Join(a, " "), len(a) > 0 }},
		{[]string{"su", "runuser"}, suCommand},
		{[]string{"watch"}, watchCommand},
		{[]string{"flock"}, flockCommand},
		{[]string{"script"}, scriptCommand},
		{[]string{"find"}, findCommand},
		{[]string{"parallel"}, parallelCommand},
		{[]string{"socat"}, socatCommand},
		{shells, shellCommandLine},
	} {
		if hasName(prog, r.names...) {
			if l, ok := r.read(args); ok {
				lines = append(lines, l)
			}
		}
	}
	return strings.Join(lines, " ; "), len(lines) > 0
}

// shellCommandLine is the -c string a shell run with args takes.
func shellCommandLine(args []string) (string, bool) {
	inline := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--", a == "-":
			if inline && i+1 < len(args) {
				return args[i+1], true
			}
			return "", false
		case a == "--rcfile", a == "--init-file":
			i++
		case strings.HasPrefix(a, "--"):
		case len(a) > 1 && (a[0] == '-' || a[0] == '+'):
			inline = inline || a[0] == '-' && strings.IndexByte(a, 'c') > 0
			// As in bash, each o or O in a bundle takes the next argument.
			i += strings.Count(a, "o") + strings.Count(a, "O")
		case inline:
			return a, true
		default:
			return "", false
		}
	}
	return "", false
}

var (
	suValues       = []string{"-c", "-s", "-g", "-G", "-w", "--command", "--session-command", "--shell", "--group", "--supp-group", "--whitelist-environment"}
	suLongs        = []string{"--login", "--preserve-environment", "--pty", "--fast", "--help", "--version"}
	scriptValues   = []string{"-c", "-B", "-E", "-I", "-O", "-o", "-T", "-m", "--command", "--log-io", "--echo", "--log-in", "--log-out", "--output-limit", "--log-timing", "--logging-format"}
	scriptLongs    = []string{"--append", "--return", "--flush", "--force", "--quiet", "--timing", "--help", "--version"}
	watchValues    = []string{"-n", "-q", "--interval", "--equexit"}
	watchLongs     = []string{"--beep", "--color", "--no-color", "--differences", "--errexit", "--chgexit", "--exec", "--precise", "--no-title", "--no-wrap", "--no-linewrap", "--help", "--version"}
	parallelValues = []string{"-a", "-d", "-E", "-I", "-j", "-P", "-n", "-N", "-L", "-l", "-s", "-S", "-C", "--arg-file", "--delimiter", "--jobs", "--max-procs", "--max-args", "--max-lines", "--max-chars", "--sshlogin", "--sshloginfile", "--slf", "--colsep", "--joblog", "--results", "--res", "--tmpdir", "--timeout", "--delay", "--retries", "--env", "--workdir", "--wd", "--basefile", "--bf", "--transferfile", "--tf", "--return", "--tagstring", "--memfree", "--load", "--nice", "--halt", "--block", "--recstart", "--recend", "--shebang-wrap", "-J", "--profile", "--header", "--ssh", "--limit", "--rpl", "--termseq", "--filter", "--sshdelay", "--group-by", "--trim", "--arg-sep", "--arg-file-sep", "--ctagstring", "--block-size", "--sshlogin-file"}
)

// suCommand is the -c or --command string su, or runuser without -u, runs
// through the target user's shell: the last one given, as su keeps.
func suCommand(args []string) (string, bool) {
	return optionCommand(args, suValues, suLongs, "-c", "--command", "--session-command")
}

// scriptCommand is the command line script runs with -c or --command.
func scriptCommand(args []string) (string, bool) {
	return optionCommand(args, scriptValues, scriptLongs, "-c", "--command")
}

// optionCommand is the value of the last of the options names in args,
// whose options that take a value are values and those that do not longs.
func optionCommand(args, values, longs []string, names ...string) (string, bool) {
	line, found := "", false
	for i := 0; i < len(args); i++ {
		a := args[i]
		var flag, val string
		var attached bool
		if strings.HasPrefix(a, "--") {
			flag, val, attached = strings.Cut(longOption(a, values, longs), "=")
		} else {
			flag, val, attached = shortFlag(a, values)
		}
		if !slices.Contains(values, flag) {
			continue
		}
		if !attached {
			if i++; i == len(args) {
				break
			}
			val = args[i]
		}
		if slices.Contains(names, flag) {
			line, found = val, true
		}
	}
	return line, found
}

// socatCommand is the command lines socat's EXEC: and SYSTEM: addresses
// run, each read both as socat 1.7.4 and later pass it on, without its
// quotes and escapes, and as written, as older versions pass it.
func socatCommand(args []string) (string, bool) {
	var lines []string
	for _, a := range args {
		typ, rest, ok := strings.Cut(a, ":")
		if t := strings.ToUpper(typ); ok && (t == "EXEC" || t == "SYSTEM") {
			raw, plain := socatParams(rest)
			lines = append(lines, plain, raw)
		}
	}
	return strings.Join(lines, " ; "), len(lines) > 0
}

// watchCommand is the command line watch runs through sh -c, its words
// joined by spaces, or with -x, which runs them directly, quoted.
func watchCommand(args []string) (string, bool) {
	direct := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "--") {
			a = longOption(a, watchValues, watchLongs)
		}
		switch {
		case a == "--":
			return joinCommand(args[i+1:], direct)
		case a == "--exec":
			direct = true
		case slices.Contains(watchValues, a):
			i++
		case strings.HasPrefix(a, "--"):
		case len(a) > 1 && a[0] == '-':
			for j := 1; j < len(a); j++ {
				if a[j] == 'x' {
					direct = true
				}
				if slices.Contains(watchValues, "-"+a[j:j+1]) {
					if j == len(a)-1 {
						i++
					}
					break
				}
			}
		default:
			return joinCommand(args[i:], direct)
		}
	}
	return "", false
}

// findCommand is the commands find's -exec, -execdir, -ok and -okdir
// actions run, each quoted and separated by semicolons.
func findCommand(args []string) (string, bool) {
	var lines []string
	for i := 0; i < len(args); i++ {
		if !slices.Contains([]string{"-exec", "-execdir", "-ok", "-okdir"}, args[i]) {
			continue
		}
		j := i + 1
		for j < len(args) && args[j] != ";" && (args[j] != "+" || args[j-1] != "{}") {
			j++
		}
		if line, ok := joinCommand(args[i+1:j], true); ok {
			lines = append(lines, line)
		}
		i = j
	}
	return strings.Join(lines, " ; "), len(lines) > 0
}

// parallelCommand is the command line GNU parallel runs through the shell
// with the arguments after its ::: separators appended, or those arguments
// as commands when it is given none.
func parallelCommand(args []string) (string, bool) {
	_, cmd, inputs, _ := parallelArgs(args)
	if len(cmd) == 0 {
		return strings.Join(inputs, " ; "), len(inputs) > 0
	}
	return joinCommand(append(cmd, inputs...), false)
}

// parallelArgs splits GNU parallel's args into the options it gives that
// take a value, each with that value, the command it runs and the
// arguments after its ::: separators. stdin is set when it runs the lines
// of its standard input as commands, as it does given no command, no :::
// and no -a or --arg-file.
func parallelArgs(args []string) (opts [][2]string, cmd, inputs []string, stdin bool) {
	sep, argFile := ":::", false
	i := 0
	for ; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			i++
			break
		}
		if !strings.HasPrefix(a, "-") {
			break
		}
		var flag, val string
		var attached bool
		if strings.HasPrefix(a, "--") {
			flag, val, attached = strings.Cut(a, "=")
		} else {
			flag, val, attached = shortFlag(a, parallelValues)
		}
		if !slices.Contains(parallelValues, flag) {
			continue
		}
		if !attached {
			if i+1 == len(args) {
				break
			}
			i++
			val = args[i]
		}
		opts = append(opts, [2]string{flag, val})
		switch flag {
		case "--arg-sep":
			sep = val
		case "-a", "--arg-file":
			argFile = true
		}
	}
	for _, a := range args[min(i, len(args)):] {
		switch {
		case strings.HasPrefix(a, sep) || strings.HasPrefix(a, ":::"):
			inputs = append(inputs, "")
		case inputs == nil:
			cmd = append(cmd, a)
		default:
			inputs = append(inputs, a)
		}
	}
	stdin = len(cmd) == 0 && inputs == nil && !argFile
	inputs = slices.DeleteFunc(inputs, func(a string) bool { return a == "" })
	return opts, cmd, inputs, stdin
}

// joinCommand is words as one command line: quoted when a program runs them
// as its arguments, or joined by spaces when it hands them to a shell.
func joinCommand(words []string, quote bool) (string, bool) {
	if len(words) == 0 {
		return "", false
	}
	if !quote {
		return strings.Join(words, " "), true
	}
	q := make([]string, len(words))
	for i, w := range words {
		q[i] = shellQuote(w)
	}
	return strings.Join(q, " "), true
}

// devStdin are the paths through which a shell given one as its script
// reads standard input.
var devStdin = []string{"/dev/stdin", "/dev/fd/0", "/proc/self/fd/0"}

// readsStdin reports whether the command words run reads a script on
// standard input: a shell given no script file, -s or /dev/stdin, GNU
// parallel given no command, which runs each line, source /dev/stdin, or a
// shell's -c string or eval's words that run one without
// redirecting its input. A command xargs runs reads none, since xargs gives
// it no input.
func readsStdin(words []string, depth int) bool {
	prog, args := simpleCommand(words)
	if prog == "" {
		return false
	}
	if k := slices.Index(words, prog); k > 0 && slices.ContainsFunc(words[:k], func(w string) bool { return hasName(w, "xargs") }) {
		return false
	}
	if hasName(prog, "parallel") {
		if _, _, _, stdin := parallelArgs(args); stdin {
			return true
		}
	}
	if line, ok := inlineCommand(prog, args); ok {
		if depth == maxHostScanNesting {
			return false
		}
		for _, seg := range shellPipeline(line) {
			if seg.feed == -1 && len(stdinRedirects(seg.words)) == 0 && readsStdin(seg.words, depth+1) {
				return true
			}
		}
		return false
	}
	if hasName(prog, "source", ".") {
		return len(args) == 0 || slices.Contains(devStdin, args[0])
	}
	if !hasName(prog, shells...) {
		return false
	}
	stdin := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--", a == "-":
			return stdin || i+1 == len(args) || slices.Contains(devStdin, args[i+1])
		case a == "--rcfile", a == "--init-file":
			i++
		case strings.HasPrefix(a, "--"):
		case len(a) > 1 && (a[0] == '-' || a[0] == '+'):
			stdin = stdin || a[0] == '-' && strings.IndexByte(a, 's') > 0
			i += strings.Count(a, "o") + strings.Count(a, "O")
		default:
			return stdin || slices.Contains(devStdin, a)
		}
	}
	return true
}

// stdinRedirects lists the redirections of standard input in words, each as
// its operator, such as < or <<<, and its target; an empty target was a
// substitution.
func stdinRedirects(words []string) [][2]string {
	var out [][2]string
	for k := 0; k < len(words); k++ {
		m := redirectWord.FindString(words[k])
		op := strings.TrimLeft(m, "0123456789")
		if op == "" || op[0] != '<' || len(op) < len(m) && m[:len(m)-len(op)] != "0" {
			continue
		}
		target := words[k][len(m):]
		if m == words[k] && k+1 < len(words) {
			k++
			target = words[k]
		}
		out = append(out, [2]string{op, target})
	}
	return out
}

// stdinScripts is what segs[i] reads as a script on standard input, when it
// reads one: command lines, from echo, printf or a here-string, and files,
// from cat or a < redirection, through any number of cats; a heredoc's
// lines are segments of the command line already. unread is set when it
// reads one from anything else, such as another program, a group, a
// substitution, a parameter or a redirection of another command, which the
// gate cannot see, when it is a coproc that runs a compound command or
// reads one, or when it is a shell whose script is a device or /proc file,
// such as /dev/fd/3. A coproc of two words may be a name followed by a
// subshell, which the tokenizer splits off.
func stdinScripts(segs []segment, i int) (lines, files []string, unread bool) {
	if w := segs[i].words; w[0] == "coproc" {
		return nil, nil, len(w) < 3 || slices.Contains(compoundWords, w[1]) || slices.Contains(compoundWords, w[2]) || readsStdin(w, 0)
	}
	if prog, args := simpleCommand(segs[i].words); hasName(prog, "source", ".") || hasName(prog, shells...) {
		for _, a := range scriptArgs(prog, args) {
			if !slices.Contains(devStdin, a) && (strings.HasPrefix(a, "/dev/") || strings.HasPrefix(a, "/proc/")) {
				return nil, nil, true
			}
		}
	}
	if !readsStdin(segs[i].words, 0) {
		return nil, nil, false
	}
	text := func(t string, ok bool) {
		switch {
		case !ok || strings.Contains(t, "$"):
			unread = true
		case !slices.Contains(lines, t):
			lines = append(lines, t)
		}
	}
	var input func(i int)
	output := func(j int) {
		prog, args := simpleCommand(segs[j].words)
		names := commandNames(prog)
		switch {
		case segs[j].subst || len(names) != 1:
			unread = true
		case names[0] == "echo":
			for len(args) > 0 && echoOptions.MatchString(args[0]) {
				args = args[1:]
			}
			t := strings.Join(args, " ")
			text(t, true)
			d, _ := unescape(t)
			text(d, true)
		case names[0] == "printf":
			if len(args) > 0 && args[0] == "--" {
				args = args[1:]
			}
			if len(args) > 0 && !strings.HasPrefix(args[0], "-v") {
				text(printfText(args[0], args[1:]))
			}
		case names[0] == "cat":
			operands := 0
			for _, a := range args {
				switch {
				case a == "-" || slices.Contains(devStdin, a):
					input(j)
				case strings.HasPrefix(a, "-"):
					continue
				case strings.Contains(a, "$"):
					unread = true
				default:
					files = append(files, a)
				}
				operands++
			}
			if operands == 0 {
				input(j)
			}
		default:
			unread = true
		}
	}
	input = func(i int) {
		seg := segs[i]
		if seg.subst {
			unread = true
			return
		}
		rs := stdinRedirects(seg.words)
		for _, r := range rs {
			switch {
			case r[1] == "" || strings.Contains(r[1], "$"):
				unread = true
			case r[0] == "<<<":
				text(r[1], true)
			case r[0] == "<" || r[0] == "<>":
				files = append(files, r[1])
			case r[0] == "<&" && r[1] != "-":
				unread = true
			}
		}
		switch {
		case len(rs) > 0:
		case seg.feed >= 0:
			output(seg.feed)
		case seg.feed == pipeGroup || slices.ContainsFunc(segs, func(s segment) bool { return s.feed != -1 || redirectsStdin(s) }):
			unread = true
		}
	}
	input(i)
	return lines, files, unread
}

// redirectsStdin reports whether seg redirects standard input from other
// than a heredoc, whose lines are segments of the command line, which also
// feeds a shell in a group, loop or function it runs, or after it with exec.
func redirectsStdin(seg segment) bool {
	return slices.ContainsFunc(stdinRedirects(seg.words), func(r [2]string) bool {
		return r[0] != "<<" && r[1] != "-"
	})
}

var echoOptions = regexp.MustCompile(`^-[neE]+$`)

// maxPrinted bounds the text printfText writes, and maxPrintedWidth the
// field widths and precisions it honors.
const (
	maxPrinted      = 1 << 20
	maxPrintedWidth = 1024
)

// printfText is what printf writes for format and args, with the arguments
// of %b decoded as echo -e does; ok is false past maxPrinted or
// maxPrintedWidth.
func printfText(format string, args []string) (string, bool) {
	var b strings.Builder
	next := func() string {
		if len(args) == 0 {
			return ""
		}
		a := args[0]
		args = args[1:]
		return a
	}
	for {
		left := len(args)
		for i := 0; i < len(format); i++ {
			c := format[i]
			switch {
			case c == '\\' && i+1 < len(format) && format[i+1] == 'c':
				b.WriteString(`\c`)
				i++
				continue
			case c == '\\' && i+1 < len(format):
				i = escape(format, i, false, &b)
				continue
			case c != '%':
				b.WriteByte(c)
				continue
			case i+1 < len(format) && format[i+1] == '%':
				b.WriteByte('%')
				i++
				continue
			}
			spec, width, prec, j := "%", 0, -1, i+1
			for ; j < len(format) && strings.IndexByte("-+ #0'", format[j]) >= 0; j++ {
				if format[j] != '\'' {
					spec += format[j : j+1]
				}
			}
			for ; j < len(format) && strings.IndexByte("0123456789*.", format[j]) >= 0; j++ {
				n := int(format[j] - '0')
				switch format[j] {
				case '.':
					prec = 0
					spec += "."
					continue
				case '*':
					n, _ = strconv.Atoi(next())
					n = max(n, -n)
				}
				if prec >= 0 {
					prec = prec*10 + n
				} else {
					width = width*10 + n
				}
				if width > maxPrintedWidth || prec > maxPrintedWidth {
					return "", false
				}
				spec += strconv.Itoa(n)
			}
			if j == len(format) {
				b.WriteString(format[i:])
				break
			}
			i = j
			a := next()
			switch conv := format[j]; conv {
			case 'd', 'i', 'u', 'o', 'x', 'X':
				v, err := strconv.ParseInt(a, 0, 64)
				if len(a) > 1 && (a[0] == '\'' || a[0] == '"') {
					v, err = int64(a[1]), nil
				}
				if conv == 'i' || conv == 'u' {
					conv = 'd'
				}
				if err == nil {
					a = fmt.Sprintf(spec+string(conv), v)
				}
			case 'e', 'E', 'f', 'F', 'g', 'G':
				if v, err := strconv.ParseFloat(a, 64); err == nil {
					a = fmt.Sprintf(spec+string(conv), v)
				}
			case 'c':
				a = a[:min(len(a), 1)]
			case 'b':
				var stop bool
				if a, stop = unescape(a); stop {
					if prec >= 0 && prec < len(a) {
						a = a[:prec]
					}
					b.WriteString(a)
					return b.String(), b.Len() <= maxPrinted
				}
				fallthrough
			default:
				if prec >= 0 && prec < len(a) {
					a = a[:prec]
				}
			}
			b.WriteString(a)
			if b.Len() > maxPrinted {
				return "", false
			}
		}
		if len(args) == 0 || len(args) == left {
			return b.String(), true
		}
	}
}

// hostTool describes a network tool whose arguments name hosts: hostFlags
// take a host, valueFlags take something else (a port, a file, a count) that
// must not be read as one, and shellFlags take a command line, such as
// rsync's remote shell, whose hosts are read. Without positional, only flags
// name hosts; with firstOnly, only the first positional argument does, as
// for ssh, where the rest is the remote command. With remotePaths,
// positional arguments are scp and rsync operands, which name a host only
// when remote, as host:path, unless firstOnly, as for sftp, whose bare
// destination is a host. With bundled, short options combine getopt style,
// as in -vp 22 or -p22. With sshOptions, -o takes an ssh_config option and
// -F an ssh_config file, whose hosts are read too. With sshConfig, the tool
// connects over ssh, which reads the default user and system config unless
// -F is given. programFlags take a local program the tool runs in place of
// ssh, which is read like a script. listenFlags make the tool listen, with
// its positional address the one it binds, so an unspecified one there
// names no target. settingFlags take key=value, a proxy when the key names
// one, as wget -e and git -c do. With urls, a positional argument or host
// flag value is a URL that may lack its scheme, as curl and wget take, so
// its host is read past any path and even when it is a plain number. A tool
// with longs takes a unique prefix of a long option, as getopt_long and
// optparse do; longs holds its long options the other lists leave out.
// routeFlags take HOST:PORT:ADDRESS, as curl's --resolve and --connect-to
// do, sending traffic for HOST to ADDRESS. optionalFlags are short options
// whose value, if any, is joined to them, as mysql's -p, so they end a
// bundle and never take the next word. hosts, when set, reads the hosts in
// a positional argument (flag "") or a valueFlags value, such as a libpq
// connection string, in place of reading a positional argument as one.
type hostTool struct {
	hostFlags     []string
	valueFlags    []string
	shellFlags    []string
	programFlags  []string
	listenFlags   []string
	settingFlags  []string
	urls          bool
	globs         bool
	positional    bool
	firstOnly     bool
	remotePaths   bool
	bundled       bool
	sshOptions    bool
	sshConfig     bool
	longs         []string
	routeFlags    []string
	optionalFlags []string
	hosts         func(flag, val string) []string
}

var (
	pingTool  = hostTool{positional: true, bundled: true, valueFlags: []string{"-c", "-i", "-I", "-s", "-t", "-W", "-w", "-l", "-p", "-Q", "-M", "-m"}}
	traceTool = hostTool{positional: true, bundled: true, valueFlags: []string{"-f", "-m", "-p", "-q", "-w", "-s", "-i", "-z", "-N", "-t", "-g", "-c", "-l", "-P", "-o"}}
	mtrTool   = hostTool{positional: true, bundled: true, valueFlags: []string{"-F", "-I", "-a", "-f", "-m", "-U", "-P", "-L", "-s", "-B", "-i", "-G", "-Q", "-Z", "-M", "-c", "-o", "-y"}}
	ncTool    = hostTool{positional: true, bundled: true, listenFlags: []string{"-l", "--listen"}, hostFlags: []string{"-x", "--proxy"}, valueFlags: []string{"-p", "-s", "-w", "-i", "-q", "-X", "-e", "-c", "-o", "-O", "-T", "-V", "--sh-exec", "--lua-exec", "--exec", "--output", "--append-output", "--hex-dump", "--proxy-type", "--proxy-auth", "--source", "--source-port", "--wait", "--idle-timeout", "--max-conns", "--allow", "--allowfile", "--deny", "--denyfile"}}
	// scp's and sftp's options are OpenSSH 9.9's.
	scpTool  = hostTool{positional: true, remotePaths: true, bundled: true, sshOptions: true, sshConfig: true, hostFlags: []string{"-J"}, shellFlags: []string{"-D"}, programFlags: []string{"-S"}, valueFlags: []string{"-c", "-F", "-i", "-l", "-o", "-P", "-S", "-X"}}
	sftpTool = hostTool{positional: true, firstOnly: true, remotePaths: true, bundled: true, sshOptions: true, sshConfig: true, hostFlags: []string{"-J"}, shellFlags: []string{"-D"}, programFlags: []string{"-S"}, valueFlags: []string{"-B", "-b", "-c", "-F", "-i", "-l", "-o", "-P", "-R", "-S", "-s", "-X"}}
	// rsync's options are rsync 3.x's, with the aliases its manual lists.
	rsyncTool = hostTool{positional: true, remotePaths: true, bundled: true, sshConfig: true, shellFlags: []string{"-e", "--rsh"}, valueFlags: []string{
		"-B", "-f", "-T", "-M", "-@",
		"--info", "--debug", "--stderr", "--backup-dir", "--suffix", "--confine-root", "--chmod", "--checksum-choice", "--cc",
		"--block-size", "--rsync-path", "--max-delete", "--max-size", "--min-size", "--max-alloc", "--partial-dir",
		"--usermap", "--groupmap", "--chown", "--timeout", "--contimeout", "--modify-window", "--temp-dir",
		"--compare-dest", "--copy-dest", "--link-dest", "--compress-choice", "--zc", "--compress-level", "--zl",
		"--compress-threads", "--zt", "--skip-compress", "--filter", "--exclude", "--exclude-from", "--include",
		"--include-from", "--files-from", "--copy-as", "--address", "--port", "--sockopts", "--outbuf",
		"--remote-option", "--out-format", "--log-format", "--log-file", "--log-file-format", "--password-file",
		"--early-input", "--bwlimit", "--stop-after", "--time-limit", "--stop-at", "--write-batch",
		"--only-write-batch", "--read-batch", "--protocol", "--iconv", "--checksum-seed",
	}}
)

var (
	// pip's long options are pip 25's that share a prefix with --proxy.
	pipHostTool = hostTool{hostFlags: []string{"--proxy"}, longs: []string{"--pre", "--prefer-binary", "--prefix", "--progress-bar"}}
	// curl's and wget's options are curl 8.14's and GNU Wget 1.25's, wget's
	// with the hidden and --no- forms its getopt_long table holds. curl
	// takes no abbreviation.
	curlTool = hostTool{positional: true, urls: true, globs: true, bundled: true, routeFlags: []string{"--connect-to", "--resolve"}, hostFlags: []string{
		"-x", "--proxy", "--preproxy", "--proxy1.0", "--socks4", "--socks4a", "--socks5", "--socks5-hostname", "--url", "--doh-url", "--ipfs-gateway",
	}, valueFlags: []string{
		"-A", "-b", "-c", "-C", "-d", "-D", "-e", "-E", "-F", "-H", "-K", "-m", "-o", "-P", "-Q", "-r", "-t", "-T", "-u", "-U", "-w", "-X", "-y", "-Y", "-z",
		"--abstract-unix-socket", "--alt-svc", "--aws-sigv4", "--cacert", "--capath", "--cert", "--cert-type", "--ciphers",
		"--config", "--connect-timeout", "--continue-at", "--cookie", "--cookie-jar", "--create-file-mode",
		"--crlfile", "--curves", "--data", "--data-ascii", "--data-binary", "--data-raw", "--data-urlencode", "--delegation",
		"--dns-interface", "--dns-ipv4-addr", "--dns-ipv6-addr", "--dns-servers", "--dump-header", "--ech", "--egd-file",
		"--engine", "--etag-compare", "--etag-save", "--expect100-timeout", "--form", "--form-string", "--ftp-account",
		"--ftp-alternative-to-user", "--ftp-method", "--ftp-port", "--ftp-ssl-ccc-mode", "--happy-eyeballs-timeout-ms",
		"--haproxy-clientip", "--header", "--hostpubmd5", "--hostpubsha256", "--hsts", "--interface", "--ip-tos", "--json",
		"--keepalive-cnt", "--keepalive-time", "--key", "--key-type", "--krb", "--libcurl", "--limit-rate", "--local-port",
		"--login-options", "--mail-auth", "--mail-from", "--mail-rcpt", "--max-filesize", "--max-redirs", "--max-time",
		"--netrc-file", "--noproxy", "--oauth2-bearer", "--output", "--output-dir", "--parallel-max", "--pass",
		"--pinnedpubkey", "--proto", "--proto-default", "--proto-redir", "--proxy-cacert", "--proxy-capath", "--proxy-cert",
		"--proxy-cert-type", "--proxy-ciphers", "--proxy-crlfile", "--proxy-header", "--proxy-key", "--proxy-key-type",
		"--proxy-pass", "--proxy-pinnedpubkey", "--proxy-service-name", "--proxy-tls13-ciphers", "--proxy-tlsauthtype",
		"--proxy-tlspassword", "--proxy-tlsuser", "--proxy-user", "--pubkey", "--quote", "--random-file", "--range", "--rate",
		"--referer", "--request", "--request-target", "--retry", "--retry-delay", "--retry-max-time",
		"--sasl-authzid", "--service-name", "--sigalgs", "--socks5-gssapi-service", "--speed-limit", "--speed-time",
		"--ssl-sessions", "--stderr", "--telnet-option", "--tftp-blksize", "--time-cond", "--tls-max", "--tls13-ciphers",
		"--tlsauthtype", "--tlspassword", "--tlsuser", "--trace", "--trace-ascii", "--trace-config", "--unix-socket",
		"--upload-file", "--upload-flags", "--url-query", "--user", "--user-agent", "--variable", "--vlan-priority",
		"--write-out",
	}}
	wgetTool = hostTool{positional: true, urls: true, bundled: true, settingFlags: []string{"-e", "--execute"}, valueFlags: []string{
		"-a", "-A", "-B", "-D", "-i", "-I", "-l", "-n", "-o", "-O", "-P", "-Q", "-R", "-t", "-T", "-U", "-w", "-X", "-Y",
		"--accept", "--accept-regex", "--append-output", "--base", "--bind-address", "--body-data", "--body-file",
		"--ca-certificate", "--ca-directory", "--certificate", "--certificate-type", "--ciphers", "--compression",
		"--config", "--connect-timeout", "--crl-file", "--cut-dirs", "--default-page", "--directory-prefix",
		"--dns-timeout", "--domains", "--dot-style", "--egd-file", "--exclude-directories", "--exclude-domains",
		"--follow-tags", "--ftp-password", "--ftp-user", "--header", "--hsts-file", "--http-passwd", "--http-password",
		"--http-user", "--ignore-tags", "--include-directories", "--input-file", "--level", "--limit-rate",
		"--load-cookies", "--local-encoding", "--max-redirect", "--method", "--no", "--output-document", "--output-file",
		"--password", "--pinnedpubkey", "--post-data", "--post-file", "--prefer-family", "--private-key",
		"--private-key-type", "--progress", "--proxy-passwd", "--proxy-password", "--proxy-user", "--proxy__compat",
		"--quota", "--random-file", "--read-timeout", "--referer", "--regex-type", "--reject", "--reject-regex",
		"--rejected-log", "--remote-encoding", "--retry-on-http-error", "--save-cookies", "--secure-protocol",
		"--start-pos", "--timeout", "--tries", "--use-askpass", "--user", "--user-agent", "--wait", "--waitretry",
		"--warc-dedup", "--warc-file", "--warc-header", "--warc-max-size", "--warc-tempdir",
	}, longs: []string{
		"--adjust-extension", "--ask-password", "--auth-no-challenge", "--background", "--backup-converted", "--backups",
		"--cache", "--check-certificate", "--clobber", "--content-disposition", "--content-on-error", "--continue",
		"--convert-file-only", "--convert-links", "--cookies", "--debug", "--delete-after", "--directories", "--dns-cache",
		"--dont-remove-listing", "--follow-ftp", "--force-directories", "--force-html", "--ftps-clear-data-connection",
		"--ftps-fallback-to-ftp", "--ftps-implicit", "--ftps-resume-ssl", "--glob", "--help", "--host-directories",
		"--hsts", "--html-extension", "--htmlify", "--http-keep-alive", "--https-only", "--if-modified-since",
		"--ignore-case", "--ignore-length", "--inet4-only", "--inet6-only", "--iri", "--keep-badhash",
		"--keep-session-cookies", "--mirror", "--netrc", "--no-adjust-extension", "--no-ask-password",
		"--no-auth-no-challenge", "--no-background", "--no-backup-converted", "--no-backups", "--no-cache",
		"--no-check-certificate", "--no-clobber", "--no-config", "--no-content-disposition", "--no-content-on-error",
		"--no-continue", "--no-convert-file-only", "--no-convert-links", "--no-cookies", "--no-debug", "--no-delete-after",
		"--no-directories", "--no-dns-cache", "--no-follow-ftp", "--no-force-directories", "--no-force-html",
		"--no-ftps-clear-data-connection", "--no-ftps-fallback-to-ftp", "--no-ftps-implicit", "--no-ftps-resume-ssl",
		"--no-glob", "--no-host-directories", "--no-hsts", "--no-html-extension", "--no-htmlify", "--no-http-keep-alive",
		"--no-https-only", "--no-if-modified-since", "--no-ignore-case", "--no-ignore-length", "--no-inet4-only",
		"--no-inet6-only", "--no-iri", "--no-keep-badhash", "--no-keep-session-cookies", "--no-mirror", "--no-netrc",
		"--no-no-clobber", "--no-no-config", "--no-no-parent", "--no-page-requisites", "--no-parent", "--no-passive-ftp",
		"--no-preserve-permissions", "--no-protocol-directories", "--no-proxy", "--no-quiet", "--no-random-wait",
		"--no-recursive", "--no-relative", "--no-remove-listing", "--no-report-speed", "--no-restrict-file-names",
		"--no-retr-symlinks", "--no-retry-connrefused", "--no-retry-on-host-error", "--no-save-headers",
		"--no-server-response", "--no-show-progress", "--no-span-hosts", "--no-spider", "--no-strict-comments",
		"--no-timestamping", "--no-trust-server-names", "--no-unlink", "--no-use-server-timestamps", "--no-verbose",
		"--no-warc-cdx", "--no-warc-compression", "--no-warc-digests", "--no-warc-keep-log", "--no-xattr",
		"--page-requisites", "--parent", "--passive-ftp", "--preserve-permissions", "--protocol-directories", "--proxy",
		"--quiet", "--random-wait", "--recursive", "--relative", "--remove-listing", "--report-speed",
		"--restrict-file-names", "--retr-symlinks", "--retry-connrefused", "--retry-on-host-error", "--save-headers",
		"--server-response", "--show-progress", "--span-hosts", "--spider", "--strict-comments", "--timestamping",
		"--trust-server-names", "--unlink", "--use-server-timestamps", "--verbose", "--version", "--warc-cdx",
		"--warc-compression", "--warc-digests", "--warc-keep-log", "--xattr",
	}}
)

var hostTools = map[string]hostTool{
	"nmap": {positional: true, valueFlags: []string{
		"-p", "-oN", "-oX", "-oG", "-oA", "-oS", "-oM", "-iL", "-iR", "-e", "-g", "-D", "-S", "-sI",
		"--source-port", "--script", "--script-args", "--script-args-file", "--exclude", "--excludefile",
		"--top-ports", "--port-ratio", "--min-rate", "--max-rate", "--max-retries", "--host-timeout",
		"--scan-delay", "--max-scan-delay", "--min-hostgroup", "--max-hostgroup", "--min-parallelism",
		"--max-parallelism", "--min-rtt-timeout", "--max-rtt-timeout", "--initial-rtt-timeout",
		"--data-length", "--data", "--data-string", "--ttl", "--datadir", "--stylesheet", "--resume",
		"--version-intensity", "--dns-servers", "--spoof-mac", "--mtu", "--proxies",
	}},
	"dig":        {positional: true, hostFlags: []string{"-q"}, valueFlags: []string{"-b", "-c", "-f", "-k", "-p", "-t", "-x", "-y"}},
	"host":       {positional: true, bundled: true, valueFlags: []string{"-c", "-N", "-R", "-t", "-W", "-m"}},
	"nslookup":   {positional: true},
	"nc":         ncTool,
	"ncat":       ncTool,
	"netcat":     ncTool,
	"ssh":        {positional: true, firstOnly: true, bundled: true, sshOptions: true, sshConfig: true, hostFlags: []string{"-J"}, valueFlags: []string{"-B", "-b", "-c", "-D", "-E", "-e", "-F", "-I", "-i", "-L", "-l", "-m", "-O", "-o", "-P", "-p", "-Q", "-R", "-S", "-W", "-w"}},
	"scp":        scpTool,
	"sftp":       sftpTool,
	"rsync":      rsyncTool,
	"ping":       pingTool,
	"ping6":      pingTool,
	"traceroute": traceTool,
	"tracepath":  traceTool,
	"mtr":        mtrTool,
	"whois":      {positional: true, bundled: true, hostFlags: []string{"-h"}, valueFlags: []string{"-p", "-s", "-T", "-i", "-g"}},
	"nuclei":     {hostFlags: []string{"-u", "-target", "--target", "-p", "-proxy", "--proxy"}},
	"ffuf":       {hostFlags: []string{"-u", "-x", "-replay-proxy"}},
	"curl":       curlTool,
	"wget":       wgetTool,
	"git":        {bundled: true, settingFlags: []string{"-c", "--config"}},
	"pip":        pipHostTool,
	"pip3":       pipHostTool,
	"sqlmap":     {hostFlags: []string{"--proxy"}},
	"psql":       {positional: true, bundled: true, hosts: pgHosts, hostFlags: []string{"-h", "--host"}, valueFlags: []string{"-c", "-d", "-f", "-v", "-L", "-o", "-F", "-P", "-R", "-T", "-p", "-U", "--command", "--dbname", "--file", "--set", "--variable", "--log-file", "--output", "--field-separator", "--pset", "--record-separator", "--table-attr", "--port", "--username"}},
	"pg_dump": {positional: true, bundled: true, hosts: pgHosts, hostFlags: []string{"-h", "--host"}, valueFlags: []string{
		"-d", "-E", "-f", "-F", "-j", "-n", "-N", "-p", "-S", "-t", "-T", "-U", "-Z", "-e",
		"--dbname", "--encoding", "--file", "--format", "--jobs", "--schema", "--exclude-schema", "--port", "--superuser",
		"--table", "--exclude-table", "--username", "--compress", "--extension", "--exclude-extension", "--role",
		"--lock-wait-timeout", "--exclude-table-data", "--section", "--snapshot", "--filter", "--table-and-children",
		"--exclude-table-and-children", "--exclude-table-data-and-children", "--rows-per-insert", "--extra-float-digits",
	}},
	"pg_dumpall": {positional: true, bundled: true, hosts: pgHosts, hostFlags: []string{"-h", "--host"}, valueFlags: []string{"-f", "-d", "-E", "-l", "-p", "-S", "-U", "--file", "--dbname", "--encoding", "--database", "--port", "--superuser", "--username", "--role", "--lock-wait-timeout", "--exclude-database", "--extra-float-digits", "--rows-per-insert", "--filter"}},
	"pg_restore": {positional: true, bundled: true, hosts: pgHosts, hostFlags: []string{"-h", "--host"}, valueFlags: []string{
		"-d", "-f", "-F", "-I", "-j", "-L", "-n", "-N", "-P", "-p", "-S", "-t", "-T", "-U", "-e",
		"--dbname", "--file", "--format", "--index", "--jobs", "--use-list", "--schema", "--exclude-schema", "--function",
		"--port", "--superuser", "--table", "--trigger", "--username", "--role", "--section", "--filter",
	}},
	"mysql":      mysqlTool,
	"mariadb":    mysqlTool,
	"redis-cli":  redisTool,
	"valkey-cli": redisTool,
	"mongosh":    mongoTool,
	"mongo":      mongoTool,
	"socat":      {positional: true, hosts: socatHosts, valueFlags: []string{"-b", "-t", "-T", "-L", "-W", "-lf", "-lp"}},
}

// mysql's -p takes a password only when joined to it, as -psecret, and -P
// is the port.
var mysqlTool = hostTool{bundled: true, hostFlags: []string{"-h", "--host"}, optionalFlags: []string{"-p", "-#"}, valueFlags: []string{
	"-D", "-e", "-P", "-S", "-u",
	"--database", "--execute", "--port", "--socket", "--user", "--defaults-file", "--defaults-extra-file",
	"--defaults-group-suffix", "--login-path", "--init-command", "--default-character-set", "--character-sets-dir",
	"--protocol", "--ssl-ca", "--ssl-capath", "--ssl-cert", "--ssl-cipher", "--ssl-key", "--ssl-crl", "--ssl-crlpath",
	"--ssl-mode", "--tls-version", "--tls-ciphersuites", "--plugin-dir", "--default-auth", "--server-public-key-path",
	"--max-allowed-packet", "--net-buffer-length", "--connect-timeout", "--max-join-size", "--select-limit",
	"--delimiter", "--prompt", "--tee", "--bind-address", "--load-data-local-dir",
}}

// redis-cli does not bundle short options; -p is its port.
var redisTool = hostTool{hostFlags: []string{"-h"}, valueFlags: []string{
	"-p", "-s", "-a", "-u", "-n", "-r", "-i", "-d", "-D", "-t",
	"--user", "--pass", "--sni", "--cacert", "--cacertdir", "--cert", "--key", "--tls-ciphers", "--tls-ciphersuites",
	"--rdb", "--functions-rdb", "--pipe-timeout", "--eval", "--pattern", "--quoted-pattern", "--count", "--memkeys-samples",
}}

var mongoTool = hostTool{positional: true, hosts: mongoHosts, valueFlags: []string{
	"--host", "--port", "-u", "-p", "-f", "--username", "--password", "--authenticationDatabase", "--authenticationMechanism",
	"--eval", "--file", "--tlsCAFile", "--tlsCertificateKeyFile", "--tlsCertificateKeyFilePassword", "--tlsCRLFile",
	"--tlsDisabledProtocols", "--apiVersion", "--awsAccessKeyId", "--awsSecretAccessKey", "--awsSessionToken",
	"--gssapiServiceName", "--sspiHostnameCanonicalization", "--sspiRealmOverride", "--keyVaultNamespace", "--kmsURL",
	"--cryptSharedLibPath", "--oidcRedirectUri", "--oidcFlows", "--browser", "--jsContext",
}}

var conninfoEquals = regexp.MustCompile(`\s*=\s*`)

// pgHosts reads the hosts of a libpq connection string given as the
// database: the host and hostaddr of a conninfo string, such as psql
// 'host=db.corp dbname=x', and of a postgres:// or postgresql:// URL's
// query, and each host of the URL's own host list.
func pgHosts(flag, val string) []string {
	if flag != "" && flag != "-d" && flag != "--dbname" {
		return nil
	}
	var out []string
	if strings.HasPrefix(val, "postgres://") || strings.HasPrefix(val, "postgresql://") {
		u, err := url.Parse(val)
		if err != nil {
			return nil
		}
		out = strings.Split(u.Host, ",")
		for _, k := range []string{"host", "hostaddr"} {
			for _, v := range u.Query()[k] {
				out = append(out, strings.Split(v, ",")...)
			}
		}
		return out
	}
	for _, f := range strings.Fields(conninfoEquals.ReplaceAllString(val, "=")) {
		if k, v, ok := strings.Cut(f, "="); ok && (k == "host" || k == "hostaddr") {
			out = append(out, strings.Split(strings.Trim(v, "'"), ",")...)
		}
	}
	return out
}

// mongoHosts reads the host of an address, such as 127.1/db, and each host
// of --host, which may name a replica set as set/host:port,....
func mongoHosts(flag, val string) []string {
	switch flag {
	case "":
		return []string{val}
	case "--host":
		if i := strings.LastIndexByte(val, '/'); i >= 0 {
			val = val[i+1:]
		}
		return strings.Split(val, ",")
	}
	return nil
}

// socatHosts reads the host of a socat address that connects, such as
// TCP:host:port or OPENSSL:host:port, and the proxy and host of a SOCKS or
// PROXY address, proxy:host:port.
func socatHosts(flag, val string) []string {
	typ, rest, ok := strings.Cut(val, ":")
	if flag != "" || !ok {
		return nil
	}
	_, rest = socatParams(rest)
	switch strings.ToUpper(typ) {
	case "TCP", "TCP4", "TCP6", "TCP-CONNECT", "TCP4-CONNECT", "TCP6-CONNECT",
		"UDP", "UDP4", "UDP6", "UDP-CONNECT", "UDP4-CONNECT", "UDP6-CONNECT", "UDP-SENDTO", "UDP4-SENDTO", "UDP6-SENDTO",
		"UDP-DATAGRAM", "UDP4-DATAGRAM", "UDP6-DATAGRAM", "IP-SENDTO", "IP4-SENDTO", "IP6-SENDTO", "IP-DATAGRAM", "IP4-DATAGRAM", "IP6-DATAGRAM",
		"SCTP", "SCTP4", "SCTP6", "SCTP-CONNECT", "SCTP4-CONNECT", "SCTP6-CONNECT", "DCCP-CONNECT", "DCCP4-CONNECT", "DCCP6-CONNECT",
		"OPENSSL", "OPENSSL-CONNECT", "SSL", "OPENSSL-DTLS-CLIENT":
		return []string{rest}
	case "SOCKS", "SOCKS4", "SOCKS4A", "SOCKS5", "SOCKS5-CONNECT", "PROXY", "PROXY-CONNECT":
		proxy, target, _ := strings.Cut(rest, ":")
		return []string{proxy, target}
	}
	return nil
}

// socatParams is s, what follows a socat address's type, up to the comma
// that starts its options, which socat finds outside quotes, brackets and
// \ escapes: as written, and with those quotes and escapes removed, as
// socat 1.7.4 and later read it.
func socatParams(s string) (raw, plain string) {
	var b strings.Builder
	var quote byte
	depth := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s):
			i++
			b.WriteByte(s[i])
		case quote != 0:
			if c == quote {
				quote = 0
			} else {
				b.WriteByte(c)
			}
		case c == '"' || c == '\'':
			quote = c
		case c == ',' && depth == 0:
			return s[:i], b.String()
		default:
			switch c {
			case '(', '[', '{':
				depth++
			case ')', ']', '}':
				depth = max(0, depth-1)
			}
			b.WriteByte(c)
		}
	}
	return s, b.String()
}

// labTLDs are names outside the public suffix list that labs and internal
// networks use for hosts.
var labTLDs = []string{"test", "example", "invalid", "localhost", "local", "localdomain", "internal", "intranet", "lan", "corp", "home", "private", "htb", "thm"}

var (
	hostName   = regexp.MustCompile(`(?i)^(?:[a-z0-9_](?:[a-z0-9_-]*[a-z0-9])?\.)+[a-z](?:[a-z0-9-]*[a-z0-9])?$`)
	hostLabels = regexp.MustCompile(`(?i)^[a-z0-9_](?:[a-z0-9_-]*[a-z0-9])?(?:\.[a-z0-9_](?:[a-z0-9_-]*[a-z0-9])?)*$`)
	sshToken   = regexp.MustCompile(`%.`)
)

// sshSystemConfig is the system-wide config ssh reads after the user's.
var sshSystemConfig = "/etc/ssh/ssh_config"

// maxSSHConfigFiles bounds how many ssh config files one command's check
// opens and how many Include patterns it expands, maxSSHIncludeDepth how
// deep Include lines are followed, maxHostScanNesting how deep it reads
// command lines inside command lines, such as a ProxyCommand in rsync -e,
// and maxCanonicalDomains how many distinct CanonicalDomains it takes, the
// most ssh accepts on one line.
const (
	maxSSHConfigFiles   = 8
	maxSSHIncludeDepth  = 4
	maxHostScanNesting  = 8
	maxCanonicalDomains = 32
)

// rshEnv are the variables whose value rsync runs as a command line to reach
// the remote host.
var rshEnv = []string{"RSYNC_RSH=", "RSYNC_CONNECT_PROG="}

// hostScan finds the bare host names the network tools in commands are
// given, calling add for each, and reads the ssh config files they load with
// read, which reads a file for the gate, at most maxSSHConfigFiles of them.
// A relative path is below ws.Cwd. limited is set when it leaves out config
// or a command line past one of its bounds. system is set while it reads
// the system config, defaults once it has read the default configs, and
// canonicalize, domains and dests collect what canonicalHosts needs. proxies
// are how the command gave the workspace's own proxies as proxies.
type hostScan struct {
	ws           Workspace
	add          func(string)
	read         func(path string) ([]byte, bool)
	files        int
	includes     int
	nesting      int
	text         int
	seen         map[string]bool
	limited      bool
	system       bool
	defaults     bool
	canonicalize bool
	domains      []string
	dests        []string
	proxies      map[proxyUse]bool
}

// command calls add for the hosts the network tools in cmd name and the
// hosts of the /dev/tcp and /dev/udp paths bash connects to.
func (s *hostScan) command(cmd string) {
	if s.nesting == maxHostScanNesting {
		s.limited = true
		return
	}
	s.nesting++
	defer func() { s.nesting-- }()
	if s.nesting > 1 {
		if s.text += len(cmd); s.text > maxNestedText {
			s.limited = true
			return
		}
	}
	segs := shellPipeline(cmd)
	for i, seg := range segs {
		s.limited = s.limited || seg.limited
		for _, w := range seg.words {
			if v, ok := strings.CutPrefix(w, "SSH_CONFIG="); ok {
				s.cmdConfig(v)
			}
			for _, env := range rshEnv {
				if v, ok := strings.CutPrefix(w, env); ok {
					s.command(v)
				}
			}
			for _, dev := range []string{"/dev/tcp/", "/dev/udp/"} {
				if _, v, ok := strings.Cut(w, dev); ok {
					h, port, _ := strings.Cut(v, "/")
					if port, _, _ = strings.Cut(port, "/"); !s.ws.ownProxy(h, port) {
						hostWord(h, s.add)
					}
				}
			}
			if name, v, ok := strings.Cut(w, "="); ok && proxyVar(name) {
				for _, h := range strings.Split(v, ",") {
					s.host(h, &proxyUse{prefix: name + "="})
				}
			}
		}
		lines, _, _ := stdinScripts(segs, i)
		for _, l := range lines {
			s.command(l)
		}
		for words := seg.words; len(words) > 0; {
			prog, args := simpleCommand(words)
			if inner, ok := inlineCommand(prog, args); ok {
				s.command(inner)
			}
			for _, name := range commandNames(prog) {
				if tool, ok := hostTools[name]; ok {
					s.toolArgs(tool, args)
				}
			}
			if hasName(prog, "parallel") {
				s.parallelLogins(args)
			}
			if hasName(prog, "git") {
				s.gitArgs(args)
			}
			words = wrapped(prog, args)
		}
	}
}

// toolArgs calls add for the hosts a network tool's arguments name.
func (s *hostScan) toolArgs(tool hostTool, args []string) {
	defaults, connects := tool.sshConfig, false
	add := s.add
	for _, a := range args {
		f, _, _ := strings.Cut(a, "=")
		if tool.bundled && strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") {
			f, _, _ = shortFlag(a, tool.listenFlags, tool.optionalFlags, tool.hostFlags, tool.valueFlags, tool.shellFlags)
		}
		if slices.Contains(tool.listenFlags, f) {
			add = func(t string) {
				if a, err := netip.ParseAddr(t); err != nil || !a.Unmap().IsUnspecified() {
					s.add(t)
				}
			}
			break
		}
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			word := a
			if tool.longs != nil && strings.HasPrefix(a, "--") {
				a = longOption(a, tool.longs, tool.hostFlags, tool.valueFlags, tool.settingFlags)
			}
			flag, val, hasVal := strings.Cut(a, "=")
			if tool.bundled && !strings.HasPrefix(a, "--") {
				flag, val, hasVal = shortFlag(a, tool.optionalFlags, tool.hostFlags, tool.valueFlags, tool.shellFlags, tool.settingFlags)
			}
			ssh := tool.sshOptions && (flag == "-o" || flag == "-F")
			host := slices.Contains(tool.hostFlags, flag)
			shell := slices.Contains(tool.shellFlags, flag)
			setting := slices.Contains(tool.settingFlags, flag)
			route := slices.Contains(tool.routeFlags, flag)
			if !ssh && !host && !shell && !setting && !route && !slices.Contains(tool.valueFlags, flag) {
				continue
			}
			if ssh && flag == "-F" {
				defaults = false
			}
			if !hasVal {
				if i+1 == len(args) {
					continue
				}
				i++
				val = args[i]
			}
			switch {
			case ssh && flag == "-o":
				s.sshOption(val, 0)
			case ssh && val != "none":
				s.cmdConfig(val)
			case host && tool.sshConfig:
				for _, h := range strings.Split(val, ",") {
					s.dest(h)
				}
			case host && tool.globs && flag == "--url":
				s.curlURL(val)
			case host:
				use := &proxyUse{prefix: word, sep: true}
				if hasVal {
					use = &proxyUse{prefix: word[:len(word)-len(val)]}
				}
				for _, h := range strings.Split(val, ",") {
					s.host(h, use)
				}
			case shell:
				s.command(val)
			case setting:
				s.proxySetting(val)
			case route:
				s.route(val)
			case tool.hosts != nil:
				for _, h := range tool.hosts(flag, val) {
					s.host(h, nil)
				}
			}
			continue
		}
		if !tool.positional || strings.HasPrefix(a, "+") {
			continue
		}
		if tool.remotePaths {
			if h, ok := remoteHost(a); ok {
				a = h
			} else if !tool.firstOnly {
				continue
			}
		}
		switch a = strings.TrimPrefix(a, "@"); {
		case tool.sshConfig:
			connects = true
			s.dest(a)
		case tool.globs:
			s.curlURL(a)
		case tool.hosts != nil:
			for _, h := range tool.hosts("", a) {
				s.host(h, nil)
			}
		case tool.urls:
			s.host(a, nil)
		default:
			hostWord(a, add)
		}
		if tool.firstOnly {
			break
		}
	}
	if defaults && connects {
		s.defaultConfigs()
	}
}

// proxyVar reports whether name, in any case, is ALL_PROXY or a
// <scheme>_PROXY variable, such as HTTPS_PROXY or FTP_PROXY, whose value is
// the proxy curl and wget use for that scheme.
func proxyVar(name string) bool {
	scheme, ok := strings.CutSuffix(strings.ToUpper(name), "_PROXY")
	if !ok || scheme == "" || scheme == "NO" || scheme == "USE" {
		return false
	}
	return !strings.ContainsFunc(scheme, func(r rune) bool {
		return (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '+' && r != '-' && r != '.'
	})
}

// host calls add for the host of w, a URL or a host:port that may lack its
// scheme, as curl reads it. Given use, w is the value of a proxy option or
// variable, and when it is one of the workspace's own proxies with its port
// use is noted in proxies instead, for findTargets. An own proxy in a URL
// is skipped, as extractTargets skips it.
func (s *hostScan) host(w string, use *proxyUse) {
	if strings.Contains(w, "://") {
		if h, port, ok := urlHostPort(w); ok && !s.ws.ownProxy(h, port) {
			s.add(h)
		}
		return
	}
	w = authority(w)
	if d, err := url.PathUnescape(w); err == nil {
		w = authority(d)
	}
	if h, port, err := net.SplitHostPort(w[strings.LastIndexByte(w, '@')+1:]); err == nil && use != nil && s.ws.ownProxy(h, port) {
		if s.proxies == nil {
			s.proxies = map[proxyUse]bool{}
		}
		s.proxies[*use] = true
		return
	}
	hostWord(w, s.add)
}

// route calls add for where a curl --resolve or --connect-to value sends
// traffic: the addresses past its first two fields, or the host, an empty
// one meaning the URL's own.
func (s *hostScan) route(v string) {
	v = strings.TrimLeft(v, "+-")
	for range 2 {
		if strings.HasPrefix(v, "[") {
			_, v, _ = strings.Cut(v, "]")
		}
		var ok bool
		if _, v, ok = strings.Cut(v, ":"); !ok {
			return
		}
	}
	for _, h := range strings.Split(v, ",") {
		if h != "" && h[0] != ':' {
			s.host(h, nil)
		}
	}
}

// proxySetting calls add for the proxy host a wget -e command or a git -c
// setting, key=value, gives, when its key names one: http_proxy,
// https_proxy or ftp_proxy as wget reads them, ignoring case, _ and -, or a
// git key ending in .proxy, such as http.proxy.
func (s *hostScan) proxySetting(kv string) {
	k, v, ok := strings.Cut(kv, "=")
	if !ok {
		return
	}
	k = strings.ToLower(strings.TrimSpace(k))
	if slices.Contains([]string{"httpproxy", "httpsproxy", "ftpproxy"}, strings.NewReplacer("_", "", "-", "").Replace(k)) || strings.HasSuffix(k, ".proxy") {
		s.host(strings.TrimSpace(v), &proxyUse{prefix: kv[:len(kv)-len(strings.TrimLeft(v, " \t"))]})
	}
}

// authority is w up to a path, query or fragment, as a URL given without a
// scheme ends its authority, so in evil.com#@127.0.0.1 the host is
// evil.com, as curl reads it.
func authority(w string) string {
	if i := strings.IndexAny(w, "/?#"); i >= 0 {
		return w[:i]
	}
	return w
}

// dest calls add for an ssh destination or HostName, which ssh
// canonicalizes too, as hostWord does, and keeps its
// name, minus a user@ prefix and a :port suffix, for canonicalHosts: up to
// one more than maxScopeTargets distinct names, since that many with a
// valid CanonicalDomains entry already name more targets than the gate
// checks.
func (s *hostScan) dest(w string) {
	hostWord(w, s.add)
	if strings.Contains(w, "://") || strings.Contains(w, "[") {
		return
	}
	if i := strings.LastIndexByte(w, '@'); i >= 0 {
		w = w[i+1:]
	}
	w, _, _ = strings.Cut(w, ":")
	w = strings.ToLower(w)
	if _, err := netip.ParseAddr(w); err == nil || !hostLabels.MatchString(w) || slices.Contains(s.dests, w) || len(s.dests) > maxScopeTargets {
		return
	}
	s.dests = append(s.dests, w)
}

// defaultConfigs reads, once per scan, the configs ssh loads when no -F is
// given: the user config, ~/.ssh/config, then the system config. ssh takes ~
// from the passwd entry, the workspace for an executor account, else the
// server user's home, while HOME is the directory the command starts in,
// so below Cwd and Root are both read. A default that does not exist does
// not count against the read caps, so it denies no ordinary command; each
// costs one lstat of a fixed path.
func (s *hostScan) defaultConfigs() {
	if s.defaults {
		return
	}
	s.defaults = true
	var homes []string
	if !s.ws.Drop {
		if h, err := os.UserHomeDir(); err == nil {
			homes = append(homes, h)
		}
	}
	for _, h := range append(homes, s.ws.Cwd, s.ws.Root) {
		if h == "" {
			continue
		}
		if p := filepath.Join(h, ".ssh", "config"); exists(p, s.ws) {
			s.config(p, 0)
		}
	}
	if exists(sshSystemConfig, s.ws) {
		s.system = true
		s.config(sshSystemConfig, 0)
		s.system = false
	}
}

// exists reports whether p exists as the command sees it. With ws.Drop, a
// path the executor cannot reach counts as missing, since its tool could not
// read it either, and any other failure as present, so the read that follows
// fails closed.
func exists(p string, ws Workspace) bool {
	_, err := statAs(ws, p, os.Lstat)
	if !ws.Drop {
		return err == nil
	}
	return err == nil || !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) && !errors.Is(err, fs.ErrPermission) && !errors.Is(err, syscall.ENAMETOOLONG)
}

// asCommand runs fn as the command's user: the executor with ws.Drop, else
// the server's own.
func asCommand(ws Workspace, fn func() error) error {
	if ws.Drop {
		return asExecutor(ws.UID, ws.GID, fn)
	}
	return fn()
}

// statAs is stat of path, run as the command's user.
func statAs(ws Workspace, path string, stat func(string) (fs.FileInfo, error)) (fs.FileInfo, error) {
	var fi fs.FileInfo
	err := asCommand(ws, func() (err error) {
		fi, err = stat(path)
		return err
	})
	return fi, err
}

// canonicalHosts calls add for the names ssh canonicalizes a destination
// to, <host>.<domain> for each CanonicalDomains entry, when an option or
// config file the scan read sets CanonicalizeHostname yes or always.
func (s *hostScan) canonicalHosts() {
	if !s.canonicalize {
		return
	}
	for _, h := range s.dests {
		for _, d := range s.domains {
			hostWord(h+"."+d, s.add)
		}
	}
}

// cmdConfig reads the ssh config file a command names.
func (s *hostScan) cmdConfig(p string) {
	for _, path := range s.cmdPaths(p) {
		s.config(path, 0)
	}
}

// cmdPaths are the files a path a command names may be, as the shell
// expands it: a relative path or a leading ~+/ is below Cwd, a leading ~/
// is below the command's HOME, the directory it starts in, so both Cwd and
// Root, and ~user/ is below that account's home.
func (s *hostScan) cmdPaths(p string) []string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		paths := []string{s.ws.path(rest)}
		if s.ws.Root != "" {
			paths = append(paths, filepath.Join(s.ws.Root, rest))
		}
		return paths
	}
	if rest, ok := strings.CutPrefix(p, "~+/"); ok {
		p = rest
	}
	return []string{s.ws.path(userHome(p))}
}

// gitGlobalValues are git's options before its subcommand that take the
// next word as their value; any other option there is read as taking none.
var gitGlobalValues = []string{"-C", "-c", "--git-dir", "--work-tree", "--namespace", "--attr-source", "--config-env", "--super-prefix"}

// gitValues are the options of the git subcommands that name a repository
// that take the next word as their value.
var gitValues = map[string][]string{
	"clone": {"-b", "-c", "-j", "-o", "-u", "--branch", "--bundle-uri", "--config", "--depth", "--filter", "--jobs", "--origin",
		"--ref-format", "--reference", "--reference-if-able", "--revision", "--separate-git-dir", "--server-option",
		"--shallow-exclude", "--shallow-since", "--template", "--upload-pack"},
	"fetch": {"-j", "-o", "--deepen", "--depth", "--filter", "--jobs", "--negotiation-tip", "--refmap", "--server-option",
		"--shallow-exclude", "--shallow-since", "--upload-pack"},
	"pull": {"-j", "-o", "-s", "-X", "--deepen", "--depth", "--filter", "--jobs", "--negotiation-tip", "--refmap",
		"--server-option", "--shallow-exclude", "--shallow-since", "--strategy", "--strategy-option", "--upload-pack"},
	"push":      {"-o", "--exec", "--push-option", "--receive-pack", "--repo"},
	"ls-remote": {"-o", "--server-option", "--sort", "--upload-pack"},
	"archive":   {"-o", "--add-file", "--add-virtual-file", "--exec", "--format", "--output", "--prefix", "--remote"},
	"remote":    {"-m", "-t"},
	"submodule": {"-b", "--branch", "--depth", "--name", "--reference"},
}

// gitArgs calls add for the host of the repository a git command names as
// an scp-style [user@]host:path, which git reaches over ssh, and reads the
// default ssh config then: the first operand of clone, fetch, pull, push
// and ls-remote, the URL of remote add and set-url and of submodule add,
// and the value of push --repo and archive --remote. The operands after a
// repository are refspecs or paths, not hosts. A URL with a scheme is left
// to the text scan.
func (s *hostScan) gitArgs(args []string) {
	i := 0
	for ; i < len(args) && strings.HasPrefix(args[i], "-"); i++ {
		if slices.Contains(gitGlobalValues, args[i]) {
			i++
		}
	}
	if i >= len(args) {
		return
	}
	verb := args[i]
	values, ok := gitValues[verb]
	if !ok {
		return
	}
	var ops []string
	for j := i + 1; j < len(args); j++ {
		a := args[j]
		if a == "--" {
			ops = append(ops, args[j+1:]...)
			break
		}
		if len(a) < 2 || a[0] != '-' {
			ops = append(ops, a)
			continue
		}
		name, val, hasVal := strings.Cut(a, "=")
		if a[1] != '-' {
			// Short options bundle, as in -fu or -bmain.
			name, val, hasVal = a, "", false
			for k := 1; k < len(a); k++ {
				if slices.Contains(values, "-"+a[k:k+1]) {
					name, val, hasVal = "-"+a[k:k+1], a[k+1:], k+1 < len(a)
					break
				}
			}
		}
		if !hasVal && slices.Contains(values, name) && j+1 < len(args) {
			j++
			val, hasVal = args[j], true
		}
		if hasVal && len(name) > 4 && (verb == "push" && strings.HasPrefix("--repo", name) || verb == "archive" && strings.HasPrefix("--remote", name)) {
			s.gitRemote(val)
		}
	}
	switch {
	case len(ops) == 0:
	case verb == "remote" && (ops[0] == "add" || ops[0] == "set-url") && len(ops) > 2:
		s.gitRemote(ops[2])
	case verb == "submodule" && ops[0] == "add" && len(ops) > 1:
		s.gitRemote(ops[1])
	case verb != "remote" && verb != "submodule" && verb != "archive":
		s.gitRemote(ops[0])
	}
}

// gitRemote calls add for the host of r when it is an scp-style remote,
// and reads the default ssh config.
func (s *hostScan) gitRemote(r string) {
	if strings.Contains(r, "://") {
		return
	}
	if h, ok := remoteHost(r); ok {
		s.dest(h)
		s.defaultConfigs()
	}
}

// maxCurlURLs bounds how many URLs the gate reads from one curl URL's {}
// sets.
const maxCurlURLs = 256

// curlURL calls add for the hosts of a curl URL, with its {a,b} sets
// expanded as curl's globbing does, even under -g, which leaves them as an
// unresolvable host. It sets limited when the URL expands past
// maxCurlURLs or a host holds a [] range, which the gate does not expand.
func (s *hostScan) curlURL(u string) {
	urls, ok := curlGlob(u)
	if !ok {
		s.limited = true
		return
	}
	for _, u := range urls {
		auth := u
		if _, rest, found := strings.Cut(u, "://"); found {
			auth = rest
		}
		if i := strings.IndexAny(auth, "/?#"); i >= 0 {
			auth = auth[:i]
		}
		auth = auth[strings.LastIndexByte(auth, '@')+1:]
		if i := strings.IndexByte(auth, '['); i >= 0 {
			v6, _, _ := strings.Cut(auth[1:], "]")
			if _, err := netip.ParseAddr(v6); i > 0 || err != nil {
				s.limited = true
				return
			}
		}
		s.host(u, nil)
	}
}

// curlGlob expands the {a,b} sets in u, with \ escaping a brace or comma,
// into at most maxCurlURLs URLs of at most maxBraceText bytes in all; ok is
// false past that.
func curlGlob(u string) (urls []string, ok bool) {
	parts := [][]string{}
	n := 1
	var b strings.Builder
	for i := 0; i < len(u); i++ {
		switch {
		case u[i] == '\\' && i+1 < len(u) && strings.IndexByte("{},[]", u[i+1]) >= 0:
			i++
			b.WriteByte(u[i])
		case u[i] == '{':
			end := strings.IndexByte(u[i:], '}')
			if end < 0 {
				b.WriteString(u[i:])
				i = len(u)
				break
			}
			alts := strings.Split(u[i+1:i+end], ",")
			if n *= len(alts); n > maxCurlURLs || n*len(u) > maxBraceText {
				return nil, false
			}
			parts = append(parts, []string{b.String()}, alts)
			b.Reset()
			i += end
		default:
			b.WriteByte(u[i])
		}
	}
	parts = append(parts, []string{b.String()})
	urls = []string{""}
	for _, p := range parts {
		next := make([]string, 0, len(urls)*len(p))
		for _, u := range urls {
			for _, alt := range p {
				next = append(next, u+alt)
			}
		}
		urls = next
	}
	return urls, true
}

// parallelLogins calls add for the hosts GNU parallel's -S or --sshlogin
// values and --slf or --sshloginfile files name, and reads the command
// line its --ssh option gives.
func (s *hostScan) parallelLogins(args []string) {
	opts, _, _, _ := parallelArgs(args)
	for _, o := range opts {
		switch o[0] {
		case "-S", "--sshlogin":
			for _, l := range strings.Split(o[1], ",") {
				s.sshLogin(l)
			}
		case "--slf", "--sshloginfile", "--sshlogin-file":
			s.loginFile(o[1])
		case "--ssh":
			s.command(o[1])
		}
	}
}

// sshLogin calls add for the host of a GNU parallel sshlogin,
// [@hostgroups/][ncpus/]sshlogin, which parallel reaches over ssh: : is the
// local machine, .. the logins in ~/.parallel/sshloginfile, and one with a
// blank the ssh command line to run, such as ssh -p 2222 host.
func (s *hostScan) sshLogin(l string) {
	l = strings.TrimSpace(l)
	if strings.HasPrefix(l, "@") {
		_, l, _ = strings.Cut(l, "/")
	}
	if n, rest, ok := strings.Cut(l, "/"); ok && n != "" && strings.Trim(n, "0123456789") == "" {
		l = rest
	}
	switch {
	case l == "" || l == ":":
	case l == "..":
		s.loginFile("~/.parallel/sshloginfile")
	case strings.ContainsAny(l, " \t"):
		s.command(l)
	default:
		s.dest(l)
		s.defaultConfigs()
	}
}

// loginFile reads a GNU parallel sshloginfile, one sshlogin a line, which
// counts against the ssh config files the scan reads.
func (s *hostScan) loginFile(p string) {
	for _, path := range s.cmdPaths(p) {
		if s.seen[path] || !exists(path, s.ws) {
			continue
		}
		if s.files >= maxSSHConfigFiles {
			s.limited = true
			return
		}
		if s.seen == nil {
			s.seen = map[string]bool{}
		}
		s.seen[path] = true
		s.files++
		data, ok := s.read(path)
		if !ok {
			continue
		}
		for line := range strings.SplitSeq(string(data), "\n") {
			if line = strings.TrimSpace(line); line != "" && line[0] != '#' {
				s.sshLogin(line)
			}
		}
	}
}

// userHome expands a leading ~user/ to that account's home directory, as
// the shell and ssh do.
func userHome(p string) string {
	if !strings.HasPrefix(p, "~") {
		return p
	}
	name, rest, _ := strings.Cut(p[1:], "/")
	if name == "" || name == "+" || name == "-" {
		return p
	}
	u, err := user.Lookup(name)
	if err != nil {
		return p
	}
	return filepath.Join(u.HomeDir, rest)
}

// sshOption calls add for the hosts an ssh_config option, given as
// "Key value" or "Key=value", connects to: HostName, each ProxyJump hop, and
// the host words of the commands ProxyCommand, LocalCommand,
// KnownHostsCommand and Match exec run, where the %h and %p tokens name no
// host. A token is read as a label, so %h.evil.com still names a host below
// evil.com. Include reads the files it names, at depth, the levels of
// Include that led to the option.
func (s *hostScan) sshOption(opt string, depth int) {
	opt = strings.TrimSpace(opt)
	i := strings.IndexAny(opt, "= \t")
	if i < 0 {
		return
	}
	raw := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(opt[i:]), "="))
	val := sshToken.ReplaceAllString(raw, "x")
	switch strings.ToLower(opt[:i]) {
	case "hostname":
		s.dest(strings.Trim(val, `"'`))
	case "proxyjump":
		for _, h := range strings.Split(strings.Trim(val, `"'`), ",") {
			s.dest(strings.TrimSpace(h))
		}
	case "canonicalizehostname":
		if v := strings.ToLower(strings.Trim(raw, `"'`)); v == "yes" || v == "always" {
			s.canonicalize = true
		}
	case "canonicaldomains":
		for _, d := range strings.Fields(strings.Trim(raw, `"'`)) {
			d = strings.ToLower(strings.Trim(d, "."))
			if slices.Contains(s.domains, d) {
				continue
			}
			if len(s.domains) == maxCanonicalDomains {
				s.limited = true
				return
			}
			s.domains = append(s.domains, d)
		}
	case "proxycommand", "localcommand", "knownhostscommand":
		s.command(val)
	case "match":
		for _, seg := range shellSegments(val) {
			for j := 0; j+1 < len(seg); j++ {
				if strings.EqualFold(strings.TrimPrefix(seg[j], "!"), "exec") {
					s.command(seg[j+1])
				}
			}
		}
	case "include":
		if depth >= maxSSHIncludeDepth {
			s.limited = true
			return
		}
		for _, seg := range shellSegments(raw) {
			for _, pattern := range seg {
				s.include(pattern, depth+1)
			}
		}
	}
}

// include reads the files an Include pattern matches, in lexical order. As
// ssh does in a user config, which -F and -o are, a relative pattern is
// below ~/.ssh, where ~ is the home directory ssh looks up: the workspace,
// the executor account's home, under Drop, else the server user's, and
// ~user/ is that account's home. In the system config and the files it
// includes, a relative pattern is beside it, and ssh refuses a ~ one. Only
// the last path element may hold a wildcard, so expanding one is a single
// directory read.
func (s *hostScan) include(pattern string, depth int) {
	if s.files >= maxSSHConfigFiles || s.includes >= maxSSHConfigFiles {
		s.limited = true
		return
	}
	s.includes++
	if s.system {
		if strings.HasPrefix(pattern, "~") {
			return
		}
		if !filepath.IsAbs(pattern) {
			pattern = filepath.Join(filepath.Dir(sshSystemConfig), pattern)
		}
	}
	home := s.ws.Root
	if !s.ws.Drop {
		home, _ = os.UserHomeDir()
	}
	pattern = userHome(pattern)
	if !filepath.IsAbs(pattern) {
		if home == "" {
			return
		}
		if rest, ok := strings.CutPrefix(pattern, "~/"); ok {
			pattern = filepath.Join(home, rest)
		} else {
			pattern = filepath.Join(home, ".ssh", pattern)
		}
	}
	if strings.ContainsAny(filepath.Dir(pattern), `*?[\`) {
		s.limited = true
		return
	}
	// As the executor, so the read cap never counts files it cannot list.
	var matches []string
	err := asCommand(s.ws, func() (err error) {
		matches, err = filepath.Glob(pattern)
		return err
	})
	if err != nil {
		return
	}
	for _, m := range matches {
		s.config(m, depth)
	}
}

// config reads an ssh config file, calling add for the targets its lines
// name, as on a command line, and for the hosts its options connect to.
func (s *hostScan) config(path string, depth int) {
	if s.seen[path] {
		return
	}
	if s.files >= maxSSHConfigFiles {
		s.limited = true
		return
	}
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	s.seen[path] = true
	s.files++
	data, ok := s.read(path)
	if !ok {
		return
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		extractTargets(line, s.ws, s.add, nil)
		s.sshOption(line, depth)
	}
}

// remoteHost is the [user@]host part of an scp or rsync operand, such as
// user@host:path, [v6]:path or host::module, and false for a local path:
// as scp and rsync read it, an operand is remote when a colon comes before
// any slash.
func remoteHost(w string) (string, bool) {
	bracket := strings.HasPrefix(w, "[")
	for i := 0; i < len(w); i++ {
		switch {
		case w[i] == '@' && strings.HasPrefix(w[i+1:], "["):
			bracket = true
		case w[i] == ']' && bracket && strings.HasPrefix(w[i+1:], ":"):
			return w[:i+1], true
		case w[i] == ':' && !bracket:
			return w[:i], i > 0
		case w[i] == '/':
			return "", false
		}
	}
	return "", false
}

// shortFlag splits a bundle of short options, such as -vp or -p2222, at the
// first one in flags: that option, and the rest of the word as its value.
// Without one, it returns a whole and no value.
func shortFlag(a string, flags ...[]string) (string, string, bool) {
	for j := 1; j < len(a); j++ {
		f := a[:1] + a[j:j+1]
		for _, fs := range flags {
			if slices.Contains(fs, f) {
				return f, a[j+1:], j+1 < len(a)
			}
		}
	}
	return a, "", false
}

// hostWord adds w, minus a user@ prefix and a :port suffix, when it is an IP
// address in any form inet_aton reads, or a name that ends in a public
// suffix or a lab TLD.
func hostWord(w string, add func(string)) {
	if strings.Contains(w, "://") {
		return
	}
	w = authority(w)
	if i := strings.LastIndexByte(w, '@'); i >= 0 {
		w = w[i+1:]
	}
	if v6, _, ok := strings.Cut(w, "]"); ok && strings.HasPrefix(v6, "[") {
		w = v6[1:]
	}
	if a, err := netip.ParseAddr(strings.Trim(w, "[]")); err == nil {
		add(a.String())
		return
	}
	if ap, err := netip.ParseAddrPort(w); err == nil {
		add(ap.Addr().String())
		return
	}
	if h, _, ok := strings.Cut(w, ":"); ok {
		w = h
	}
	if a, ok := parseIPv4(w); ok {
		// A bare port or count, such as nc's 22, reads as 0.0.0.22; nothing
		// listens in 0.0.0.0/8 but 0.0.0.0 itself, which is this host.
		if a.As4()[0] == 0 && !a.IsUnspecified() {
			return
		}
		add(a.String())
		return
	}
	h := strings.ToLower(strings.TrimSuffix(w, "."))
	if h == "localhost" {
		add(h)
		return
	}
	if !hostName.MatchString(h) {
		return
	}
	suffix, icann := publicsuffix.PublicSuffix(h)
	if !icann && !strings.Contains(suffix, ".") && !slices.Contains(labTLDs, h[strings.LastIndexByte(h, '.')+1:]) {
		return
	}
	add(h)
}

// readGateFile reads a regular file of at most maxConfigFileSize for the
// gate, which runs as the server's user: never a device, FIFO or symlink,
// with ws.Drop only one the executor could open itself, its path resolved,
// checked and opened as the executor so a component it cannot search fails
// as it would for the tool, and free of symlinks, since a /proc/self link
// would let the server's thread past a directory the executor cannot
// search, and with confine, only a file below ws.Root, both checked again on
// the opened file so a path swapped after the check is not read.
func readGateFile(path string, ws Workspace, confine bool) ([]byte, bool) {
	root := ""
	if confine {
		if ws.Root == "" {
			return nil, false
		}
		root = ws.Root
	}
	if ws.Drop && (ws.UID <= 0 || ws.GID <= 0) {
		return nil, false
	}
	var fi os.FileInfo
	var f *os.File
	err := asCommand(ws, func() error {
		if root != "" || ws.Drop {
			real, err := filepath.EvalSymlinks(path)
			if err != nil {
				return err
			}
			if root != "" && !within(real, root) {
				return errors.New("outside the workspace")
			}
			path = real
		}
		var err error
		if fi, err = os.Lstat(path); err != nil {
			return err
		}
		if !fi.Mode().IsRegular() || fi.Size() > maxConfigFileSize {
			return errors.New("not a config file")
		}
		f, err = os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0) //nolint:gosec // checked above, and again on the open file
		return err
	})
	if err != nil {
		return nil, false
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !os.SameFile(fi, st) {
		return nil, false
	}
	if root != "" || ws.Drop {
		p, err := os.Readlink("/proc/self/fd/" + strconv.Itoa(int(f.Fd())))
		if err == nil && root != "" && !within(p, root) || ws.Drop && (err != nil || p != path) {
			return nil, false
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, maxConfigFileSize+1))
	if err != nil || len(data) > maxConfigFileSize {
		return nil, false
	}
	return data, true
}

// readFile reads path with readGateFile, counting the attempt whatever its
// outcome; past maxGateReads it reads nothing and sets tooManyReads, which
// blocks the command.
func (c *shellCommand) readFile(path string, confine bool) ([]byte, bool) {
	if c.reads == maxGateReads {
		c.tooManyReads = true
		return nil, false
	}
	c.reads++
	return readGateFile(path, c.ws, confine)
}

// interpreter describes how a script interpreter takes its script: a short
// option with a letter in inline, or a long option in inlineLong, means the
// code is on the command line or a module runs, so no script file follows;
// valueFlags take a value that is not the script, attached, after = or as
// the next argument, and of those, preload take a file the interpreter runs
// before the script; attached letters take the rest of their word, if any,
// and never the next argument. Short options combine getopt style, so in
// -I/lib or -Wignore the value's letters are not options.
type interpreter struct {
	inline     string
	inlineLong []string
	valueFlags []string
	preload    []string
	attached   string
}

// shortOptions reads a bundle of short options, such as -lne or -I/lib: it
// reports whether one of them takes inline code, or else the one that takes
// a value, with the rest of the word as that value.
func (in interpreter) shortOptions(a string) (inline bool, flag, val string) {
	for j := 1; j < len(a); j++ {
		c := a[j]
		switch {
		case a[0] == '-' && strings.IndexByte(in.inline, c) >= 0:
			return true, "", ""
		case slices.Contains(in.valueFlags, a[:1]+string(c)):
			return false, a[:1] + string(c), a[j+1:]
		case strings.IndexByte(in.attached, c) >= 0:
			return false, "", ""
		}
	}
	return false, "", ""
}

var (
	shellInterpreter = interpreter{
		inline:     "c",
		valueFlags: []string{"-o", "-O", "+o", "+O", "--rcfile", "--init-file"},
		preload:    []string{"--rcfile", "--init-file"},
	}
	pythonInterpreter = interpreter{inline: "cm", valueFlags: []string{"-W", "-X", "-Q", "--check-hash-based-pycs"}}
	nodeInterpreter   = interpreter{
		inline:     "ep",
		inlineLong: []string{"--eval", "--print", "--run"},
		valueFlags: []string{
			"-r", "--require", "--import", "--loader", "--experimental-loader", "-C", "--conditions",
			"--allow-fs-read", "--allow-fs-write", "--build-snapshot-config", "--cpu-prof-dir",
			"--cpu-prof-interval", "--cpu-prof-name", "--diagnostic-dir", "--disable-proto", "--disable-warning",
			"--dns-result-order", "--env-file", "--env-file-if-exists", "--experimental-config-file",
			"--experimental-default-type", "--experimental-sea-config", "--experimental-test-isolation",
			"--heap-prof-dir", "--heap-prof-interval", "--heap-prof-name", "--heapsnapshot-near-heap-limit",
			"--heapsnapshot-signal", "--icu-data-dir", "--input-type", "--debug-port", "--inspect-port",
			"--inspect-publish-uid", "--localstorage-file", "--max-http-header-size",
			"--max-old-space-size-percentage", "--network-family-autoselection-attempt-timeout",
			"--openssl-config", "--redirect-warnings", "--report-directory", "--report-dir", "--report-filename",
			"--report-signal", "--secure-heap", "--secure-heap-min", "--snapshot-blob", "--test-concurrency",
			"--test-coverage-branches", "--test-coverage-exclude", "--test-coverage-functions",
			"--test-coverage-include", "--test-coverage-lines", "--test-name-pattern", "--test-reporter",
			"--test-reporter-destination", "--test-shard", "--test-skip-pattern", "--test-timeout", "--title",
			"--tls-cipher-list", "--tls-keylog", "--trace-event-categories", "--trace-event-file-pattern",
			"--trace-require-module", "--unhandled-rejections", "--use-largepages", "--v8-pool-size",
			"--watch-kill-signal", "--watch-path",
		},
		preload: []string{"-r", "--require", "--import", "--loader", "--experimental-loader"},
	}
	rubyInterpreter = interpreter{
		inline: "e",
		valueFlags: []string{
			"-I", "-r", "-C", "-E", "--encoding", "--external-encoding", "--internal-encoding", "--dump",
			"--enable", "--disable", "--parser", "--backtrace-limit", "--crash-report",
		},
		preload:  []string{"-r"},
		attached: "iFKWx",
	}
	pythonName = regexp.MustCompile(`^(python|pypy)[0-9.]*$`)
)

var interpreters = map[string]interpreter{
	"bash":   shellInterpreter,
	"sh":     shellInterpreter,
	"zsh":    shellInterpreter,
	"dash":   shellInterpreter,
	"ksh":    shellInterpreter,
	"ash":    shellInterpreter,
	"source": {},
	".":      {},
	"perl":   {inline: "eE", valueFlags: []string{"-I", "-M", "-m"}, attached: "iCdDFVx"},
	"ruby":   rubyInterpreter,
	"node":   nodeInterpreter,
	"nodejs": nodeInterpreter,
	"php":    {inline: "rR", valueFlags: []string{"-c", "-d", "-z"}},
}

// maxGateReads bounds how many files, scripts and config files alike, one
// command's check tries to read: at most 16 MiB, and with executor ids 16
// short-lived threads, per hook call, well above what a real command names.
const maxGateReads = 16

type gateScript struct {
	name string
	text string
}

// executedScripts reads the scripts cmd and the command lines nested in it
// run, by path (./x.sh, tools/scan), through an interpreter (bash x.sh,
// python3 x.py, source env.sh) or on a shell's standard input (sh < x.sh,
// cat x.sh | sh), and the files an interpreter preloads (node -r a.js),
// with comment lines left out. Only text files below the workspace's Root
// are read.
func (c *shellCommand) executedScripts() []gateScript {
	if c.ws.Root == "" {
		return nil
	}
	var out []gateScript
	seen := map[string]bool{}
	for _, line := range c.lines {
		segs := shellPipeline(line)
		for i, seg := range segs {
			_, fed, _ := stdinScripts(segs, i)
			for _, script := range append(scriptArgs(simpleCommand(seg.words)), fed...) {
				for _, path := range c.scriptPaths(script) {
					if seen[path] {
						continue
					}
					seen[path] = true
					data, ok := c.readFile(path, true)
					if !ok || slices.Contains(data, 0) {
						continue
					}
					out = append(out, gateScript{name: script, text: scriptText(data)})
				}
			}
		}
	}
	return out
}

// scriptPaths is the file script names, below Cwd when relative, and when
// its last path element is a glob pattern, the files the pattern matches
// in a directory below Root, listed as the command's user. A pattern before
// the last element sets hostsLimited.
func (c *shellCommand) scriptPaths(script string) []string {
	p := c.ws.path(script)
	if !strings.ContainsAny(p, "*?[") {
		return []string{p}
	}
	if strings.ContainsAny(filepath.Dir(p), "*?[") {
		c.hostsLimited = true
		return nil
	}
	var matches []string
	ok := false
	_ = asCommand(c.ws, func() error {
		dir, err := filepath.EvalSymlinks(filepath.Dir(p))
		if err != nil || !within(dir, c.ws.Root) {
			return err
		}
		ok = true
		matches, _ = filepath.Glob(filepath.Join(dir, filepath.Base(p)))
		return nil
	})
	if !ok {
		return []string{p}
	}
	return append(matches, p)
}

// maxNestedText bounds the total length of the command lines nested in one
// command that the gate reads.
const maxNestedText = 8 << 20

// commandLines lists cmd and the command lines nested in it, such as a
// shell's -c string or the text echo pipes to a shell, at most
// maxHostScanNesting deep and maxNestedText long, as hostScan reads them;
// past that, or past a brace expansion's maxBraceWords, it sets
// hostsLimited. It sets stdinUnread when a shell reads a script on standard
// input that the gate cannot see.
func (c *shellCommand) commandLines() []string {
	lines := []string{c.cmd}
	next := lines
	size := 0
	for depth := 1; len(next) > 0; depth++ {
		var inner []string
		for _, line := range next {
			segs := shellPipeline(line)
			for i, seg := range segs {
				c.hostsLimited = c.hostsLimited || seg.limited
				for words := seg.words; len(words) > 0; {
					prog, args := simpleCommand(words)
					if l, ok := inlineCommand(prog, args); ok {
						inner = append(inner, l)
					}
					words = wrapped(prog, args)
				}
				fed, _, unread := stdinScripts(segs, i)
				inner = append(inner, fed...)
				c.stdinUnread = c.stdinUnread || unread
			}
		}
		for _, l := range inner {
			size += len(l)
		}
		if depth == maxHostScanNesting && len(inner) > 0 || size > maxNestedText {
			c.hostsLimited = true
			break
		}
		lines = append(lines, inner...)
		next = inner
	}
	return lines
}

// scriptArgs lists the files that prog, run with args, executes: the files
// its interpreter options preload, then the script.
func scriptArgs(prog string, args []string) []string {
	names := commandNames(prog)
	k := slices.IndexFunc(names, func(n string) bool {
		_, ok := interpreters[n]
		return ok || pythonName.MatchString(n)
	})
	if k < 0 {
		var files []string
		if strings.Contains(prog, "/") {
			files = append(files, prog)
		}
		for _, name := range names {
			if tool := hostTools[name]; tool.programFlags != nil {
				files = append(files, tool.programs(args)...)
			}
		}
		return files
	}
	in, ok := interpreters[names[k]]
	if !ok {
		in = pythonInterpreter
	}
	var files []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		flag, val, hasVal := strings.Cut(a, "=")
		switch {
		// A shell takes - as --; other interpreters then read stdin, and
		// the next argument is read too, to be safe.
		case a == "--", a == "-":
			if i+1 < len(args) {
				files = append(files, args[i+1])
			}
			return files
		case slices.Contains(in.inlineLong, flag):
			return files
		case slices.Contains(in.valueFlags, flag):
		case strings.HasPrefix(a, "--"):
			continue
		case len(a) > 1 && (a[0] == '-' || a[0] == '+'):
			var inline bool
			inline, flag, val = in.shortOptions(a)
			if inline {
				return files
			}
			if flag == "" {
				continue
			}
			hasVal = val != ""
		default:
			return append(files, a)
		}
		if !hasVal && i+1 < len(args) {
			i++
			val = args[i]
		}
		if slices.Contains(in.preload, flag) && val != "" {
			files = append(files, val)
		}
	}
	return files
}

// programs lists the local programs args give the tool's programFlags, such
// as scp -S prog, by path: a bare name is looked up in PATH, as for a
// command.
func (t hostTool) programs(args []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if !strings.HasPrefix(a, "-") {
			continue
		}
		flag, val, hasVal := shortFlag(a, t.hostFlags, t.valueFlags, t.shellFlags)
		if !slices.Contains(t.hostFlags, flag) && !slices.Contains(t.valueFlags, flag) && !slices.Contains(t.shellFlags, flag) {
			continue
		}
		if !hasVal && i+1 < len(args) {
			i++
			val = args[i]
		}
		if slices.Contains(t.programFlags, flag) && strings.Contains(val, "/") {
			out = append(out, val)
		}
	}
	return out
}

func scriptText(data []byte) string {
	var b strings.Builder
	for line := range strings.SplitSeq(string(data), "\n") {
		if t := strings.TrimSpace(line); strings.HasPrefix(t, "#") || strings.HasPrefix(t, "//") {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

// risk scores the command, with the command lines nested in it and those
// its config files run, with ShellRisk, and the workspace scripts it runs
// too, keeping the highest score and naming each script's reasons after
// it.
func (c shellCommand) risk() RiskReport {
	r := ShellRisk(append(slices.Clone(c.lines), c.cfgLines...)...)
	for _, s := range c.scripts {
		sr := ShellRisk(s.text)
		if sr.Score > r.Score {
			r.Score, r.Level = sr.Score, sr.Level
		}
		for _, reason := range sr.Reasons {
			r.Reasons = append(r.Reasons, s.name+": "+reason)
		}
		for _, sig := range sr.Signals {
			if !slices.Contains(r.Signals, sig) {
				r.Signals = append(r.Signals, sig)
			}
		}
	}
	return r
}

// redirOp reports whether word is a redirection operator so far, such as 2>
// or <, which a following & or | belongs to.
func redirOp(word string) bool {
	return word != "" && strings.IndexByte("<>", word[len(word)-1]) >= 0 && strings.Trim(word, "0123456789<>") == ""
}
