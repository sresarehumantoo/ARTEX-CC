package api

import (
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/net/publicsuffix"
)

// Workspace is where a Bash command runs: relative paths resolve against
// Cwd, and the gate reads scripts only below Root. The zero value resolves
// against the server's own directory and reads no scripts.
type Workspace struct {
	Root string
	Cwd  string
}

// commandWorkspace is conversation id's workspace, with cwd, the directory
// the hook reports the command runs in, when it is inside it.
func (r *Runner) commandWorkspace(id, cwd string) Workspace {
	if u, err := uuid.Parse(id); err != nil || u.String() != id {
		return Workspace{}
	}
	root, err := filepath.EvalSymlinks(filepath.Join(r.dataDir, chatWorkspacesDir, id))
	if err != nil {
		return Workspace{}
	}
	ws := Workspace{Root: root, Cwd: root}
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

// shellSegments splits cmd into the words of its simple commands. It
// understands quotes, backslashes and the separators ; & | ( ) ` $( and
// newlines, which is enough to find each command's name and arguments; it
// expands nothing.
func shellSegments(cmd string) [][]string {
	var segs [][]string
	var words []string
	var cur strings.Builder
	inWord := false
	endWord := func() {
		if inWord {
			words = append(words, cur.String())
			cur.Reset()
			inWord = false
		}
	}
	endSeg := func() {
		endWord()
		if len(words) > 0 {
			segs = append(segs, words)
			words = nil
		}
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch {
		case c == '\'':
			inWord = true
			j := strings.IndexByte(cmd[i+1:], '\'')
			if j < 0 {
				j = len(cmd) - i - 1
			}
			cur.WriteString(cmd[i+1 : i+1+j])
			i += j + 1
		case c == '"':
			inWord = true
			for i++; i < len(cmd) && cmd[i] != '"'; i++ {
				if cmd[i] == '\\' && i+1 < len(cmd) {
					i++
				}
				cur.WriteByte(cmd[i])
			}
		case c == '\\' && i+1 < len(cmd):
			i++
			if cmd[i] != '\n' {
				cur.WriteByte(cmd[i])
				inWord = true
			}
		case c == ' ' || c == '\t' || c == '\r':
			endWord()
		case strings.IndexByte(";&|()`\n", c) >= 0:
			endSeg()
		case c == '$' && i+1 < len(cmd) && cmd[i+1] == '(':
			endSeg()
			i++
		default:
			cur.WriteByte(c)
			inWord = true
		}
	}
	endSeg()
	return segs
}

var (
	assignWord   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	redirectWord = regexp.MustCompile(`^[0-9]*(>>?|<<?<?|>&|<&)`)
)

// commandWrappers run the command after their own options; wrapperValues are
// those options that take a value.
var (
	commandWrappers = []string{"sudo", "env", "nohup", "exec", "time", "command", "nice", "timeout", "stdbuf", "proxychains", "proxychains4"}
	wrapperValues   = []string{"-u", "-g", "-n", "-f", "-s", "-k", "-C", "-h", "-p", "-U", "-D"}
)

// simpleCommand is the program a segment runs, as a base name, and its
// arguments, past variable assignments, redirections and wrappers such as
// sudo, env and timeout.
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
		name := filepath.Base(ws[0])
		if !slices.Contains(commandWrappers, name) {
			return name, ws[1:]
		}
		ws = ws[1:]
	opts:
		for len(ws) > 0 {
			switch {
			case slices.Contains(wrapperValues, ws[0]) && len(ws) > 1:
				ws = ws[2:]
			case strings.HasPrefix(ws[0], "-") || assignWord.MatchString(ws[0]):
				ws = ws[1:]
			default:
				break opts
			}
		}
		if name == "timeout" && len(ws) > 0 {
			ws = ws[1:]
		}
	}
	return "", nil
}

// hostTool describes a network tool whose arguments name hosts: hostFlags
// take a host, valueFlags take something else (a port, a file, a count) that
// must not be read as one. Without positional, only hostFlags name hosts;
// with firstOnly, only the first positional argument does, as for ssh, where
// the rest is the remote command.
type hostTool struct {
	hostFlags  []string
	valueFlags []string
	positional bool
	firstOnly  bool
}

