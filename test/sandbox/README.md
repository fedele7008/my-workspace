# Manual sandbox

A persistent Linux container for trying my-workspace by hand, the way a newcomer
would: build it, install it, configure it, and use it in bash, zsh or fish. It holds
only this repository's source, copied from your working tree (uncommitted changes
included, but without `.git` and other top-level dotfiles).

The real RBTools (0.6.3 by default, the `rbt` command the rbt add-on wraps) is already
installed in the sandbox, system-wide in `/usr/local/bin/rbt`, like on a work machine.
my-workspace itself is not: you build and install it by hand, as below. Together with a
throwaway Review Board on your own machine ("A local Review Board server"), this lets you
run a real `rbt post` through the wrapper. RBTools 0.6 needs Python 2.7 and its old
OpenSSL, which is why they are in the image. This is a throwaway sandbox and never a
place for real logins.

The real `kubectl` v1.37.3 is in `/usr/local/bin`, and `mw-sandbox-kube` starts three
throwaway Kubernetes clusters (`dev`, `staging` and `prod`) inside the sandbox, with no
root and no internet, so you can try the kube add-on without touching a real cluster.
See "kube: local Kubernetes clusters".

The network is on by default, so you can clone from GitHub. `SANDBOX_NET=0` gives an
offline sandbox with only the private network of the local Review Board (no internet),
where a read-only module cache still builds everything. There are no host mounts unless
you ask for your SSH agent with `SANDBOX_SSH=1`. All capabilities are dropped and you
work as the non-root user `dev` (no sudo). Go 1.26 lives at `/usr/local/go`, and
`~/.local/bin` and `/usr/local/go/bin` are already on PATH.

This is for manual exploration. The automated test lanes are `make test-docker`.

## Start it

From the repo root on the host:

```sh
make sandbox                      # bash, Debian trixie: bash 5.2, zsh 5.9, fish 4.9.3
make sandbox SANDBOX_SHELL=zsh    # or SANDBOX_SHELL=fish
make sandbox SANDBOX_LANE=min     # Rocky Linux 8: bash 4.4.20, zsh 5.5.1, fish 3.3.1
make sandbox SANDBOX_NET=0        # offline: only the private Review Board network, no internet
make sandbox SANDBOX_SSH=1        # share your SSH agent (Docker Desktop only)
```

The shell is a normal interactive, non-login shell, like a terminal emulator starts.

## Build and install

Inside the sandbox:

```sh
cd ~/my-workspace
CGO_ENABLED=0 go build -trimpath -o bin/ ./cmd/...
mkdir -p ~/.local/bin ~/.local/lib/my-workspace/addons
install -m 0755 bin/my-workspace ~/.local/bin/
install -m 0755 bin/my-workspace-repo ~/.local/lib/my-workspace/addons/
install -m 0755 bin/my-workspace-rbt ~/.local/lib/my-workspace/addons/
install -m 0755 bin/my-workspace-kube ~/.local/lib/my-workspace/addons/
```

The last two lines are the rbt and kube add-ons. You only need them for the rbt and
kube sections below. On a real machine you add `~/.local/bin` to PATH yourself; the sandbox already has it.

## Configure

```sh
my-workspace config init
```

It prints the path of the starter file (`~/.config/my-workspace/config.yaml`). Edit it
with `vim` or `nano` and replace the line `addons: {}` with:

```yaml
addons:
  repo:
    enabled: true
```

## Hook into your shell

Add the line for each shell you want to try:

```sh
echo 'eval "$(my-workspace init bash)"' >> ~/.bashrc

echo 'eval "$(my-workspace init zsh)"' >> ~/.zshrc

mkdir -p ~/.config/fish
echo 'my-workspace init fish | source' >> ~/.config/fish/config.fish
```

Start a fresh shell that reads it: `exec bash`, `exec zsh` or `exec fish`, or run
`make sandbox-shell SANDBOX_SHELL=zsh` from another host terminal. Then check:

```sh
mw version
mw addons
repo help
```

## Clone from GitHub

HTTPS URLs work as they are:

```sh
repo clone https://github.com/OWNER/REPO.git 1.0
```

For an SSH URL such as `git@github.com:OWNER/REPO.git`, the sandbox needs your SSH agent.
First check on your Mac that the agent holds a key:

```sh
ssh-add -l
```

Then recreate the sandbox with forwarding on. Inside it, `ssh-add -l` lists the same key,
and the clone works:

```sh
make sandbox-reset SANDBOX_SSH=1
repo clone git@github.com:OWNER/REPO.git 1.0
```

GitHub's published host keys are preinstalled in `/etc/ssh/ssh_known_hosts`, so the first
connection to github.com asks nothing. Other hosts still ask as usual.

A note on safety:

- While forwarding is on, programs in the sandbox can ask your agent to sign, but they
  cannot read or copy your keys.
- Docker Desktop's socket belongs to root with mode 0660. So `SANDBOX_SSH=1` also gives
  the container the root group (gid 0). `dev` keeps uid 1000 and gets no capabilities.
- The feature needs Docker Desktop, which provides `/run/host-services/ssh-auth.sock`.

## Tools

Besides bash, zsh, fish, tmux and vim, the sandbox has everyday tools: `ssh`, `rg`, `fd`,
`jq`, `tree`, `htop`, `dig`, `ip`, `ping`, `strace`, `lsof`, `rsync`, `wget`, `zip`,
`unzip`, `openssl` and the real `kubectl`. Man pages and bash completion work too.

