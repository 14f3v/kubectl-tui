# kubetui

A full-screen **terminal UI for managing and monitoring Kubernetes clusters** — in the spirit of [k9s](https://k9scli.io/), written in Go with [Bubble Tea](https://charm.land). Browse **~45 built-in resource kinds plus any CRD**, tail logs, exec/debug into pods, scale/rollout/restart, drain nodes, `cp` files, port-forward, diff-and-apply YAML, and more — all from the keyboard.

**Plug-and-play:** point it at a kubeconfig and go. No cluster-side install, no operator, no sidecar, no extra binaries — kubetui speaks the standard Kubernetes API your cluster already exposes.

![kubetui](docs/screenshots/demo.gif)

<!-- Generate this GIF (and the stills) with: vhs docs/demo.tape  (see "Screenshots" below) -->

---

## Features

- **Live resource tables** — workloads (pods, deployments, statefulsets, daemonsets, replicasets, jobs, cronjobs), services/ingresses/network-policies/endpoint-slices, config & storage (configmaps, secrets, PVCs/PVs, storage classes, CSI drivers/nodes, volume attachments, CSI storage capacities), RBAC (roles/bindings, cluster roles/bindings, service accounts), scheduling & flow-control (priority classes, runtime classes, priority-level configs, flow schemas, leases), admission (validating/mutating webhook configs and admission policies + bindings), certificate signing requests, HPAs, PDBs, quotas, limit ranges, nodes, namespaces, events — driven by watch and coalesced for a smooth UI.
- **Generic CRD browser** — `:crds` lists CustomResourceDefinitions; open any of them (or `:<plural>.<group>`, or a bare `:<plural>` resolved via discovery) and browse its instances with **kubectl-identical columns** via the server-side Table protocol. No per-CRD code.
- **Logs** — follow a single pod/container or **every pod of a workload merged** with color-coded `[pod]` tags. Toggle wrap, save to file, view previous (terminated) logs, pick a container, set tail count.
- **Exec & debug** — `s` opens an interactive shell in a pod (WebSocket→SPDY, raw-terminal handoff, resize); `D` attaches an **ephemeral debug container** (great for distroless) or a privileged **node debug** pod.
- **File copy** — `C` copies files to/from a pod (`kubectl cp` parity, tar over exec).
- **Workload actions** — scale, rolling restart, rollout status, **rollout history + undo**, **pause/resume**, and **`kubectl set`** (image / env / resources / service-account) + raw patch (`=`).
- **CronJobs** — trigger a run now (`kubectl create job --from` parity) and suspend/resume (`enter`).
- **Node operations** — **SSH into a node** (`s`) with your own `ssh` config and keys, cordon, uncordon, drain (skips DaemonSet/mirror pods), **taint** add/remove, and **`:nodetop`** CPU/MEM usage.
- **Port-forward** — `p` on a pod, **service, or workload** (resolves a ready backing pod).
- **Inspect & mutate** — YAML view, kubectl-style describe, `$EDITOR` edit (server-side apply), **label/annotate** (`L`), delete / force-kill, and **bulk multi-select** (`space`) for batch delete.
- **Apply from YAML** — `:apply` opens `$EDITOR` and **previews a server-side dry-run diff** before applying (multi-doc, any kind including CRDs).
- **CSR approve/deny** — `a` / `x` on a CertificateSigningRequest.
- **API discovery & docs** — `:explain <kind[.field.path]>` renders OpenAPI field docs; `:api-resources` / `:api-versions` list what the cluster serves.
- **Navigation** — command palette (`:`), context picker, namespace + **workload → pods** drill-in, runtime **sort**, and a **multi-term filter** (`/`) with column scoping, regex, and a suggestion dropdown.
- **Secrets are safe** — values are hidden in the table and redacted in YAML; `enter` reveals a chosen key on demand.
- **`:whoami`** — resolved identity + a `can-i` access-review grid.
- **Capsule dashboard** — `:tenants` renders a [Capsule](https://projectcapsule.dev/) multi-tenancy view (tier, quota bars, owner, status) when the operator is installed.
- **Metrics** (optional) — per-pod CPU/MEM columns and cluster gauges when `metrics-server` is installed.
- **Read-only mode** — disable every mutating action with one config flag.

### Under the hood

- **Resilient reads** — the rendered table is never cleared on a network blip; it's marked *stale* and keeps rendering while the watch reconnects. Terminal errors (`401`/`403`/TLS, including a failed exec credential plugin) stop retrying and surface an actionable banner — press `r` on it to rebuild the view, or to re-run your credential plugin and rebuild the session after re-authenticating.
- **Independently restartable views** — one informer per kind, so an RBAC `403` on one resource degrades only that view.
- **Fire-and-observe writes** — a mutation never edits the local cache; the resulting watch event does. A failed write shows a toast and leaves the read state untouched.

See [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) for the full design.

---

## Screenshots

| Pods | Deployments |
|---|---|
| ![pods](docs/screenshots/pods.png) | ![deployments](docs/screenshots/deployments.png) |
| **Multi-term filter** | **Demo** |
| ![filter](docs/screenshots/filter.png) | ![demo](docs/screenshots/demo.gif) |

These are generated reproducibly with [VHS](https://github.com/charmbracelet/vhs) — no manual capture:

```bash
brew install vhs
vhs docs/demo.tape     # → docs/screenshots/{pods,deployments,filter}.png + demo.gif
```

Point kubetui at a demo/dev cluster with representative resources first, then commit the generated images under `docs/screenshots/`.

---

## Install

### Homebrew

```bash
brew install 14f3v/tap/kubetui
```

The formula lives in [`14f3v/homebrew-tap`](https://github.com/14f3v/homebrew-tap) and is published automatically on each release.

### Download a binary

Grab the archive for your OS/arch from [Releases](https://github.com/14f3v/kubectl-tui/releases), extract it, and put `kubetui` on your `PATH`. On Linux/macOS:

```bash
install -m 0755 kubetui /usr/local/bin/kubetui
```

On Windows, download `kubetui_<version>_windows_amd64.zip` (`windows_arm64` on Arm devices), extract it into a folder of its own and add that folder to your user `PATH`, e.g. in PowerShell:

```powershell
$dir = "$env:LOCALAPPDATA\Programs\kubetui"
Expand-Archive .\kubetui_<version>_windows_amd64.zip -DestinationPath $dir -Force
$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
[Environment]::SetEnvironmentVariable('Path', "$userPath;$dir", 'User')
```

Then open a new terminal and run `kubetui`. To upgrade, run just the first two lines again with the new zip. See [Windows notes](#windows-notes) if SmartScreen blocks it.

### `go install`

```bash
go install github.com/14f3v/kubectl-tui/cmd/kubetui@latest
```

This works on Windows too, and installs `kubetui.exe` into Go's bin directory (`%USERPROFILE%\go\bin` by default).

### Build from source

Requires **Go 1.26+**.

```bash
git clone https://github.com/14f3v/kubectl-tui.git
cd kubectl-tui
go build -o kubetui ./cmd/kubetui
./kubetui
```

On Windows, name the binary `kubetui.exe` (`make build` does this for you):

```powershell
go build -o kubetui.exe ./cmd/kubetui
.\kubetui.exe
```

---

## Quick start

```bash
# Pick a cluster: the contexts in ~/.kube/config (or $KUBECONFIG), plus any
# kubeconfig you pasted into kubetui or loaded from a file
kubetui

# Connect straight to a kubeconfig file (remembered for the picker) and/or a context
kubetui -kubeconfig /path/to/kubeconfig
kubetui -context staging

# Open on a specific view
kubetui -kind deployments
```

Then:

- Press `:` and type a resource (e.g. `:deploy`) — the palette suggests matches as you type.
- Use `↑`/`↓` (or `j`/`k`) to move, `enter` to drill in, `esc` to go back.
- Press `?` any time for in-app help, `q` to quit.

### CLI flags

| Flag | Default | Description |
|---|---|---|
| `-kubeconfig <path>` | — | connect directly with this kubeconfig file (overrides `$KUBECONFIG` and `~/.kube/config`); kubetui remembers it in the cluster picker |
| `-context <name>` | the file's current-context | connect directly to this context, of `-kubeconfig` or else of your default kubeconfig |
| `-kind <kind>` | the view you left the cluster on, else `pods` | resource view the first cluster opens on; clusters you switch to later open where you left them |
| `-version` | — | print version and exit |

---

## Usage

### Starting

Plain `kubetui` opens the **cluster picker** (the one `:ctx` opens, see [Namespaces & contexts](#namespaces--contexts)) with the cluster you used last under the cursor, so going back to it is one `enter`; the first time, before you have used any, the cursor is on your kubeconfig's current-context. It lists the contexts in your kubeconfig and the kubeconfigs you pasted or loaded. A set `$KUBECONFIG` changes which contexts are listed; it does not skip the picker. With nothing to list, kubetui opens the paste box. Until a cluster is connected only the picker's keys, `?` and `q` work. A connect that fails leaves the picker up, with the error under that cluster's row, or above the list for a cluster that has no row (a `-context` your kubeconfig does not have). Whatever the picker could not read (a kubeconfig that does not load, an unreadable `state.yaml`) it says above the list, and it lists everything else.

`-kubeconfig` and `-context` skip the picker and connect directly. A `-kubeconfig` file is remembered by its absolute path, so the picker lists it from then on. If a direct connect fails, kubetui opens the picker and says why.

### The command line (`:`)

Press `:` to open the command palette, then type a resource name or alias and `enter`. The dropdown filters as you type; `↑`/`↓` select and `Tab` completes. Arguments work too (`:pods kube-system`).

```
:pods        :deploy        :svc         :nodes        :ns
:secrets     :hpa           :ingress     :crds         :ctx
```

Fully-qualified custom resources work too:

```
:certificates.cert-manager.io
:applications.argoproj.io
```

### Filtering (`/`)

Press `/` and filter the current table live. The filter is a set of **whitespace-separated terms combined with AND** — a row is kept only if it matches every term — so you can progressively narrow a list. A **suggestion dropdown** shows candidate values as you type; `↑`/`↓` and `Tab` cycle through them.

Each term is `[!][col:][~]value`:

| Syntax | Meaning |
|---|---|
| `web` | case-insensitive **substring** (matches namespace, name, or any cell) |
| `web prod` | multiple terms → **AND** (contains `web` *and* `prod`) |
| `ns:kube-system` | **column-scoped** — `ns:`/`name:` always, or any column title (`status:`, `image:`, …) |
| `ns:prod\|staging` | `\|` → **alternatives within one term** (`prod` *or* `staging`) |
| `~^web-\d+$` | leading `~` → case-insensitive **regex** |
| `!running` | leading `!` → **invert** (must NOT match) |
| `status:running ns:prod !error` | mix scopes, regex, and negation |

Terms are AND-ed, so `ns:prod ns:staging` asks for one namespace containing *both*
names and matches nothing. To match several values of the same column, use
alternation inside a single term: `ns:prod|staging`. Inversion applies to the
whole term, so `!ns:prod|staging` means "neither". Repeating the column inside an
alternative is accepted, so `ns:prod|ns:staging` works too and means the same
thing — the scope belongs to the whole term, so `ns:prod|staging` is the canonical
form. Alternation is plain text —
for anchored or pattern matching, the regex form still works
(`ns:~^(prod|staging)$`), and a `~` value is never split. Note `~` is only
recognized at the start of a value, so `a|~b` is two literal alternatives (the
second being the literal text `~b`).

An unknown `col:` is treated as literal text (so `nginx:1.25` matches that image tag). `esc` clears the filter.

### Sorting

| Key | Action |
|---|---|
| `>` | cycle the **sort column** |
| `<` | toggle **sort direction** |

### Namespaces & contexts

- `0`–`9` — jump namespace: `0` = all namespaces, `1`–`9` = your configured favorites (see [Configuration](#configuration)).
- `enter` on a **namespace** row — open that namespace's pods.
- Each cluster opens where you left it: on the same view (`:deploy`, `:svc`, …) and namespace, after a switch, after `r` on the expired-credentials banner, and the next time you start kubetui. A cluster you have not used yet opens on pods in its context's namespace (all namespaces if the context names none). `-kind` picks the view of the first cluster only.
- `:ctx` — open the **cluster picker**: every cluster kubetui knows (each context of your kubeconfig, kubeconfigs you pasted, and files you loaded), most recently used first, with `●` on the one you are on. `enter` connects, `p` pastes a kubeconfig, `f` loads a kubeconfig file by path, `ctrl+d` removes a saved entry and `esc` goes back.
  - `p` opens the **paste box**: paste a kubeconfig into it (the terminal's paste, e.g. `ctrl+shift+v` or right-click). The box never shows the text, only how much arrived, the contexts it found with their servers, and any problem; `↑`/`↓` picks the context to connect to. `ctrl+s` asks for a name (the context's, to start with; up to 64 characters), saves the kubeconfig in kubetui's own folder (see [Saved kubeconfigs](#saved-kubeconfigs)) and connects; `esc` cancels, asking first if anything was pasted. The name labels the cluster in the picker and, once connected, in the header and the window title next to its context, which tells apart the many pastes whose context is called `default`. Pasting a saved kubeconfig again under a new name renames it rather than saving a copy. A kubeconfig that runs a login command, reads files on your computer, logs in through an auth-provider or skips TLS verification is shown for review first, with secret values hidden, and a second `ctrl+s` saves it. That `ctrl+s` works only while the whole review is on the screen; on a short window kubetui asks you to make it taller. One that points to certificate or token files by a relative path is refused, since the path would break once saved; export a self-contained copy with `kubectl config view --raw --flatten --minify --context <name>`.
  - A file in that folder that kubetui has no record of (one copied in by hand, say) is listed as "needs review", and `enter` on it shows the same review before anything in it runs.
  - `f` takes a path as you would type it in a shell, a leading `~/` included. A file loaded with `f` is remembered by its absolute path, not copied, so later edits to it are picked up. Removing it only forgets the path; the file is left alone.
  - Contexts from your kubeconfig cannot be removed, since kubetui never edits that file. The cluster you are connected to cannot be removed either: switch to another one first.
  - `:ctx <name>` switches directly when exactly one cluster has that name (the name shown in the picker, or a context name). If several do, it opens the picker on the first of them.
  - The current cluster stays up while the new one connects, and esc cancels the connect, as does picking the cluster you are on. A failed connect leaves you where you were and says why: on its row while the picker is open, otherwise (as after `:ctx <name>` on a resource page) as a toast. Switching closes your port-forwards, so kubetui asks first when any are open.

### Resource actions

Available on resource tables (gated by kind, and disabled in read-only mode):

| Key | Action | Applies to |
|---|---|---|
| `enter` | drill in | pod→containers · **workload→pods** · secret→reveal · cronjob→menu · node→ops · namespace→pods |
| `d` | describe (kubectl-style) | most kinds |
| `y` | YAML view (`/` to search) | all |
| `l` | logs | pods · workloads (merged multi-pod) |
| `s` | shell (exec) · SSH session | pods · nodes |
| `D` | debug — ephemeral container / node debug pod | pods · nodes |
| `C` | copy files to/from (`kubectl cp`) | pods |
| `e` | edit in `$EDITOR` (server-side apply) | all |
| `=` | set image/env/resources/service-account · raw patch | pods, workloads |
| `L` | label / annotate | all |
| `p` | port-forward (resolves a ready pod) | pods, services, workloads |
| `S` | scale replicas | Deployments, StatefulSets, ReplicaSets |
| `r` | rollout menu (restart / status / history+undo / pause·resume) | Deployments, StatefulSets, DaemonSets |
| `a` · `x` | approve · deny | CertificateSigningRequests |
| `space` | select row (for bulk actions) | all |
| `ctrl+d` | delete (all selected, or the row) | all |
| `ctrl+k` | kill (force delete, grace 0) | all |

### Logs

Open with `l`. On a **workload**, logs from all matching pods are merged with color-coded `[pod]` tags.

| Key | Action |
|---|---|
| `j`/`k`, `PgUp`/`PgDn`, `g`/`G` | scroll |
| `f` | toggle follow (tail) |
| `w` | toggle soft-wrap |
| `C` | save buffer to a file |
| `p` | previous (terminated) container logs *(single pod)* |
| `c` | container picker *(single pod)* |
| `t` | set tail line count *(single pod)* |
| `esc` | back |

### Node operations

`enter` on a node opens a menu:

- **SSH** (also `s` on the node) — open an SSH session on the node, and come back to kubetui when you leave it. See below.
- **Cordon** / **Uncordon** — mark (un)schedulable.
- **Drain** — cordon, then evict pods (DaemonSet-owned and mirror pods are skipped). Confirm-gated.
- **Taint** — add or remove a taint.
- **Debug** (also `D` on the node) — a shell in a privileged pod on the node, for a node you have no SSH access to. The host's files are at `/host`; `chroot /host` gives you the node's own tools. It asks which image to start from and suggests one with a shell that the node already holds, so it also works where nodes cannot reach a public registry. `esc` cancels while the pod starts. The pod is removed when you leave the shell, when you cancel, and when it cannot start; one still pulling after 2 minutes is left, and named.

#### SSH

kubetui runs your own `ssh`, so your keys, agent, jump hosts, host-key checks and password prompts work as they do in your terminal. It never creates, copies or stores keys or passwords, and never writes to `~/.ssh`.

It connects straight away when your `~/.ssh/config` knows the node: by a `Host` entry with the node's name, by one with its IP, or by one whose `HostName` is its IP (so an entry you gave another name still works). After those it tries wildcard patterns such as `Host 10.0.*`; a bare `Host *` does not count.

Otherwise it asks for the user and connects to the node's IP. Answer `user@host` to go somewhere else, or leave it empty to let `ssh` pick the user. The answer is used until you quit kubetui; after a connection that failed, kubetui asks again with it filled in. Add an entry to `~/.ssh/config` to make it permanent. The same prompt appears when an entry has the node's name but an IP the node does not list, as happens when node names repeat between clusters. That entry is not used unless you answer `user@<entry>`, and the prompt says so.

kubetui first checks that the machine answers, or the first jump host on the way to it. `esc` cancels that, and it gives up after 10 seconds, or after the `ConnectTimeout` in your ssh config. Then `ssh` gets the terminal, and Ctrl+C cancels until you are logged in. An entry with a `ProxyCommand` goes straight to `ssh`.

If `ssh` cannot connect, kubetui shows its reason.

### Rollout history & undo

`r` on a Deployment/StatefulSet/DaemonSet → **History** lists revisions (newest first, current marked). `enter` rolls back to the selected revision (confirm-gated). **Restart** and **Status** are in the same menu.

### Apply from YAML

`:apply` opens `$EDITOR` on a blank manifest; save & quit to **server-side apply** it. Multi-document YAML is supported, and it works for any kind — including CRDs — resolving each object's type via discovery.

### Secrets

The secrets table only shows the type and data-key count. `enter` opens a reveal view where keys are masked; `enter` on a key toggles its cleartext value in memory. The YAML view shows each value as `<redacted: N bytes of KEY>`, and describe (`d`) shows each as its size, a service-account token included. The `:apply` preview shows a Secret's values as `<redacted: N bytes>`, with `, changed` on each value the apply would change.

`e` edits a Secret with its values masked as in the YAML view, so they are never written to the editor's temp file. Values you leave as placeholders are kept: kubetui puts them back from memory before applying. To change a value, replace its placeholder with the new value in plain text and kubetui encodes it to base64 for you; to paste ready-made base64, prefix it with `base64:`. `stringData` entries also pass through as plain text. A placeholder that is not under its own key, because the key was renamed or the placeholder was moved, copied or swapped, stops the apply with an error, and nothing is applied. If the Secret changed while the editor was open, the apply fails with a conflict instead of overwriting the newer values.

### Identity

`:whoami` shows the resolved user/groups (via `SelfSubjectReview`) and a `can-i` grid (list/create/delete pods, get secrets, list nodes, cluster-admin).

---

## Command reference

| Command | Aliases | Opens |
|---|---|---|
| `:pods` | `po`, `pod` | Pods |
| `:deployments` | `deploy`, `dp` | Deployments |
| `:statefulsets` | `sts` | StatefulSets |
| `:daemonsets` | `ds` | DaemonSets |
| `:replicasets` | `rs` | ReplicaSets |
| `:jobs` | `job` | Jobs |
| `:cronjobs` | `cj` | CronJobs |
| `:services` | `svc` | Services |
| `:ingresses` | `ing` | Ingresses |
| `:networkpolicies` | `netpol` | NetworkPolicies |
| `:endpointslices` | `eps` | EndpointSlices |
| `:configmaps` | `cm` | ConfigMaps |
| `:secrets` | `secret` | Secrets |
| `:persistentvolumeclaims` | `pvc` | PVCs |
| `:persistentvolumes` | `pv` | PVs |
| `:storageclasses` | `sc` | StorageClasses |
| `:serviceaccounts` | `sa` | ServiceAccounts |
| `:roles` · `:rolebindings` | — | RBAC (namespaced) |
| `:clusterroles` · `:clusterrolebindings` | `crb` | RBAC (cluster) |
| `:horizontalpodautoscalers` | `hpa` | HPAs |
| `:poddisruptionbudgets` | `pdb` | PDBs |
| `:resourcequotas` | `quota` | ResourceQuotas |
| `:limitranges` | `limits` | LimitRanges |
| `:nodes` | `no`, `node` | Nodes |
| `:namespaces` | `ns` | Namespaces |
| `:events` | `ev`, `event` | Events |
| `:portforwards` | `pf` | Active port-forwards |
| `:crds` | `crd` | CustomResourceDefinitions |
| `:<plural>.<group>` | — | Any resource by GVR (e.g. `certificates.cert-manager.io`) |
| `:certificatesigningrequests` | `csr` | CSRs (`a` approve / `x` deny) |
| `:apiservices` | `apiservice` | APIServices (kube-aggregator) |
| `:apply` | `create` | Apply YAML from `$EDITOR` (dry-run diff first) |
| `:nodetop` | `topnodes` | Node CPU/memory usage |
| `:explain <kind[.field]>` | `exp` | OpenAPI field docs (e.g. `:explain pod.spec.containers`) |
| `:api-resources` · `:api-versions` | — | Served resources / group-versions |
| `:ctx` | `context` | Cluster picker: every saved cluster (or `:ctx <name>`) |
| `:whoami` | `auth` | Identity + access review |
| `:tenants` | `tnt` | Capsule tenant dashboard |
| `:q` | `quit`, `exit` | Quit |

> Every built-in kind has a command — beyond those above, that includes `:priorityclasses` (`pc`), `:runtimeclasses`, `:ingressclasses`, `:leases`, the admission (`:vwc`, `:mwc`, `:vap`, …), flow-control (`:flowschemas`, `:prioritylevelconfigurations`), CSI-internal (`:csidrivers`, `:csinodes`, `:volumeattachments`, `:csistoragecapacities`), and kube-aggregator (`:apiservices`) kinds. Press `:` and start typing — the palette suggests matches.

### Global keys

| Key | Action |
|---|---|
| `:` | command palette |
| `/` | filter |
| `?` | help |
| `esc` | back / clear filter |
| `q` · `ctrl+c` | quit · force-quit |
| `0`–`9` | namespace (0 = all, 1–9 = favorites) |

---

## Configuration

kubetui reads an optional config file at **`~/.config/kubetui/config.yaml`** (or `$XDG_CONFIG_HOME/kubetui/config.yaml`); on Windows that is `%USERPROFILE%\.config\kubetui\config.yaml`. A missing or malformed file falls back to defaults.

```yaml
accent: indigo          # indigo | green | teal | pink | #RRGGBB
density: comfortable    # comfortable | compact
readOnly: false         # true disables every mutating action
tierLabel: tier         # label key shown as the TIER column (Capsule tenants)
favorites:              # namespaces on digit keys 1-9
  - kube-system
  - default
  - monitoring
```

| Key | Default | Notes |
|---|---|---|
| `accent` | `indigo` | preset name or a hex color |
| `density` | `comfortable` | `compact` removes inter-column padding |
| `readOnly` | `false` | when `true`, kubetui behaves as if your RBAC were read-only (see below) |
| `tierLabel` | `tier` | tenant label key for the TIER column |
| `favorites` | — | namespaces surfaced by the `1`–`9` keys |

### Saved kubeconfigs

Kubeconfigs you paste into kubetui are stored in **`clusters/`** next to the config file (`~/.config/kubetui/clusters/`, or `$XDG_CONFIG_HOME/kubetui/clusters/`). The folder is private to you (mode `0700`, files `0600` on Unix) and holds a `.gitignore` of `*` so a dotfiles repo never picks the credentials up. kubetui never writes `~/.kube/config`, your `$KUBECONFIG` files or a `--kubeconfig` file.

Beside `clusters/`, **`state.yaml`** lists the clusters kubetui knows and, for each, when you last used it and the view and namespace you were on. It holds names, paths, positions and the login commands you approved for a pasted kubeconfig, never credentials. A missing one is fine, and a malformed one is moved aside to `state.yaml.bad`. One kubetui cannot read never stops it: the picker says so and lists everything else, with your pasted kubeconfigs marked "needs review" until it can be read again. If it can't be written (a read-only or full config folder), kubetui says so once while it runs, tries again on exit and prints the error there if that fails too.

### Read-only mode

`readOnly: true` makes kubetui behave exactly as a read-only ServiceAccount would:
**create, update, patch and delete are refused**, and everything else works
normally. Refusal happens in the client transport, before a request leaves the
process, so it covers every client — including the SPDY/WebSocket transports
behind exec and port-forward — rather than depending on each page remembering to
check a flag.

Practically, that means these are also disabled, because Kubernetes treats them
as `create` on a pod subresource: **`s` exec/shell**, **`C` file copy** (a shell
or an upload can change a container from the inside), and **`p` port-forward**.
**SSH to a node** is disabled too. It makes no API request, so this one is a
check in kubetui rather than in the transport.

`:whoami` and its `can-i` grid keep working: `SelfSubjectReview` and
`SelfSubjectAccessReview` are POSTs by API shape but only ever read.

---

## Requirements & authentication

- **A kubeconfig**, or one pasted into kubetui. Resolution order: `-kubeconfig` flag (connects directly) → `$KUBECONFIG` (a list of files, merged; separate them with `:` on Linux/macOS and `;` on Windows) → `~/.kube/config`. Without `-kubeconfig` or `-context` kubetui opens the cluster picker, which lists the contexts found that way next to your pasted and loaded kubeconfigs. `-context` connects directly to that context; `:ctx` switches live.
- **Standard auth is supported** — client certificates, tokens, OIDC, and **exec credential plugins** (Teleport `tsh`, `aws eks get-token`, `gke-gcloud-auth-plugin`, etc.) all work through client-go's normal config resolution.
- **RBAC.** kubetui only does what your credentials allow; a forbidden resource shows a clear banner rather than failing. Mutating actions preflight a `SelfSubjectAccessReview` where possible.
- **Metrics** (CPU/MEM columns, cluster gauges) require `metrics-server`; they're simply absent otherwise.
- No cluster-side components are installed. The CRD browser uses the built-in Table protocol and discovery — the same APIs `kubectl get` uses.

---

## Windows notes

kubetui is a native Windows console app for **Windows 10 1809+ and Windows Server 2019+**. It needs a console that understands VT (ANSI) sequences, so in the legacy console mode ("Use legacy console" in the window's properties) it exits with a console-mode error.

- **Terminal.** Use **Windows Terminal** (the default on current Windows 11). The classic console window that PowerShell and cmd open on older systems works, but its fonts lack some of the symbols kubetui draws, so they show as boxes. On a Chinese, Japanese or Korean system code page it also draws the table and border glyphs two cells wide, which misaligns columns and boxes. Windows Terminal has neither problem.
- **Git Bash / mintty.** Recent Git for Windows releases run console programs on a pseudo console (ConPTY), and kubetui works there. Without one (an older Git Bash, or with pseudo console support turned off) you get a blank screen that ignores keys: run kubetui from Windows Terminal, or as `winpty kubetui`.
- **kubeconfig.** Found the same way kubectl finds it (normally `%USERPROFILE%\.kube\config`). `KUBECONFIG` takes a `;`-separated list on Windows, not `:`.
- **Pasting a kubeconfig.** Windows Terminal hands a paste to the paste box in one piece. The classic console window types it in key by key instead, which is slow and not reliable for a whole kubeconfig: there, save it to a file and load it with `f` in the cluster picker, or use Windows Terminal.
- **Config file.** `%XDG_CONFIG_HOME%\kubetui\config.yaml` if that variable is set, otherwise `%USERPROFILE%\.config\kubetui\config.yaml` — `%USERPROFILE%` even when `%HOME%` is set and kubectl reads its kubeconfig from there.
- **Saved kubeconfigs.** The `clusters/` and `state.yaml` files live in the same folder as the config file, `%XDG_CONFIG_HOME%\kubetui\` if that variable is set, otherwise `%USERPROFILE%\.config\kubetui\`. Windows has no `0700`/`0600`: the files rely on the folder's inherited ACL, which under `%USERPROFILE%` is limited to you, SYSTEM and Administrators. If `XDG_CONFIG_HOME` points outside your profile (say a shared drive), check who can read that folder, since kubetui does not change its ACL.
- **Editor.** `e` and `:apply` open `KUBE_EDITOR`, else `EDITOR`, else Notepad. kubetui waits for the editor to exit, so a GUI editor needs its wait flag: `$env:EDITOR = 'code --wait'`. Quote a program path that has spaces: `$env:EDITOR = '"C:\Program Files\Notepad++\notepad++.exe" -multiInst'`.
- **Paths in prompts.** The file-copy (`C`) and log-save prompts accept a quoted path, as Explorer's **Copy as path** produces. The log-save prompt suggests `%TEMP%\<pod>.log`.
- **SSH.** `s` on a node runs the `ssh` on your `PATH`; Windows 10 1809+ has it as the optional feature *OpenSSH Client*. The config it reads is `%USERPROFILE%\.ssh\config`.
- **Pod shells.** Arrow keys, Home/End, Delete, F-keys and colours work in `s` shells and debug sessions, and Ctrl+Z goes to the pod. Ctrl+Break ends the shell, not kubetui.
- **Downloaded file names.** A pod file whose name Windows can't hold (`:`, `<>"|?*`, a trailing dot or space, a device name such as `con` or `nul`) is saved under a cleaned-up name, and the toast says how many were renamed. Names that differ only in case land on the same file, and the toast warns when that happens.
- **Unsigned binary.** Release binaries aren't code-signed. If SmartScreen stops `kubetui.exe` ("Windows protected your PC"), choose **More info → Run anyway**, or clear the download mark before extracting with `Unblock-File .\kubetui_<version>_windows_amd64.zip`.

---

## Development

```bash
go build ./...          # build everything
go test ./...           # run the test suite
go vet ./...            # vet
gofmt -l internal cmd   # formatting check
```

### Layout

```
cmd/kubetui/            entrypoint
internal/app/           root Bubble Tea model: chrome, command line, keymap, routing
internal/view/          pages (one per kind + drill-ins, pickers, menus)
internal/engine/        watch/informer engine + coalescing; columns/ = per-kind projectors
internal/component/     the table component (widths, sort, render)
internal/action/        cluster actions: logstream, execshell, nodessh, editor, write, scale,
                        rollout, nodeops, apply (+dry-run diff), inspect, portfwd/portforward,
                        cp, debug, setspec, metaedit, cronjob, csr, dynbrowse (CRD/Table),
                        explain, apidisco
internal/k8s/           session: kubeconfig, clients, factory registration
internal/style/         theme (design tokens + prebuilt lipgloss styles)
internal/config/        config file loading
internal/metrics/       optional metrics-server integration
internal/tenant/        Capsule tenant dashboard
```

Adding a new **built-in** kind is a `columns/<kind>.go` projector plus a line in each of four registries (`view/kinds.go`, `k8s/session.go`, `action/inspect/inspect.go`, `k8s/resources.go`). Arbitrary CRDs need no code — they render through the Table protocol.

---

## Notes

- Built with `charm.land/bubbletea`, `charm.land/lipgloss`, `charm.land/bubbles` (v2) and `k8s.io/client-go`.
- Pasted kubeconfigs are saved under the `clusters/` folder, readable only by you, like `~/.kube/config`. kubetui never writes your own kubeconfig files (client-go's oidc provider refreshing tokens excepted). Secret values are never written to disk. `.gitignore` excludes local kubeconfig files.

## License

Licensed under the [Apache License 2.0](LICENSE).
