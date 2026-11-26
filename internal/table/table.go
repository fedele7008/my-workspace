// Package table writes plain aligned columns for listings on stdout, shared by
// the core's add-ons.
package table

import "io"

// Write is not implemented yet.
func Write(w io.Writer, header []string, rows [][]string, marks []string) {}

// WriteBare is not implemented yet.
func WriteBare(w io.Writer, header []string, rows [][]string) {}
