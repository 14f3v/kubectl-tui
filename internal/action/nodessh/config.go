// Package nodessh opens an SSH session on a cluster node with the user's own ssh
// program. It finds the destination ~/.ssh/config has for the node (Config.Find)
// and runs ssh in the terminal Bubble Tea hands over (Cmd). Keys, agents,
// known_hosts, jump hosts and prompts stay ssh's business.
//
// Node names and addresses come from the cluster and are not trusted: none may
// reach ssh as an option, or carry whitespace, a control character or shell
// syntax.
package nodessh

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"k8s.io/apimachinery/pkg/util/validation"
)

// Config is what ~/.ssh/config says about which host an alias is. It holds only
// the Host and HostName lines: they pick the destination, and ssh reads the rest
// for itself.
type Config struct {
	blocks []block // in the order ssh reads them
	files  int     // files read so far (see maxFiles)
}

// block is a run of lines that apply to the same hosts.
type block struct {
	// hosts holds the patterns of every Host line the block is under. All of them
	// have to match: more than one means the block's file was included from inside
	// another Host block. The last one is the block's own.
	hosts    [][]string
	hostName string // the block's first HostName, unexpanded; "" when it has none
}

// maxFiles bounds how many files one LoadConfig reads. ssh gives up on files that
// include each other; this only has to come to an end, and quickly, since with a
// few such files the paths through them are endless.
const maxFiles = 512

// LoadConfig reads home/.ssh/config and its Includes. Whatever cannot be read is
// left out; it never fails.
func LoadConfig(home string) *Config {
	c := &Config{}
	if home != "" { // a relative path would read the working directory's
		c.read(home, filepath.Join(home, ".ssh", "config"), nil)
	}
	return c
}

// read adds the file at path, whose lines apply to the hosts under allows.
func (c *Config) read(home, path string, under [][]string) {
	// ~/.ssh holds sockets as well as files, and an `Include *` names them all.
	// Opening a pipe would block for good.
	if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() || c.files >= maxFiles {
		return
	}
	c.files++
	text, err := os.ReadFile(path)
	if err != nil {
		return
	}

	c.blocks = append(c.blocks, block{hosts: under})
	inMatch := false
	for line := range strings.Lines(string(text)) {
		keyword, args := splitLine(line)
		if len(args) == 0 {
			continue
		}
		switch {
		case keyword == "host":
			inMatch = false
			c.blocks = append(c.blocks, block{hosts: append(slices.Clip(under), args)})
		case keyword == "match":
			// Whether a Match applies can depend on running a command, so what is
			// under one is left out here. ssh still applies it.
			inMatch = true
		case inMatch:
		case keyword == "hostname":
			if b := &c.blocks[len(c.blocks)-1]; b.hostName == "" {
				b.hostName = args[0]
			}
		case keyword == "include":
			hosts := c.blocks[len(c.blocks)-1].hosts
			for _, arg := range args {
				for _, file := range includes(home, arg) {
					c.read(home, file, hosts)
				}
			}
			// The block goes on, but behind what was included.
			c.blocks = append(c.blocks, block{hosts: hosts})
		}
	}
}

// includes lists the files an Include argument names, in ssh's order.
func includes(home, arg string) []string {
	if rest, ok := strings.CutPrefix(arg, "~/"); ok {
		arg = filepath.Join(home, rest)
	} else if !filepath.IsAbs(arg) {
		arg = filepath.Join(home, ".ssh", arg)
	}
	files, err := filepath.Glob(arg)
	if err != nil {
		return nil
	}
	if strings.HasPrefix(filepath.Base(arg), ".") {
		return files
	}
	// To ssh a wildcard does not match a leading dot, so an editor's swap file
	// next to the real one is not configuration.
	return slices.DeleteFunc(files, func(f string) bool {
		return strings.HasPrefix(filepath.Base(f), ".")
	})
}

// splitLine splits a config line into its keyword, in lower case, and arguments.
// The two are separated by whitespace, by one equals sign, or by both.
func splitLine(line string) (keyword string, args []string) {
	line = strings.TrimSpace(line)
	i := strings.IndexAny(line, " \t=")
	if i < 0 {
		return "", nil
	}
	rest := strings.TrimLeft(line[i:], " \t")
	return strings.ToLower(line[:i]), splitArgs(strings.TrimPrefix(rest, "="))
}