`locate` uses an index built with the image, so it does not know files you create later.

## Try it offline with a local demo repository

```sh
git config --global user.name dev
git config --global user.email dev@example.invalid
git init -q ~/src/demo
git -C ~/src/demo commit -q --allow-empty -m init
git -C ~/src/demo branch 1.2
git -C ~/src/demo branch 1.3

repo clone ~/src/demo 1.2
repo clone ~/src/demo 1.3
cd ~
rj demo 1.2
pwd
repo ls
rj demo
```

`rj demo 1.2` jumps to `~/work/demo-1.2`. `rj demo` matches two profiles and opens the
picker. tmux is available if you want to try several shells side by side.

## rbt (RBTools 0.6)

The sandbox carries the real rbt, the program the rbt add-on wraps. It is installed
system-wide, so it is the only `rbt` before you turn the add-on on:

```sh
rbt --version        # RBTools 0.6.3
type -a rbt          # one line: rbt is /usr/local/bin/rbt
```

To try another 0.6 release, recreate the sandbox. Take `0.6`, `0.6.0`, `0.6.1`, `0.6.2` or
`0.6.3`. RBTools 0.6.0 prints just `RBTools 0.6`:

```sh
make sandbox-reset SANDBOX_RBTOOLS=0.6.1
```

Once you enable the rbt add-on, `rbt` becomes a shell function that adds your review
profile and then runs this program. The original stays reachable as `rbt-ordinary`.
RBTools 0.6 runs on Python 2.7 with an old OpenSSL, which is why both are in the image. That
is fine for a throwaway sandbox. Never type a real Review Board login in it.

## A local Review Board server

`make rb-up` starts a throwaway Review Board 8.1 with two demo git repositories on your
machine, so the real `rbt post` has something real to talk to. Run it on the host, in the
repo root. The order of `make rb-up` and `make sandbox` does not matter:

```sh
make rb-up       # start and seed it; prints URLs, logins and the seeded review requests
make sandbox     # joins the private network mw-rb-net by itself
```

The first start pulls four images (about 1 GB, so Docker Hub must be reachable once) and
Review Board sets itself up, which takes a few minutes. The summary at the end looks
like this:

```
rb-up: seed verified
  web UI on this Mac:   http://127.0.0.1:18088/
  inside the sandbox:   http://reviewboard.test/   (second name: http://rb2.test/)
  demo repositories:    git://git.test/demo-core.git   git://git.test/demo-tools.git
  throwaway logins:     admin/admin (site admin)   dev/dev   alice/alice
  review group:         core
  seeded requests:      #1 by dev, #2 by alice (not saved under any alias)
  The logins are throwaway and reachable only on 127.0.0.1 and the private network mw-rb-net.
rb-up: mw-sandbox-latest joined mw-rb-net; Review Board answers there at http://reviewboard.test/
```

What the lines mean:

- `seed verified`: the demo data was checked through Review Board's own API.
- `web UI on this Mac`: open it in your browser and log in as `admin` to see what rbt posts.
  The port is open on `127.0.0.1` only.
- `inside the sandbox`: use `http://reviewboard.test/` for your profile. `http://rb2.test/` is
  the same server under a second name. The wrapper treats it as another server, which is
  handy for trying the checks that stop a post going to the wrong one.
- `demo repositories`: clone exactly these addresses. Both have the branches `master` and
  `with-rc`, and `with-rc` carries a `.reviewboardrc` file.
- `throwaway logins` and `review group`: `dev` is the user you post as, `alice` owns
  request #2, and `core` is the group review requests go to.
- `seeded requests`: two review requests that already exist. Neither is in your alias list yet.

The logins only work on this throwaway server and it listens on your machine only.
Never reuse a real password for them.

How the sandbox reaches the server depends on `SANDBOX_NET`:

- `1` (default): the sandbox has the internet and also joins the private network
  `mw-rb-net`. It joins by itself when it is created, at every `make sandbox`, and when
  you start the server after the sandbox is already running.
- `0`: the sandbox has `mw-rb-net` and nothing else. It reaches the Review Board and the
  demo repositories but has no internet. Building still works from the modules in the
  image. Switch with `make sandbox-reset SANDBOX_NET=0`.

The server has three more targets:

- `make rb-down` stops it and keeps everything, so `make rb-up` brings back the same
  review requests.
- `make rb-clean` removes it: the containers, its data, the private network and the four
  images it pulled. An image or network that something still uses stays, and `rb-clean`
  says so.
- `make rb-smoke` is an opt-in end-to-end check: it starts a separate throwaway copy on
  its own port, runs one real `rbt post` automatically, removes that copy and the images
  it pulled, and needs the network. It is never part of `make test-docker`.

## Walk through the rbt wrapper

Do this in a sandbox with the Review Board running. The commands are the ones the
walkthrough used. Ask for the oldest shells with `make sandbox SANDBOX_LANE=min` if you
want bash 4.4, zsh 5.5 and fish 3.3 (add `SANDBOX_RBTOOLS=0.6` for RBTools 0.6).

### 1. Install and turn on the add-on

Build and install with the rbt add-on as shown under "Build and install". Then run these
lines, skipping any you already ran under "Configure" and "Hook into your shell" (adding
the hook line twice only repeats it):

```sh
my-workspace config init
my-workspace addons enable repo --yes
echo 'eval "$(my-workspace init bash)"' >> ~/.bashrc
exec bash -i
my-workspace addons enable rbt           # answer y; Enter keeps both function names; answer y once more
exec bash -i
```

