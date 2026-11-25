package rbtaddon

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/pflag"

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
type searchOptions struct{}

// searchSpec is the one definition of `search`: its help text and its flags.
func searchSpec(_ *searchOptions) addonsdk.CommandSpec {
	return addonsdk.CommandSpec{
		Sub:     "search",
		Summary: "pick a saved review request or bug by fuzzy search; the pick is printed as alias, server, id and URL",
		Usage:   "search [query...]",
		Examples: []string{
			"search fix",
			`update "$(review search fix)"`,
		},
		Flags:   pflag.NewFlagSet("search", pflag.ContinueOnError),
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
var confirmTTY = func(prompt string) (bool, error) { return false, errors.New("no terminal to confirm on") }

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
// 1 for any other failure.
func (a *App) pickIn(req protocol.PickRequest) (id string, code int, ok bool) {
	id, err := a.askPicker(req)
	switch {
	case errors.Is(err, addonsdk.ErrCancelled):
		return "", protocol.PickExitCancelled, false
	case errors.Is(err, addonsdk.ErrNoTTY):
		return "", protocol.PickExitNoTTY, false
	case err != nil:
		fmt.Fprintf(a.Stderr, "%s search: %s\n", a.name("review"), matcher.Sanitize(err.Error()))
		return "", 1, false
	}
	return id, 0, true
}

// runSearch is `search [query...]`: it opens the core picker over every saved review
// request and bug, pre-filtered with the query words, and prints what was picked.
// A request prints its requestLine, a bug prints one for each request filed under
// it. Cancelling prints nothing and exits 130; with no terminal the core lists the
// candidates on stderr and the exit status is 75.
func (a *App) runSearch(args []string) int {
	spec := searchSpec(&searchOptions{})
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
	id, code, ok := a.pickIn(protocol.PickRequest{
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
			fmt.Fprintln(a.Stdout, requestLine(q))
			return 0
		}
	}
	if bugID, isBug := strings.CutPrefix(id, "b:"); isBug {
		if _, found := recs.bug(bugID); found {
			return a.printBugRequests(recs, bugID)
		}
	}
	fmt.Fprintf(a.Stderr, "%s search: the picker returned an unknown choice\n", a.name("review"))
	return 1
}

// printBugRequests prints a requestLine for each request filed under the bug, in
// file order; a bug with none says so and fails.
func (a *App) printBugRequests(recs Records, bugID string) int {
	reqs := recs.under(bugID)
	if len(reqs) == 0 {
		fmt.Fprintf(a.Stderr, "bug %s has no review requests\n", matcher.Sanitize(bugID))
		return 1
	}
	for _, q := range reqs {
		fmt.Fprintln(a.Stdout, requestLine(q))
	}
	return 0
}
