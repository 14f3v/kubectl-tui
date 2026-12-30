# SSH into a node from `:nodes`

Status: approved in conversation · 2026-12-30

## Why

Spotting a bad node in kubetui and fixing it are two tools today: you read the
node's name, remember which SSH alias, user and jump host reach it, and open
another terminal. The user wants to pick the node in `:nodes` and be on it.

## What it does

- `s` on a node opens an SSH session. The node's `enter` menu gains **SSH** as
  its first item (it was Cordon, so enter-enter no longer mutates the node).
- kubetui works out what to pass to `ssh` from `~/.ssh/config`, first hit wins:
  1. a `Host` entry named exactly like the node;
  2. a `Host` entry named exactly like one of its IPs;
  3. a `Host` entry whose `HostName` is one of its IPs;
  4. a wildcard `Host` pattern matching one of its IPs, then its name. A bare
     `*` applies to everything and so says nothing about this node: no match.
- **An alias that points elsewhere.** Node names repeat between clusters. If the
  entry in step 1 has an IP as its `HostName` and that IP is not the node's, it
  is not taken. If nothing else matches, the prompt below says so and offers the
  node's own IP. (The entry can be right, a VPN address the cluster does not know:
  answering `user@<entry>` uses it.)
- **No match:** kubetui asks for the user, and connects to the node's IP. A
  `user@host` answer replaces the IP too; an empty one leaves the user to ssh.
  The answer is remembered per node until kubetui quits; after a connection that
  failed the node is asked about again, with its answer filled in. The user typed
  last pre-fills the prompt for a new node. A trusted entry in `~/.ssh/config`
  always goes before a remembered answer.
- **A node with no IP** and no entry is asked about too, for a `user@host`.
- The session is the user's own `ssh` program with the terminal handed over, as
  for `$EDITOR`: keys, agent, known_hosts, ProxyJump and password prompts are
  ssh's. Leaving the session returns to where it was opened.
- **Failures** (unreachable, permission denied, host key changed) appear as an
  error toast with ssh's own reason, worded to fit an 80-column screen. The status of the last remote command is
  not a failure.
- **Read-only mode** refuses SSH, as it refuses pod shells.

## Non-goals

- Creating, copying or storing keys or passwords; writing `~/.ssh/config`.
- Saving answers to disk. A permanent answer is an entry in `~/.ssh/config`.
- `/etc/ssh/ssh_config`, and evaluating `Match` blocks when looking for an entry
  (ssh itself still applies both once it runs).
- Keeping the TUI live beside the session (a new pane, tab or window).

## Approaches

1. **Run the system `ssh`. Chosen.** Everything that already works in the user's
   terminal works here. Costs a dependency on `ssh` being on PATH (it ships with
   macOS, Linux and Windows 10 1809+).
2. **An SSH client in Go** (`x/crypto/ssh`). No external program, but kubetui
   would reimplement ssh_config, jump hosts, agents, known_hosts and prompts.
3. **Extend node Debug.** Needs no SSH access, but starts a privileged pod on the
   node and needs a working kubelet. It stays as the option without SSH.

## Checked against real nodes

Ten nodes on three clusters: five have an alias by name, two by IP, three only
by `HostName`. All ten resolve by the rules above; `ssh <node name>` alone gets
five.

## Addendum: cancelling a connection

`ssh` owns the terminal while it connects, so the TUI can neither show a way out nor take
`esc`, and without a `ConnectTimeout` an unreachable machine holds it for over a minute.

- Before the handoff, kubetui connects to the first machine `ssh` would (from `ssh -G`:
  the destination, or the first `ProxyJump` host) and hangs up. A dialog shows this;
  `esc`, `q` and Ctrl+C cancel it. The limit is the config's `ConnectTimeout`, else 10 s.
- With a `ProxyCommand`, a name that does not resolve, or an `ssh -G` that fails,
  kubetui cannot tell, and leaves it to `ssh`.
- After the handoff the banner says that Ctrl+C cancels. `ssh` gets no extra options: a
  `ConnectTimeout` set for it would also run while the user types a jump host's password.
- A machine that does not answer counts as a failed session: a typed answer is asked for
  again.

The dialog is `view.WaitRequest`, for any slow action.
