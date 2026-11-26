package rbtaddon

// RED stub: the real helpers arrive with the green commit.

const maxBugPattern = 256

func checkBugFromBranch(s string) error { return nil }

func checkBugURL(s string) error { return nil }

func checkBugFields(p, orig Profile) error { return nil }

func branchBug(pattern, branch string) (id string, ok bool, err error) { return "", false, nil }

func expandBugURL(tmpl, id string) string { return tmpl }