The last question is whether `rbt` may wrap the real rbt. Say yes. Then check that rbt is
a function and that the original is still reachable:

```sh
for n in rbt review rbt-ordinary; do type $n | head -1; done
rbt-ordinary --version
```

All three are functions, and `rbt-ordinary --version` prints `RBTools 0.6.3`.

### 2. Clone, make a profile and link it

```sh
git config --global user.name dev
git config --global user.email dev@example.invalid
repo clone git://git.test/demo-core.git master
review profile add local --server http://reviewboard.test --target-groups core --publish
cd ~/work/demo-core-master
review link local
```

Clone exactly `git://git.test/demo-core.git`. Review Board finds the repository by the
address of the clone's origin, so a clone from any other address is not recognised.

### 3. See what would run, then post

```sh
rbt --dry-run post
```

prints what it would run and posts nothing:

```
→ rbt profile local (linked to demo-core-master)
rbt post --server=http://reviewboard.test --target-groups=core --publish
injected: --server=http://reviewboard.test (profile local)
injected: --target-groups=core (profile local)
injected: --publish (profile local)
```

Now commit a change and post it. Commit something new before every post: the same commit
twice gives `HTTP 409`.

```sh
echo '# change 1' >> hello.py && git commit -qam 'change 1'
rbt post
```

rbt asks for a login at its own prompts (`dev`, then `dev`). The banner comes first, then
the `Username:` prompt, just as in plain rbt:

```
→ rbt profile local (linked to demo-core-master)

==> HTTP Authentication Required
Enter authorization information for "Web API" at reviewboard.test
Username: dev
Password:
Review request #3 posted.

http://reviewboard.test/r/3/
http://reviewboard.test/r/3/diff/
```

Your review request number may differ. After rbt finishes, a small form titled
`save review request #3 (http://reviewboard.test)` offers to save it under an alias. Enter
saves it with the suggested alias (`demo-core-master-master`) and Esc saves nothing. Check:

```sh
review alias ls
```

### 4. Update the same review request

```sh
echo '# change 2' >> hello.py && git commit -qam 'change 2'
review update demo-core-master-master
```

It prints `updating review request 3 on http://reviewboard.test (demo-core-master-master)`
and posts a second diff to the same request, with no form. You are already logged in, so
there is no prompt.

### 5. Ctrl-C at the login prompt

rbt keeps its login in `~/.rbtools-cookies`. Move the file aside to see the prompt again:

```sh
mv ~/.rbtools-cookies ~/.rbtools-cookies.aside
echo '# change 3' >> hello.py && git commit -qam 'change 3'
review update demo-core-master-master
```

Press Ctrl-C at `Username:`, then run `echo $?` (in fish `echo $status`). It prints `130`.
The terminal is as it was and the review records are unchanged. Do it once more, this time
typing `dev` and pressing Ctrl-C at `Password:`. Put the file back when you are done:

```sh
mv ~/.rbtools-cookies.aside ~/.rbtools-cookies
```

### 6. The original rbt

```sh
rbt-ordinary --version
git checkout -q master && echo '# plain' >> hello.py && git commit -qam plain
rbt-ordinary post
```

`rbt-ordinary` never goes through the add-on, so it knows no profile and says
`Unable to find a Review Board server for this source code tree.` (`rbt --no-profile post`
says the same on `master`).

### Edge cases to try

Each one is a short variation of the steps above. Commit something new before each post.

- A request you did not create through the wrapper: `rbt post -r 1` posts a new diff to
  the seeded request #1 (yours, as `dev`) and offers to save it, because the number is
  not saved yet.
- Someone else's request: `rbt post -r 2` fails with `You do not have permissions to
  modify this review request`. The exit status is 1 and no form opens.
- A second server: `review profile add alt --server http://rb2.test --target-groups core`,
  then `review link 'demo-*' alt`. Clone `git://git.test/demo-tools.git` (`repo clone
  git://git.test/demo-tools.git master`) and `rbt post` from `~/work/demo-tools-master`.
  It posts to `http://rb2.test/` and asks you to log in again, because the server name
  differs. Then `review update demo-core-master-master` there stops with `the active rbt
  profile alt posts to http://rb2.test`, and `review update demo-core-master-master
  --server http://rb2.test` stops with `belongs to http://reviewboard.test`. Both exit with
  status 2 and post nothing.
- The `with-rc` branch: `git checkout with-rc` in `demo-core-master`. It has a
  `.reviewboardrc` that names the server. `rbt --dry-run post` still adds your profile's
  options, while `rbt --no-profile post` posts through the committed file. The save form
  shows `http://reviewboard.test` as the server.
- No terminal. The save form needs a terminal, and "terminal" means the process can open
  `/dev/tty`. Redirecting stdin, stdout and stderr is not enough, because tmux or a
  terminal window still gives your shell one. Start the command in a new session to see
  what happens without:
  `setsid -w bash -c 'eval "$(my-workspace init bash)"; rbt post </dev/null 2>&1 | cat'`.
  The post still goes through, nothing is saved, and a line tells you how: `review request 7
  created — save with: review alias add 7 <alias> --bug …`. Scripts, cron and CI have no
  terminal either.
- The same commit twice: `rbt post` again with no new commit prints `ERROR: Error creating
  review request: The commit ID specified has already been used. (HTTP 409, API Error
  204)`. The exit status is 1 and nothing is offered.

### zsh and fish

The profile, the link and your aliases live in files under `~/.config/my-workspace`, so
they are already there. Only the hook line is per shell:

