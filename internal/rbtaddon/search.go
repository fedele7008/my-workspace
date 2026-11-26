package rbtaddon

import (
	"bufio"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/pflag"

	"my-workspace/internal/formrun"
	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// This file is the search verb (RBT-08, D-27): the core's fuzzy picker over every
// saved review request alias and bug, and a line on stdout for whatever was picked.

func init() {
	register(subcommand{
		names:   []string{"search"},
		summary: "find a saved review request or bug by fuzzy search and print it",
		run:     func(a *App, args []string) int { return a.runSearch(args) },
		spec:    func() addonsdk.CommandSpec { return searchSpec(&searchOptions{}) },
	})
}

// searchOptions holds the values of `search`'s flags.
type searchOptions struct{ action bool }

// searchSpec is the one definition of `search`: its help text and its flags.
func searchSpec(o *searchOptions) addonsdk.CommandSpec {
	fs := pflag.NewFlagSet("search", pflag.ContinueOnError)
	fs.SetInterspersed(true)
	fs.BoolVar(&o.action, "action", false, "after the pick, offer a menu: update, show the URL, edit or remove the alias")
	return addonsdk.CommandSpec{
		Sub:     "search",
		Summary: "pick a saved review request or bug by fuzzy search; the pick is printed as alias, server, id and URL",
		Usage:   "search [query...] [--action]",
		Examples: []string{
			"search fix",
			`update "$(review search fix)"`,
			"search --action login",
		},
		Flags:   fs,
		MinArgs: 0,
		MaxArgs: -1,
	}
}

// pickStub, when set, answers picker requests instead of the core; only a test
// sets it.
var pickStub func(req protocol.PickRequest) (string, error)

// askPicker draws the core's picker for req (a.Ctx.Pick) and returns the id chosen.
func (a *App) askPicker(req protocol.PickRequest) (string, error) {
	if pickStub != nil {
		return pickStub(req)
	}
	return a.Ctx.Pick(req)
}

// confirmTTY asks a yes/no question on the controlling terminal; a test replaces
// it. An error means no answer could be asked for (no terminal): never a yes.
var confirmTTY = askYesNo

// askYesNo prints prompt on the controlling terminal and reads one line from it
// (never from stdin, which may be a pipe or the output of another command). Only
// y or yes, in any case, is a yes.
func askYesNo(prompt string) (bool, error) {
	tty, err := openTTY()
	if err != nil {
		return false, err
	}
	defer tty.Close()
	fmt.Fprint(tty, prompt+" ")
	line, err := bufio.NewReader(tty).ReadString('\n')
	if err != nil && line == "" {
		return false, err
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true, nil
	}
	return false, nil
}

// reviewURL is the web address of review request id on server: the server without a
// trailing slash, then /r/<id>/.
func reviewURL(server string, id int) string {
	return strings.TrimRight(server, "/") + "/r/" + strconv.Itoa(id) + "/"
}

// requestLine is what a picked request prints: alias, server, id and review URL,
// separated by tabs, so `update "$(search ...)"` finds the alias before the first
// tab (aliasArg) while a script can still cut the other fields. Every field is
// plain text; none can hold a tab.
func requestLine(q Request) string {
	server := matcher.Sanitize(q.Server)
	return strings.Join([]string{matcher.Sanitize(q.Alias), server, strconv.Itoa(q.ID), reviewURL(server, q.ID)}, "\t")
}

// serverHost is how a server is shown in a row: the host (and port) when the server
// is a URL, the text itself otherwise.
func serverHost(server string) string {
	if u, err := url.Parse(server); err == nil && u.Host != "" {
		return u.Host
	}
	return server
}

// searchHeader names the picker's columns.
var searchHeader = []string{"alias or bug", "id", "server", "bugs"}

// requestRow is the picker row of one request.
func requestRow(q Request) protocol.PickItem {
	bugs := "unfiled"
	if len(q.Bugs) > 0 {
		bugs = strings.Join(q.Bugs, ", ")
	}
	search := append([]string{q.Alias, strconv.Itoa(q.ID), q.Server}, q.Bugs...)
	search = append(search, q.Note)
	return protocol.PickItem{
		ID:     "r:" + q.Alias,
		Cells:  cleanAll(q.Alias, "#"+strconv.Itoa(q.ID), serverHost(q.Server), bugs),
		Search: cleanAll(search...),
	}
}

// cleanAll sanitises every text.
func cleanAll(texts ...string) []string {
	out := make([]string, len(texts))
	for i, t := range texts {
		out[i] = matcher.Sanitize(t)
	}
	return out
}

// searchRows are the picker's rows: every request in file order, then every bug.
// Recorded text may have been edited by hand, so every cell and search part is
// sanitised; a row whose id repeats an earlier one is dropped (the picker needs
// unique ids).
func searchRows(r Records) []protocol.PickItem {
	var rows []protocol.PickItem
	seen := map[string]bool{}
	add := func(it protocol.PickItem) {
		if !seen[it.ID] {
			seen[it.ID] = true
			rows = append(rows, it)
		}
	}
	for _, q := range r.Requests {
		add(requestRow(q))
	}
	for _, b := range r.Bugs {
		add(protocol.PickItem{
			ID:     "b:" + b.ID,
			Cells:  cleanAll("bug "+b.ID, b.Title, plural(len(r.under(b.ID)), "request"), ""),
			Search: cleanAll(b.ID, b.Title, b.Note),
		})
	}
	return rows
}

// pickIn asks the picker and returns its answer, or the exit code to end with: 130
// for a cancel and 75 for no terminal (the core has already listed the candidates),
// 1 for any other failure. verb names the command in that failure's line.
func (a *App) pickIn(verb string, req protocol.PickRequest) (id string, code int, ok bool) {
	id, err := a.askPicker(req)
	switch {
	case errors.Is(err, addonsdk.ErrCancelled):
		return "", protocol.PickExitCancelled, false
	case errors.Is(err, addonsdk.ErrNoTTY):
		return "", protocol.PickExitNoTTY, false
	case err != nil:
		fmt.Fprintf(a.Stderr, "%s %s: %s\n", a.name("review"), verb, matcher.Sanitize(err.Error()))
		return "", 1, false
	}
	return id, 0, true
}

// runSearch is `search [query...] [--action]`: it opens the core picker over every
// saved review request and bug, pre-filtered with the query words, and prints what
// was picked. A request prints its requestLine, a bug prints one for each request
// filed under it. With --action the pick is followed by a menu instead (a bug first
// by a second pick over its requests). Cancelling prints nothing and exits 130;
// with no terminal the core lists the candidates on stderr and the exit status is
// 75.
func (a *App) runSearch(args []string) int {
	var o searchOptions
	spec := searchSpec(&o)
	rest, code, done := spec.Parse(a.Ctx, a.cmdID(), args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	recs, code, ok := a.loadRecords("search")
	if !ok {
		return code
	}
	if len(recs.Requests) == 0 && len(recs.Bugs) == 0 {
		fmt.Fprintln(a.Stderr, "no bugs or review request aliases yet")
		return 1
	}
	rows := searchRows(recs)
	if len(rows) > protocol.PickMaxItems {
		fmt.Fprintf(a.Stderr, "%s search: showing the first %d of %d entries\n", a.name("review"), protocol.PickMaxItems, len(rows))
		rows = rows[:protocol.PickMaxItems]
	}
	id, code, ok := a.pickIn("search", protocol.PickRequest{
		Title:  a.name("review") + " search",
		Header: searchHeader,
		Items:  rows,
		Query:  strings.Join(rest, " "),
		Prompt: "> ",
	})
	if !ok {
		return code
	}
	if alias, isReq := strings.CutPrefix(id, "r:"); isReq {
		if q, found := recs.byAlias(alias); found {
			if o.action {
				return a.requestMenu(recs, q)
			}
			fmt.Fprintln(a.Stdout, requestLine(q))
			return 0
		}
	}
	if bugID, isBug := strings.CutPrefix(id, "b:"); isBug {
		if _, found := recs.bug(bugID); found {
			return a.pickedBug(recs, bugID, o.action)
		}
	}
	fmt.Fprintf(a.Stderr, "%s search: the picker returned an unknown choice\n", a.name("review"))
	return 1
}

// pickedBug handles a picked bug: its requests' lines, or with action a second pick
// over those requests followed by the menu. A bug with no requests says so and
// fails either way.
func (a *App) pickedBug(recs Records, bugID string, action bool) int {
	reqs := recs.under(bugID)
	if len(reqs) == 0 {
		fmt.Fprintf(a.Stderr, "bug %s has no review requests\n", matcher.Sanitize(bugID))
		return 1
	}
	if !action {
		for _, q := range reqs {
			fmt.Fprintln(a.Stdout, requestLine(q))
		}
		return 0
	}
	rows := make([]protocol.PickItem, len(reqs))
	for i, q := range reqs {
		rows[i] = requestRow(q)
	}
	id, code, ok := a.pickIn("search", protocol.PickRequest{
		Title:  matcher.Sanitize(bugID) + " requests",
		Header: searchHeader,
		Items:  rows,
		Prompt: "> ",
	})
	if !ok {
		return code
	}
	if alias, isReq := strings.CutPrefix(id, "r:"); isReq {
		if q, found := recs.byAlias(alias); found {
			return a.requestMenu(recs, q)
		}
	}
	fmt.Fprintf(a.Stderr, "%s search: the picker returned an unknown choice\n", a.name("review"))
	return 1
}

// menuItems are the actions --action offers for a picked request.
var menuItems = []protocol.PickItem{
	{ID: "update", Cells: []string{"update", "post new changes to this review request"}, Search: []string{"update"}},
	{ID: "url", Cells: []string{"url", "print its address"}, Search: []string{"url"}},
	{ID: "edit", Cells: []string{"edit", "change the alias, bugs or note"}, Search: []string{"edit"}},
	{ID: "remove", Cells: []string{"remove", "forget the alias (the review itself stays)"}, Search: []string{"remove"}},
}

// requestMenu asks which action to take on q and runs it. The menu's title names
// the request.
func (a *App) requestMenu(recs Records, q Request) int {
	id, code, ok := a.pickIn("search", protocol.PickRequest{
		Title:  matcher.Sanitize(fmt.Sprintf("%s (#%d on %s)", q.Alias, q.ID, q.Server)),
		Header: []string{"action", "what it does"},
		Items:  menuItems,
		Prompt: "> ",
	})
	if !ok {
		return code
	}
	switch id {
	case "update":
		return a.updateRecord(q, ownFlags{}, nil)
	case "url":
		fmt.Fprintln(a.Stdout, matcher.Sanitize(reviewURL(q.Server, q.ID)))
		return 0
	case "edit":
		return a.editRequest(recs, q)
	case "remove":
		return a.removeRequest(q)
	}
	fmt.Fprintf(a.Stderr, "%s search: the picker returned an unknown choice\n", a.name("review"))
	return 1
}

// editRequest is the menu's edit: the save form (offerForm(), reached through the
// runOfferForm seam) prefilled with the request's alias, bugs and note, saved
// through the records file with the same rules as `alias edit`: the alias stays
// unique and a new bug is created in the same edit. Bugs the form keeps stay in
// their recorded order, and a bug the records no longer know is not dropped.
func (a *App) editRequest(recs Records, q Request) int {
	name := a.name("review")
	tty, err := openTTY()
	if err != nil {
		fmt.Fprintf(a.Stderr, "%s search: editing needs a terminal; nothing changed (without one use: %s alias edit %s ...)\n", name, name, matcher.Sanitize(q.Alias))
		return 1
	}
	defer tty.Close()
	taken := func(alias string) bool {
		if alias == q.Alias {
			return false
		}
		_, used := recs.byAlias(alias)
		return used
	}
	ans := offerAnswer{Bugs: slices.Clone(q.Bugs), Alias: q.Alias, Note: q.Note, Taken: taken}
	if err := runOfferForm(tty, "edit "+matcher.Sanitize(q.Alias), recs.Bugs, &ans); err != nil {
		var interrupted *formrun.InterruptedError
		if errors.Is(err, formrun.ErrFormCancelled) || errors.As(err, &interrupted) {
			fmt.Fprintln(a.Stderr, "nothing changed")
			return protocol.PickExitCancelled
		}
		fmt.Fprintf(a.Stderr, "%s search: %s\n", name, matcher.Sanitize(err.Error()))
		return 1
	}
	var bugs []string
	for _, b := range q.Bugs {
		if _, known := recs.bug(b); !known || slices.Contains(ans.Bugs, b) {
			bugs = append(bugs, b)
		}
	}
	for _, b := range ans.Bugs {
		if !slices.Contains(bugs, b) {
			bugs = append(bugs, b)
		}
	}
	for _, nb := range splitBugIDs(ans.NewBug) {
		if !slices.Contains(bugs, nb) {
			bugs = append(bugs, nb)
		}
	}
	changed := false
	nq, created, err := a.recordStore().updateRequest(q.Alias, func(r *Request) error {
		before := *r
		r.Alias, r.Note, r.Bugs = strings.TrimSpace(ans.Alias), strings.TrimSpace(ans.Note), bugs
		changed = r.Alias != before.Alias || r.Note != before.Note || !slices.Equal(r.Bugs, before.Bugs)
		return nil
	})
	if err != nil {
		return a.recFailure("search", err)
	}
	a.noteCreatedBugs(created)
	if !changed {
		fmt.Fprintf(a.Stderr, "review request alias %s is already as given\n", nq.Alias)
		return 0
	}
	fmt.Fprintf(a.Stderr, "updated review request alias %s\n", nq.Alias)
	return 0
}

// removeRequest is the menu's remove: it forgets the alias after an explicit y on
// the terminal. Without a terminal, or with any other answer, nothing is removed.
func (a *App) removeRequest(q Request) int {
	prompt := fmt.Sprintf("remove alias %s (review request %d on %s)? [y/N]", q.Alias, q.ID, q.Server)
	yes, err := confirmTTY(matcher.Sanitize(prompt))
	if err != nil {
		fmt.Fprintf(a.Stderr, "%s search: cannot ask for confirmation: %s; nothing changed\n", a.name("review"), matcher.Sanitize(err.Error()))
		return 1
	}
	if !yes {
		fmt.Fprintln(a.Stderr, "nothing changed")
		return 0
	}
	if err := a.recordStore().RemoveRequest(q.Alias); err != nil {
		return a.recFailure("search", err)
	}
	fmt.Fprintf(a.Stderr, "removed alias %s (the review request itself is untouched)\n", matcher.Sanitize(q.Alias))
	return 0
}

// errNoOpener means there is no way to open a link here (no opener, or no display).
var errNoOpener = errors.New("no way to open a link here")

// lookPath and startOpener are the seams under the default openURL; only a test
// replaces them.
var (
	lookPath    = exec.LookPath
	startOpener = func(u string) error { return errNoOpener }
)

func defaultOpenURL(a *App, u string) error { return errNoOpener }

// openURL opens u with the system opener; a test replaces it.
var openURL = defaultOpenURL
