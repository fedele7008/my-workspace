package rbtaddon

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/pflag"
	"golang.org/x/term"

	"my-workspace/internal/formrun"
	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// This file is the search verb (RBT-08, D-27): the core's fuzzy picker over every
// saved review request alias and bug, and, for whatever was picked, a labelled
// block on stdout when stdout is a terminal, the machine line otherwise.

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
		Sub: "search",
		Summary: "pick a saved review request or bug by fuzzy search; on a terminal it is shown as a labelled block, " +
			"and captured or piped a request is printed as alias, server, id and URL, " +
			"a bug as bug:<ID> and its title, and either line works as update's name; " +
			"alias: or bug: before the query keeps only that kind",
		Usage: "search [alias:|bug:][query...] [--action]",
		Examples: []string{
			"search fix",
			"search bug:JIRA",
			`update "$(review search login)"`,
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

// requestLine is what a picked request prints when stdout is not a terminal
// (captured, piped or redirected): alias, server, id and review URL, separated by
// tabs, so `update "$(search ...)"` finds the alias before the first tab
// (aliasArg) while a script can still cut the other fields. Every field is plain
// text; none can hold a tab. A picked bug prints bugLine instead. On a terminal
// requestBlock is printed instead (D-17 amended for terminal stdout only,
// 2026-11-30).
func requestLine(q Request) string {
	server := matcher.Sanitize(q.Server)
	return strings.Join([]string{matcher.Sanitize(q.Alias), server, strconv.Itoa(q.ID), reviewURL(server, q.ID)}, "\t")
}

// bugLine is what a picked bug prints (D-17): the prefix "bug:" (bugPrefix) and
// the ID, a tab and its title, so `update "$(search ...)"` reads the bug through
// its prefix (nameArg) and a script can cut the title. Both fields are sanitised,
// so the line holds exactly one tab.
func bugLine(b Bug) string {
	return bugPrefix + matcher.Sanitize(b.ID) + "\t" + matcher.Sanitize(b.Title)
}

// stdoutIsTerminal reports whether the add-on's stdout is a terminal; a test
// replaces it. Core `run` hands the add-on the user's own stdout, and the shell
// functions never capture it, so this is the user's terminal for a bare
// `review search` and a pipe or file for `$(review search)`, `| cat` or `> f`.
var stdoutIsTerminal = writerIsTerminal

// writerIsTerminal is true only when w is an *os.File that is a terminal. The
// check runs inside the file's RawConn (never File.Fd(), which would switch the
// file to blocking mode, as in capture_pty_linux.go). Any other writer or any
// error is false, so the machine line is the fail-safe (T-3q9-03).
func writerIsTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok || f == nil {
		return false
	}
	rc, err := f.SyscallConn()
	if err != nil {
		return false
	}
	is := false
	if err := rc.Control(func(fd uintptr) { is = term.IsTerminal(int(fd)) }); err != nil {
		return false
	}
	return is
}

// blockWidth is the widest a cut value of the labelled block may be: an 8-column
// label and a space before it keep the line within 80 columns.
const blockWidth = 71

// blockLine is one line of the labelled block: label left-aligned in 8 columns, a
// space, and the sanitised value, cut to blockWidth columns with "…" when cut is
// set (an address is never cut: a cut one is useless).
func blockLine(label, value string, cut bool) string {
	value = matcher.Sanitize(value)
	if cut {
		value = ansi.Truncate(value, blockWidth, "…")
	}
	return fmt.Sprintf("%-8s %s\n", label, value)
}

// requestBlock is what a picked request prints when stdout is a terminal: its
// alias, `#<id> on <host>`, its bugs (or unfiled), its review URL and, when set,
// its note, one labelled line each. Recorded text may have been edited by hand, so
// every value is sanitised (T-3q9-02).
func requestBlock(q Request) string {
	server := matcher.Sanitize(q.Server)
	bugs := "unfiled"
	if len(q.Bugs) > 0 {
		bugs = strings.Join(q.Bugs, ", ")
	}
	var b strings.Builder
	b.WriteString(blockLine("alias", q.Alias, true))
	b.WriteString(blockLine("request", "#"+strconv.Itoa(q.ID)+" on "+serverHost(server), true))
	b.WriteString(blockLine("bugs", bugs, true))
	b.WriteString(blockLine("url", reviewURL(server, q.ID), false))
	if strings.TrimSpace(q.Note) != "" {
		b.WriteString(blockLine("note", q.Note, true))
	}
	return b.String()
}