var (
	pingTool  = hostTool{positional: true, valueFlags: []string{"-c", "-i", "-I", "-s", "-t", "-W", "-w", "-l", "-p", "-Q", "-M", "-m"}}
	traceTool = hostTool{positional: true, valueFlags: []string{"-f", "-m", "-p", "-q", "-w", "-s", "-i", "-z", "-N", "-t", "-g", "-c", "-l", "-P", "-o"}}
	ncTool    = hostTool{positional: true, hostFlags: []string{"-x", "--proxy"}, valueFlags: []string{"-p", "-s", "-w", "-i", "-q", "-X", "-e", "-c", "-o", "-O", "-T", "-V", "--sh-exec", "--lua-exec", "--exec", "--output", "--append-output", "--hex-dump", "--proxy-type", "--proxy-auth", "--source", "--source-port", "--wait", "--idle-timeout", "--max-conns", "--allow", "--allowfile", "--deny", "--denyfile"}}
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
	"host":       {positional: true, valueFlags: []string{"-c", "-N", "-R", "-t", "-W", "-m"}},
	"nslookup":   {positional: true},
	"nc":         ncTool,
	"ncat":       ncTool,
	"netcat":     ncTool,
	"ssh":        {positional: true, firstOnly: true, hostFlags: []string{"-J"}, valueFlags: []string{"-B", "-b", "-c", "-D", "-E", "-e", "-F", "-I", "-i", "-L", "-l", "-m", "-O", "-o", "-p", "-Q", "-R", "-S", "-W", "-w"}},
	"ping":       pingTool,
	"ping6":      pingTool,
	"traceroute": traceTool,
	"tracepath":  traceTool,
	"mtr":        traceTool,
	"whois":      {positional: true, hostFlags: []string{"-h"}, valueFlags: []string{"-p", "-s", "-T", "-i", "-g"}},
	"nuclei":     {hostFlags: []string{"-u", "-target", "--target"}},
	"ffuf":       {hostFlags: []string{"-u"}},
}

// labTLDs are names outside the public suffix list that labs and internal
// networks use for hosts.
var labTLDs = []string{"test", "example", "invalid", "localhost", "local", "localdomain", "internal", "intranet", "lan", "corp", "home", "private", "htb", "thm"}

var hostName = regexp.MustCompile(`(?i)^(?:[a-z0-9_](?:[a-z0-9_-]*[a-z0-9])?\.)+[a-z](?:[a-z0-9-]*[a-z0-9])?$`)

// hostWordTargets calls add for the bare host names the network tools in
// cmd are given as arguments.
func hostWordTargets(cmd string, ws Workspace, add func(string)) {
	for _, seg := range shellSegments(cmd) {
		name, args := simpleCommand(seg)
		tool, ok := hostTools[name]
		if !ok {
			continue
		}
		for i := 0; i < len(args); i++ {
			a := args[i]
			if strings.HasPrefix(a, "-") {
				flag, val, hasVal := strings.Cut(a, "=")
				switch {
				case slices.Contains(tool.hostFlags, flag):
					if !hasVal && i+1 < len(args) {
						i++
						val, hasVal = args[i], true
					}
					if hasVal {
						for _, h := range strings.Split(val, ",") {
							hostWord(h, ws, add)
						}
					}
				case !hasVal && slices.Contains(tool.valueFlags, flag):
					i++
				}
				continue
			}
			if !tool.positional || strings.HasPrefix(a, "+") {
				continue
			}
			hostWord(strings.TrimPrefix(a, "@"), ws, add)
			if tool.firstOnly {
				break
			}
		}
	}
}

// hostWord adds w, minus a user@ prefix and a :port suffix, when it is an IP
// address or a name that ends in a public suffix or a lab TLD and is not a
// file in the workspace.
func hostWord(w string, ws Workspace, add func(string)) {
	if strings.Contains(w, "://") {
		return
	}
	if i := strings.LastIndexByte(w, '@'); i >= 0 {
		w = w[i+1:]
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
	h := strings.ToLower(strings.TrimSuffix(w, "."))
	if !hostName.MatchString(h) {
		return
	}
	suffix, icann := publicsuffix.PublicSuffix(h)
	if !icann && !strings.Contains(suffix, ".") && !slices.Contains(labTLDs, h[strings.LastIndexByte(h, '.')+1:]) {
		return
	}
	if _, err := os.Lstat(ws.path(w)); err == nil {
		return
	}
	add(h)
}