```sh
echo 'eval "$(my-workspace init zsh)"' >> ~/.zshrc
exec zsh

mkdir -p ~/.config/fish
echo 'my-workspace init fish | source' >> ~/.config/fish/config.fish
exec fish
```

Check with `type rbt`: zsh says `rbt is a shell function`, and fish prints the function.
Then repeat steps 3 to 5. Everything behaves the same. The one difference is how you
read the exit status in step 5: `echo $status` in fish.

### Carry a login to another home

rbt's login can travel with an export, inside the encrypted bundle. The flag is off by
default. A second home folder plays the new machine, because the sandbox user has no sudo:

```sh
my-workspace export ~/w.mwbundle --with-rbt-cookies
```

Type a throwaway password of at least 12 characters, twice. The output lists
`cookie in rbt/cookies/rbtools-cookies file (rbt cookies)` among the secrets. Then:

```sh
OLD=$HOME
mkdir -p $OLD/newhome
HOME=$OLD/newhome MW_ADDON_DIR=$OLD/.local/lib/my-workspace/addons my-workspace import ~/w.mwbundle
```

Use `OLD=$HOME` as shown: writing `HOME=$HOME/newhome` makes the second `$HOME` expand to the
new home as well, and the add-ons are not found. At the checklist of repos to clone,
leave everything unticked, and answer `n` when it offers to install the shell hook. It
reports `rbt cookies: added: wrote ~/.rbtools-cookies`. Check that the login arrived:

```sh
cmp ~/.rbtools-cookies ~/newhome/.rbtools-cookies && echo cookies-same
cd ~/work/demo-core-master
HOME=$OLD/newhome rbt-ordinary api-get --server http://reviewboard.test /session/ </dev/null
```

The answer holds `"authenticated": true` and no `Username:` prompt appeared. Run this from
inside a clone: outside one, rbt says `The current directory does not contain a checkout
from a supported source code repository`. Without `--with-rbt-cookies` the export says
`bundle contains no secrets` and the login stays behind. API tokens have their own flag: a
profile's `api_token` goes into the bundle only with `--with-rbt-tokens`, and without it the
export prints one line for each profile whose token it left out. Remove what you made:

```sh
cd ~ && rm -rf ~/newhome ~/w.mwbundle
```

When you are done with the whole walkthrough, `make rb-clean` on the host removes the
server and its images, and `make sandbox-clean` removes the sandbox.

## kube: local Kubernetes clusters

The kube add-on switches a terminal between Kubernetes clusters (`kc`), keeps
the list of clusters (`kube`) and puts a production guard in front of `kubectl`.
To try it you need clusters, and you never want to try a production guard on a
real one. So the sandbox starts three throwaway clusters of its own:

- `dev`, with its API server at `https://127.0.0.1:6441`
- `staging`, at `https://127.0.0.1:6442`
- `prod`, at `https://127.0.0.1:6443`

Each one is a real `kube-apiserver` with its own controller-manager and
scheduler. The three share one etcd. The nodes are fake: kwok (Kubernetes
Without Kubelet) pretends there are two nodes per cluster and marks every pod
Running, so no container ever starts. Everything listens on `127.0.0.1` inside
the sandbox, runs as `dev` without root, and needs no internet. `dev` and
`staging` each hold a `web` deployment (2 pods) and an `api` deployment (1 pod)
in the namespace `shop`. `prod` has `web` (3), `api` (2) and, in the namespace
`payments`, `billing` (2).

### 1. Start the clusters

Build and install first, with the kube add-on, as shown under "Build and
install". Then:

```sh
mw-sandbox-kube up
```

The first start creates keys and certificates, starts the daemons, and puts two
nodes and the sample deployments into every cluster. It takes about a minute:

```
mw-sandbox-kube: creating keys and certificates for dev
mw-sandbox-kube: creating keys and certificates for staging
mw-sandbox-kube: creating keys and certificates for prod
mw-sandbox-kube: started etcd
mw-sandbox-kube: started dev apiserver
mw-sandbox-kube: started staging apiserver
mw-sandbox-kube: started prod apiserver
mw-sandbox-kube: started dev controller-manager
mw-sandbox-kube: started dev scheduler
mw-sandbox-kube: started dev kwok
mw-sandbox-kube: started staging controller-manager
mw-sandbox-kube: started staging scheduler
mw-sandbox-kube: started staging kwok
mw-sandbox-kube: started prod controller-manager
mw-sandbox-kube: started prod scheduler
mw-sandbox-kube: started prod kwok
mw-sandbox-kube: seeding dev: two nodes, namespaces and deployments
mw-sandbox-kube: seeding staging: two nodes, namespaces and deployments
mw-sandbox-kube: seeding prod: two nodes, namespaces and deployments
mw-sandbox-kube: ~/.kube/config was absent: created it as a copy of dev.yaml

mw-sandbox-kube: clusters up (etcd on 127.0.0.1:2379)
  dev      https://127.0.0.1:6441  2 nodes  3 pods running
  staging  https://127.0.0.1:6442  2 nodes  3 pods running
  prod     https://127.0.0.1:6443  2 nodes  7 pods running

Kubeconfigs: ~/kube-sandbox/{dev,staging,prod,all}.yaml
Try it:      kubectl --kubeconfig ~/kube-sandbox/prod.yaml get pods -A
Logs:        ~/kube-sandbox/logs
Stop:        mw-sandbox-kube down
```