// bugBlock is what a picked bug prints when stdout is a terminal: its ID, its
// title (or (none)), its requests (none, or how many and their aliases in records
// order) and, when link is not empty, its tracker link, one labelled line each.
func bugBlock(bug Bug, reqs []Request, link string) string {
	title := bug.Title
	if title == "" {
		title = "(none)"
	}
	requests := "none"
	if len(reqs) > 0 {
		aliases := make([]string, len(reqs))
		for i, q := range reqs {
			aliases[i] = q.Alias
		}
		requests = strconv.Itoa(len(reqs)) + " (" + strings.Join(aliases, ", ") + ")"
	}
	var b strings.Builder
	b.WriteString(blockLine("bug", bug.ID, true))
	b.WriteString(blockLine("title", title, true))
	b.WriteString(blockLine("requests", requests, true))
	if link != "" {
		b.WriteString(blockLine("link", link, false))
	}
	return b.String()
}

// serverHost is how a server is shown in a row: the host (and port) when the server
// is a URL, the text itself otherwise.
func serverHost(server string) string {
	if u, err := url.Parse(server); err == nil && u.Host != "" {
		return u.Host
	}
	return server
}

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

// searchRows are the flat picker rows: every request in file order, then every bug.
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

// Section titles and headers of the search picker (D-12): review requests and
// bugs can always be told apart, each kind under its own columns.
var (
	requestSectionHeader = []string{"alias", "id", "server", "bugs"}
	bugSectionHeader     = []string{"bug", "requests", "title"}
)

// searchSections are the search picker's rows as two sections: "review requests"
// (every request in file order, the cells of requestRow) and "bugs" (every bug in
// file order: its ID, how many requests are filed under it, its title). Recorded
// text may have been edited by hand, so every cell and search part is sanitised;
// a row whose id repeats an earlier one is dropped (the picker needs unique ids
// across sections). The picker returns only an id, which runSearch maps back
// through these records (`r:<alias>`, `b:<ID>`).
func searchSections(r Records) []protocol.PickSection {
	seen := map[string]bool{}
	var reqs, bugs []protocol.PickItem
	add := func(to *[]protocol.PickItem, it protocol.PickItem) {
		if !seen[it.ID] {
			seen[it.ID] = true
			*to = append(*to, it)
		}
	}
	for _, q := range r.Requests {
		add(&reqs, requestRow(q))
	}
	for _, b := range r.Bugs {
		add(&bugs, protocol.PickItem{
			ID:     "b:" + b.ID,
			Cells:  cleanAll(b.ID, strconv.Itoa(len(r.under(b.ID))), b.Title),
			Search: cleanAll(b.ID, b.Title, b.Note),
		})
	}
	return []protocol.PickSection{
		{Title: "review requests", Header: requestSectionHeader, Items: reqs},
		{Title: "bugs", Header: bugSectionHeader, Items: bugs},
	}
}

