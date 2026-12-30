//go:build !windows

package ggcef

import "context"

// released has nothing to wait for: here a file that is open can be opened again.
func released(context.Context, string) error { return nil }