The four kubeconfig files are your way in. `dev.yaml`, `staging.yaml` and
`prod.yaml` hold one cluster each. `all.yaml` holds all three as separate
contexts and has no current one. The line about `~/.kube/config` appears only
when nothing was there: the script made it as a plain copy of `dev.yaml`, like a
machine whose kubeconfig was never registered anywhere. You will use that in
step 8. Look at the dev cluster with the real kubectl, which does not know about
the add-on yet:

```sh
kubectl --kubeconfig ~/kube-sandbox/dev.yaml get nodes,deploy,pods -A
```

You see two Ready nodes, two Available deployments and three Running pods:

```
NAME              STATUS   ROLES    AGE   VERSION
node/dev-node-1   Ready    <none>   66s   kwok-v0.8.0
node/dev-node-2   Ready    <none>   66s   kwok-v0.8.0

NAMESPACE   NAME                  READY   UP-TO-DATE   AVAILABLE   AGE
shop        deployment.apps/api   1/1     1            1           65s
shop        deployment.apps/web   2/2     2            2           65s

NAMESPACE   NAME                       READY   STATUS    RESTARTS   AGE
shop        pod/api-7c5b468964-4lc5j   1/1     Running   0          65s
shop        pod/web-69c6f74b8b-q77fs   1/1     Running   0          65s
shop        pod/web-69c6f74b8b-v4fsz   1/1     Running   0          65s
```

Pod names and ages differ on your machine. The clusters keep what you change in
them: `kubectl scale` takes effect and a deleted pod is replaced by its
deployment, just like on a real cluster.

### 2. Turn the add-on on

```sh
my-workspace config init            # skip it if you already ran it
my-workspace addons enable kube
```

It lists the names it adds and asks `y/N`; say `y`. A form then offers the three
function names (`kubectl`, `kube` and `kc`); Enter keeps each one. Last, it asks
whether the add-on's `kubectl` may take over the name of the real one. Say `y`:
the real kubectl stays reachable as `kubectl-ordinary`.

```
…
enable add-on kube? [y/N] y
…
open a new shell or run 'exec $SHELL' to get: kubectl, kube, kc
```

In a script, give both answers up front: `my-workspace addons enable kube --yes
--allow-shadow kubectl </dev/null`. The shell hook under "Hook into your shell"
has to be in `~/.bashrc` (or the file of your shell). Start a fresh shell and
check the four names:

```sh
exec bash -i
type kubectl kubectl-ordinary kube kc | grep 'is a function'
```

```
kubectl is a function
kubectl-ordinary is a function
kube is a function
kc is a function
```

### 3. Register the clusters

The add-on only knows the clusters you register. Do the three in three different
ways:

```sh
kube add dev ~/kube-sandbox/dev.yaml
kube add staging ~/kube-sandbox/staging.yaml --copy
kube add prod ~/kube-sandbox/prod.yaml
```

```
added dev (production; 'kube prod off dev' if it is not)
added staging (production; 'kube prod off staging' if it is not)
kept a copy at ~/.config/my-workspace/kube/staging.yaml
added prod (production; 'kube prod off prod' if it is not)
```

`dev` and `prod` point at the files in `~/kube-sandbox` and use them in place.
`staging` has a private copy under `~/.config/my-workspace/kube/`, which is the
one that travels in an export (step 11). Every new cluster starts as production,
so a forgotten flag never leaves production unguarded. Turn the guard off on
`dev` and `staging`, which asks a question each (add `--yes` to skip it), and
make sure it is on for `prod`:

```sh
kube prod off dev
kube prod off staging
kube prod on prod
kube ls | cut -c1-50
```

```
Turn off the production guard for dev? [y/N] y
dev is not production: kubectl no longer guards it
Turn off the production guard for staging? [y/N] y
staging is not production: kubectl no longer guards it
prod is production: kubectl asks before risky commands
   NAME     PROD  CONTEXT  SERVER
   dev      -     dev      https://127.0.0.1:6441
   staging  -     staging  https://127.0.0.1:6442
   prod     PROD  prod     https://127.0.0.1:6443
```

`kube ls` also shows the kubeconfig of each cluster; `cut` leaves it out so the
lines fit here.

### 4. Another way in: import a folder

`kube rm` takes a cluster off the list. A file you pointed at is never touched,
and for a copied cluster it asks first (`--yes` answers for you). Then `kube
import` registers every kubeconfig file in a folder in one go:

```sh
kube rm dev
kube rm prod
kube rm staging --yes
kube import ~/kube-sandbox
```

```
removed dev; its kubeconfig was not touched
removed prod; its kubeconfig was not touched
removed staging and deleted its copy ~/.config/my-workspace/kube/staging.yaml
kube: import: skipped all.yaml: no current-context
added dev (production)
added prod (production)
added staging (production)
imported 3 cluster(s), skipped 1
('kube prod off NAME' for one that is not production)
```

It skipped `all.yaml` because that file has no current context, so it would not
know which of its three clusters to register. `all.yaml` is for `--context`,
which pins one context of a file under a name of your own:

```sh
kube add all-prod ~/kube-sandbox/all.yaml --context prod
kube ls | cut -c1-50
kube rm all-prod
```

```
added all-prod (production; 'kube prod off all-prod' if it is not)
   NAME      PROD  CONTEXT  SERVER
   dev       PROD  dev      https://127.0.0.1:6441
   prod      PROD  prod     https://127.0.0.1:6443
   staging   PROD  staging  https://127.0.0.1:6442
   all-prod  PROD  prod     https://127.0.0.1:6443
removed all-prod; its kubeconfig was not touched
```