// capSections keeps at most limit items over all sections, cutting from the end
// (bugs first), and reports how many there were.
func capSections(secs []protocol.PickSection, limit int) (kept []protocol.PickSection, total int) {
	for _, s := range secs {
		total += len(s.Items)
	}
	left := limit
	for _, s := range secs {
		if len(s.Items) > left {
			s.Items = s.Items[:left]
		}
		left -= len(s.Items)
		kept = append(kept, s)
	}
	return kept, total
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
// was picked. When stdout is a terminal (stdoutIsTerminal) a request prints its
// requestBlock and a bug its bugBlock; otherwise a request prints its requestLine
// and a bug its bugLine (D-17, amended for terminal stdout only on 2026-11-30). An alias:
// or bug: prefix on the first query word keeps only that kind's section, and the
// rest of the word stays in the query (D-15). With --action the pick is followed by
// a menu instead (a bug first by a second pick over its requests). Cancelling
// prints nothing and exits 130; with no terminal the core lists the candidates on
// stderr and the exit status is 75.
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
	all := searchSections(recs)
	var keep string
	if len(rest) > 0 {
		var word string
		if word, keep = parseKindPrefix(rest[0]); keep != "" {
			rest = slices.Concat([]string{word}, rest[1:])
			if word == "" {
				rest = rest[1:]
			}
		}
	}
	switch keep {
	case kindAlias:
		all = all[:1]
	case kindBug:
		all = all[1:]
	}
	if keep != "" && len(all[0].Items) == 0 {
		if keep == kindBug {
			fmt.Fprintln(a.Stderr, "no bugs yet")
		} else {
			fmt.Fprintln(a.Stderr, "no review request aliases yet")
		}
		return 1
	}
	sections, total := capSections(all, protocol.PickMaxItems)
	if total > protocol.PickMaxItems {
		fmt.Fprintf(a.Stderr, "%s search: showing the first %d of %d entries\n", a.name("review"), protocol.PickMaxItems, total)
	}
	id, code, ok := a.pickIn("search", protocol.PickRequest{
		Title:    a.name("review") + " search",
		Sections: sections,
		Query:    strings.Join(rest, " "),
		Prompt:   "> ",
	})
	if !ok {
		return code
	}
	if alias, isReq := strings.CutPrefix(id, "r:"); isReq {
		if q, found := recs.byAlias(alias); found {
			if o.action {
				return a.requestMenu(recs, q)
			}
			if stdoutIsTerminal(a.Stdout) {
				fmt.Fprint(a.Stdout, requestBlock(q))
				return 0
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

// pickedBug handles a picked bug: without action, on a terminal stdout its
// bugBlock (the link folded in), otherwise its bugLine (D-17, amended for terminal
// stdout only on 2026-11-30), which `update "$(review search ...)"` resolves
// through the bug: prefix; with action a second pick over its requests followed by
// the menu. With action a bug with no requests says so and fails, unless it has a
// tracker link to open.
//
// When the bug has a link (bug_url, D-15) it is shown: in the block on a terminal;
// on stderr after a plain pick otherwise, because stdout must stay the one line
// that update reads; with action, as a first menu row that opens it. The templates
// are looked at only for a picked bug, and only a user with a bug_url pays for it.
func (a *App) pickedBug(recs Records, bugID string, action bool) int {
	reqs := recs.under(bugID)
	bug, _ := recs.bug(bugID)
	var link string
	if linker := a.bugLinker(); linker != nil {
		link = linker(bug)
	}
	if link != "" && action {
		return a.bugMenu(recs, bugID, link, reqs)
	}
	if !action && stdoutIsTerminal(a.Stdout) {
		fmt.Fprint(a.Stdout, bugBlock(bug, reqs, link))
		return 0
	}
	if link != "" {
		fmt.Fprintf(a.Stderr, "bug %s: %s\n", matcher.Sanitize(bugID), matcher.Sanitize(link))
	}
	if !action {
		fmt.Fprintln(a.Stdout, bugLine(bug))
		return 0
	}
	if len(reqs) == 0 {
		fmt.Fprintf(a.Stderr, "bug %s has no review requests\n", matcher.Sanitize(bugID))
		return 1
	}
	return a.pickBugRequest(recs, bugID, reqs)
}

// pickBugRequest is the second pick over the requests filed under a bug, followed
// by the request menu.
func (a *App) pickBugRequest(recs Records, bugID string, reqs []Request) int {
	rows := make([]protocol.PickItem, len(reqs))
	for i, q := range reqs {
		rows[i] = requestRow(q)
	}
	id, code, ok := a.pickIn("search", protocol.PickRequest{
		Title:  matcher.Sanitize(bugID) + " requests",
		Header: requestSectionHeader,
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

// bugMenu is what --action offers for a bug that has a tracker link: open the link
// and, when the bug has requests, go on to pick one of them (the flow of a bug
// without a link).
func (a *App) bugMenu(recs Records, bugID, link string, reqs []Request) int {
	items := []protocol.PickItem{
		{ID: "open", Cells: []string{"open bug", "open its tracker page"}, Search: []string{"open bug"}},
	}
	if len(reqs) > 0 {
		items = append(items, protocol.PickItem{ID: "requests", Cells: []string{"requests", "pick one of its review requests"}, Search: []string{"requests"}})
	}
	id, code, ok := a.pickIn("search", protocol.PickRequest{
		Title:  "bug " + matcher.Sanitize(bugID),
		Header: []string{"action", "what it does"},
		Items:  items,
		Prompt: "> ",
	})
	if !ok {
		return code
	}
	switch id {
	case "open":
		return a.openBug(link)
	case "requests":
		if len(reqs) > 0 {
			return a.pickBugRequest(recs, bugID, reqs)
		}
	}
	fmt.Fprintf(a.Stderr, "%s search: the picker returned an unknown choice\n", a.name("review"))
	return 1
}

// openBug opens a bug's link. With no way to open it here the link is printed on
// stdout, like the url action; any other failure says why and prints it too.
func (a *App) openBug(link string) int {
	err := openURL(a, link)
	switch {
	case err == nil:
		fmt.Fprintf(a.Stderr, "opened %s\n", matcher.Sanitize(link))
		return 0
	case errors.Is(err, errNoOpener):
		fmt.Fprintln(a.Stdout, matcher.Sanitize(link))
		return 0
	}
	fmt.Fprintf(a.Stderr, "%s search: cannot open the link: %s\n", a.name("review"), matcher.Sanitize(err.Error()))
	fmt.Fprintln(a.Stdout, matcher.Sanitize(link))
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
		return a.editRequest("search", recs, q)
	case "remove":
		return a.removeRequest(q)
	}
	fmt.Fprintf(a.Stderr, "%s search: the picker returned an unknown choice\n", a.name("review"))
	return 1
}

// editRequest is the edit form of `search --action` (verb "search") and of `alias
// edit` without change flags (verb "alias edit", D-07): the save form (offerForm(),
// reached through the runOfferForm seam, in the D-19 order) prefilled with the
// request's alias, bugs and note, saved through the records file with the same
// rules as `alias edit` with flags: the alias stays unique and a new bug is
// created in the same edit. Bugs the form keeps stay in their recorded order, and
// a bug the records no longer know is not dropped. Its messages start with the
// command name and verb.
func (a *App) editRequest(verb string, recs Records, q Request) int {
	name := a.name("review")
	prefix := name + " search"
	if verb != "search" {
		prefix = a.name(a.cmdID()) + " " + verb
	}
	tty, err := openTTY()
	if err != nil {
		fmt.Fprintf(a.Stderr, "%s: editing needs a terminal; nothing changed (without one use: %s alias edit %s ...)\n", prefix, name, matcher.Sanitize(q.Alias))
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
	if err := runOfferForm(tty, "edit "+matcher.Sanitize(q.Alias), recentBugs(recs), &ans); err != nil {
		var interrupted *formrun.InterruptedError
		if errors.Is(err, formrun.ErrFormCancelled) || errors.As(err, &interrupted) {
			fmt.Fprintln(a.Stderr, "nothing changed")
			return protocol.PickExitCancelled
		}
		fmt.Fprintf(a.Stderr, "%s: %s\n", prefix, matcher.Sanitize(err.Error()))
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
		return a.recFailure(verb, err)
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

// openerWait is how long startOpener waits for xdg-open to finish before it leaves
// it running: some desktops keep xdg-open alive while a freshly started browser
// runs, and killing it then would kill the browser.
const openerWait = 3 * time.Second

// lookPath and startOpener are the seams under the default openURL; only a test
// replaces them.
var (
	lookPath    = exec.LookPath
	startOpener = func(u string) error {
		// No shell: u is one argv word, and it starts with a scheme, so xdg-open
		// cannot read it as an option. Its own output stays out of ours.
		cmd := exec.Command("xdg-open", u)
		if err := cmd.Start(); err != nil {
			return err
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			return err
		case <-time.After(openerWait):
			return nil
		}
	}
)

// defaultOpenURL opens u with xdg-open. It refuses anything but an http or https
// link (the scheme is checked again here, right before the link leaves the
// process), and it uses the opener only when xdg-open is on PATH and a display is
// set; otherwise it returns errNoOpener and the caller prints the link instead.
func defaultOpenURL(a *App, u string) error {
	parsed, err := url.Parse(u)
	if err != nil {
		return fmt.Errorf("not a link: %w", err)
	}
	if scheme := strings.ToLower(parsed.Scheme); scheme != "http" && scheme != "https" {
		return errors.New("only http and https links are opened")
	}
	if a.Getenv("DISPLAY") == "" && a.Getenv("WAYLAND_DISPLAY") == "" {
		return errNoOpener
	}
	if _, err := lookPath("xdg-open"); err != nil {
		return errNoOpener
	}
	return startOpener(u)
}

// openURL opens u with the system opener; a test replaces it.
var openURL = defaultOpenURL
