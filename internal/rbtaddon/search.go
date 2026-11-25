package rbtaddon

import (
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// This file is the search verb (RBT-08, D-27). The first cut only has the shapes
// the tests name.

// pickFn asks the core's picker; a test replaces it.
var pickFn = func(c addonsdk.Context, req protocol.PickRequest) (string, error) { return c.Pick(req) }

// confirmTTY asks a yes/no question on the controlling terminal; a test replaces it.
var confirmTTY = func(prompt string) (bool, error) { return false, nil }

func searchRows(r Records) []protocol.PickItem { return nil }

func requestLine(q Request) string { return "" }

func reviewURL(server string, id int) string { return "" }

func (a *App) runSearch(args []string) int { return 1 }