Now put things back the way step 3 left them. Adding a name that is registered
replaces its file and makes it production again, so turn the flags off once
more:

```sh
kube add dev ~/kube-sandbox/dev.yaml
kube add staging ~/kube-sandbox/staging.yaml --copy
kube add prod ~/kube-sandbox/prod.yaml
kube prod off dev --yes
kube prod off staging --yes
kube prod on prod
```

### 5. Switch this terminal

```sh
kc dev
NO_COLOR=1 mw_kube_prompt; echo
kube status
```

```
→ dev
[k8s:dev]
this terminal: dev
global: ~/.kube/config is not managed (treated as production)
```

`kc dev` points this terminal at `dev` and nothing else. `mw_kube_prompt` is the
segment for your prompt (next step). `kube status` shows both sides: the cluster
of this terminal, and the global one, which is whatever `~/.kube/config` is.
Right now that is the plain copy of `dev.yaml` that `mw-sandbox-kube` made,
which the add-on does not manage, so it treats it as production. Step 8 shows
what that means.

`kc` with no name opens a picker. Move with the arrow keys, Enter picks, Esc
cancels:

```
kc: choose a cluster
>
  NAME     PROD  CONTEXT  SERVER
▸ dev      -     dev      https://127.0.0.1:6441
  prod     PROD  prod     https://127.0.0.1:6443
  staging  -     staging  https://127.0.0.1:6442
  3/3
```

A few letters that match one name switch at once: `kc prod`. Other terminals
keep their own cluster.

### 6. The cluster in your prompt

Add one line for your shell below the hook line in its rc file, then start a new
shell. Try the line in the terminal you have open first, to see it work:

```sh
# bash, in ~/.bashrc:
PS1='$(mw_kube_prompt --ps1) '"$PS1"

# zsh, in ~/.zshrc:
setopt PROMPT_SUBST
PROMPT='$(mw_kube_prompt --ps1) '$PROMPT

# fish, in ~/.config/fish/config.fish:
functions --copy fish_prompt my_fish_prompt
function fish_prompt
    mw_kube_prompt
    echo -n ' '
    my_fish_prompt
end
```

After the bash line, with a terminal that has no cluster of its own yet:

```
[k8s:?] $ kc dev
→ dev
[k8s:dev] $ kc prod
→ prod (PROD)
[k8s:PROD prod] $ kc --unset
kc: this terminal now follows ~/.kube/config
[k8s:?] $
```

`[k8s:dev]` means this terminal uses `dev`, which is not production. `[k8s:PROD
prod]` is red and means production. `[k8s:?]` means the kubeconfig in use is not
one of your clusters, which is the plain copy again, and the guard treats it as
production.

### 7. The production guard

Switch to `prod`. Reading never asks:

```sh
kc prod
kubectl get pods -n shop
```

Pick a pod name from your own list for the next lines (yours differ). A delete
asks you to type the cluster name; Enter cancels:

```
$ kubectl delete pod web-69c6f74b8b-jt59n -n shop

  PRODUCTION  prod  (https://127.0.0.1:6443)
  kubectl delete pod web-69c6f74b8b-jt59n -n shop

  Type the cluster name to run it, or press Enter to cancel:
  >
kubectl: cancelled
```

Nothing was sent to the cluster. Run it again and type `prod`. The delete goes
through, and `kubectl get pods -n shop` shows a new pod that the deployment made
in its place:

```
$ kubectl delete pod web-69c6f74b8b-jt59n -n shop

  PRODUCTION  prod  (https://127.0.0.1:6443)
  kubectl delete pod web-69c6f74b8b-jt59n -n shop

  Type the cluster name to run it, or press Enter to cancel:
  > prod
pod "web-69c6f74b8b-jt59n" deleted from shop namespace
```

`kubectl scale` asks the same way. The banner shows the exact command that will
run:

```
$ kubectl scale deployment web --replicas=4 -n shop

  PRODUCTION  prod  (https://127.0.0.1:6443)
  kubectl scale deployment web '--replicas=4' -n shop

  Type the cluster name to run it, or press Enter to cancel:
  > prod
deployment.apps/web scaled
```

`kubectl-ordinary` is the real kubectl and never asks. Use it to put the
replicas back:

```sh
kubectl-ordinary scale deployment web --replicas=3 -n shop
```

On `dev` nothing asks: `kc dev`, then the same delete runs at once.

Without a terminal there is nobody to ask, so the guard blocks the command.
Start it in a new session to see that (put a pod name of `prod` where it says
`NAME`):

```sh
setsid -w bash -c 'eval "$(my-workspace init bash)"
kc prod
kubectl delete pod -n shop NAME'
```

```
→ prod (PROD)
kubectl: blocked: no terminal to confirm on
```

The exit status is 1 and the pod is still there. Scripts and cron jobs have no
terminal either.

### 8. A kubeconfig the add-on does not know

In a terminal that never ran `kc`, `kubectl` follows `~/.kube/config`. Here that
is the plain copy of `dev.yaml`, which is not registered, so the guard cannot
tell what it is. It treats it as production and asks for the context name (`kc
--unset` puts a terminal back in that state):

```
$ kubectl delete pod api-7c5b468964-6zhgx -n shop

  UNKNOWN TARGET (treated as production)
  the cluster is not in the kube registry
  context dev
  server  https://127.0.0.1:6441
  kubectl delete pod api-7c5b468964-6zhgx -n shop

  Type the context name to run it, or press Enter to cancel:
  >
```