// splitArgs splits a line's arguments the way ssh does (OpenSSH misc.c
// argv_split): either quote groups, a backslash escapes only a quote, itself or,
// outside quotes, a space, and a # that starts a word starts a comment. A line
// whose quotes do not balance has no arguments; ssh refuses the whole file.
func splitArgs(s string) []string {
	var (
		args   []string
		word   strings.Builder
		inWord bool
		quote  byte
	)
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if !inWord {
			if ch == ' ' || ch == '\t' {
				continue
			}
			if ch == '#' {
				break
			}
			inWord = true
		}
		switch {
		case ch == '\\' && i+1 < len(s) && (strings.IndexByte(`'"\`, s[i+1]) >= 0 || quote == 0 && s[i+1] == ' '):
			i++
			word.WriteByte(s[i])
		case quote == 0 && (ch == ' ' || ch == '\t'):
			args = append(args, word.String())
			word.Reset()
			inWord = false
		case quote == 0 && (ch == '"' || ch == '\''):
			quote = ch
		case quote != 0 && ch == quote:
			quote = 0
		default:
			word.WriteByte(ch)
		}
	}
	if quote != 0 {
		return nil
	}
	if inWord {
		args = append(args, word.String())
	}
	return args
}

// Match is the destination found for a node. Dest is "" when there is none.
// Elsewhere is set when Dest is an entry named like the node whose HostName is
// this other IP: node names repeat between clusters, so the entry may well be for
// another machine, and only the user can tell.
type Match struct{ Dest, Elsewhere string }

// Find looks for the config's entry for the node called name. addrs are the node's
// IPs, most preferred first. The first hit wins:
//
//  1. an entry named like the node, unless its HostName is another machine's IP;
//  2. an entry named like one of the IPs;
//  3. an entry whose HostName is one of the IPs;
//  4. a wildcard entry matching one of the IPs, then the name.
//
// An entry left out in step 1 is still the answer when nothing else matches, with
// Elsewhere set.
func (c *Config) Find(name string, addrs []string) Match {
	addrs = slices.DeleteFunc(slices.Clone(addrs), func(a string) bool { return !isIP(a) })
	// The API server accepts no other node names, so anything else is not one.
	if len(validation.IsDNS1123Subdomain(name)) > 0 {
		name = ""
	}

	named := name != "" && c.named(name)
	elsewhere := c.elsewhere(name, addrs)
	if named && elsewhere == "" {
		return Match{Dest: name}
	}
	for _, addr := range addrs {
		if c.named(addr) {
			return Match{Dest: addr}
		}
	}
	for _, addr := range addrs {
		if alias := c.aliasFor(addr); alias != "" {
			return Match{Dest: alias}
		}
	}
	for _, addr := range addrs {
		if c.wildcard(addr) {
			return Match{Dest: addr}
		}
	}
	// A wildcard on the name runs the same `ssh name` as an entry called that, so
	// it leads to the same HostName and has to answer for it too.
	if named || name != "" && c.wildcard(name) {
		return Match{Dest: name, Elsewhere: elsewhere}
	}
	return Match{}
}

// named reports whether a Host line that applies to host names it in full.
func (c *Config) named(host string) bool {
	return slices.ContainsFunc(c.blocks, func(b block) bool {
		return slices.Contains(b.names(), host) && b.applies(host)
	})
}

// wildcard reports whether a Host line that applies to host has a wildcard for it.
// A bare * is not one: it applies to every host and so says nothing about this one.
func (c *Config) wildcard(host string) bool {
	return slices.ContainsFunc(c.blocks, func(b block) bool {
		return b.applies(host) && slices.ContainsFunc(b.names(), func(p string) bool {
			return strings.ContainsAny(p, "*?") && p != "*" && matchPattern(p, host)
		})
	})
}

// aliasFor returns the first alias in the config whose HostName is addr, or "".
func (c *Config) aliasFor(addr string) string {
	for _, b := range c.blocks {
		for _, alias := range b.names() {
			// ssh reads user@host out of a destination, so an alias with an @ in it
			// can never be reached.
			if strings.ContainsAny(alias, "*?@") || checkWord(alias) != nil || !b.applies(alias) {
				continue
			}
			if parseIP(c.hostName(alias)) == parseIP(addr) {
				return alias
			}
		}
	}
	return ""
}

// elsewhere returns the IP ssh would take host to when it is none of addrs, and ""
// when it is one of them or there is no telling (no HostName, or a DNS name).
func (c *Config) elsewhere(host string, addrs []string) string {
	hostName := c.hostName(host)
	ip := parseIP(hostName)
	if !ip.IsValid() || slices.ContainsFunc(addrs, func(a string) bool { return parseIP(a) == ip }) {
		return ""
	}
	return hostName
}

// hostName returns the HostName ssh would use for host: the first one that applies
// to it. It is "" when there is none.
func (c *Config) hostName(host string) string {
	for _, b := range c.blocks {
		if b.hostName != "" && b.applies(host) {
			return strings.NewReplacer("%%", "%", "%h", host).Replace(b.hostName)
		}
	}
	return ""
}

// names returns the patterns of the block's own Host line, or nil without one.
func (b block) names() []string {
	if len(b.hosts) == 0 {
		return nil
	}
	return b.hosts[len(b.hosts)-1]
}

// applies reports whether the block's lines apply to host.
func (b block) applies(host string) bool {
	return !slices.ContainsFunc(b.hosts, func(patterns []string) bool { return !matchHost(patterns, host) })
}

// matchHost reports whether a Host line with these patterns applies to host: one of
// them has to match, and none of those negated with a !.
func matchHost(patterns []string, host string) bool {
	matched := false
	for _, p := range patterns {
		if not, ok := strings.CutPrefix(p, "!"); ok {
			if matchPattern(not, host) {
				return false
			}
		} else if matchPattern(p, host) {
			matched = true
		}
	}
	return matched
}

// matchPattern matches s against a pattern of ssh_config(5): * is any run of
// characters, ? exactly one, and everything else itself.
func matchPattern(pattern, s string) bool {
	for ; pattern != ""; pattern, s = pattern[1:], s[1:] {
		if pattern[0] == '*' {
			rest := strings.TrimLeft(pattern, "*")
			for i := range len(s) + 1 {
				if matchPattern(rest, s[i:]) {
					return true
				}
			}
			return false
		}
		if s == "" || pattern[0] != '?' && pattern[0] != s[0] {
			return false
		}
	}
	return s == ""
}

// parseIP returns the address s spells, in one form for every spelling of it, and
// the zero Addr when s is not an IP.
func parseIP(s string) netip.Addr {
	ip, _ := netip.ParseAddr(s)
	return ip.Unmap().WithZone("")
}

// isIP reports whether s, an address from the cluster, is an IP and nothing more. A
// zone is refused: whatever follows the % is taken as it comes, spaces included.
func isIP(s string) bool {
	return parseIP(s).IsValid() && !strings.Contains(s, "%")
}

// Dest turns the answer to the user prompt into a destination: "" is addr, a user is
// that user at addr, and user@host replaces addr as well.
func Dest(answer, addr string) (string, error) {
	answer = strings.TrimSpace(answer)
	user, host := answer, addr
	if i := strings.LastIndexByte(answer, '@'); i >= 0 { // the last, as ssh splits it
		user, host = answer[:i], answer[i+1:]
		if user == "" || host == "" {
			return "", fmt.Errorf("%q is not a user or user@host", answer)
		}
	} else if !isIP(addr) {
		return "", errors.New("the node has no IP address: answer with user@host")
	}
	if user == "" {
		return host, nil
	}
	for _, word := range []string{user, host} {
		if err := checkWord(word); err != nil {
			return "", err
		}
	}
	return user + "@" + host, nil
}

// checkWord refuses a string that must not become an argument of ssh, or the user
// or host in one.
func checkWord(s string) error {
	switch {
	case s == "":
		return errors.New("the name is empty")
	case strings.HasPrefix(s, "-"):
		return fmt.Errorf("%q starts with a dash", s)
	case strings.ContainsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }):
		return fmt.Errorf("%q has a space or control character in it", s)
	}
	return nil
}
