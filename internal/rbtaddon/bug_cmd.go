package rbtaddon

func init() {
	register(subcommand{
		names:   []string{"bug"},
		summary: "bugs that hold review requests: add, ls, show, edit, rm",
		run:     runBug,
	})
}

func runBug(a *App, args []string) int { return a.recFailure("bug", errTodo) }