Press Enter. The next step makes `~/.kube/config` a registered cluster.

### 9. Switch every terminal

`kc NAME --global` points `~/.kube/config` itself at a cluster, so every
terminal that has not picked its own, and every tool that reads
`~/.kube/config`, follows it:

```sh
kc dev --global
kube status
```

The old `~/.kube/config` was a real file, so it is kept as a backup with the
time in its name. Then `~/.kube/config` is a link to `dev.yaml`:

```
kc: your previous ~/.kube/config is saved as
kc:   ~/.kube/config.mw-backup-20261201T200927Z
→ dev
kc: ~/.kube/config now points at it (every terminal without its own)
this terminal: dev
global: dev
```

For a production cluster the same command shows a banner and asks for the name,
because every terminal would use it:

```
$ kc prod --global

  PRODUCTION  prod  (https://127.0.0.1:6443)
  every terminal will use it (~/.kube/config)

  Type the cluster name to run it, or press Enter to cancel:
  >
```

Type `prod`, check `kube status`, then go back with `kc dev --global`.

### 10. Check it with doctor

```sh
my-workspace doctor | sed -n '/^kube$/,$p'
```

The `kube` section lists what the guard covers and what it does not, and checks
your setup. Two of the longer lines are shown as `…` here:

```
kube
  ✓ not guarded: \kubectl and command kubectl skip the wrapper function
  ✓ not guarded: an absolute path such as /usr/bin/kubectl skips the wrapper
  ✓ not guarded: kubectl-ordinary (the escape hatch) runs the real kubectl
  …
  ✓ to guard a script, call: my-workspace run kube kubectl -- ARGS
  …
  ✓ not guarded: kuberc aliases and defaults (kubectl 1.34+), bar retargets
  ✓ a pinned context is applied only through the wrapper, never in helm or k9s
  ✓ tools that write ~/.kube/config write into the global cluster's file
  ✓ such tools: kubectl config, kind, minikube, aws/gcloud/az get-credentials
  ✓ kube.yaml: 3 clusters (1 production)
  ✓ ~/.kube/config points at cluster dev; writes go to its file
  ✓ the prompt index is up to date
  ✓ kubectl v1.37.3 at /usr/local/bin/kubectl; guard tables from v1.37.3

21 ok, 2 warnings, 0 errors
```

The two warnings are about the zsh and fish hooks you have not added. No line in
the `kube` section is a failure.

### 11. Export and import

The staging copy travels in an export, because it lives in the add-on's own
folder. The files that `dev` and `prod` point at do not. A second home folder
plays the new machine:

```sh
my-workspace export ~/k.mwbundle 2>&1 | head -n 2
```

Type a throwaway password of at least 12 characters, twice:

```
/home/dev/k.mwbundle
export: wrote /home/dev/k.mwbundle (1 add-ons, 3 files)
```

The lines after those two say the bundle holds secrets: the private key of the
staging kubeconfig. Then import it into a second home. Use `OLD=$HOME` as shown,
so the add-ons are still found:

```sh
OLD=$HOME
mkdir -p $OLD/newhome
HOME=$OLD/newhome MW_ADDON_DIR=$OLD/.local/lib/my-workspace/addons \
  my-workspace import ~/k.mwbundle
```

Type the password. Answer `n` when it offers to install the shell hook. Among
its lines are the clusters whose files did not come along:

```
import: kube: dev: ~/kube-sandbox/dev.yaml is missing
…
import: kube: prod: ~/kube-sandbox/prod.yaml is missing
```

Look at the second home. `dev` and `prod` are marked with `!` and come in as
production, and `staging` arrived with its copy:

```sh
HOME=$OLD/newhome kube ls | cut -c1-50
ls $OLD/newhome/.config/my-workspace/kube
```

```
! kubeconfig missing; fix it with: kube add NAME NEWPATH
   NAME     PROD  CONTEXT  SERVER
!  dev      PROD  dev      https://127.0.0.1:6441
!  prod     PROD  prod     https://127.0.0.1:6443
   staging  -     staging  https://127.0.0.1:6442
staging.yaml
```

Remove what you made:

```sh
cd ~ && rm -r ~/newhome ~/k.mwbundle
```

### 12. Stop, start and reset

```sh
mw-sandbox-kube status
```

```
  etcd                       running
  dev apiserver              running  ready
  dev controller-manager     running
  dev scheduler              running
  dev kwok                   running
  staging apiserver          running  ready
  staging controller-manager running
  staging scheduler          running
  staging kwok               running
  prod apiserver             running  ready
  prod controller-manager    running
  prod scheduler             running
  prod kwok                  running
```

The exit status is 0 when everything runs and answers, 1 when something is
stopped or not ready, and 3 when nothing runs. `mw-sandbox-kube down` stops
everything and keeps the objects. `mw-sandbox-kube up` brings the same clusters
back with what you changed in them and the same certificates, so the
registrations keep working, including the copied one. After the second `up`, its
summary looks like the first:

```sh
mw-sandbox-kube down
mw-sandbox-kube up | tail -n 9
```

```
mw-sandbox-kube: clusters up (etcd on 127.0.0.1:2379)
  dev      https://127.0.0.1:6441  2 nodes  3 pods running
  staging  https://127.0.0.1:6442  2 nodes  3 pods running
  prod     https://127.0.0.1:6443  2 nodes  7 pods running

Kubeconfigs: ~/kube-sandbox/{dev,staging,prod,all}.yaml
Try it:      kubectl --kubeconfig ~/kube-sandbox/prod.yaml get pods -A
Logs:        ~/kube-sandbox/logs
Stop:        mw-sandbox-kube down
```

