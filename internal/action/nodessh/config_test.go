package nodessh

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeHome makes a home directory whose .ssh holds files, keyed by their path
// under .ssh, and returns it. The user's own ~/.ssh is never read.
func writeHome(t *testing.T, files map[string]string) string {
	t.Helper()
	home := t.TempDir()
	for name, text := range files {
		path := filepath.Join(home, ".ssh", filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func loadText(t *testing.T, config string) *Config {
	t.Helper()
	return LoadConfig(writeHome(t, map[string]string{"config": config}))
}

func TestFind(t *testing.T) {
	cases := []struct {
		name   string
		config string
		node   string   // "worker-1" when empty
		addrs  []string // 10.0.0.5 when nil
		want   string
	}{
		{name: "entry named like the node", config: "Host worker-1\n  User ops\n", want: "worker-1"},
		{name: "entry named like the node with its IP", config: "Host worker-1\n  HostName 10.0.0.5\n", want: "worker-1"},
		{name: "entry named like the node with its second IP", config: "Host worker-1\n  HostName 192.168.1.5\n", addrs: []string{"10.0.0.5", "192.168.1.5"}, want: "worker-1"},
		{name: "entry named like the IP", config: "Host 10.0.0.5\n  User ops\n", want: "10.0.0.5"},
		{name: "entry found by HostName", config: "Host dc-n03\n  HostName 10.0.0.5\n", want: "dc-n03"},
		{name: "first alias of a line found by HostName", config: "Host dc-n03 n03\n  HostName 10.0.0.5\n", want: "dc-n03"},
		{name: "second address named", config: "Host 192.168.1.5\n", addrs: []string{"10.0.0.5", "192.168.1.5"}, want: "192.168.1.5"},
		{name: "second address by HostName", config: "Host dc-n03\n  HostName 192.168.1.5\n", addrs: []string{"10.0.0.5", "192.168.1.5"}, want: "dc-n03"},
		{name: "preferred address first, whatever the file's order", config: "Host b\n  HostName 192.168.1.5\nHost a\n  HostName 10.0.0.5\n", addrs: []string{"10.0.0.5", "192.168.1.5"}, want: "a"},
		{name: "two names on one line", config: "Host web 10.0.0.5\n  User ops\n", want: "10.0.0.5"},
		{name: "wildcard on the IP", config: "Host 10.0.*\n  User ops\n", want: "10.0.0.5"},
		{name: "wildcard on the second IP", config: "Host 192.168.1.?\n", addrs: []string{"10.0.0.5", "192.168.1.5"}, want: "192.168.1.5"},
		{name: "wildcard on the name", config: "Host node-*\n  User ops\n", node: "node-7", want: "node-7"},
		{name: "wildcard on the IP beats one on the name", config: "Host worker-*\nHost 10.0.*\n", want: "10.0.0.5"},
		{name: "name beats IP", config: "Host 10.0.0.5\nHost worker-1\n", want: "worker-1"},
		{name: "IP beats HostName", config: "Host dc-n03\n  HostName 10.0.0.5\nHost 10.0.0.5\n", want: "10.0.0.5"},
		{name: "HostName beats a wildcard", config: "Host 10.0.*\n  User ops\nHost dc-n03\n  HostName 10.0.0.5\n", want: "dc-n03"},
		{name: "IPv6 HostName in another spelling", config: "Host dc-n03\n  HostName 2001:DB8::5\n", addrs: []string{"2001:db8:0::5"}, want: "dc-n03"},
		{name: "bare star says nothing", config: "Host *\n  User ops\n", want: ""},
		{name: "bare star with an exception says nothing", config: "Host * !10.0.0.6\n  User ops\n", want: ""},
		{name: "wildcard beside a bare star", config: "Host * 10.0.*\n", want: "10.0.0.5"},
		{name: "negated IP", config: "Host 10.0.* !10.0.0.5\n", want: ""},
		{name: "negation first", config: "Host !10.0.0.5 10.0.*\n", want: ""},
		{name: "negated by a wildcard", config: "Host 10.0.0.5 !10.0.*\n", want: ""},
		{name: "only negations", config: "Host !10.0.0.6\n", want: ""},
		{name: "HostName under a line that excludes its alias", config: "Host dc-n03 !dc-*\n  HostName 10.0.0.5\n", want: ""},
		{name: "names are matched in full", config: "Host worker\nHost worker-10\nHost 10.0.0.50\nHost 0.0.5\n", want: ""},
		{name: "names are matched by case, as ssh does", config: "Host Worker-1\n", want: ""},
		{name: "a dot is a dot", config: "Host 10x0x0x*\n", want: ""},
		{name: "question mark is exactly one character", config: "Host worker-1?\nHost 10.0.0.5?\n", want: ""},
		{name: "HostName before any Host names no alias", config: "HostName 10.0.0.5\n", want: ""},
		{name: "no addresses", config: "Host 10.0.0.5\nHost *\n", addrs: []string{}, want: ""},
		{name: "name without addresses", config: "Host worker-1\n", addrs: []string{}, want: "worker-1"},
		{name: "empty file", config: "", want: ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			node, addrs := c.node, c.addrs
			if node == "" {
				node = "worker-1"
			}
			if addrs == nil {
				addrs = []string{"10.0.0.5"}
			}
			if got := loadText(t, c.config).Find(node, addrs); got != (Match{Dest: c.want}) {
				t.Errorf("Find(%q, %q) = %+v, want Dest %q\nconfig:\n%s", node, addrs, got, c.want, c.config)
			}
		})
	}
}

func TestFindWithoutAConfig(t *testing.T) {
	if got := LoadConfig(t.TempDir()).Find("worker-1", []string{"10.0.0.5"}); got != (Match{}) {
		t.Errorf("no config file: Find = %+v, want no match", got)
	}

	// An unknown home must not turn into the working directory: a repository
	// that ships a .ssh/config is not the user's own configuration.
	t.Chdir(writeHome(t, map[string]string{"config": "Host worker-1\n"}))
	if got := LoadConfig("").Find("worker-1", []string{"10.0.0.5"}); got != (Match{}) {
		t.Errorf("no home: Find = %+v, want no match", got)
	}
}

// TestFindDoesNotTrustAnAliasForAnotherMachine is the case that must never
// connect silently: node names repeat between clusters, and ssh would take the
// name to whichever machine the config gives it.
func TestFindDoesNotTrustAnAliasForAnotherMachine(t *testing.T) {
	const otherMachine = "Host worker-1\n  HostName 10.9.9.9\n"
	asks := Match{Dest: "worker-1", Elsewhere: "10.9.9.9"}
	cases := []struct {
		name   string
		config string
		addrs  []string // 10.0.0.5 when nil
		want   Match
	}{
		{name: "nothing else matches", config: otherMachine, want: asks},
		{name: "node without addresses", config: otherMachine, addrs: []string{}, want: asks},
		{name: "an entry for the IP", config: otherMachine + "Host 10.0.0.5\n", want: Match{Dest: "10.0.0.5"}},
		{name: "an entry with the IP as HostName", config: otherMachine + "Host b-w1\n  HostName 10.0.0.5\n", want: Match{Dest: "b-w1"}},
		{name: "a wildcard on the IP", config: otherMachine + "Host 10.0.*\n", want: Match{Dest: "10.0.0.5"}},
		// The wildcard leads to the same `ssh worker-1`, and so to 10.9.9.9.
		{name: "a wildcard on the name does not clear it", config: otherMachine + "Host worker-*\n", want: asks},
		{name: "a wildcard that sets the HostName", config: "Host worker-*\n  HostName 10.9.9.9\n", want: asks},
		{name: "HostName from an earlier wildcard", config: "Host worker-*\n  HostName 10.9.9.9\nHost worker-1\n  HostName 10.0.0.5\n", want: asks},
		{name: "IPv6", config: "Host worker-1\n  HostName 2001:db8::9\n", want: Match{Dest: "worker-1", Elsewhere: "2001:db8::9"}},
		{name: "DNS name cannot be checked", config: "Host worker-1\n  HostName w1.example.com\n", want: Match{Dest: "worker-1"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			addrs := c.addrs
			if addrs == nil {
				addrs = []string{"10.0.0.5"}
			}
			if got := loadText(t, c.config).Find("worker-1", addrs); got != c.want {
				t.Errorf("Find = %+v, want %+v\nconfig:\n%s", got, c.want, c.config)
			}
		})
	}
}

func TestLoadConfigSyntax(t *testing.T) {
	// Each config leads worker-1 at 10.0.0.5 to want when it is read right.
	cases := []struct {
		name  string
		files map[string]string // "config" and whatever it includes
		want  string
	}{
		{name: "keywords in any case", files: map[string]string{"config": "hOST dc-n03\n  HOSTNAME 10.0.0.5\n"}, want: "dc-n03"},
		{name: "equals sign", files: map[string]string{"config": "Host=dc-n03\nHostName=10.0.0.5\n"}, want: "dc-n03"},
		{name: "equals sign with spaces", files: map[string]string{"config": "Host = dc-n03\nHostName = 10.0.0.5\n"}, want: "dc-n03"},
		{name: "quoted names", files: map[string]string{"config": "Host \"dc-n03\" 'dc-n04'\n  HostName \"10.0.0.5\"\n"}, want: "dc-n03"},
		{name: "a quoted space does not split a name", files: map[string]string{"config": "Host \"x worker-1\"\n"}, want: ""},
		{name: "unbalanced quote", files: map[string]string{"config": "Host \"worker-1\nHost dc-n03\n  HostName 10.0.0.5\n"}, want: "dc-n03"},
		{name: "comment lines", files: map[string]string{"config": "# Host worker-1\n  #Host worker-1\nHost dc-n03\n  # HostName 10.9.9.9\n  HostName 10.0.0.5\n"}, want: "dc-n03"},
		{name: "comment after the value", files: map[string]string{"config": "Host dc-n03 # not worker-1 worker-1\n  HostName 10.0.0.5 # n03\n"}, want: "dc-n03"},
		{name: "tabs", files: map[string]string{"config": "Host\tweb\tdc-n03\n\tHostName\t10.0.0.6\nHost\tdc-n04\n\tHostName\t10.0.0.5\n"}, want: "dc-n04"},
		{name: "CRLF", files: map[string]string{"config": "Host dc-n03\r\n  HostName 10.0.0.5\r\n"}, want: "dc-n03"},
		{name: "no newline at the end", files: map[string]string{"config": "Host dc-n03\n  HostName 10.0.0.5"}, want: "dc-n03"},
		{name: "Match ends the Host block", files: map[string]string{"config": "Host dc-n03\n  User ops\nMatch host other\n  HostName 10.0.0.5\n"}, want: ""},
		{name: "Host ends the Match block", files: map[string]string{"config": "Match all\n  User ops\nHost dc-n03\n  HostName 10.0.0.5\n"}, want: "dc-n03"},
		{name: "%h is the alias", files: map[string]string{"config": "Host 4 5\n  HostName 10.0.0.%h\n"}, want: "5"},
		{name: "%% is a percent sign", files: map[string]string{"config": "Host 5\n  HostName 10.0.0.%%h\n"}, want: ""},
		{name: "first HostName wins", files: map[string]string{"config": "Host dc-n03\n  HostName 10.0.0.6\n  HostName 10.0.0.5\nHost dc-*\n  HostName 10.0.0.5\nHost dc-n04\n"}, want: "dc-n04"},
		{name: "HostName from a later block", files: map[string]string{"config": "Host dc-n03\n  User ops\nHost dc-*\n  HostName 10.0.0.5\n"}, want: "dc-n03"},
		{name: "HostName before any Host wins", files: map[string]string{"config": "HostName 10.0.0.6\nHost dc-n03\n  HostName 10.0.0.5\n"}, want: ""},

		{name: "Include relative to .ssh", files: map[string]string{
			"config":      "Include work/nodes\n",
			"work/nodes":  "Host dc-n03\n  HostName 10.0.0.5\n",
			"work/unused": "Host worker-1\n",
		}, want: "dc-n03"},
		{name: "Include under home", files: map[string]string{
			"config":     "Include ~/.ssh/work/nodes\n",
			"work/nodes": "Host dc-n03\n  HostName 10.0.0.5\n",
		}, want: "dc-n03"},
		{name: "Include with a glob, in order", files: map[string]string{
			"config":        "Include conf.d/*.conf\n",
			"conf.d/b.conf": "Host b\n  HostName 10.0.0.5\n",
			"conf.d/a.conf": "Host a\n  HostName 10.0.0.5\n",
			"conf.d/c.txt":  "Host worker-1\n",
		}, want: "a"},
		{name: "a glob skips hidden files", files: map[string]string{
			"config":            "Include conf.d/*\n",
			"conf.d/.nodes.swp": "Host worker-1\n",
			"conf.d/nodes":      "Host dc-n03\n  HostName 10.0.0.5\n",
		}, want: "dc-n03"},
		{name: "several files in one Include", files: map[string]string{
			"config": "Include one two\n",
			"one":    "Host dc-n01\n  HostName 10.0.0.1\n",
			"two":    "Host dc-n03\n  HostName 10.0.0.5\n",
		}, want: "dc-n03"},
		{name: "Include that finds nothing", files: map[string]string{
			"config": "Include missing nope/*\nHost dc-n03\n  HostName 10.0.0.5\n",
		}, want: "dc-n03"},
		{name: "Include naming a directory", files: map[string]string{
			"config":     "Include work\nHost dc-n03\n  HostName 10.0.0.5\n",
			"work/nodes": "Host worker-1\n",
		}, want: "dc-n03"},
		{name: "the block goes on after an Include", files: map[string]string{
			"config": "Host dc-n03\n  Include common\n  HostName 10.0.0.5\n",
			"common": "User ops\nHost other\n  HostName 10.0.0.6\n",
		}, want: "dc-n03"},
		{name: "HostName included into a block", files: map[string]string{
			"config": "Host dc-n03\n  Include common\n",
			"common": "HostName 10.0.0.5\n",
		}, want: "dc-n03"},
		{name: "Include inside a block applies to that block's hosts only", files: map[string]string{
			"config": "Host dc-*\n  Include nodes\n",
			"nodes":  "Host worker-1\nHost dc-n03\n  HostName 10.0.0.5\n",
		}, want: "dc-n03"},
		{name: "blocks under nested Includes stay apart", files: map[string]string{
			"config": "Host dc-*\n  Include a\n",
			"a":      "Host dc-n*\n  Include b\n",
			"b":      "Host dc-n0*\n  Include c\n",
			"c":      "Host dc-n01\n  HostName 10.0.0.1\nHost dc-n03\n  HostName 10.0.0.5\nHost dc-n04\n",
		}, want: "dc-n03"},
		{name: "Include inside a Match block is left out", files: map[string]string{
			"config": "Match host other\n  Include nodes\nHost dc-n03\n  HostName 10.0.0.5\n",
			"nodes":  "Host worker-1\n",
		}, want: "dc-n03"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := LoadConfig(writeHome(t, c.files)).Find("worker-1", []string{"10.0.0.5"})
			if got != (Match{Dest: c.want}) {
				t.Errorf("Find = %+v, want Dest %q\nfiles: %q", got, c.want, c.files)
			}
		})
	}
}

func TestLoadConfigIncludesAnAbsolutePath(t *testing.T) {
	nodes := filepath.Join(t.TempDir(), "nodes")
	if err := os.WriteFile(nodes, []byte("Host dc-n03\n  HostName 10.0.0.5\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := loadText(t, "Include \""+nodes+"\"\n").Find("worker-1", []string{"10.0.0.5"})
	if got != (Match{Dest: "dc-n03"}) {
		t.Errorf("Find = %+v, want dc-n03", got)
	}
}

// TestLoadConfigIncludeCycleEnds covers configs ssh itself refuses. Files that
// all include each other are the bad case: following every path through them
// would take longer than the user will ever wait.
func TestLoadConfigIncludeCycleEnds(t *testing.T) {
	mesh := map[string]string{"config": "Include mesh/*\nHost dc-n03\n  HostName 10.0.0.5\n"}
	for _, f := range strings.Split("abcdefghijklmnop", "") {
		mesh["mesh/"+f] = "Include mesh/*\n"
	}
	for name, files := range map[string]map[string]string{
		"a file including itself":    {"config": "Host dc-n03\n  HostName 10.0.0.5\nInclude config\nInclude config\n"},
		"files including each other": mesh,
	} {
		home := writeHome(t, files)
		loaded := make(chan *Config, 1)
		go func() { loaded <- LoadConfig(home) }()
		select {
		case c := <-loaded:
			if got := c.Find("worker-1", []string{"10.0.0.5"}); got != (Match{Dest: "dc-n03"}) {
				t.Errorf("%s: Find = %+v, want dc-n03", name, got)
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("%s: LoadConfig did not return", name)
		}
	}
}

// TestFindRefusesOptionLikeNames feeds Find what a hostile cluster could report.
// The config has a pattern for each of them, so only the check on the name or
// the address stands between it and ssh's arguments.
func TestFindRefusesOptionLikeNames(t *testing.T) {
	c := loadText(t, "Host -*\nHost a*\nHost fe80*\nHost worker-*\nHost \"a b\"\nHost node.example.com\n")
	for _, tc := range []struct {
		name  string
		node  string
		addrs []string
	}{
		{name: "option as a name", node: "-oProxyCommand=x"},
		{name: "space", node: "a b"},
		{name: "newline", node: "a\nb"},
		{name: "escape sequence", node: "a\x1b[2J"},
		{name: "user in the name", node: "a@b"},
		// ssh puts %h into a ProxyCommand that a shell runs, and releases before
		// 9.6 did not check the name for shell syntax.
		{name: "shell syntax", node: "worker-$(id)"},
		{name: "empty name", node: ""},
		{name: "option as an address", node: "x", addrs: []string{"-F/x"}},
		{name: "address that is not an IP", node: "x", addrs: []string{"node.example.com", "a", ""}},
		{name: "address with a zone", node: "x", addrs: []string{"fe80::1%a -oProxyCommand=x"}},
	} {
		if got := c.Find(tc.node, tc.addrs); got != (Match{}) {
			t.Errorf("%s: Find(%q, %q) = %+v, want no match", tc.name, tc.node, tc.addrs, got)
		}
	}

	// The same goes for an alias that ssh would not read back as that alias.
	for _, alias := range []string{"-oProxyCommand=x", `"my node"`, "root@box", `""`} {
		c := loadText(t, "Host "+alias+"\n  HostName 10.0.0.5\n")
		if got := c.Find("worker-1", []string{"10.0.0.5"}); got != (Match{}) {
			t.Errorf("Host %s: Find = %+v, want no match", alias, got)
		}
		c = loadText(t, "Host "+alias+" dc-n03\n  HostName 10.0.0.5\n")
		if got := c.Find("worker-1", []string{"10.0.0.5"}); got != (Match{Dest: "dc-n03"}) {
			t.Errorf("Host %s dc-n03: Find = %+v, want dc-n03", alias, got)
		}
	}
}

func TestDest(t *testing.T) {
	const addr = "10.0.0.5"
	for _, c := range []struct{ answer, addr, want string }{
		{"", addr, "10.0.0.5"},
		{"  ", addr, "10.0.0.5"},
		{"ops", addr, "ops@10.0.0.5"},
		{" ops ", addr, "ops@10.0.0.5"},
		{"root@box", addr, "root@box"},
		{"root@box", "", "root@box"},
		{`corp\me`, addr, `corp\me@10.0.0.5`},
		{"me@corp.com@box", addr, "me@corp.com@box"}, // ssh splits at the last @ too
		{"ops", "2001:db8::5", "ops@2001:db8::5"},
	} {
		if got, err := Dest(c.answer, c.addr); err != nil || got != c.want {
			t.Errorf("Dest(%q, %q) = (%q, %v), want %q", c.answer, c.addr, got, err, c.want)
		}
	}
	for _, c := range []struct{ answer, addr string }{
		{"-x", addr},
		{"-x@h", addr},
		{"a@-h", addr},
		{"a@b@-h", addr},
		{"a b", addr},
		{"a@b c", addr},
		{"a\x1b[2J", addr},
		{"a\u00a0b", addr},
		{"@h", addr},
		{"a@", addr},
		{"@", addr},
		{"", ""},
		{"ops", ""},
		{"", "-F/x"},
		{"ops", "-F/x"},
		{"ops", "fe80::1%a -oProxyCommand=x"},
	} {
		if got, err := Dest(c.answer, c.addr); err == nil || got != "" {
			t.Errorf("Dest(%q, %q) = (%q, %v), want an error", c.answer, c.addr, got, err)
		}
	}
}