A container restart stops the clusters, but not their files, so run
`mw-sandbox-kube up` again. `mw-sandbox-kube reset` stops everything and deletes
`~/kube-sandbox`: the data, the keys and the four kubeconfigs. It removes
`~/.kube/config` only if that is still the plain copy it made, and keeps a link,
which works again after the next `up`. Backups named
`~/.kube/config.mw-backup-*` are never touched.

```
mw-sandbox-kube: ~/.kube/config is a link into ~/kube-sandbox; kept
mw-sandbox-kube: (it works again after the next up)
mw-sandbox-kube: deleted ~/kube-sandbox
mw-sandbox-kube: after the next up, clusters registered with --copy need
mw-sandbox-kube: kube add NAME FILE --copy again (they hold the old keys)
```

The new keys are different, so a cluster registered with `--copy` holds the old
keys and needs `kube add NAME FILE --copy` again. A cluster you pointed at works
again at once.

### zsh and fish

The list of clusters and their flags live in files under
`~/.config/my-workspace`, so they are already there. Only the hook and the
prompt line are per shell, as under "Hook into your shell" and step 6. Then
`type kubectl` says `kubectl is a shell function` in zsh, and fish prints the
function. Everything behaves the same.

## Lifecycle

State persists across `make sandbox` sessions and container restarts.

- `make sandbox` starts or reuses the container and opens a shell. It warns when your
  source changed since the container was created, or when it was created with other
  `SANDBOX_NET` or `SANDBOX_SSH` values.
- `make sandbox-shell` opens another shell in the running sandbox.
- `make sandbox-reset` discards the container (and its home) and starts a fresh one built
  from the current source. That also discards the local Kubernetes clusters.
- A container restart (`docker restart mw-sandbox-latest`) stops the local Kubernetes
  clusters but keeps their files; `mw-sandbox-kube up` brings them back.
- `make sandbox-clean` removes the container and image of `SANDBOX_LANE`.
- `make rb-up`, `make rb-down`, `make rb-clean` and `make rb-smoke` start, stop, remove and
  check the local Review Board (see "A local Review Board server"). `make sandbox` joins
  the running server's network by itself.
- `make docker-clean` removes all project images and containers, the local Review Board's
  volumes and networks and its four pinned images (never forced), and the `mw-builder`
  builder with its cache. It never touches another project's containers, volumes,
  networks or images, even when their names look alike.

## Knobs

| Variable | Values | Meaning |
|---|---|---|
| `SANDBOX_LANE` | `latest` (default), `min` | Which distribution to use. |
| `SANDBOX_SHELL` | `bash` (default), `zsh`, `fish` | Which shell `make sandbox` opens. |
| `SANDBOX_NET` | `1` (default), `0` | `0` creates a container with only the private Review Board network (no internet). Takes effect when the container is created; switch with `make sandbox-reset SANDBOX_NET=0`. |
| `SANDBOX_SSH` | `0` (default), `1` | `1` shares your SSH agent from Docker Desktop. Takes effect when the container is created; switch with `make sandbox-reset SANDBOX_SSH=1`. |
| `SANDBOX_RBTOOLS` | `0.6`, `0.6.0`, `0.6.1`, `0.6.2`, `0.6.3` (default) | The real RBTools release in the image. Takes effect when the image is built; switch with `make sandbox-reset SANDBOX_RBTOOLS=0.6`. |
| `RB_PORT` | `18088` (default) | The port of the Review Board web page, on `127.0.0.1` only. Used by `make rb-up`. |
| `RB_SMOKE_PORT` | `18089` (default) | The port of the throwaway copy that `make rb-smoke` starts. |
| `RB_WAIT` | `240` (default) | Seconds `make rb-up` waits for Review Board to answer before it gives up and keeps the data. |
| `RB_IMAGE` | digest-pinned only | Overrides the Review Board image. The value must end in `@sha256:` and a digest, or `make rb-up` refuses it. `RB_DB_IMAGE`, `RB_MEMCACHED_IMAGE` and `RB_NGINX_IMAGE` work the same way for the other three images. Give them on the `make` command line. The defaults are in `test/rb/images.env`. |
| `MW_BUILDER` | name, or empty | Project buildx builder (default `mw-builder`); empty means plain `docker build`. |
| `KEEP_IMAGES` | `1` | Test lanes only: keep the lane images a run built. |

## Disk

- Project builds use the dedicated builder `mw-builder`, so its cache can be removed
  alone: `docker buildx prune --builder mw-builder` for the cache only, or
  `make docker-clean` for everything.
- Cache that older runs left in the default builder cannot be separated per project.
  Pruning it is a global decision left to you.
- The `moby/buildkit` image that buildx pulled is shared tooling and is left in place.
- Each sandbox image is about 380 MB larger for the Kubernetes binaries (the real
  kubectl, the API server, controller manager, scheduler, etcd and kwok). The two
  images measured 1.18 GB (latest) and 1.26 GB (min) in total on arm64.
- The local Review Board pulls four images, about 1 GB together, and keeps its data in
  Docker volumes. `make rb-down` frees nothing on disk. `make rb-clean` removes the data
  and the images it pulled. `make docker-clean` removes them too, never forced and never
  anything of another project's. A tag you pulled yourself, such as `postgres:17-alpine`,
  stays.
